package verifier

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func computed(t *testing.T, name secret.Name, data []byte) Computed {
	t.Helper()
	res, err := facts.Compute(context.Background(), bytes.NewReader(data), facts.Options{ComputeHashes: true})
	if err != nil {
		t.Fatal(err)
	}
	return Computed{Name: name, Result: res}
}

func withoutReadOrder(c Computed) Computed {
	var kept []model.Fact
	for _, f := range c.Result.Facts {
		if f.Kind != "read_order" {
			kept = append(kept, f)
		}
	}
	c.Result.Facts = kept
	return c
}

func withoutReadSample(c Computed) Computed {
	for i, f := range c.Result.Facts {
		if f.Kind == "read_ends" {
			ends, _, _ := readEndsOf(&FileReport{Result: c.Result})
			c.Result.Facts[i].Value, _ = json.Marshal(ends)
		}
	}
	return c
}

func TestMatesReadByAnOlderExtractorAreNotSaidToDiffer(t *testing.T) {
	d1, _ := mates(t)
	decl := Declaration{Source: "ena", Accession: "SRR1", Samples: []model.Sample{pairedRun(d1, d1)}}
	decl.Samples[0].Layout = "SINGLE"
	files := []Computed{
		withoutReadSample(computed(t, secret.NewName("/x/SRR1_1.fastq.gz"), d1)),
		computed(t, secret.NewName("/x/SRR1_2.fastq.gz"), d1),
	}
	got := CheckComputedAgainstSource(files, decl, Options{})
	for _, f := range got.Files {
		last := f.Assertions[len(f.Assertions)-1]
		if last.ID != diagnoses.PairSameReads || !last.Skipped || last.SkippedBy != NoReadOrder || !passedID(f.Assertions, diagnoses.PairOrder) {
			t.Errorf("%s: %+v", f.Name, f.Assertions)
		}
	}
	for _, a := range got.Source.Runs[0].Assertions {
		if a.ID == diagnoses.LayoutMismatch && !a.Passed {
			t.Errorf("mates that were not compared confirmed the layout: %+v", a)
		}
	}
}

func TestComputedFactsGiveTheReportOfAReadWithoutOpeningAFile(t *testing.T) {
	dir := t.TempDir()
	d1, d2 := mates(t)
	one := write(t, dir, "SRR1_1.fastq.gz", d1)
	two := write(t, dir, "SRR1_2.fastq.gz", d2)
	decl := Declaration{Source: "ena", Accession: "SRR1", Samples: []model.Sample{pairedRun(d1, d2)}}
	read := against(t, decl, one, two)

	gone := secret.NewName(dir + "/elsewhere")
	files := []Computed{
		computed(t, secret.NewName(gone.String()+"/SRR1_1.fastq.gz"), d1),
		computed(t, secret.NewName(gone.String()+"/SRR1_2.fastq.gz"), d2),
	}
	got := CheckComputedAgainstSource(files, decl, Options{})
	if got.ExitCode(false) != ExitOK || read.ExitCode(false) != ExitOK {
		t.Fatalf("exit %d and %d, failures %v", got.ExitCode(false), read.ExitCode(false), sourceFailures(got))
	}
	for i := range got.Files {
		got.Files[i].Name = read.Files[i].Name
	}
	for i := range got.Source.Runs[0].Files {
		got.Source.Runs[0].Files[i].Local = read.Source.Runs[0].Files[i].Local
	}
	a, _ := json.Marshal(got.Files)
	b, _ := json.Marshal(read.Files)
	if !bytes.Equal(a, b) {
		t.Fatalf("files differ:\ncomputed %s\nread     %s", a, b)
	}
	a, _ = json.Marshal(got.Source)
	b, _ = json.Marshal(read.Source)
	if !bytes.Equal(a, b) {
		t.Fatalf("source differs:\ncomputed %s\nread     %s", a, b)
	}
}

func TestComputedFactsAreHeldToThePublishedChecksum(t *testing.T) {
	d1, d2 := mates(t)
	decl := Declaration{Source: "ena", Accession: "SRR1", Samples: []model.Sample{pairedRun(d1, d2)}}
	other := append([]byte(nil), d1...)
	other[len(other)-9] ^= 0xff
	files := []Computed{computed(t, secret.NewName("/x/SRR1_1.fastq.gz"), other), computed(t, secret.NewName("/x/SRR1_2.fastq.gz"), d2)}
	got := CheckComputedAgainstSource(files, decl, Options{})
	if got.ExitCode(false) != ExitFatal || failedAtOrAbove(got.Files[0].Assertions, model.Fatal) != diagnoses.ChecksumMismatch {
		t.Fatalf("exit %d, assertions %+v", got.ExitCode(false), got.Files[0].Assertions)
	}
}

func TestPairWithoutReadOrderIsSkippedAloudAndNeverConfirmed(t *testing.T) {
	d1, d2 := mates(t)
	decl := Declaration{Source: "ena", Accession: "SRR1", Samples: []model.Sample{pairedRun(d1, d2)}}
	decl.Samples[0].Layout = "SINGLE"
	files := []Computed{
		withoutReadOrder(computed(t, secret.NewName("/x/SRR1_1.fastq.gz"), d1)),
		withoutReadOrder(computed(t, secret.NewName("/x/SRR1_2.fastq.gz"), d2)),
	}
	got := CheckComputedAgainstSource(files, decl, Options{})
	for _, f := range got.Files {
		var order *model.Assertion
		for i, a := range f.Assertions {
			if a.ID == diagnoses.PairOrder {
				order = &f.Assertions[i]
			}
		}
		if order == nil || !order.Skipped || order.SkippedBy != NoReadOrder || order.Passed {
			t.Fatalf("%s: pair_order %+v", f.Name, order)
		}
		if !passedID(f.Assertions, diagnoses.PairCount) || !passedID(f.Assertions, diagnoses.PairIDs) {
			t.Fatalf("%s: count and ends were not compared: %+v", f.Name, f.Assertions)
		}
	}
	for _, a := range got.Source.Runs[0].Assertions {
		if a.ID == diagnoses.LayoutMismatch && !a.Passed {
			t.Fatalf("a pair whose order was never compared confirmed the layout: %+v", a)
		}
	}
	if got.ExitCode(false) != ExitOK {
		t.Fatalf("exit %d", got.ExitCode(false))
	}
}

func passedID(as []model.Assertion, id string) bool {
	for _, a := range as {
		if a.ID == id && a.Passed && !a.Skipped {
			return true
		}
	}
	return false
}

func TestAFileThatItsSourceSaysIsOfAnUnreadFormatIsHeldByItsBytes(t *testing.T) {
	profiles, reads := []byte("#   Release: Dfam_4.0\nHMMER3/f\n"), int64(20)
	declared := model.Sample{Accession: "R1", Declared: model.RunCounts{ReadCount: &reads, BaseCount: &reads}, Artifacts: []model.Artifact{{Name: secret.NewName("profiles.hmm")}}}
	for format, want := range map[string]struct {
		code      int
		unread    bool
		uncounted string
	}{
		"hmm":   {ExitOK, true, NoExtractor},
		"fasta": {ExitIncomplete, false, diagnoses.FormatUnknown},
		"":      {ExitIncomplete, false, diagnoses.FormatUnknown},
	} {
		file := computed(t, secret.NewName("/x/profiles.hmm"), profiles)
		file.Format = format
		got := CheckComputedAgainstSource([]Computed{file}, Declaration{Source: "lab", Accession: "R1", Samples: []model.Sample{declared}}, Options{})
		unread, uncounted := false, ""
		for _, a := range got.Files[0].Assertions {
			unread = unread || a.ID == diagnoses.FormatUnknown && a.SkippedBy == NoExtractor
		}
		for _, a := range got.Source.Runs[0].Assertions {
			if a.ID == diagnoses.CountMismatch && a.Skipped {
				uncounted = a.SkippedBy
			}
		}
		if got.ExitCode(false) != want.code || unread != want.unread || uncounted != want.uncounted {
			t.Errorf("said to be %q: exit %d, said that the content was not checked: %v, counts skipped by %q", format, got.ExitCode(false), unread, uncounted)
		}
	}
}
