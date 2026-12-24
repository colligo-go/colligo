package verifier

import (
	"bytes"
	"context"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/model"
)

func otherMate(prefix string, n, length int) []byte {
	return bytes.ReplaceAll(reads(prefix, n, length), []byte("A"), []byte("C"))
}

func sheetAgainst(t *testing.T, dir, text string, decl Declaration) Report {
	t.Helper()
	if decl.Source == "" {
		decl.Source, decl.Accession = "ena", "TEST"
	}
	rep, err := CheckSamplesheetAgainstSource(context.Background(), parseSheet(t, dir, text), decl, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestSamplesheetAgainstSourceComparesTheRunsOfTheFilesTheSheetLists(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq", reads("R", 10, 8))
	write(t, dir, "R_2.fastq", otherMate("R", 10, 8))
	decl := Declaration{Samples: []model.Sample{sample("R", "PAIRED", "public", count(10), count(160), "R_1.fastq.gz", "R_2.fastq.gz")}}
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nS,R_1.fastq,R_2.fastq\n", decl)
	if !rep.FromSamplesheet || rep.Source == nil {
		t.Fatalf("the report must carry both the samplesheet and the source: %+v", rep)
	}
	if a := runAssertion(t, rep, 0, diagnoses.CountMismatch); !a.Passed {
		t.Fatalf("bases: %+v", a)
	}
	for _, f := range rep.Files {
		if f.Status != StatusVerified {
			t.Errorf("%s: %s %v", f.Name, f.Status, failed(f))
		}
		if !has(pairAssertions(f), diagnoses.PairOrder) {
			t.Errorf("%s: the samplesheet pair was not compared", f.Name)
		}
	}
}

func TestSamplesheetAgainstSourceBlocksAShortenedMateByTheBases(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq", reads("R", 10, 8))
	write(t, dir, "R_2.fastq", otherMate("R", 10, 1))
	decl := Declaration{Samples: []model.Sample{sample("R", "PAIRED", "public", count(10), count(160), "R_1.fastq.gz", "R_2.fastq.gz")}}
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nS,R_1.fastq,R_2.fastq\n", decl)
	if a := runAssertion(t, rep, 0, diagnoses.CountMismatch); a.Passed || a.Skipped {
		t.Fatalf("a shortened mate must fail the bases: %+v", a)
	}
	for _, f := range rep.Files {
		if has(failed(f), diagnoses.MateCollapsed) {
			t.Errorf("%s: mate_collapsed stays although the bases were compared", f.Name)
		}
	}
}

func TestSamplesheetAgainstSourceTakesTheMatesFromTheSheetNotFromTheNames(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq", reads("R", 10, 8))
	write(t, dir, "R_2.fastq", otherMate("R", 10, 8))
	write(t, dir, "Q_1.fastq", reads("Q", 10, 8))
	write(t, dir, "Q_2.fastq", otherMate("Q", 10, 8))
	decl := Declaration{Samples: []model.Sample{
		sample("R", "PAIRED", "public", count(10), count(160), "R_1.fastq.gz", "R_2.fastq.gz"),
		sample("Q", "PAIRED", "public", count(10), count(160), "Q_1.fastq.gz", "Q_2.fastq.gz"),
	}}
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nA,R_1.fastq,Q_2.fastq\nB,Q_1.fastq,R_2.fastq\n", decl)
	if len(failures(rep, diagnoses.SheetMatesSwapped)) == 0 {
		t.Fatal("rows that exchanged their fastq_2 were not found swapped")
	}
	for run := range rep.Source.Runs {
		if a := runAssertion(t, rep, run, diagnoses.CountMismatch); !a.Skipped {
			t.Errorf("run %d: the bases were compared although its files failed the pair check: %+v", run, a)
		}
	}
}

func TestSamplesheetAgainstSourceMissingAndUnlistedFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq", reads("R", 10, 8))
	write(t, dir, "R_2.fastq", otherMate("R", 10, 8))
	write(t, dir, "extra.fastq", reads("X", 4, 8))
	decl := Declaration{Samples: []model.Sample{
		sample("R", "PAIRED", "public", count(10), count(160), "R_1.fastq.gz", "R_2.fastq.gz"),
		sample("Q", "PAIRED", "public", count(10), count(160), "Q_1.fastq.gz", "Q_2.fastq.gz"),
	}}
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nS,R_1.fastq,R_2.fastq\nX,extra.fastq,\n", decl)
	if a := runAssertion(t, rep, 1, diagnoses.SourceFileMissing); a.Passed {
		t.Errorf("a run the samplesheet leaves out is complete: %+v", a)
	}
	if len(failures(rep, diagnoses.SourceFileUnlisted)) != 1 {
		t.Errorf("a samplesheet file the source does not list is not reported")
	}
}

func TestSamplesheetAgainstSourceKeepsTheRemoteEntryOutOfTheSourceLinks(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq", reads("R", 10, 8))
	decl := Declaration{Samples: []model.Sample{sample("R", "SINGLE", "public", count(10), count(80), "R_1.fastq.gz")}}
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nS,R_1.fastq,\nT,https://example.org/R_2.fastq.gz,\n", decl)
	if len(failures(rep, diagnoses.SheetRemotePath)) != 1 {
		t.Fatal("the remote entry is not reported")
	}
	if a := runAssertion(t, rep, 0, diagnoses.CountMismatch); !a.Passed {
		t.Errorf("the run of the local file: %+v", a)
	}
}

func TestSamplesheetAgainstSourceHoldsAnExactNameToThePublishedChecksum(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "R_1.fastq.gz", gzipped(t, reads("R", 10, 8)))
	write(t, dir, "R_2.fastq.gz", gzipped(t, otherMate("R", 10, 8)))
	s := sample("R", "PAIRED", "public", count(10), count(160), "R_1.fastq.gz", "R_2.fastq.gz")
	s.Artifacts[0].MD5, s.Artifacts[0].Size = "00000000000000000000000000000000", 1
	rep := sheetAgainst(t, dir, "sample,fastq_1,fastq_2\nS,R_1.fastq.gz,R_2.fastq.gz\n", Declaration{Samples: []model.Sample{s}})
	if len(failures(rep, diagnoses.ChecksumMismatch)) != 1 || len(failures(rep, diagnoses.SizeMismatch)) != 1 {
		t.Fatalf("the file with the published name was not held to the published MD5 and size")
	}
}
