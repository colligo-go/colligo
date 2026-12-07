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
