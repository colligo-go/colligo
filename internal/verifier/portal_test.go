package verifier

import (
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func listedAs(t *testing.T, a model.Artifact, number, status string) model.Artifact {
	t.Helper()
	address, err := secret.NewEndpoint("https://www.encodeproject.org/files/" + number + "/@@download/" + number + ".fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	a.URL, a.SourceStatus = address, status
	return a
}

func portalPair(t *testing.T, r1, r2 []byte) model.Sample {
	t.Helper()
	s := sample("ENCFF001RED", "PAIRED", "public", count(20), nil, "ENCFF001RED_1.fastq.gz", "ENCFF001RED_2.fastq.gz")
	s = withChecksum(withChecksum(s, 0, r1), 1, r2)
	s.Artifacts[0] = listedAs(t, s.Artifacts[0], "ENCFF001RED", "public")
	s.Artifacts[1] = listedAs(t, s.Artifacts[1], "ENCFF001RDZ", "public")
	return s
}

func portalDeclares(samples ...model.Sample) Declaration {
	return Declaration{Source: "encode", Accession: "ENCSR000AEM", Samples: samples}
}

func TestAFileStandsForTheOneTheSourceListsUnderAnotherName(t *testing.T) {
	d1, d2 := mates(t)
	decl := portalDeclares(portalPair(t, d1, d2))
	for title, names := range map[string][2]string{
		"the names Colligo gives": {"ENCFF001RED_1.fastq.gz", "ENCFF001RED_2.fastq.gz"},
		"the names of the portal": {"ENCFF001RED.fastq.gz", "ENCFF001RDZ.fastq.gz"},
	} {
		t.Run(title, func(t *testing.T) {
			dir := t.TempDir()
			rep := against(t, decl, write(t, dir, names[0], d1), write(t, dir, names[1], d2))
			if code := rep.ExitCode(false); code != ExitOK {
				t.Fatalf("exit %d: %v %v", code, sourceFailures(rep), failed(rep.Files[0]))
			}
			for i, f := range rep.Files {
				if !slices.ContainsFunc(f.Assertions, func(a model.Assertion) bool { return a.ID == diagnoses.PairOrder && a.Passed }) {
					t.Errorf("%s was not compared with its mate: %+v", f.Name, f.Assertions)
				}
				if !slices.ContainsFunc(f.Assertions, func(a model.Assertion) bool { return a.ID == diagnoses.ChecksumMismatch && a.Passed }) {
					t.Errorf("%s was not held to the MD5 of the source", f.Name)
				}
				if link := rep.Source.Runs[0].Files[i]; link.Local == nil || link.LinkedBy != LinkedByName {
					t.Errorf("%+v", link)
				}
			}
		})
	}
}

func TestMatesUnderTheNamesOfTheSourceAreComparedAsAPair(t *testing.T) {
	r1 := gzipped(t, reads("A", 10, 50))
	r2 := gzipped(t, asSecondMate(reads("B", 10, 50)))
	dir := t.TempDir()
	rep := against(t, portalDeclares(portalPair(t, r1, r2)), write(t, dir, "ENCFF001RED.fastq.gz", r1), write(t, dir, "ENCFF001RDZ.fastq.gz", r2))
	for _, f := range rep.Files {
		if !has(failed(f), diagnoses.PairIDs) {
			t.Errorf("%s: %v", f.Name, failed(f))
		}
	}
	if code := rep.ExitCode(false); code != ExitIncomplete {
		t.Errorf("exit %d", code)
	}
}

func TestACopyUnderTheNameOfTheSourceDoesNotTakeTheMateOfItsRun(t *testing.T) {
	d1, d2 := mates(t)
	dir := t.TempDir()
	rep := against(t, portalDeclares(portalPair(t, d1, d2)),
		write(t, dir, "ENCFF001RED_1.fastq.gz", d1), write(t, dir, "ENCFF001RED_2.fastq.gz", d2), write(t, dir, "ENCFF001RED.fastq", reads("SRR1", 10, 50)))
	for _, f := range rep.Files[:2] {
		if !slices.ContainsFunc(f.Assertions, func(a model.Assertion) bool { return a.ID == diagnoses.PairOrder && a.Passed }) {
			t.Errorf("%s was not compared with its mate: %+v", f.Name, f.Assertions)
		}
	}
	if !has(failed(rep.Files[2]), diagnoses.SourceFileUnlisted) {
		t.Errorf("the copy: %v", failed(rep.Files[2]))
	}
}

func TestAMateFoundByItsContentIsNotMissingForOneUnderTheNameOfTheSource(t *testing.T) {
	d1, d2 := mates(t)
	dir := t.TempDir()
	rep := against(t, portalDeclares(portalPair(t, d1, d2)), write(t, dir, "ENCFF001RED.fastq.gz", d1), write(t, dir, "renamed.fastq.gz", d2))
	for _, f := range rep.Files {
		if len(failed(f)) != 0 {
			t.Errorf("%s: %v", f.Name, failed(f))
		}
	}
	if link := rep.Source.Runs[0].Files[1]; link.LinkedBy != LinkedByMD5 {
		t.Errorf("%+v", link)
	}
}

func TestAFileThatIsNotThereIsNamedAsTheSourceDoesToo(t *testing.T) {
	d1, d2 := mates(t)
	run := portalPair(t, d1, d2)
	rep := against(t, portalDeclares(run), write(t, t.TempDir(), "ENCFF001RED.fastq.gz", d1))
	if got := runAssertion(t, rep, 0, diagnoses.SourceFileMissing); got.Declared != "ENCFF001RED_2.fastq.gz (ENCFF001RDZ.fastq.gz at the source)" {
		t.Errorf("%q", got.Declared)
	}
	if got := rep.Source.Runs[0].Files; got[0].SourceName != secret.NewName("ENCFF001RED.fastq.gz") || got[1].SourceName != secret.NewName("ENCFF001RDZ.fastq.gz") {
		t.Errorf("%+v", got)
	}
	run.Artifacts[1].Name = secret.NewName("ENCFF001RDZ.fastq.gz")
	rep = against(t, portalDeclares(run), write(t, t.TempDir(), "ENCFF001RED.fastq.gz", d1))
	if got := runAssertion(t, rep, 0, diagnoses.SourceFileMissing); got.Declared != "ENCFF001RDZ.fastq.gz" {
		t.Errorf("%q", got.Declared)
	}
	run.Artifacts[1].Name, run.Artifacts[1].URL = secret.NewName("ENCFF001RED_2.fastq.gz"), secret.Endpoint{}
	rep = against(t, portalDeclares(run), write(t, t.TempDir(), "ENCFF001RED.fastq.gz", d1))
	if got := runAssertion(t, rep, 0, diagnoses.SourceFileMissing); got.Declared != "ENCFF001RED_2.fastq.gz" {
		t.Errorf("%q", got.Declared)
	}
}

func TestTheSourceSaysThatItArchivedARunAndNothingIsWrongWithIt(t *testing.T) {
	data := gzipped(t, reads("A", 10, 50))
	run := withChecksum(sample("ENCFF765LQM", "SINGLE", "public", count(10), nil, "ENCFF765LQM.fastq.gz"), 0, data)
	run.Artifacts[0].SourceStatus = "archived, superseded by ENCFF634WPJ"
	rep := against(t, portalDeclares(run), write(t, t.TempDir(), "ENCFF765LQM.fastq.gz", data))
	got := runAssertion(t, rep, 0, diagnoses.SourceArchived)
	if got.Passed || got.Severity != model.Advisory || got.Mode != "M16" || got.Observed != "archived, superseded by ENCFF634WPJ" || !strings.Contains(got.Observation, "ENCFF765LQM") {
		t.Errorf("%+v", got)
	}
	if rep.Files[0].Status != StatusVerified || rep.ExitCode(false) != ExitOK {
		t.Errorf("%s, exit %d", rep.Files[0].Status, rep.ExitCode(false))
	}
	for _, status := range []string{"", "public"} {
		run.Artifacts[0].SourceStatus = status
		if rep := CheckRuns(portalDeclares(run), nil); has(sourceFailures(rep), diagnoses.SourceArchived) {
			t.Errorf("a file with the status %q is said to be archived", status)
		}
	}
	run.SourceStatus, run.Artifacts[0].SourceStatus = "revoked", "revoked"
	if got := sourceFailures(CheckRuns(portalDeclares(run), nil)); !slices.Equal(got, []string{diagnoses.SourceStatus}) {
		t.Errorf("a revoked run: %v", got)
	}
}

func TestARunAndTheOneThatReplacedItAreNotTakenTogether(t *testing.T) {
	old := sample("ENCFF765LQM", "SINGLE", "public", count(10), nil, "ENCFF765LQM.fastq.gz")
	old.Artifacts[0].SourceStatus, old.ReplacedBy = "archived", "ENCFF634WPJ"
	current := sample("ENCFF634WPJ", "SINGLE", "public", count(10), nil, "ENCFF634WPJ.fastq.gz")
	rep := CheckRuns(portalDeclares(old, current), nil)
	if got := sourceFailures(rep); !slices.Equal(got, []string{diagnoses.SourceRunReplaced}) {
		t.Fatalf("%v", got)
	}
	got := runAssertion(t, rep, 0, diagnoses.SourceRunReplaced)
	if got.Severity != model.Blocking || got.Mode != "M19" || got.Observed != "ENCFF765LQM" || got.Declared != "ENCFF634WPJ" {
		t.Errorf("%+v", got)
	}
	dir, data := t.TempDir(), gzipped(t, reads("A", 10, 50))
	full := against(t, portalDeclares(old, current), write(t, dir, "ENCFF765LQM.fastq.gz", data), write(t, dir, "ENCFF634WPJ.fastq.gz", data))
	if full.Files[0].Status != StatusVerified || full.Files[1].Status != StatusVerified || full.ExitCode(false) != ExitIncomplete {
		t.Errorf("%s and %s, exit %d: the two together are wrong, and neither file is", full.Files[0].Status, full.Files[1].Status, full.ExitCode(false))
	}
	if got := sourceFailures(CheckRuns(portalDeclares(old), nil)); !slices.Equal(got, []string{diagnoses.SourceArchived}) {
		t.Errorf("without the one that replaced it: %v", got)
	}
}

func TestTheRunsThatTheSourceSetsAsideAreInTheReport(t *testing.T) {
	decl := portalDeclares()
	decl.Issues = []model.ValidationIssue{{Severity: model.Advisory, Code: diagnoses.SourceRunsSetAside, Subject: "ENCSR000AEM", Message: "2 revoked (ENCFF009REV, ENCFF009REW)"}}
	rep := against(t, decl)
	if got := rep.Source.Assertions; len(got) != 1 || got[0].ID != diagnoses.SourceRunsSetAside || got[0].Severity != model.Advisory || !strings.Contains(got[0].Observation, "2 revoked (ENCFF009REV, ENCFF009REW)") {
		t.Errorf("%+v", got)
	}
}
