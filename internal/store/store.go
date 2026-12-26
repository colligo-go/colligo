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
	"runtime"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const timeLayout = "2006-01-02T15:04:05.000Z"

type Store struct {
	db          *sql.DB
	name        secret.Name
	file        secret.Name
	root        secret.Name
	mode        JournalMode
	overridden  bool
	filesystem  Filesystem
	warnings    []string
	now         func() time.Time
	fs          fsaccess.FS
	lock        io.Closer
	interrupted *Interruption
	restricted  bool
	salt        []byte
	active      *writer
}

type options struct {
	mode       JournalMode
	now        func() time.Time
	detect     func(dir string) (Filesystem, error)
	fs         fsaccess.FS
	study      string
	classified string
	exposure   Exposure
	platform   string
}

type Option func(*options) error

// WithJournalMode overrides the journal mode the filesystem would choose. WAL
// is refused on a filesystem not known to be local, where it can corrupt in
// silence (CONTRACT.md §2).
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

// WithFS replaces the disk on which the store takes the lock of the study and
// syncs what a durable commit wrote. The database is still a file of SQLite.
func WithFS(fsys fsaccess.FS) Option {
	return func(o *options) error {
		if fsys == nil {
			return errors.New("store: filesystem is required")
		}
		o.fs = fsys
		return nil
	}
}

// WithStudy names the study and its classification, which never changes
// (CONFIDENTIALITY.md §2). What a Restricted study prints is opaque, whatever
// the name it is opened with, and it keeps no body of a response.
func WithStudy(id, classification string) Option {
	return func(o *options) error {
		if classification != Public && classification != Restricted {
			return &SchemaError{Reason: fmt.Sprintf("classification %q is neither public nor restricted", classification)}
		}
		o.study, o.classified = id, classification
		return nil
	}
}

// Open opens the study database at name as CONTRACT.md §2 says, creating it
// when it does not exist; its directory must exist. The contract tables are
// checked before anything is written.
func Open(ctx context.Context, name secret.Name, opts ...Option) (*Store, error) {
	o := options{now: time.Now, detect: detectFilesystem, fs: fsaccess.OS{}, platform: runtime.GOOS}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			return nil, err
		}
	}
	if o.classified == Restricted && !name.Restricted() {
		name = name.Restrict(Hidden)
	}
	db, err := name.Absolute()
	if err != nil {
		return nil, &OpenError{Name: name, Reason: "cannot resolve the path", Err: err}
	}
	s := &Store{name: db, root: db.Dir(), now: o.now, fs: o.fs, restricted: o.classified == Restricted}
	if s.file, err = db.RealPath(); err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot find its directory", Err: err}
	}
	if s.restricted {
		if err := s.checkExposure(o); err != nil {
			return nil, err
		}
	} else if s.isSynced(o) {
		s.warnings = append(s.warnings, "the study is in a folder that is copied to a cloud: the copy may take the database while it is written, and takes every partial download")
	}
	if err := s.resolveJournalMode(o, fsaccess.Reveal(s.file.Dir().Raw)); err != nil {
		return nil, err
	}
	if err := s.createFile(); err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot create", Err: err}
	}
	s.db = sql.OpenDB(newConnector(dsnFor(fsaccess.Reveal(db.Raw), s.mode)))
	s.db.SetMaxOpenConns(4)
	if err := s.prepare(ctx, o); err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	return s, nil
}

func (s *Store) resolveJournalMode(o options, dir string) error {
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
		return &JournalModeError{Name: s.name, Kind: fs.Type}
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

func (s *Store) createFile() error {
	there, err := fsaccess.OS{}.Exists(s.file.Raw)
	if err != nil || there {
		return err
	}
	f, err := fsaccess.OS{}.OpenWrite(s.file)
	if err != nil {
		return err
	}
	return f.Close()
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
	lock, err := s.fs.Lock(s.mutex())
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

func (s *Store) mutex() secret.Name { return s.file.WithSuffix("-mutex") }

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

// Warnings are what opening and BeginRun found that the user must hear about
// on stderr: a filesystem not known to be local, an override, no locks.
func (s *Store) Warnings() []string { return append([]string(nil), s.warnings...) }

func (s *Store) timestamp() string { return s.now().UTC().Format(timeLayout) }

func (s Store) String() string   { return "study database " + s.name.String() }
func (s Store) GoString() string { return s.String() }
