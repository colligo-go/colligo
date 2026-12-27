package custody

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/sentineltest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/secret"
)

func TestEveryTextOfTheReportOfARestrictedStudyIsConcealedOrIsOneOfColligo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a restricted study is refused on native Windows")
	}
	folder := t.TempDir()
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), secret.NewName(filepath.Join(folder, "study.db")), store.WithStudy("trial", store.Restricted))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	written := []string{
		"Baseline.MTime", "Declared.BSDSum", "Declared.MD5", "Declared.SHA256", "Derivation.BuiltAt", "Derivation.Classification", "Derivation.Parents", "Duplicate.Root",
		"ExperimentRef.ID", "ExperimentRef.Source", "ExperimentSummary.AskedAt", "ExperimentSummary.Reason", "ExperimentSummary.RecheckDue", "ExperimentSummary.Source", "ExperimentSummary.Type",
		"FileCustody.Custody", "FileCustody.Reason",
		"FileRecord.Classification", "FileRecord.Format", "FileRecord.ID", "FileRecord.LastVerifiedAt", "FileRecord.Origin", "FileRecord.Role", "FileRecord.Root", "FileRecord.Source", "FileRecord.SourceStatus", "FileRecord.Status", "FileRecord.Supersedes",
		"Interruption.StartedAt", "Interruption.Step",
		"OpenDiscrepancy.CreatedAt", "OpenDiscrepancy.Declared", "OpenDiscrepancy.Field", "OpenDiscrepancy.File", "OpenDiscrepancy.Observed", "OpenDiscrepancy.Severity", "OpenDiscrepancy.Step",
		"Parent.ID", "Parent.Outdated", "Parent.Root",
		"SampleSummary.Unprocessed",
		"Signal.At", "Signal.Detail", "Signal.Kind", "Signal.Source",
		"SupersededFile.ID", "SupersededFile.Source",
	}
	var r Report
	sentineltest.Fill(&r)
	conceal(st, &r)
	for _, field := range sentineltest.Left(r) {
		if !slices.Contains(written, field) {
			t.Errorf("%s is shown as it is: conceal it, or list it here if colligo writes it or it names nothing", field)
		}
	}
	for what, d := range map[string]store.OpenDiscrepancy{
		"of a run":           {Field: "source_status", Declared: sentineltest.Text, Observed: sentineltest.Text},
		"of a file left out": {File: "f", Field: store.FileLeftOut, Declared: sentineltest.Text, Observed: sentineltest.Text},
	} {
		r := Report{Open: []store.OpenDiscrepancy{d}}
		conceal(st, &r)
		if left := sentineltest.Left(r); len(left) != 0 {
			t.Errorf("a discrepancy %s shows %v", what, left)
		}
	}
}
