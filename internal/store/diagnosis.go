package store

import (
	"context"

	"github.com/colligo-go/colligo/model"
)

// Setting is a PRAGMA with the value that a connection of the study reads back.
type Setting struct {
	Pragma string
	Value  string
}

// Engine is the version of SQLite and the PRAGMAs of CONTRACT.md §2, read back
// and never assumed.
func (s *Store) Engine(ctx context.Context) (version string, settings []Setting, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT sqlite_version()`).Scan(&version); err != nil {
		return "", nil, &OpenError{Name: s.name, Reason: "cannot read its version", Err: err}
	}
	for _, pragma := range []string{"busy_timeout", "foreign_keys", "journal_mode", "synchronous"} {
		var value string
		if err := s.db.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&value); err != nil {
			return "", nil, &OpenError{Name: s.name, Reason: "cannot read PRAGMA " + pragma, Err: err}
		}
		settings = append(settings, Setting{Pragma: pragma, Value: value})
	}
	return version, settings, nil
}

// Queue is what a fetch has still to download: the files, the bytes of them that
// no group has verified, and how many of them have no declared size.
type Queue struct {
	Files   int
	Bytes   int64
	Unsized int
}

func (s *Store) Queue(ctx context.Context) (Queue, error) {
	var q Queue
	err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(max(coalesce(f.size_expected, 0) - coalesce(
			(SELECT sum(g.size) FROM file_groups g WHERE g.file_id = f.id AND g.state = 'verified'), 0), 0)), 0), count(*) FILTER (WHERE f.size_expected IS NULL)
		FROM files f JOIN samples sm ON sm.id = f.sample_id
		WHERE f.origin = 'fetched' AND f.status NOT IN ('done', 'stale', 'superseded') AND NOT `+leftOut).Scan(&q.Files, &q.Bytes, &q.Unsized)
	if err != nil {
		return Queue{}, &OpenError{Name: s.name, Reason: "cannot count what is still to download", Err: err}
	}
	return q, nil
}

// Tally counts the files of the study in each status.
func (s *Store) Tally(ctx context.Context) (map[model.Status]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, count(*) FROM files GROUP BY status`)
	if err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot count its files", Err: err}
	}
	defer rows.Close()
	out := map[model.Status]int{}
	for rows.Next() {
		var status model.Status
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, &OpenError{Name: s.name, Reason: "cannot count its files", Err: err}
		}
		out[status] = n
	}
	return out, rows.Err()
}

// Failure is something that went wrong in a run of colligo: a file that reached
// a status, with the message of its error, a discrepancy, with its severity, or a
// whole run, with its exit code. Message may name anything.
type Failure struct {
	Step     string
	What     string
	Severity string
	Message  string
}

// Failures are the last ones of the study, the newest first.
func (s *Store) Failures(ctx context.Context, limit int) ([]Failure, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT step, what, severity, message FROM (
			SELECT e.occurred_at AS at, 1 AS part, e.id AS id, coalesce(r.step, '') AS step, 'file_' || e.to_status AS what, '' AS severity, coalesce(e.reason, '') AS message
				FROM file_events e JOIN tool_runs r ON r.id = e.run_id WHERE e.to_status IN ('failed', 'abandoned', 'invalid', 'stale')
			UNION ALL
			SELECT d.created_at, 2, d.id, coalesce(r.step, ''), d.field, d.severity, ''
				FROM discrepancies d JOIN tool_runs r ON r.id = d.run_id WHERE d.severity IN ('blocking', 'fatal')
			UNION ALL
			SELECT ended_at, 3, id, coalesce(step, ''), 'run_exit_' || exit_code, '', ''
				FROM tool_runs WHERE tool = 'colligo' AND exit_code IN (2, 3)
		) ORDER BY at DESC, part DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, &OpenError{Name: s.name, Reason: "cannot read its failures", Err: err}
	}
	defer rows.Close()
	var out []Failure
	for rows.Next() {
		var f Failure
		if err := rows.Scan(&f.Step, &f.What, &f.Severity, &f.Message); err != nil {
			return nil, &OpenError{Name: s.name, Reason: "cannot read its failures", Err: err}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
