package store

import (
	"context"
	"slices"
	"strings"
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

func TestAFetchReplacesOnlyWhatAFetchFoundInTheFilesItJudged(t *testing.T) {
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	ctx := context.Background()
	open := func(when string, want ...string) {
		t.Helper()
		found, err := s.OpenDiscrepancies(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range found {
			got = append(got, strings.TrimSpace(d.Step+" "+d.Field+" "+d.Declared+" "+d.Observed))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: open %q, want %q", when, got, want)
		}
	}
	end := func(run *Run, code int) {
		t.Helper()
		if err := run.End(code); err != nil {
			t.Fatal(err)
		}
	}
	if err := run.saveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", File: f.ID(), Field: "redeclared_md5", Severity: model.Advisory}); err != nil {
		t.Fatal(err)
	}
	failed := []model.Assertion{{ID: "count_mismatch", Declared: "2400", Observed: "2000", Severity: model.Blocking}, {ID: "pair_count", Declared: "20", Observed: "19", Severity: model.Blocking}}
	for range 2 {
		if err := run.SaveChecks(ctx, map[FileID][]model.Assertion{f.ID(): failed}); err != nil {
			t.Fatal(err)
		}
	}
	open("the same accession given twice", "fetch count_mismatch 2400 2000", "fetch pair_count 20 19", "fetch redeclared_md5")
	end(run, 3)
	verify, err := s.BeginRun(ctx, RunMeta{Step: "verify", ArgvShape: "verify --deep"})
	if err != nil {
		t.Fatal(err)
	}
	if err := verify.SaveFinding(ctx, f.ID(), Finding{Field: "checksum_mismatch"}, model.Fatal); err != nil {
		t.Fatal(err)
	}
	end(verify, 2)
	recheck, err := s.BeginRun(ctx, RunMeta{Step: "recheck", ArgvShape: "recheck --upstream"})
	if err != nil {
		t.Fatal(err)
	}
	if err := recheck.saveDiscrepancy(ctx, Discrepancy{Experiment: "PRJ1", File: f.ID(), Field: "source_status", Declared: "public", Observed: "suppressed", Severity: model.Blocking}); err != nil {
		t.Fatal(err)
	}
	end(recheck, 3)
	next, err := s.BeginRun(ctx, RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	if err := next.SaveChecks(ctx, nil); err != nil {
		t.Fatal(err)
	}
	open("a fetch that judged another file", "fetch count_mismatch 2400 2000", "fetch pair_count 20 19", "fetch redeclared_md5", "recheck source_status public suppressed", "verify checksum_mismatch")
	if err := next.SaveChecks(ctx, map[FileID][]model.Assertion{f.ID(): nil}); err != nil {
		t.Fatal(err)
	}
	open("a fetch the file passed", "fetch redeclared_md5", "verify checksum_mismatch")
}

func TestTheFindingsOfOneJudgementAreInTheSameOrderEveryTime(t *testing.T) {
	s, run := adoptRun(t)
	ids := declareAdopted(t, s, run, "a_1.fastq", "a_2.fastq", "b_1.fastq", "b_2.fastq", "c_1.fastq", "c_2.fastq")
	failed := map[FileID][]model.Assertion{}
	for _, id := range ids {
		failed[id] = []model.Assertion{{ID: "pair_count", Severity: model.Blocking}}
	}
	if err := run.SavePairs(context.Background(), failed); err != nil {
		t.Fatal(err)
	}
	found, err := s.OpenDiscrepancies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []FileID
	for _, d := range found {
		got = append(got, d.File)
	}
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		t.Errorf("the open findings are of %q, want %q", got, ids)
	}
}

func TestARejectedRecordIsOpenOnceUntilItsExperimentIsFetchedWithoutIt(t *testing.T) {
	s, run := runOn(t, freshName(t))
	declaredFile(t, s, run)
	ctx := context.Background()
	if err := run.SaveExperiment(ctx, Experiment{ID: "PRJ2", Source: "ena", Type: "unknown"}); err != nil {
		t.Fatal(err)
	}
	save := func(experiment string, rejected ...model.ValidationIssue) []string {
		t.Helper()
		if err := run.SaveRejectedRecords(ctx, experiment, rejected); err != nil {
			t.Fatal(err)
		}
		found, err := s.OpenDiscrepancies(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range found {
			out = append(out, strings.Join([]string{d.Experiment, string(d.File), d.Field, d.Declared, d.Observed, string(d.Severity)}, "|"))
		}
		return out
	}
	bad := model.ValidationIssue{Severity: model.Blocking, Code: "bad_number", Subject: "SRR9", Message: "base_count is not a number"}
	save("PRJ1", bad)
	save("PRJ1", bad)
	if got, want := save("PRJ2", bad), []string{"PRJ1||source_row_rejected|SRR9|base_count is not a number|blocking", "PRJ2||source_row_rejected|SRR9|base_count is not a number|blocking"}; !slices.Equal(got, want) {
		t.Errorf("open %q, want %q", got, want)
	}
	if got := save("PRJ1"); len(got) != 1 || !strings.HasPrefix(got[0], "PRJ2|") {
		t.Errorf("open %q: only the record of PRJ1 can be used now", got)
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
