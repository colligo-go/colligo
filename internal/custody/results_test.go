package custody

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
)

const (
	paired = "SRR0000001"
	single = "SRR0000003"
)

var qc = Results{Table: "rnaseq_qc", Fields: []string{"mapped", "assigned"}}

func keyOf(sample string) string { return `[["sample","` + sample + `"]]` }

func (s *study) scribo() {
	s.t.Helper()
	s.exec(store.ResultInputsDDL)
	s.exec(`CREATE TABLE IF NOT EXISTS rnaseq_qc (sample TEXT, mapped INTEGER, assigned INTEGER, UNIQUE(sample))`)
	s.exec(`INSERT INTO tool_runs (contract_version, tool, tool_version, git_sha, go_version, argv_shape, started_at) VALUES (3, 'scribo', 'v', 's', 'g', '{}', 't')`)
}

func (s *study) result(sample, field string, value any, from ...string) {
	s.t.Helper()
	s.scribo()
	s.exec(`INSERT INTO rnaseq_qc (sample, `+field+`) VALUES (?, ?) ON CONFLICT (sample) DO UPDATE SET `+field+` = excluded.`+field, sample, value)
	for _, rel := range from {
		s.exec(`INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at)
			SELECT (SELECT max(id) FROM tool_runs), 'rnaseq_qc', ?, ?, blake3_root, 'file', 't' FROM files WHERE path = ?`, keyOf(sample), field, rel)
	}
}

func (s *study) results() {
	s.t.Helper()
	for _, field := range qc.Fields {
		s.result(paired, field, 80, mateOne, mateTwo)
		s.result(single, field, 0, big)
	}
}

func unprocessedOf(r Report) map[string]string {
	out := map[string]string{}
	for _, e := range r.Experiments {
		for _, s := range e.Samples {
			if s.Expected {
				out[s.Accession] = s.Unprocessed
			}
		}
	}
	return out
}

func TestAStudyIsCompleteOnlyWithTheResultsOfEverySample(t *testing.T) {
	s := fetched(t)
	const none, unrecorded = "the study has no table rnaseq_qc", "rnaseq_qc has no record of it"
	for i, step := range []struct {
		do   func()
		want map[string]string
	}{
		{func() {}, map[string]string{paired: none, single: none}},
		{s.scribo, map[string]string{paired: unrecorded, single: unrecorded}},
		{func() { s.result(paired, "mapped", 80) }, map[string]string{paired: "its record in rnaseq_qc has no value for assigned", single: unrecorded}},
		{func() { s.result(single, "assigned", 0) }, map[string]string{paired: "its record in rnaseq_qc has no value for assigned", single: "its record in rnaseq_qc has no value for mapped"}},
		{func() { s.result(paired, "assigned", 60); s.result(single, "mapped", 0) }, map[string]string{paired: "", single: ""}},
	} {
		step.do()
		r := s.status(StatusOptions{Results: qc})
		if got := unprocessedOf(r); !maps.Equal(got, step.want) {
			t.Fatalf("step %d: %v, want %v", i, got, step.want)
		}
		lacking, processed, reason, exit := 0, 0, "", verifier.ExitOK
		for _, why := range step.want {
			if why == "" {
				processed++
			} else {
				lacking++
				reason, exit = "a sample does not have its results in rnaseq_qc", verifier.ExitIncomplete
			}
		}
		e := r.Experiments[0]
		if done, of := e.Processed(); done != processed || of != processed+lacking {
			t.Fatalf("step %d: %d of %d processed", i, done, of)
		}
		if r.Incomplete() != reason || r.ExitCode(true) != exit || r.ExitCode(false) != verifier.ExitOK {
			t.Fatalf("step %d: %q, exit %d and %d", i, r.Incomplete(), r.ExitCode(true), r.ExitCode(false))
		}
		if r := s.status(StatusOptions{}); !r.Complete() || len(unprocessedOf(r)) != 0 {
			t.Fatalf("step %d: results that nobody declared are expected: %q", i, r.Incomplete())
		}
	}
}

func TestAResultIsStaleWhenAnInputOfItNoLongerHolds(t *testing.T) {
	stale := func(fields string) string {
		return "its record in rnaseq_qc has a stale value for " + fields + ", and scribo stale says why"
	}
	for name, spoil := range map[string]func(*study){
		"stale":             func(s *study) { s.exec(`UPDATE files SET status = 'stale' WHERE path = ?`, big) },
		"invalid":           func(s *study) { s.exec(`UPDATE files SET status = 'invalid' WHERE path = ?`, big) },
		"superseded":        func(s *study) { s.exec(`UPDATE files SET status = 'superseded' WHERE path = ?`, big) },
		"withdrawn":         func(s *study) { s.exec(`UPDATE samples SET source_status = 'suppressed' WHERE accession = ?`, single) },
		"identity_mismatch": func(s *study) { s.signal(big, store.SignalIdentityMismatch, "somalier", `{}`) },
	} {
		t.Run(name, func(t *testing.T) {
			s := fetched(t)
			s.results()
			s.result(paired, "assigned", 61, mateOne, big)
			s.exec(`UPDATE samples SET source_status = 'PUBLIC'`)
			if got := unprocessedOf(s.status(StatusOptions{Results: qc})); !maps.Equal(got, map[string]string{paired: "", single: ""}) {
				t.Fatalf("before: %v", got)
			}
			spoil(s)
			if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[paired]; got != stale("assigned") {
				t.Fatalf("a result of another sample made from it: %q", got)
			}
			s.result(paired, "assigned", 60, mateOne, mateTwo)
			if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[paired]; got != "" {
				t.Fatalf("made again from what holds: %q", got)
			}
		})
	}
}

func TestAResultHoldsAgainOnceTheMismatchOfItsInputIsTakenBack(t *testing.T) {
	s := fetched(t)
	s.results()
	s.signal(big, store.SignalIdentityMismatch, "somalier", `{}`)
	if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[single]; !strings.Contains(got, "stale value for mapped, assigned") {
		t.Fatalf("a result of another individual: %q", got)
	}
	s.signal(big, store.SignalIdentityConfirmed, "somalier", `{}`)
	if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[single]; got != "" {
		t.Fatalf("a mismatch that was taken back: %q", got)
	}
}

func TestAResultIsStaleThroughTheResultsItWasMadeFrom(t *testing.T) {
	a, b, c := store.Result{Table: "t", Record: "a"}, store.Result{Table: "t", Record: "b"}, store.Result{Table: "t", Record: "c"}
	edges := []store.Edge{
		{Result: c, Field: "x", Used: b},
		{Result: c, Field: "y", Root: "good"},
		{Result: b, Field: "x", Used: a},
		{Result: b, Field: "y", Used: c},
		{Result: a, Field: "x", Root: "bad"},
		{Result: a, Field: "y", Root: "good"},
	}
	sorted := func(stale map[store.Result][]string) map[store.Result]string {
		out := map[store.Result]string{}
		for r, fields := range stale {
			slices.Sort(fields)
			out[r] = strings.Join(slices.Compact(fields), " ")
		}
		return out
	}
	if got := staleFields(edges, map[string]bool{}); len(got) != 0 {
		t.Fatalf("two results made from each other are not stale for that: %v", got)
	}
	if got, want := sorted(staleFields(edges, map[string]bool{"bad": true})), map[store.Result]string{a: "x", b: "x y", c: "x"}; !maps.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	edges[2].Changed = true
	if got, want := sorted(staleFields(edges, map[string]bool{})), map[store.Result]string{b: "x y", c: "x"}; !maps.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func (s *study) edge(table, sample string, field any, kind, root string) {
	s.t.Helper()
	s.scribo()
	s.exec(`INSERT INTO result_inputs (run_id, result_table, record_key, field, input_root, input_kind, recorded_at)
		VALUES ((SELECT max(id) FROM tool_runs), ?, ?, ?, ?, ?, 't')`, table, keyOf(sample), field, root, kind)
}

func (s *study) contentOf(rel string) string {
	s.t.Helper()
	var root string
	if err := s.query(`SELECT blake3_root FROM files WHERE path = ?`, rel).Scan(&root); err != nil {
		s.t.Fatal(err)
	}
	return root
}

func TestAnEdgeOfTheWholeRecordSpoilsEveryFieldOfIt(t *testing.T) {
	s := fetched(t)
	s.results()
	s.edge("rnaseq_qc", paired, nil, "file", s.contentOf(big))
	s.edge("other_qc", paired, "mapped", "file", s.contentOf(mateOne))
	if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[paired]; got != "" {
		t.Fatalf("before: %q", got)
	}
	s.exec(`UPDATE files SET status = 'stale' WHERE path = ?`, big)
	if got := unprocessedOf(s.status(StatusOptions{Results: qc}))[paired]; !strings.Contains(got, "a stale value for mapped, assigned,") {
		t.Fatalf("%q", got)
	}
}

func TestNothingElseSpoilsAResult(t *testing.T) {
	s := fetched(t)
	s.results()
	s.edge("other_qc", paired, "mapped", "file", s.contentOf(big))
	s.edge("rnaseq_qc", paired, "mapped", "result", `["align_qc",[["sample","S1"]],0]`)
	s.exec(`UPDATE files SET status = 'stale' WHERE path = ?`, big)
	s.exec(`UPDATE files SET status = 'invalid', blake3_root = NULL WHERE path = ?`, mateTwo)
	r := s.status(StatusOptions{Results: qc})
	if got := unprocessedOf(r)[paired]; got != "" {
		t.Fatalf("a result of another table that is stale, or a file that was never read: %q", got)
	}
	if got := r.Incomplete(); got != "not every declared file is downloaded" {
		t.Fatalf("%q: what the files lack is said before the results", got)
	}
}

func TestNoResultIsExpectedOfAReferenceNorOfWhatIsLeftOut(t *testing.T) {
	for name, except := range map[string]func(*study){
		"reference": func(s *study) { s.exec(`UPDATE samples SET role = 'reference' WHERE accession = ?`, single) },
		"left out":  func(s *study) { s.goesWithout(store.LeftOut{Run: single, Reason: "suppressed"}) },
	} {
		t.Run(name, func(t *testing.T) {
			s := fetched(t)
			except(s)
			r := s.status(StatusOptions{Results: qc})
			if done, of := r.Experiments[0].Processed(); done != 0 || of != 1 || unprocessedOf(r)[paired] == "" {
				t.Fatalf("%d of %d: %v", done, of, unprocessedOf(r))
			}
			for _, field := range qc.Fields {
				s.result(paired, field, 80, mateOne, mateTwo)
			}
			if r := s.status(StatusOptions{Results: qc}); !r.Complete() {
				t.Fatalf("%q: %v", r.Incomplete(), unprocessedOf(r))
			}
		})
	}
}

func TestAnExportDoesNotWaitForTheResults(t *testing.T) {
	s := fetched(t)
	if r := s.status(StatusOptions{Results: qc}); r.Complete() {
		t.Fatal("complete without results")
	}
	m, err := s.export(filepath.Join(t.TempDir(), "m.json"), s.root)
	if err != nil || len(m.Incomplete) != 0 || len(m.Files) != 3 {
		t.Fatalf("%v: %+v", err, m.Incomplete)
	}
}
