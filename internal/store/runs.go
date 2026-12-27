package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/colligo-go/colligo/internal/buildinfo"
)

// RunMeta is what a run says about itself in tool_runs. ArgvShape has every
// value removed (CONFIDENTIALITY.md); ConfigHash is the hash of Configuration,
// both empty without one. Permissive lets it begin with a clock that is behind.
type RunMeta struct {
	Step          string
	ArgvShape     string
	ConfigHash    string
	Configuration []byte
	Permissive    bool
}

func nullable(text string) sql.NullString {
	return sql.NullString{String: text, Valid: text != ""}
}

func (s *Store) insertRun(ctx context.Context, meta RunMeta) (int64, error) {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	if len(meta.Configuration) > 0 {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO study_meta (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO NOTHING`,
			configurationKey+meta.ConfigHash, meta.Configuration, s.timestamp()); err != nil {
			return 0, &WriteError{Err: err}
		}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO tool_runs
		(contract_version, tool, tool_version, git_sha, go_version, host, step, config_hash, argv_shape, started_at)
		VALUES (?, 'colligo', ?, ?, ?, ?, ?, ?, ?, ?)`,
		ContractVersion, buildinfo.Version(), buildinfo.GitSHA(), runtime.Version(),
		nullable(host), nullable(meta.Step), nullable(meta.ConfigHash), meta.ArgvShape, s.timestamp())
	if err != nil {
		return 0, &WriteError{Err: err}
	}
	return res.LastInsertId()
}

const configurationKey = "configuration:"

// LastConfiguration is the Configuration of the last fetch or adopt that recorded
// something of a file or ended without a fatal failure, and when it began. It is
// nil when there is none, or when the version that ran kept only the hash.
func (s *Store) LastConfiguration(ctx context.Context) (configuration []byte, startedAt string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT m.value, r.started_at FROM tool_runs r LEFT JOIN study_meta m ON m.key = ? || r.config_hash
		WHERE r.tool = 'colligo' AND r.step IN ('fetch', 'adopt') AND (r.exit_code IN (0, 3) OR EXISTS (SELECT 1 FROM file_events WHERE run_id = r.id))
		ORDER BY r.id DESC LIMIT 1`, configurationKey).Scan(&configuration, &startedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	return configuration, startedAt, err
}

func endRun(ctx context.Context, tx *sql.Tx, id int64, code int, at string) error {
	res, err := tx.ExecContext(ctx, `UPDATE tool_runs SET ended_at = ?, exit_code = ? WHERE id = ? AND tool = 'colligo' AND ended_at IS NULL`, at, code, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("run %d is not an open colligo run", id)
	}
	return nil
}

// Run is one execution of Colligo with its row in tool_runs and the writer
// goroutine that carries every write of the execution (SPEC §8).
type Run struct {
	s  *Store
	id int64
	w  *writer
}

const stepStatus = "status"

// BeginRun writes the tool_runs row of this execution and starts its writer.
// Any step but status first takes the study for this process until End or
// Close: BusyError while another one holds it, ClockError with a clock behind.
func (s *Store) BeginRun(ctx context.Context, meta RunMeta) (*Run, error) {
	if meta.Step != stepStatus {
		if err := s.hold(ctx); err != nil {
			return nil, errors.Join(err, s.release())
		}
	}
	behind, err := s.ClockBehind(ctx)
	if err != nil {
		return nil, errors.Join(err, s.release())
	}
	if behind != nil {
		if meta.Step != stepStatus && !meta.Permissive {
			return nil, errors.Join(behind, s.release())
		}
		s.warnings = append(s.warnings, behind.Error())
	}
	id, err := s.insertRun(ctx, meta)
	if err != nil {
		return nil, errors.Join(err, s.release())
	}
	w, err := newWriter(ctx, s, id)
	if err != nil {
		return nil, errors.Join(err, s.release())
	}
	s.active = w
	return &Run{s: s, id: id, w: w}, nil
}

// ClockBehind is the clock of this machine when it is behind the last event that
// the study recorded, and nil when it is not.
func (s *Store) ClockBehind(ctx context.Context) (*ClockError, error) {
	var recorded string
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(ended_at, (SELECT occurred_at FROM file_events WHERE run_id = r.id ORDER BY id DESC LIMIT 1), started_at)
		FROM tool_runs r WHERE tool = 'colligo' AND step IN ('fetch', 'recheck', 'verify', 'adopt') ORDER BY id DESC LIMIT 1`).Scan(&recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot read the time of its last event", Err: err}
	}
	last, err := time.Parse(time.RFC3339, recorded)
	if err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot read the time of its last event", Err: err}
	}
	if now := s.now().UTC().Truncate(time.Millisecond); now.Before(last) {
		return &ClockError{Name: s.name, Now: now, Last: last}, nil
	}
	return nil, nil
}

func (r *Run) ID() int64 { return r.id }

func (r *Run) write(ctx context.Context, u urgency, op operation) error {
	return r.w.send(ctx, u, op)
}

// End commits the events already sent, writes ended_at and exit_code and
// releases the study (SPEC §8). Cancel the work first: an event sent after End
// is ErrClosed.
func (r *Run) End(code int) error {
	drained := r.w.close()
	if errors.Is(drained, ErrClosed) {
		return ErrClosed
	}
	r.s.active = nil
	defer r.w.conn.Close()
	return errors.Join(drained, r.commitEnd(context.Background(), code), r.s.release())
}

func (r *Run) commitEnd(ctx context.Context, code int) error {
	tx, err := r.w.conn.BeginTx(ctx, nil)
	if err != nil {
		return &WriteError{Err: err}
	}
	if err := endRun(ctx, tx, r.id, code, r.s.timestamp()); err != nil {
		return errors.Join(&WriteError{Err: err}, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return &WriteError{Err: err}
	}
	if err := r.s.makeDurable(); err != nil {
		return &WriteError{Err: err}
	}
	return nil
}

func (r Run) String() string   { return fmt.Sprintf("run %d", r.id) }
func (r Run) GoString() string { return r.String() }
