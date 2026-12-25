package store

import (
	"context"
	"maps"
	"testing"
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
	for _, statement := range []string{
		ResultInputsDDL,
		`INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, argv_shape, started_at)
			SELECT 3, 'scribo', 'v', 's', 'g', '{}', 't' FROM (VALUES (2), (3), (4), (5))`,
		`INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at) VALUES
			(1, 'qc', 'S1', 'mapped', 'old', 'file', 't1'),
			(1, 'qc', 'S1', 'assigned', 'aa', 'file', 't1'),
			(2, 'qc', 'S1', 'mapped', 'aa', 'file', 't2'),
			(2, 'qc', 'S1', 'mapped', 'bb', 'file', 't2'),
			(3, 'qc', 'S2', 'mapped', 'aa', 'file', 't3'),
			(4, 'other', 'S1', 'mapped', 'aa', 'file', 't4'),
			(5, 'study', 'all', 'mapped', '["qc","S1",9]', 'result', 't5')`,
	} {
		if _, err := d.s.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.s.Dependents(ctx)
	if want := map[string]int{"aa": 3, "bb": 1}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v (%v), want %v", got, err, want)
	}
}
