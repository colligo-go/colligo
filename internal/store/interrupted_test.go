package store

import (
	"context"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func seedFiles(t *testing.T, s *Store, statuses map[string]string) {
	t.Helper()
	at := s.timestamp()
	stmts := []string{
		`INSERT OR IGNORE INTO sources (id, classification, declared_at) VALUES ('ena', 'public', '` + at + `')`,
		`INSERT OR IGNORE INTO experiments (id, source, type, declared_at) VALUES ('PRJ1', 'ena', 'rnaseq', '` + at + `'), ('PRJ2', 'ena', 'rnaseq', '` + at + `')`,
		`INSERT OR IGNORE INTO samples (id, experiment_id, accession, role, confidence) VALUES ('s1', 'PRJ1', 'SRR1', 'run', 'declared'), ('s2', 'PRJ2', 'SRR2', 'run', 'declared')`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, status := range statuses {
		sample := "s1"
		if id[0] == 'b' {
			sample = "s2"
		}
		if _, err := s.db.Exec(`INSERT INTO files (id, sample_id, origin, status, created_at, updated_at) VALUES (?, ?, 'fetched', ?, ?, ?)`, id, sample, status, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func reopen(t *testing.T, name secret.Name) *Store {
	t.Helper()
	s, err := openLocal(t, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAKilledFetchIsReportedOnTheNextOpening(t *testing.T) {
	name := freshName(t)
	s := reopen(t, name)
	seedFiles(t, s, map[string]string{"a1": "done", "a2": "downloading", "b1": "failed", "b2": "done"})
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	in := reopen(t, name).Interrupted()
	if in == nil {
		t.Fatal("a fetch that never ended was not reported")
	}
	if in.Step != "fetch" || in.Cancelled || in.NotDone != 2 || len(in.Experiments) != 2 || in.Experiments[0] != (ExperimentRef{Source: "ena", ID: "PRJ1"}) || in.StartedAt == "" {
		t.Fatalf("got %+v", in)
	}
}

func TestAnInterruptedFetchIsReportedUntilAFetchEnds(t *testing.T) {
	name := freshName(t)
	s := reopen(t, name)
	seedFiles(t, s, map[string]string{"a1": "retrying"})
	run, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = reopen(t, name)
	if in := s.Interrupted(); in == nil || !in.Cancelled || in.NotDone != 1 {
		t.Fatalf("an interrupted fetch (exit 4) gave %+v", in)
	}
	status, err := s.BeginRun(context.Background(), RunMeta{Step: "status", ArgvShape: "status"})
	if err != nil {
		t.Fatal(err)
	}
	if err := status.End(0); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = reopen(t, name)
	if s.Interrupted() == nil {
		t.Fatal("a status run hid the interrupted fetch")
	}
	fetch, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := fetch.End(3); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if in := reopen(t, name).Interrupted(); in != nil {
		t.Fatalf("a fetch that ended still reports %+v", in)
	}
}

func TestNothingIsReportedWhenEveryFileIsDone(t *testing.T) {
	name := freshName(t)
	s := reopen(t, name)
	seedFiles(t, s, map[string]string{"a1": "done"})
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if in := reopen(t, name).Interrupted(); in != nil {
		t.Fatalf("got %+v", in)
	}
}

func TestWhatIsLeftOutIsNotLeftToDo(t *testing.T) {
	for _, step := range []string{"fetch", "verify"} {
		t.Run(step, func(t *testing.T) {
			name := freshName(t)
			s := reopen(t, name)
			seedFiles(t, s, map[string]string{"a1": "downloading", "a2": "stale", "a3": "done"})
			if _, err := s.BeginRun(context.Background(), RunMeta{Step: step, ArgvShape: step}); err != nil {
				t.Fatal(err)
			}
			s.Close()
			s = reopen(t, name)
			if in := s.Interrupted(); in == nil || in.NotDone != 1 || in.Stale != 1 || in.NotVerified != map[string]int{"verify": 1}[step] {
				t.Fatalf("before: %+v", in)
			}
			run, err := s.BeginRun(context.Background(), RunMeta{Step: step, ArgvShape: step})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := run.SaveSourceSet(context.Background(), "PRJ1", nil, []LeftOut{{Run: "SRR1", Reason: "why"}}); err != nil {
				t.Fatal(err)
			}
			s.Close()
			if in := reopen(t, name).Interrupted(); in != nil {
				t.Fatalf("after: %+v", in)
			}
		})
	}
}

func TestAKilledVerifyIsReportedWithTheDoneFilesItDidNotRead(t *testing.T) {
	name := freshName(t)
	s := reopen(t, name)
	seedFiles(t, s, map[string]string{"a1": "done", "a2": "done", "b1": "done"})
	if _, err := s.db.Exec(`UPDATE files SET last_verified_at = '2026-01-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "verify", ArgvShape: "verify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE files SET last_verified_at = ? WHERE id = 'a1'`, s.timestamp()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = reopen(t, name)
	in := s.Interrupted()
	if in == nil || in.Step != "verify" || in.Cancelled || in.NotDone != 0 || in.NotVerified != 2 {
		t.Fatalf("a verify killed after one of three files gave %+v", in)
	}
	again, err := s.BeginRun(context.Background(), RunMeta{Step: "verify", ArgvShape: "verify"})
	if err != nil {
		t.Fatal(err)
	}
	if err := again.End(0); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if in := reopen(t, name).Interrupted(); in != nil {
		t.Fatalf("a verify that ended still reports %+v", in)
	}
}

func TestAnInterruptionCountsStaleFilesApartAndSupersededOnesNowhere(t *testing.T) {
	name := freshName(t)
	s := reopen(t, name)
	seedFiles(t, s, map[string]string{"a1": "done", "a2": "superseded", "a3": "stale", "b1": "downloading"})
	if _, err := s.BeginRun(context.Background(), RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	in := reopen(t, name).Interrupted()
	if in == nil || in.NotDone != 1 || in.Stale != 1 || len(in.Experiments) != 1 || in.Experiments[0].ID != "PRJ2" {
		t.Fatalf("got %+v: one file a fetch moves, one stale, and the superseded one nowhere", in)
	}
}
