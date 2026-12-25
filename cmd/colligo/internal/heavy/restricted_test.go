package heavy

import (
	"testing"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/fetch"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestAFailureIsOfItsOwnFileWhenTwoNamesPrintTheSame(t *testing.T) {
	folder := secret.RestrictedName("/clinic", "study-1")
	bad, good := folder.Join(secret.NewName("patient-1.fastq")), folder.Join(secret.NewName("patient-2.fastq"))
	if bad.String() != good.String() {
		t.Fatalf("%s and %s print apart: this test is of two that do not", bad, good)
	}
	report := verifier.Report{Files: []*verifier.FileReport{
		{Name: bad, Assertions: []model.Assertion{{ID: diagnoses.CountMismatch, Severity: model.Blocking}}},
		{Name: good},
	}}
	files := document([]outcome{{result: fetch.Result{Files: []acquire.File{{Name: bad}, {Name: good}}, Report: report}}}, verifier.ExitIncomplete).Experiments[0].Files
	if len(files[0].Failed) != 1 || len(files[1].Failed) != 0 {
		t.Errorf("%d failures of the file that fails and %d of the other", len(files[0].Failed), len(files[1].Failed))
	}
}
