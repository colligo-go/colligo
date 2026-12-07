package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/colligo-go/colligo/internal/buildinfo"
)

// RunMeta is what a run says about itself in tool_runs. Step is the command
// (fetch, verify, status). ArgvShape is the shape of the command line with
// every value removed (CONFIDENTIALITY.md). ConfigHash is the canonical hash
// of the effective configuration, empty when there is none.
type RunMeta struct {
	Step       string
	ArgvShape  string
	ConfigHash string
}

func nullable(text string) sql.NullString {
	return sql.NullString{String: text, Valid: text != ""}
}

func (s *Store) insertRun(ctx context.Context, meta RunMeta) (int64, error) {
	host, err := os.Hostname()
	if err != nil {
		host = ""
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

// BeginRun writes the tool_runs row of this execution and starts its writer.
func (s *Store) BeginRun(ctx context.Context, meta RunMeta) (*Run, error) {
	id, err := s.insertRun(ctx, meta)
	if err != nil {
		return nil, err
	}
	w, err := newWriter(ctx, s, id)
	if err != nil {
		return nil, err
	}
	s.active = w
	return &Run{s: s, id: id, w: w}, nil
}

func (r *Run) ID() int64 { return r.id }

func (r *Run) write(ctx context.Context, u urgency, op operation) error {
	return r.w.send(ctx, u, op)
}

// End shuts the run down in the order of SPEC §8: it stops accepting
// events, drains the ones already sent and commits them, then writes
// ended_at and exit_code in a durable commit. Cancel the work first: an
// event sent after End is ErrClosed.
func (r *Run) End(code int) error {
	drained := r.w.close()
	if errors.Is(drained, ErrClosed) {
		return ErrClosed
	}
	ctx := context.Background()
	r.s.active = nil
	defer r.w.conn.Close()
	tx, err := r.w.conn.BeginTx(ctx, nil)
	if err != nil {
		return errors.Join(drained, &WriteError{Err: err})
	}
	if err := endRun(ctx, tx, r.id, code, r.s.timestamp()); err != nil {
		return errors.Join(drained, &WriteError{Err: err}, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return errors.Join(drained, &WriteError{Err: err})
	}
	if err := r.s.makeDurable(ctx, r.w.conn); err != nil {
		return errors.Join(drained, &WriteError{Err: err})
	}
	return drained
}

func (r Run) String() string   { return fmt.Sprintf("run %d", r.id) }
func (r Run) GoString() string { return r.String() }
