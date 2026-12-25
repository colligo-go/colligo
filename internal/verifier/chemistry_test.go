package verifier

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/model"
)

const (
	cellAndTen  = "ACGACGACGACGACGAGCAGCAGCAG"
	umiOfTen    = "a UMI of 10 bases, as SC3Pv2, SC5P-PE and SC5P-R2 have, and not of 12"
	umiOfTwelve = "a UMI of 12 bases, as SC3Pv3, SC3Pv4, SC5P-PE-v3, SC5P-R2-v3 and ARC-v1 have, and not of 10"
)

func readOne(sequences ...string) []byte {
	var b bytes.Buffer
	for i, seq := range sequences {
		fmt.Fprintf(&b, "@SRR1.%d\n%s\n+\n%s\n", i+1, seq, strings.Repeat("F", len(seq)))
	}
	return b.Bytes()
}

func share(n int, of, others string) []string {
	return slices.Concat(slices.Repeat([]string{of}, n), slices.Repeat([]string{others}, 100-n))
}

func tenX(chemistry string) Declaration {
	return Declaration{Chemistry: chemistry, Samples: []model.Sample{sample("SRR1", "PAIRED", "public", nil, nil, "SRR1_1.fastq.gz", "SRR1_2.fastq.gz")}}
}

func TestReadOneIsHeldToTheChemistryThatTheStudyDeclares(t *testing.T) {
	const transcript = "GCATGCAAGCTTGGCACTGG"
	for name, tc := range map[string]struct {
		sequences     []string
		three2, three string
	}{
		"26 bases":                      {share(100, cellAndTen, ""), "", "26 bases, too few for a barcode of 16 and a UMI of 12"},
		"27 bases":                      {share(100, cellAndTen+"T", ""), "", "27 bases, too few for a barcode of 16 and a UMI of 12"},
		"an index of 8 bases":           {share(100, "ACGTACGT", ""), "8 bases, too few for a barcode of 16 and a UMI of 10", "8 bases, too few for a barcode of 16 and a UMI of 12"},
		"most reads of 26 bases":        {share(51, cellAndTen, cellAndTen+"GC"), "", "26 bases, too few for a barcode of 16 and a UMI of 12"},
		"as many of 26 bases as of 28":  {share(50, cellAndTen, cellAndTen+"GC"), umiOfTwelve, ""},
		"most reads of 28 bases":        {share(49, cellAndTen, cellAndTen+"GC"), umiOfTwelve, ""},
		"28 bases, a fifth ends in T":   {share(20, cellAndTen+"TT", cellAndTen+"GC"), "", umiOfTen},
		"28 bases, less than a fifth":   {share(19, cellAndTen+"TT", cellAndTen+"GC"), umiOfTwelve, ""},
		"long, T after 10":              {share(20, cellAndTen+"TTTTTTTTTTTT", cellAndTen+transcript), "", umiOfTen},
		"long, the 5' oligo after 10":   {share(90, cellAndTen+"TTTCTTATATGGGCAT", cellAndTen+transcript), "", umiOfTen},
		"long, T after 12":              {share(20, cellAndTen+"GCTTTTTTTTTT", cellAndTen+transcript), umiOfTwelve, ""},
		"long, few T":                   {share(19, cellAndTen+"GCTTTTTTTTTT", cellAndTen+transcript), UMINotShown, UMINotShown},
		"most reads of 30 bases":        {share(51, cellAndTen+"GCAA", cellAndTen+transcript), umiOfTwelve, ""},
		"as many of 30 bases as longer": {share(50, cellAndTen+"GCAA", cellAndTen+transcript), UMINotShown, UMINotShown},
	} {
		dir := t.TempDir()
		read1 := write(t, dir, "SRR1_1.fastq", readOne(tc.sequences...))
		read2 := write(t, dir, "SRR1_2.fastq", reads("SRR1", 100, 91))
		for chemistry, want := range map[string]string{"SC3Pv2": tc.three2, "SC5P-PE": tc.three2, "SC3Pv3": tc.three, "ARC-v1": tc.three} {
			rep := against(t, tenX(chemistry), read1, read2)
			got := runAssertion(t, rep, 0, diagnoses.ChemistryMismatch)
			if got.Mode != "M17" || got.Severity != model.Blocking || got.Declared != chemistry || got.Skipped != (want == UMINotShown) || got.Passed != (want == "") {
				t.Errorf("%s, %s: %+v", name, chemistry, got)
				continue
			}
			if got.Skipped && got.SkippedBy != want || !got.Passed && !got.Skipped && got.Observed != want {
				t.Errorf("%s, %s: observed %q, skipped by %q, want %q", name, chemistry, got.Observed, got.SkippedBy, want)
			}
			if rep.Files[0].Status != StatusVerified || rep.Files[1].Status != StatusVerified {
				t.Errorf("%s, %s: the files are %s and %s: what a study says of a run is not a fault of its files", name, chemistry, rep.Files[0].Status, rep.Files[1].Status)
			}
			if code := rep.ExitCode(false); (code == ExitOK) != (got.Passed || got.Skipped) {
				t.Errorf("%s, %s: exit %d", name, chemistry, code)
			}
		}
	}
}

func TestARunOf10xNeedsBothReads(t *testing.T) {
	for name, tc := range map[string]struct {
		files  []string
		listed string
	}{
		"both":                  {[]string{"SRR1_1.fastq.gz", "SRR1_2.fastq.gz"}, ""},
		"both and the unpaired": {[]string{"SRR1.fastq.gz", "SRR1_1.fastq.gz", "SRR1_2.fastq.gz"}, ""},
		"one with no number":    {[]string{"SRR1.fastq.gz"}, "SRR1.fastq.gz"},
		"only the first":        {[]string{"SRR1_1.fastq.gz"}, "SRR1_1.fastq.gz"},
		"only the second":       {[]string{"SRR1.fastq.gz", "SRR1_2.fastq.gz"}, "SRR1.fastq.gz, SRR1_2.fastq.gz"},
	} {
		run := sample("SRR1", "PAIRED", "public", nil, nil, tc.files...)
		rep := CheckRuns(Declaration{Chemistry: "SC3Pv3", Samples: []model.Sample{run}}, nil)
		got := runAssertion(t, rep, 0, diagnoses.BarcodeReadMissing)
		if got.Passed != (tc.listed == "") || got.Skipped || got.Severity != model.Blocking || got.Mode != "M17" || got.Declared != "SC3Pv3" {
			t.Errorf("%s: %+v", name, got)
		}
		if !got.Passed && got.Observed != "only "+tc.listed {
			t.Errorf("%s: observed %q, want %q", name, got.Observed, tc.listed)
		}
		if without := CheckRuns(Declaration{Samples: []model.Sample{run}}, nil); len(without.Source.Runs[0].Assertions) != 1 {
			t.Errorf("%s: a run is held to a chemistry that nobody declared: %+v", name, without.Source.Runs[0].Assertions)
		}
	}
	empty := runAssertion(t, CheckRuns(Declaration{Chemistry: "SC3Pv3", Samples: []model.Sample{sample("SRR1", "PAIRED", "public", nil, nil)}}, nil), 0, diagnoses.BarcodeReadMissing)
	if !empty.Skipped || empty.SkippedBy != NoFilesListed {
		t.Errorf("a run without files: %+v", empty)
	}
}

func TestTheChemistryIsNotJudgedWithoutReadOne(t *testing.T) {
	dir := t.TempDir()
	read1 := write(t, dir, "SRR1_1.fastq", readOne(share(100, cellAndTen, "")...))
	read2 := write(t, dir, "SRR1_2.fastq", reads("SRR1", 100, 91))
	cut := write(t, mkdir(t, dir+"/cut"), "SRR1_1.fastq", readOne(cellAndTen)[:40])
	alone := tenX("SC3Pv3")
	alone.Samples[0].Artifacts = alone.Samples[0].Artifacts[:1]
	for name, tc := range map[string]struct {
		rep       Report
		skippedBy string
	}{
		"read 1 is absent":        {against(t, tenX("SC3Pv3"), read2), diagnoses.SourceFileMissing},
		"read 1 is damaged":       {against(t, tenX("SC3Pv3"), cut, read2), diagnoses.StructureInvalid},
		"the source has only one": {against(t, alone, read1), diagnoses.BarcodeReadMissing},
	} {
		if got := runAssertion(t, tc.rep, 0, diagnoses.ChemistryMismatch); !got.Skipped || got.SkippedBy != tc.skippedBy {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := runAssertion(t, against(t, tenX("SC3Pv3"), read1), 0, diagnoses.ChemistryMismatch); got.Skipped || got.Passed {
		t.Errorf("read 2 is absent: %+v", got)
	}
}

func TestWhatAStudyKeptOfReadOneIsJudgedWithoutTheFile(t *testing.T) {
	dir := t.TempDir()
	decl := tenX("SC3Pv3")
	full := against(t, decl, write(t, dir, "SRR1_1.fastq", readOne(share(100, cellAndTen, "")...)), write(t, dir, "SRR1_2.fastq", reads("SRR1", 100, 91)))
	kept := full.Files[0].Result
	older := kept
	older.Facts = slices.DeleteFunc(slices.Clone(kept.Facts), func(f model.Fact) bool { return f.Kind == "barcode" })

	got := CheckRuns(decl, map[string]facts.Result{"SRR1": kept})
	if a, want := runAssertion(t, got, 0, diagnoses.ChemistryMismatch), runAssertion(t, full, 0, diagnoses.ChemistryMismatch); a.Passed || !reflect.DeepEqual(a, want) {
		t.Errorf("%+v, and with the file %+v", a, want)
	}
	if a := runAssertion(t, CheckRuns(decl, map[string]facts.Result{"SRR1": older}), 0, diagnoses.ChemistryMismatch); !a.Skipped || a.SkippedBy != NoBarcodeFact {
		t.Errorf("a study of an older version: %+v", a)
	}
	long := facts.Result{Facts: []model.Fact{
		{Kind: "records", Value: []byte(`{"records":100,"bases":900000,"length_histogram":{"9000":40},"length_overflow":60}`)},
		{Kind: "barcode", Value: []byte(`{"after_umi_10":{"reads":100,"t":7},"after_umi_12":{"reads":100,"t":2}}`)},
	}}
	if a := runAssertion(t, CheckRuns(decl, map[string]facts.Result{"SRR1": long}), 0, diagnoses.ChemistryMismatch); !a.Skipped || a.SkippedBy != UMINotShown {
		t.Errorf("reads of more lengths than are counted: %+v", a)
	}
	for name, rep := range map[string]Report{
		"nothing was kept of the run": CheckRuns(decl, map[string]facts.Result{"SRR2": kept}),
		"no chemistry is declared":    CheckRuns(tenX(""), map[string]facts.Result{"SRR1": kept}),
	} {
		if slices.ContainsFunc(rep.Source.Runs[0].Assertions, func(a model.Assertion) bool { return a.ID == diagnoses.ChemistryMismatch }) {
			t.Errorf("%s: %+v", name, rep.Source.Runs[0].Assertions)
		}
	}
}
