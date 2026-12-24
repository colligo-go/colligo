package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

// Interruption is the last fetch or verify of the study when it never wrote
// its end (the process was killed) or ended interrupted (exit 4), with files
// still outside done, or, for a verify, done files it did not verify:
// RELIABILITY.md M7. NotDone counts the files a fetch would still move,
// neither stale nor superseded; Stale the files verify found no longer
// matching, which no command resumes; a superseded file counts nowhere.
// Experiments are the ones with files not done, for the command that
// resumes them. Running means that the run did not end because another
// process is still at it.
type Interruption struct {
	RunID       int64
	Step        string
	StartedAt   string
	Cancelled   bool
	Running     bool
	NotDone     int
	NotVerified int
	Stale       int
	Experiments []ExperimentRef
}

// ExperimentRef names an experiment and the source it was fetched from.
type ExperimentRef struct {
	Source string
	ID     string
}

// Interrupted is what opening found about an earlier run, nil when the last
// fetch or verify ended, or when every file is done.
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
		ended sql.NullString
		code  sql.NullInt64
	)
	err := s.db.QueryRowContext(ctx, `SELECT id, step, started_at, ended_at, exit_code FROM tool_runs
		WHERE tool = 'colligo' AND step IN ('fetch', 'verify') ORDER BY id DESC LIMIT 1`).Scan(&in.RunID, &step, &in.StartedAt, &ended, &code)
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
	rows, err := s.db.QueryContext(ctx, `SELECT e.source, e.id, count(*) FROM files f JOIN samples s ON s.id = f.sample_id JOIN experiments e ON e.id = s.experiment_id
		WHERE f.status NOT IN ('done', 'stale', 'superseded') GROUP BY e.source, e.id ORDER BY e.id`)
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
		in.Experiments = append(in.Experiments, experiment)
		in.NotDone += n
	}
	if err := rows.Err(); err != nil {
		return &OpenError{Name: s.name, Reason: "cannot count the files outside done", Err: err}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM files WHERE status = 'stale'`).Scan(&in.Stale); err != nil {
		return &OpenError{Name: s.name, Reason: "cannot count the stale files", Err: err}
	}
	if in.Step == "verify" {
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM files WHERE status = 'done' AND (last_verified_at IS NULL OR last_verified_at < ?)`, in.StartedAt).Scan(&in.NotVerified); err != nil {
			return &OpenError{Name: s.name, Reason: "cannot count the files the interrupted verify did not read", Err: err}
		}
	}
	if in.Running || in.NotDone > 0 || in.NotVerified > 0 || in.Stale > 0 {
		s.interrupted = &in
	}
	return nil
}
