package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

// Interruption is the last fetch, verify or adopt when it did not end
// (RELIABILITY.md M7). NotDone counts what a fetch would still move, NotAdopted
// what an adopt would, and Running means another process is still at it.
type Interruption struct {
	RunID       int64
	Step        string
	StartedAt   string
	Cancelled   bool
	Running     bool
	NotDone     int
	NotAdopted  int
	NotVerified int
	Stale       int
	Experiments []ExperimentRef
}

// ExperimentRef names an experiment, as Shown gives it, and the source it was
// fetched from.
type ExperimentRef struct {
	Source string
	ID     string
}

// Interrupted is what opening found about an earlier run, nil when the last
// one ended, or when it left nothing to do.
func (s *Store) Interrupted() *Interruption { return s.interrupted }

func (s *Store) heldElsewhere() (bool, error) {
	if s.lock != nil {
		return false, nil
	}
	held, err := fsaccess.Locked(s.mutex().Raw)
	if errors.Is(err, errors.ErrUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, &OpenError{Name: s.name, Reason: "cannot read its lock", Err: err}
	}
	return held, nil
}

func (s *Store) findInterruption(ctx context.Context) error {
	s.interrupted = nil
	var (
		in    Interruption
		step  sql.NullString
		shape string
		ended sql.NullString
		code  sql.NullInt64
	)
	err := s.db.QueryRowContext(ctx, `SELECT id, step, coalesce(argv_shape, ''), started_at, ended_at, exit_code FROM tool_runs
		WHERE tool = 'colligo' AND step IN ('fetch', 'verify', 'adopt') ORDER BY id DESC LIMIT 1`).Scan(&in.RunID, &step, &shape, &in.StartedAt, &ended, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot read the earlier runs", Err: err}
	}
	in.Step = step.String
	in.Cancelled = ended.Valid && code.Valid && code.Int64 == 4
	if ended.Valid && !in.Cancelled {
		return nil
	}
	if !ended.Valid {
		if in.Running, err = s.heldElsewhere(); err != nil {
			return err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.source, e.id, count(*) FROM files f JOIN samples sm ON sm.id = f.sample_id JOIN experiments e ON e.id = sm.experiment_id
		WHERE f.origin = 'fetched' AND f.status NOT IN ('done', 'stale', 'superseded') AND NOT `+leftOut+` GROUP BY e.source, e.id ORDER BY e.id`)
	if err != nil {
		return &OpenError{Name: s.name, Reason: "cannot count the files outside done", Err: err}
	}
	defer rows.Close()
	for rows.Next() {
		var experiment ExperimentRef
		var n int
		if err := rows.Scan(&experiment.Source, &experiment.ID, &n); err != nil {
			return &OpenError{Name: s.name, Reason: "cannot count the files outside done", Err: err}
		}
		experiment.ID = s.Shown(experiment.ID)
		in.Experiments = append(in.Experiments, experiment)
		in.NotDone += n
	}
	if err := rows.Err(); err != nil {
		return &OpenError{Name: s.name, Reason: "cannot count the files outside done", Err: err}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE status = 'stale'), count(*) FILTER (WHERE origin = 'adopted' AND status = 'pending')
		FROM files f JOIN samples sm ON sm.id = f.sample_id WHERE NOT `+leftOut).Scan(&in.Stale, &in.NotAdopted); err != nil {
		return &OpenError{Name: s.name, Reason: "cannot count the stale files", Err: err}
	}
	if in.Step == "verify" && !strings.Contains(shape, "--scrub") {
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM files f JOIN samples sm ON sm.id = f.sample_id
			WHERE f.status IN ('done', 'adopted') AND (f.last_verified_at IS NULL OR f.last_verified_at < ?) AND NOT `+leftOut, in.StartedAt).Scan(&in.NotVerified); err != nil {
			return &OpenError{Name: s.name, Reason: "cannot count the files the interrupted verify did not read", Err: err}
		}
	}
	if in.Running || in.NotDone+in.NotAdopted+in.NotVerified+in.Stale > 0 || in.Step == "adopt" {
		s.interrupted = &in
	}
	return nil
}
