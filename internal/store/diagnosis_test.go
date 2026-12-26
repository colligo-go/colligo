package store

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func (s *Store) set(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func TestTheEngineIsReadBackFromTheDatabase(t *testing.T) {
	s, _ := runOn(t, freshName(t))
	version, settings, err := s.Engine(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Setting{{"busy_timeout", "5000"}, {"foreign_keys", "1"}, {"journal_mode", "wal"}, {"synchronous", "1"}}
	if !strings.HasPrefix(version, "3.") || !reflect.DeepEqual(settings, want) {
		t.Errorf("SQLite %q with %v, want %v", version, settings, want)
	}
}

func TestTheQueueIsWhatNoGroupVerifiedOfTheFilesThatAFetchStillTakes(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	if q, err := s.Queue(ctx); err != nil || q != (Queue{}) {
		t.Fatalf("an empty study has %+v to download (%v)", q, err)
	}
	first := declaredFile(t, s, run)
	for i, f := range []struct {
		id     string
		status string
		size   any
		origin string
	}{
		{"downloading", "downloading", 20 << 20, "fetched"},
		{"failed", "failed", nil, "fetched"},
		{"left out", "failed", 700, "fetched"},
		{"done", "done", 700, "fetched"},
		{"stale", "stale", 700, "fetched"},
		{"superseded", "superseded", 700, "fetched"},
		{"adopted", "adopted", 700, "adopted"},
	} {
		s.set(t, `INSERT INTO files (id, sample_id, url, path, format, size_expected, status, origin, created_at, updated_at)
			SELECT ?, sample_id, url || ?, path || ?, format, ?, ?, ?, created_at, updated_at FROM files WHERE id = ?`,
			f.id, i, i, f.size, f.status, f.origin, string(first.ID()))
	}
	s.set(t, `INSERT INTO file_groups (file_id, idx, byte_offset, size, state) VALUES ('downloading', 0, 0, 8388608, 'verified'), ('downloading', 1, 8388608, 8388608, 'pending')`)
	s.set(t, `INSERT INTO discrepancies (run_id, file_id, field, severity, created_at) VALUES (?, 'left out', 'file_left_out', 'advisory', '2026-12-06T12:00:00.000Z')`, run.ID())
	if q, err := s.Queue(ctx); err != nil || q != (Queue{Files: 3, Bytes: 42 + 12<<20, Unsized: 1}) {
		t.Errorf("%+v to download (%v), want the 42 bytes, the 12 MiB that no group verified and one file without a size", q, err)
	}
	held, err := s.Tally(ctx)
	want := map[model.Status]int{"pending": 1, "downloading": 1, "failed": 2, "done": 1, "stale": 1, "superseded": 1, "adopted": 1}
	if err != nil || !reflect.DeepEqual(held, want) {
		t.Errorf("%v (%v), want %v", held, err, want)
	}
}

func TestTheLastFailuresComeFromFilesDiscrepanciesAndRuns(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	file, id := string(f.ID()), run.ID()
	s.set(t, `INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES
		(?, ?, 'downloading', 'failed', 'gave up', '2026-12-06T12:00:01.000Z'), (?, ?, 'failed', 'queued', 'again', '2026-12-06T12:00:02.000Z'),
		(?, ?, 'downloading', 'abandoned', 'gave up again', '2026-12-06T12:00:03.000Z')`, id, file, id, file, id, file)
	s.set(t, `INSERT INTO discrepancies (run_id, field, severity, created_at) VALUES
		(?, 'run_without_files', 'blocking', '2026-12-06T12:00:03.000Z'), (?, 'run_left_out', 'advisory', '2026-12-06T12:00:04.000Z')`, id, id)
	s.set(t, `UPDATE tool_runs SET ended_at = '2026-12-06T12:00:05.000Z', exit_code = 2 WHERE id = ?`, id)
	s.set(t, `INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, step, argv_shape, started_at, ended_at, exit_code)
		SELECT contract_version, 'scribo', tool_version, git_sha, go_version, 'render', argv_shape, started_at, '2026-12-06T12:00:07.000Z', 2 FROM tool_runs`)
	want := []Failure{
		{Step: "fetch", What: "run_exit_2"},
		{Step: "fetch", What: "run_without_files", Severity: "blocking"},
		{Step: "fetch", What: "file_abandoned", Message: "gave up again"},
		{Step: "fetch", What: "file_failed", Message: "gave up"},
	}
	for _, limit := range []int{20, 2} {
		got, err := s.Failures(ctx, limit)
		if err != nil || !reflect.DeepEqual(got, want[:min(limit, len(want))]) {
			t.Errorf("the last %d are %+v (%v)", limit, got, err)
		}
	}
}
