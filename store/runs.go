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

// Run is one execution of Colligo with its row in tool_runs.
type Run struct {
	s  *Store
	id int64
}

// BeginRun writes the tool_runs row of this execution.
func (s *Store) BeginRun(ctx context.Context, meta RunMeta) (*Run, error) {
	id, err := s.insertRun(ctx, meta)
	if err != nil {
		return nil, err
	}
	return &Run{s: s, id: id}, nil
}

func (r *Run) ID() int64 { return r.id }

// End writes ended_at and exit_code.
func (r *Run) End(code int) error {
	ctx := context.Background()
	tx, err := r.s.db.BeginTx(ctx, nil)
	if err != nil {
		return &WriteError{Err: err}
	}
	if err := endRun(ctx, tx, r.id, code, r.s.timestamp()); err != nil {
		return errors.Join(&WriteError{Err: err}, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return &WriteError{Err: err}
	}
	return nil
}
