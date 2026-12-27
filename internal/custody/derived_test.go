package custody

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func (s *study) derive(experiment, rel string, parents ...string) {
	s.t.Helper()
	s.adopt("ega", experiment, rel, rel, model.StatusAdopted)
	ctx := context.Background()
	st, run := s.open("adopt")
	defer st.Close()
	d := store.Derivation{Builder: "STAR", Version: "2.7.11b", ParamsHash: "5f", BuiltAt: "2026-12-26T10:00:00Z", Classification: "public"}
	files, err := st.Files(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, p := range parents {
		i := slices.IndexFunc(files, func(f store.FileRecord) bool { return f.Path.String() == p })
		if i < 0 {
			s.t.Fatalf("the study does not hold %s", p)
		}
		d.Parents = append(d.Parents, files[i].ID)
	}
	sample := store.Sample{Experiment: experiment, Accession: rel, Role: "run"}
	if _, err := run.DeclareAdopted(ctx, store.Experiment{ID: experiment, Source: "ega", Type: "unknown"}, nil, []store.AdoptedFile{{Sample: sample.ID(), Name: secret.NewName(s.path(rel)), Derivation: &d}}); err != nil {
		s.t.Fatal(err)
	}
	if err := run.End(0); err != nil {
		s.t.Fatal(err)
	}
}

func outdated(r Report) map[string]string {
	out := map[string]string{}
	for _, f := range r.Files {
		for _, p := range f.Parents {
			out[f.Path.String()+" from "+p.Path.String()] = p.Outdated
		}
	}
	return out
}

func TestADerivedFileIsOutOfDateWithWhatItWasMadeFrom(t *testing.T) {
	const swapped, leftOut, itself = "its source replaced it", "the configuration leaves it out of the study", "it is out of date itself"
	s := emptyStudy(t)
	for _, rel := range []string{"genome", "annotation"} {
		s.adopt("ega", "EGAD1", rel, rel, model.StatusAdopted)
	}
	s.derive("MADE", "merged", "annotation", "genome")
	s.derive("MADE", "index", "merged", "genome")
	s.derive("MADE", "counts", "index")
	check := func(when string, want map[string]string) {
		t.Helper()
		r := s.status(StatusOptions{Window: time.Hour})
		got := outdated(r)
		for _, of := range []string{"merged from annotation", "merged from genome", "index from merged", "index from genome", "counts from index"} {
			if got[of] != want[of] {
				t.Errorf("%s, %s: %q, want %q", when, of, got[of], want[of])
			}
		}
		i := slices.IndexFunc(r.Experiments, func(e ExperimentSummary) bool { return e.ID == "MADE" })
		if len(got) != 5 || !r.Experiments[i].Complete || r.Fatal() {
			t.Errorf("%s: %d parents, and an experiment that is %+v", when, len(got), r.Experiments[i])
		}
	}
	check("as they were made", nil)
	s.exec(`UPDATE files SET status = 'superseded' WHERE path = 'annotation'`)
	check("the annotation was swapped", map[string]string{"merged from annotation": swapped, "index from merged": itself, "counts from index": itself})
	s.exec(`UPDATE files SET status = 'adopted' WHERE path = 'annotation'`)
	s.exec(`UPDATE files SET origin = 'fetched', url = 'https://example.org/genome' WHERE path = 'genome'`)
	s.exec(`INSERT INTO discrepancies (run_id, experiment_id, file_id, field, declared, observed, severity, created_at) SELECT 1, 'EGAD1', id, 'file_left_out', path, 'why', 'advisory', '2026-12-26T12:00:00.000Z' FROM files WHERE path = 'genome'`)
	check("the genome was left out", map[string]string{"merged from genome": leftOut, "index from genome": leftOut, "index from merged": itself, "counts from index": itself})
	s.exec(`INSERT INTO derived_parents (derived_id, parent_kind, parent_id) SELECT d.id, 'derived', p.id FROM files d, files p WHERE d.path = 'merged' AND p.path = 'counts'`)
	if got := outdated(s.status(StatusOptions{Window: time.Hour})); got["merged from counts"] != itself {
		t.Errorf("a circle that someone wrote in the database: %q", got)
	}
}

func TestAnExperimentOfFilesMadeHereIsComplete(t *testing.T) {
	s := emptyStudy(t)
	s.adopt("ega", "EGAD1", "genome", "genome", model.StatusAdopted)
	s.derive("MADE", "index", "genome")
	reason := func() string {
		t.Helper()
		experiments := s.status(StatusOptions{Window: time.Hour}).Experiments
		return experiments[slices.IndexFunc(experiments, func(e ExperimentSummary) bool { return e.ID == "MADE" })].Reason
	}
	if got := reason(); got != "" {
		t.Errorf("every file was made here, and it is not complete: %s", got)
	}
	for _, f := range s.status(StatusOptions{Window: time.Hour}).Files {
		if made := f.Path.String() == "index"; f.Custody != CustodyAdopted || strings.Contains(f.Reason, "made from others of the study") != made || strings.Contains(f.Reason, "no checksum was given") == made {
			t.Errorf("%s is %s: %s", f.Path, f.Custody, f.Reason)
		}
	}
	s.adopt("ega", "MADE", "stranger", "stranger", model.StatusAdopted)
	if got := reason(); got != uncounted {
		t.Errorf("with a file that came from outside: %q", got)
	}
	s.exec(`UPDATE files SET sample_id = (SELECT id FROM samples WHERE accession = 'genome') WHERE path IN ('stranger', 'index')`)
	s.exec(`DELETE FROM samples WHERE experiment_id = 'MADE'`)
	if got := reason(); got != uncounted {
		t.Errorf("without a file: %q", got)
	}
}

func TestAManifestSaysWhatEachFileMadeHereWasMadeFrom(t *testing.T) {
	s := emptyStudy(t)
	for _, rel := range []string{"genome", "annotation"} {
		s.adopt("ega", "EGAD1", rel, rel, model.StatusAdopted)
	}
	s.derive("MADE", "merged", "annotation", "genome")
	s.derive("MADE", "index", "merged")
	held := s.holdings()
	s.exec(`UPDATE files SET status = 'superseded' WHERE path = 'annotation'`)
	out := filepath.Join(t.TempDir(), "study.json")
	if _, err := s.export(out, s.root); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(secret.NewName(out))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, f := range m.Files {
		ids[f.Name.String()] = f.ID
	}
	if len(ids) != 3 || len(m.Derived) != 2 {
		t.Fatalf("%d files, and %d made here", len(ids), len(m.Derived))
	}
	index, merged := m.Derived[0], m.Derived[1]
	if index.ID != ids["index"] || merged.ID != ids["merged"] || merged.Builder != "STAR" || merged.BuilderVersion != "2.7.11b" || merged.ParamsHash != "5f" || merged.BuiltAt != "2026-12-26T10:00:00Z" || merged.Classification != "public" {
		t.Errorf("made as %+v and %+v", index, merged)
	}
	parent := func(rel string) manifest.Parent {
		return manifest.Parent{ID: string(held[rel].ID), BLAKE3Root: held[rel].Root}
	}
	if !slices.Equal(index.Parents, []manifest.Parent{parent("merged")}) || !slices.Equal(merged.Parents, []manifest.Parent{parent("annotation"), parent("genome")}) || held["annotation"].Root == "" {
		t.Errorf("the parents are %+v and %+v", index.Parents, merged.Parents)
	}
}
