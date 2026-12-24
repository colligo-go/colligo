package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/model"
)

func TestAJournalTheDatabaseCannotVouchForIsNeverLoaded(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		corrupt func(t *testing.T, s *Store, f File) FileID
		want    string
	}{
		{"a file the study does not hold", func(t *testing.T, s *Store, f File) FileID { return FileID("not-a-file") }, "is not in the study"},
		{"an event the state machine forbids", func(t *testing.T, s *Store, f File) FileID {
			if _, err := s.db.Exec(`INSERT INTO file_events (run_id, file_id, from_status, to_status, reason, occurred_at) VALUES (1, ?, 'pending', 'done', NULL, '2026-12-07T12:00:00Z')`, string(f.ID())); err != nil {
				t.Fatal(err)
			}
			return f.ID()
		}, "is inconsistent in the study database"},
		{"a group after a gap", func(t *testing.T, s *Store, f File) FileID {
			if _, err := s.db.Exec(`INSERT INTO file_groups (file_id, idx, byte_offset, size, cv, state) VALUES (?, 1, 8388608, 10, NULL, 'pending')`, string(f.ID())); err != nil {
				t.Fatal(err)
			}
			return f.ID()
		}, "group 1 does not follow the groups before it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, run := runOn(t, freshName(t))
			f := declaredFile(t, s, run)
			_, err := run.Journal(c.corrupt(t, s, f), f.Name).Load(ctx)
			var journal *downloader.JournalError
			if !errors.As(err, &journal) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a JournalError with %q", err, c.want)
			}
		})
	}
}

func TestACommitOverAJournalThatChangedUnderItIsRefusedAndStopsTheRun(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	first, other := run.Journal(f.ID(), f.Name), run.Journal(f.ID(), f.Name)
	mine, err := first.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := other.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	theirs.Events = append(theirs.Events, downloader.Event{From: model.StatusPending, To: model.StatusQueued, At: "2026-12-07T12:00:00Z"})
	if err := other.Commit(ctx, theirs, downloader.Lazy); err != nil {
		t.Fatal(err)
	}
	mine.Events = append(mine.Events, downloader.Event{From: model.StatusPending, To: model.StatusQueued, At: "2026-12-07T12:00:01Z"})
	err = first.Commit(ctx, mine, downloader.Lazy)
	if err == nil || !strings.Contains(err.Error(), "changed under it") {
		t.Fatalf("got %v: a commit must be checked against the journal in the database, not the one it loaded", err)
	}
	var events int
	if err := s.db.QueryRow(`SELECT count(*) FROM file_events WHERE file_id = ?`, string(f.ID())).Scan(&events); err != nil || events != 2 {
		t.Fatalf("%d events (%v): only the declaration and the commit that came first", events, err)
	}
	if err := run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: "SRR0000002", Role: "run"}); err == nil {
		t.Fatal("the run went on after a journal changed under it")
	}
}

func TestASizeOnceKnownCanNeitherBeForgottenNorChange(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	j := run.Journal(f.ID(), f.Name)
	st, err := j.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.Events = append(st.Events, downloader.Event{From: model.StatusPending, To: model.StatusQueued, At: "2026-12-07T12:00:00Z"})
	st.Size, st.Groups = 42, []string{""}
	if err := j.Commit(ctx, st, downloader.Lazy); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		size int64
		want string
	}{{-1, "the size of 42 bytes would be forgotten"}, {43, "the size would change from 42 to 43 bytes"}} {
		next := st
		next.Size = c.size
		if c.size < 0 {
			next.Groups = nil
		}
		err := j.Commit(ctx, next, downloader.Lazy)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("size %d: got %v, want %q", c.size, err, c.want)
		}
	}
}

func TestOnlyADoneFileCanBecomeStale(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	err := run.MarkStale(ctx, f.ID(), []int{0}, Finding{Field: "group_cv", Observed: "group 0 differs"})
	if err == nil || !strings.Contains(err.Error(), "is neither done nor adopted, so it cannot become stale") {
		t.Fatalf("got %v", err)
	}
	var status string
	var stale, findings int
	if err := s.db.QueryRow(`SELECT status, (SELECT count(*) FROM file_events WHERE file_id = files.id AND to_status = 'stale'), (SELECT count(*) FROM discrepancies) FROM files WHERE id = ?`, string(f.ID())).Scan(&status, &stale, &findings); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || stale != 0 || findings != 0 {
		t.Fatalf("status %s, %d stale events, %d findings: a refused change leaves nothing behind", status, stale, findings)
	}
	if err := run.SaveSample(ctx, Sample{Experiment: "PRJ1", Accession: "SRR0000002", Role: "run"}); err == nil {
		t.Fatal("the run went on after a file that was not done was marked stale")
	}
}
