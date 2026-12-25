package verifier

import (
	"reflect"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/model"
)

func TestARunIsHeldToTheTypeThatTheStudyDeclares(t *testing.T) {
	file := write(t, t.TempDir(), "SRR1.fastq", reads("SRR1", 5, 8))
	run := sample("SRR1", "SINGLE", "public", count(5), count(40), "SRR1.fastq.gz")
	run.LibraryStrategy, run.LibrarySource = "Hi-C", "GENOMIC"
	unnamed := run
	unnamed.LibraryStrategy = ""
	for name, tc := range map[string]struct {
		typ      string
		run      model.Sample
		observed string
	}{
		"another method":   {"rnaseq", run, "Hi-C (GENOMIC)"},
		"another material": {"rnaseq", unnamed, "GENOMIC"},
		"the same":         {"generic", run, ""},
	} {
		t.Run(name, func(t *testing.T) {
			decl := Declaration{Type: tc.typ, Samples: []model.Sample{tc.run}}
			rep := against(t, decl, file)
			got := runAssertion(t, rep, 0, diagnoses.LibraryMismatch)
			if got.Passed != (tc.observed == "") || got.Skipped || got.Severity != model.Blocking || got.Mode != "M17" || got.Declared != tc.typ {
				t.Errorf("%+v", got)
			}
			if !got.Passed && got.Observed != tc.observed {
				t.Errorf("observed %q, want %q", got.Observed, tc.observed)
			}
			if rep.Files[0].Status != StatusVerified {
				t.Errorf("the file is %s: what a study says of a run is not a fault of its files", rep.Files[0].Status)
			}
			if code := rep.ExitCode(false); (code == ExitOK) != got.Passed {
				t.Errorf("exit %d", code)
			}
		})
	}
	rep := against(t, Declaration{Samples: []model.Sample{run}}, file)
	if slices.ContainsFunc(rep.Source.Runs[0].Assertions, func(a model.Assertion) bool { return a.ID == diagnoses.LibraryMismatch }) {
		t.Error("a run is held to a type that nobody declared")
	}
}

func TestWhatASourceDeclaresOfARunIsJudgedWithoutItsFiles(t *testing.T) {
	good := sample("SRR1", "SINGLE", "public", count(5), count(40), "SRR1.fastq.gz")
	good.LibraryStrategy = "RNA-Seq"
	bad := sample("SRR2", "SINGLE", "suppressed", nil, nil)
	bad.LibraryStrategy = "Hi-C"
	decl := Declaration{Source: "ena", Accession: "PRJ1", Type: "rnaseq", Samples: []model.Sample{good, bad}}
	rep, full := CheckRuns(decl, nil), against(t, decl)
	if len(rep.Files) != 0 || rep.Source.ID != "ena" || rep.Source.Accession != "PRJ1" || len(rep.Source.Runs) != 2 {
		t.Fatalf("%+v", rep)
	}
	for i, run := range rep.Source.Runs {
		if len(run.Assertions) != 2 || !reflect.DeepEqual(run.Assertions, full.Source.Runs[i].Assertions[:2]) {
			t.Errorf("%s: %+v, and with its files %+v", run.Accession, run.Assertions, full.Source.Runs[i].Assertions)
		}
	}
	if CheckRuns(Declaration{Type: "rnaseq", Samples: []model.Sample{good}}, nil).ExitCode(false) != ExitOK || rep.ExitCode(false) != ExitIncomplete {
		t.Errorf("exit %d", rep.ExitCode(false))
	}
}
