// Package store is the study database of the heavy door: the SQLite schema
// of SPEC §3, opened as CONTRACT.md §2 says, with every write serialised by
// one writer goroutine (SPEC §8). The light door never imports it.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const timeLayout = "2006-01-02T15:04:05.000Z"

// Store is one open study database.
type Store struct {
	db          *sql.DB
	name        secret.Name
	root        string
	mode        JournalMode
	overridden  bool
	filesystem  Filesystem
	warnings    []string
	now         func() time.Time
	syncDir     func() error
	takeLock    func() (io.Closer, error)
	lockHeld    func() (bool, error)
	lock        io.Closer
	interrupted *Interruption
	active      *writer
}

type options struct {
	mode       JournalMode
	now        func() time.Time
	detect     func(dir string) (Filesystem, error)
	syncDir    func(secret.Name) error
	takeLock   func(secret.Name) (io.Closer, error)
	study      string
	classified string
}

type Option func(*options) error

// WithJournalMode overrides the journal mode the filesystem would choose.
// DELETE is always allowed; WAL is refused on a network filesystem, or one
// statfs cannot tell, because WAL there corrupts in silence (CONTRACT.md
// §2). The override is part of the effective configuration, so it reaches
// tool_runs through config_hash, and the flag that asked for it through
// argv_shape.
func WithJournalMode(mode JournalMode) Option {
	return func(o *options) error {
		if mode != JournalWAL && mode != JournalDelete {
			return fmt.Errorf("store: journal mode %q is neither wal nor delete", mode)
		}
		o.mode = mode
		return nil
	}
}

func WithClock(now func() time.Time) Option {
	return func(o *options) error {
		if now == nil {
			return errors.New("store: clock is required")
		}
		o.now = now
		return nil
	}
}

// WithStudy names the study and its classification. A new database records
// them in study_meta; an existing one must hold the same classification,
// which never changes (CONFIDENTIALITY.md §2). Only "public" is accepted
// until restricted mode exists (Slice 6).
func WithStudy(id, classification string) Option {
	return func(o *options) error {
		if classification != "public" {
			return &SchemaError{Reason: fmt.Sprintf("classification %q: only public studies can be opened until restricted mode exists (Slice 6)", classification)}
		}
		o.study, o.classified = id, classification
		return nil
	}
}

// Open opens the study database at name, creating it when it does not
// exist; its directory must exist. It resolves the journal mode from
// statfs, puts the PRAGMAs of CONTRACT.md §2 in the DSN, reads them back on
// every new connection, checks the contract tables before writing anything,
// creates tool_runs when it is missing and applies the embedded migrations.
func Open(ctx context.Context, name secret.Name, opts ...Option) (*Store, error) {
	o := options{
		now:      time.Now,
		detect:   detectFilesystem,
		syncDir:  func(n secret.Name) error { return fsaccess.OS{}.SyncDir(n.Raw) },
		takeLock: func(n secret.Name) (io.Closer, error) { return fsaccess.OS{}.Lock(n.Raw) },
	}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			return nil, err
		}
	}
	abs, err := fsaccess.Absolute(name.Raw)
	if err != nil {
		return nil, &OpenError{Name: name, Reason: "cannot resolve the path", Err: err}
	}
	s := &Store{name: secret.NewName(abs), root: filepath.Dir(abs), now: o.now}
	s.syncDir = func() error { return o.syncDir(s.name) }
	mutex := s.name.WithSuffix("-mutex")
	s.takeLock = func() (io.Closer, error) { return o.takeLock(mutex) }
	s.lockHeld = func() (bool, error) { return fsaccess.Locked(mutex.Raw) }
	if err := s.resolveJournalMode(o); err != nil {
		return nil, err
	}
	s.db = sql.OpenDB(newConnector(dsnFor(abs, s.mode)))
	s.db.SetMaxOpenConns(4)
	if err := s.prepare(ctx, o); err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	return s, nil
}

func (s *Store) resolveJournalMode(o options) error {
	dir, err := fsaccess.RealDir(s.name.Raw)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot find its directory", Err: err}
	}
	fs, err := o.detect(dir)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot read the filesystem of its directory", Err: err}
	}
	s.filesystem = fs
	s.mode = JournalDelete
	if fs.Local {
		s.mode = JournalWAL
	}
	switch {
	case o.mode == "":
	case o.mode == JournalWAL && s.mode == JournalDelete:
		return &OpenError{Name: s.name, Reason: fmt.Sprintf("journal mode WAL refused on filesystem %s, not known to be local: WAL on a network filesystem corrupts in silence (CONTRACT.md §2)", fs.Type)}
	default:
		s.overridden = o.mode != s.mode
		s.mode = o.mode
	}
	switch {
	case s.overridden:
		s.warnings = append(s.warnings, fmt.Sprintf("journal mode %s, as asked, instead of %s", s.mode, JournalWAL))
	case !fs.Local:
		s.warnings = append(s.warnings, fmt.Sprintf("database on %s: journal mode DELETE instead of WAL, which is safe only on a filesystem known to be local (CONTRACT.md §2)", fs.Type))
	}
	return nil
}

func (s *Store) prepare(ctx context.Context, o options) error {
	if err := s.db.PingContext(ctx); err != nil {
		var pragma *PragmaError
		if errors.As(err, &pragma) {
			return pragma
		}
		return &OpenError{Name: s.name, Reason: "cannot open", Err: err}
	}
	if err := checkContract(ctx, s.db); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, ToolRunsDDL); err != nil {
		return &OpenError{Name: s.name, Reason: "cannot create tool_runs", Err: err}
	}
	if err := s.migrate(ctx); err != nil {
		return err
	}
	if err := s.recordStudy(ctx, o.study, o.classified); err != nil {
		return err
	}
	return s.findInterruption(ctx)
}

// Close closes the database and releases the study. A run that was never
// ended is drained and left without ended_at, as a killed process leaves
// it, so the next opening reports it (RELIABILITY.md M7).
func (s *Store) Close() error {
	var errs []error
	if s.active != nil {
		if err := s.active.close(); err != nil && !errors.Is(err, ErrClosed) {
			errs = append(errs, err)
		}
		errs = append(errs, s.active.conn.Close())
	}
	return errors.Join(append(errs, s.db.Close(), s.release())...)
}

func (s *Store) hold(ctx context.Context) error {
	if s.lock != nil {
		return nil
	}
	lock, err := s.takeLock()
	switch {
	case errors.Is(err, fsaccess.ErrLocked):
		return &BusyError{Name: s.name}
	case errors.Is(err, errors.ErrUnsupported):
		s.warnings = append(s.warnings, "this filesystem has no locks: run one colligo at a time on this study")
		return nil
	case err != nil:
		return &OpenError{Name: s.name, Reason: "cannot take its lock", Err: err}
	}
	s.lock = lock
	return s.findInterruption(ctx)
}

func (s *Store) release() error {
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock = nil
	return lock.Close()
}

func (s *Store) JournalMode() JournalMode { return s.mode }

// Overridden reports whether the journal mode is the one WithJournalMode
// asked for rather than the one the filesystem chose.
func (s *Store) Overridden() bool { return s.overridden }

func (s *Store) Filesystem() Filesystem { return s.filesystem }

// Warnings are what opening and BeginRun found that the user must hear
// about on stderr: a network filesystem, an override, no locks.
func (s *Store) Warnings() []string { return append([]string(nil), s.warnings...) }

func (s *Store) timestamp() string { return s.now().UTC().Format(timeLayout) }

func (s Store) String() string   { return "study database " + s.name.String() }
func (s Store) GoString() string { return s.String() }
