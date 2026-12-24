package store

import (
	"context"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestAFindingAVerifyHoldsOpenIsNotRecordedAgain(t *testing.T) {
	name := freshName(t)
	s, run := runOn(t, name)
	f := declaredFile(t, s, run)
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 2 {
		verify, err := s.BeginRun(ctx, RunMeta{Step: "verify", ArgvShape: "verify --deep"})
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"checksum_mismatch", "count_mismatch"} {
			if err := verify.SaveFinding(ctx, f.ID(), Finding{Field: field, Observed: "x"}, model.Fatal); err != nil {
				t.Fatal(err)
			}
		}
		if err := verify.End(2); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM discrepancies WHERE resolved = 0`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d open findings after two reads (%v), want one per field", n, err)
	}
}

func TestTheGroupsOfAFileAreAllThereInOrder(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	ctx := context.Background()
	if cvs, size, err := s.Groups(ctx, f.ID()); err != nil || len(cvs) != 0 || size != -1 {
		t.Fatalf("a file with no group recorded has %d groups over %d bytes (%v)", len(cvs), size, err)
	}
	for _, g := range []struct{ idx, offset, size int }{{0, 0, 8 << 20}, {1, 8 << 20, 8 << 20}, {2, 16 << 20, 5}} {
		if _, err := s.db.Exec(`INSERT INTO file_groups (file_id, idx, byte_offset, size, cv, state) VALUES (?, ?, ?, ?, ?, 'verified')`, string(f.ID()), g.idx, g.offset, g.size, "cv"); err != nil {
			t.Fatal(err)
		}
	}
	if cvs, size, err := s.Groups(ctx, f.ID()); err != nil || len(cvs) != 3 || size != 16<<20+5 {
		t.Fatalf("%d groups over %d bytes (%v)", len(cvs), size, err)
	}
	if _, err := s.db.Exec(`DELETE FROM file_groups WHERE idx = 1`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Groups(ctx, f.ID()); err == nil {
		t.Fatal("a file that lost a group in the middle is compared as if it were whole")
	}
}
