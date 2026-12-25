package store

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestTheResultsThatScriboMadeFromEachFileAreCounted(t *testing.T) {
	got, err := openLinks(t).Dependents(context.Background())
	want := map[string]int{rootOf(t, "one\n"): 2, rootOf(t, "two\n"): 2}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v (%v), want %v", got, err, want)
	}
}

func TestAResultCountsOnceForEachFileItWasLastMadeFrom(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	if got, err := d.s.Dependents(ctx); err != nil || got != nil {
		t.Fatalf("a study that Scribo never touched: %v, %v", got, err)
	}
	write(t, d.s, ResultInputsDDL,
		`INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, argv_shape, started_at)
			SELECT 3, 'scribo', 'v', 's', 'g', '{}', 't' FROM (VALUES (2), (3), (4), (5))`,
		`INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at) VALUES
			(1, 'qc', 'S1', 'mapped', 'old', 'file', 't1'),
			(1, 'qc', 'S1', 'assigned', 'aa', 'file', 't1'),
			(2, 'qc', 'S1', 'mapped', 'aa', 'file', 't2'),
			(2, 'qc', 'S1', 'mapped', 'bb', 'file', 't2'),
			(3, 'qc', 'S2', 'mapped', 'aa', 'file', 't3'),
			(4, 'other', 'S1', 'mapped', 'aa', 'file', 't4'),
			(5, 'study', 'all', 'mapped', '["qc","S1",9]', 'result', 't5')`)
	got, err := d.s.Dependents(ctx)
	if want := map[string]int{"aa": 3, "bb": 1}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v (%v), want %v", got, err, want)
	}
}

func write(t *testing.T, s *Store, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := s.db.ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("%v: %s", err, statement)
		}
	}
}

func TestTheEdgesThatScriboWroteAreRead(t *testing.T) {
	s := openLinks(t)
	ctx := context.Background()
	one, two := rootOf(t, "one\n"), rootOf(t, "two\n")
	s1, s2 := Result{"rnaseq_qc", `[["sample","S1"]]`}, Result{"rnaseq_qc", `[["sample","S2"]]`}
	want := []Edge{
		{Result: s1, Field: "assigned", Root: one},
		{Result: s1, Field: "mapped", Root: two},
		{Result: s2, Field: "mapped", Root: one},
		{Result: s2, Field: "mapped", Root: two},
		{Result: Result{"study_qc", `[["study","demo"]]`}, Field: "mapped", Used: s1},
	}
	got, err := s.Edges(ctx)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got  %+v (%v)\nwant %+v", got, err, want)
	}
	again := `INSERT INTO rnaseq_qc_history (run_id, record_key, field, old_is_null, new_value, new_is_null, source, changed_at) VALUES (3, '%', 'mapped', 0, '9', 0, 'scribo', 't')`
	write(t, s, strings.Replace(again, "%", s2.Record, 1))
	if got, err = s.Edges(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("a record that was not used was written again: %+v (%v)", got, err)
	}
	write(t, s, strings.Replace(again, "%", s1.Record, 1))
	want[4].Changed = true
	if got, err = s.Edges(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("got  %+v (%v)\nwant %+v", got, err, want)
	}
}

func TestAnEdgeIsOfTheLastWriteAndAFieldOfNoNameIsTheRecord(t *testing.T) {
	d := newDeclaring(t)
	ctx := context.Background()
	if got, err := d.s.Edges(ctx); err != nil || got != nil {
		t.Fatalf("a study that Scribo never touched: %v, %v", got, err)
	}
	write(t, d.s, ResultInputsDDL, `INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at) VALUES
		(1, 'qc', 'S1', NULL, 'aa', 'file', 't1'),
		(1, 'qc', 'S1', 'mapped', '["never written",[["sample","S1"]],0]', 'result', 't1')`)
	got, err := d.s.Edges(ctx)
	want := []Edge{{Result: Result{"qc", "S1"}, Root: "aa"}, {Result: Result{"qc", "S1"}, Field: "mapped", Used: Result{"never written", `[["sample","S1"]]`}}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got  %+v (%v)\nwant %+v", got, err, want)
	}
	for _, used := range []string{`aa`, `["qc",[["sample","S1"]]]`, `["",[["sample","S1"]],1]`, `[1,[["sample","S1"]],1]`, `["qc",[["sample","S1"]],"1"]`} {
		write(t, d.s, `DELETE FROM result_inputs`, `INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at) VALUES (1, 'qc', 'S1', 'mapped', '`+used+`', 'result', 't1')`)
		if got, err := d.s.Edges(ctx); err == nil || !strings.Contains(err.Error(), "result_inputs row") {
			t.Errorf("%s: %+v (%v)", used, got, err)
		}
	}
}

func TestTheFieldsWithoutAValueAreGivenForEachSample(t *testing.T) {
	s := openLinks(t)
	ctx := context.Background()
	got, err := s.Unfilled(ctx, "rnaseq_qc", []string{"mapped", "assigned"})
	if want := map[string][]string{"S1": nil, "S2": {"assigned"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v (%v), want %v", got, err, want)
	}
	write(t, s, `CREATE TABLE "a ""lane"" qc" (sample TEXT, lane INTEGER, "q ""30""" REAL, note TEXT, UNIQUE(sample, lane))`,
		`INSERT INTO "a ""lane"" qc" VALUES ('S1', 1, 0, 'x'), ('S1', 2, 91.5, 'x'), ('S2', 1, 90, 'x'), ('S2', 2, NULL, 'x'), ('S3', 1, 90, ''), (NULL, 1, NULL, NULL)`)
	got, err = s.Unfilled(ctx, `a "lane" qc`, []string{"note", `q "30"`})
	if want := map[string][]string{"S1": nil, "S2": {`q "30"`}, "S3": {"note"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v (%v), want %v", got, err, want)
	}
}

func TestATableThatCannotHoldTheResultsIsNamed(t *testing.T) {
	s := openLinks(t)
	for _, c := range []struct {
		table  string
		fields []string
		want   string
	}{
		{"rnaseq", []string{"mapped"}, "the study has no table rnaseq"},
		{"RNASEQ_QC", []string{"mapped"}, "the study has no table RNASEQ_QC"},
		{"rnaseq_qc", []string{"mapped", "Mapped"}, "rnaseq_qc has no column Mapped"},
		{"study_qc", []string{"mapped"}, "study_qc has no column sample"},
	} {
		_, err := s.Unfilled(context.Background(), c.table, c.fields)
		var absent *TableError
		if !errors.As(err, &absent) || err.Error() != c.want || absent.Severity() != model.Blocking {
			t.Errorf("%s %v: %v", c.table, c.fields, err)
		}
	}
}

func TestTheSampleOfARecordIsReadFromItsRow(t *testing.T) {
	s := openLinks(t)
	write(t, s, `CREATE TABLE lane_qc (sample TEXT COLLATE NOCASE, lane INTEGER, part TEXT, UNIQUE(sample, lane, part))`,
		`INSERT INTO lane_qc VALUES ('liver_1', 2, NULL), ('S9', 1, 'a')`)
	for _, c := range []struct{ table, key, want string }{
		{"rnaseq_qc", `[["sample","S1"]]`, "S1"},
		{"rnaseq_qc", `[["sample","S3"]]`, ""},
		{"lane_qc", `[["lane","2"],["part",null],["sample","LIVER_1"]]`, "liver_1"},
		{"lane_qc", `[["lane","1"],["part",null],["sample","S9"]]`, ""},
	} {
		if got, err := s.SampleOf(context.Background(), Result{c.table, c.key}); err != nil || got != c.want {
			t.Errorf("%s %s: %q (%v), want %q", c.table, c.key, got, err, c.want)
		}
	}
	for _, key := range []string{``, `[]`, `[["sample"]]`, `[[null,"S1"]]`, `{"sample":"S1"}`} {
		if got, err := s.SampleOf(context.Background(), Result{"rnaseq_qc", key}); err == nil {
			t.Errorf("%s: %q, and it is not a key of the contract", key, got)
		}
	}
}
