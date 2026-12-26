package verifier

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/format"
)

const (
	openFasta = ">chr1\nACGTACGT\nACGT"
	openGTF   = "chr1\tx\tgene\t1\t9\t.\t+\t.\tgene_id \"A\";"
)

func openFastq() []byte { return bytes.TrimSuffix(fastqText("SRR1", 20, "ACGTACGT"), []byte("\n")) }

func TestAFastqWithoutItsLastLineBreakIsWholeAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	rep := run(t, Options{},
		write(t, dir, "plain.fastq", openFastq()),
		write(t, dir, "packed.fastq.gz", gzipped(t, openFastq())),
		write(t, dir, "windows.fastq", bytes.ReplaceAll(openFastq(), []byte("\n"), []byte("\r\n"))))
	for _, f := range rep.Files {
		if f.Status != StatusVerified || strings.Join(failed(f), " ") != diagnoses.FinalNewlineMissing {
			t.Errorf("%s: %s %v", f.Name, f.Status, failed(f))
		}
	}
	cut := run(t, Options{}, write(t, dir, "cut.fastq", openFastq()[:len(openFastq())-1])).Files[0]
	if cut.Status != StatusInvalid || !has(failed(cut), diagnoses.StructureInvalid) {
		t.Errorf("a quality line one letter short: %s %v", cut.Status, failed(cut))
	}
}

func TestATextWithoutItsLastLineBreakNeedsSomethingThatShowsItIsWhole(t *testing.T) {
	dir := t.TempDir()
	for base, text := range map[string]string{"g.fa": openFasta, "g.gtf": openGTF} {
		data := []byte(text)
		sum := md5.Sum(data)
		size := int64(len(data))
		plain := write(t, dir, base, data)
		cases := []struct {
			label    string
			rep      *FileReport
			verified bool
		}{
			{"nothing else", run(t, Options{}, plain).Files[0], false},
			{"checksum", run(t, Options{Expected: Expected{MD5: hex.EncodeToString(sum[:])}}, plain).Files[0], true},
			{"size", run(t, Options{Expected: Expected{Size: &size}}, plain).Files[0], true},
			{"gzip", run(t, Options{}, write(t, dir, base+".gz", gzipped(t, data))).Files[0], true},
			{"bgzf", run(t, Options{}, write(t, dir, "b"+base+".bgz", bgzfOf(t, data))).Files[0], true},
			{"bgzf without its end", run(t, Options{}, write(t, dir, "n"+base+".bgz", withoutEOFBlock(bgzfOf(t, data)))).Files[0], false},
		}
		for _, tc := range cases {
			if tc.verified != (tc.rep.Status == StatusVerified) || tc.verified != has(failed(tc.rep), diagnoses.FinalNewlineMissing) || tc.verified == has(failed(tc.rep), diagnoses.StructureInvalid) {
				t.Errorf("%s, %s: %s %v", base, tc.label, tc.rep.Status, failed(tc.rep))
			}
		}
	}
}

func TestQuickJudgesTheLastLineByTheEndOfTheFile(t *testing.T) {
	dir := t.TempDir()
	long := fastqText("SRR1", 3, strings.Repeat("ACGT", 30_000))
	for _, tc := range []struct {
		base string
		data []byte
		want string
	}{
		{"whole.fastq", openFastq(), diagnoses.FinalNewlineMissing},
		{"windows.fastq", bytes.ReplaceAll(openFastq(), []byte("\n"), []byte("\r\n")), diagnoses.FinalNewlineMissing},
		{"cut.fastq", openFastq()[:len(openFastq())-1], diagnoses.StructureInvalid},
		{"cut-in-the-sequence.fastq", openFastq()[:len(openFastq())-14], diagnoses.StructureInvalid},
		{"long.fastq", bytes.TrimSuffix(long, []byte("\n")), diagnoses.StructureInvalid},
		{"open.fa", []byte(openFasta), diagnoses.StructureInvalid},
		{"open.gtf", []byte(openGTF), diagnoses.StructureInvalid},
		{"closed.fa", []byte(openFasta + "\n"), ""},
	} {
		f := run(t, Options{Quick: true}, write(t, dir, tc.base, tc.data)).Files[0]
		if got := strings.Join(failed(f), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestAReferenceThatRepeatsANameIsBlocked(t *testing.T) {
	dir := t.TempDir()
	twice := run(t, Options{}, write(t, dir, "twice.fa", []byte(">chr1 a\nACGT\n>chr2\nAC\n>chr1 b\nTTTT\n"))).Files[0]
	if twice.Status != StatusInvalid || strings.Join(failed(twice), " ") != diagnoses.SequenceNameRepeated {
		t.Fatalf("%s %v", twice.Status, failed(twice))
	}
	for _, a := range twice.Assertions {
		if a.ID == diagnoses.SequenceNameRepeated && !strings.Contains(a.Observation, "named chr1") {
			t.Errorf("the name is not said: %s", a.Observation)
		}
	}
	once := run(t, Options{}, write(t, dir, "once.fa", []byte(">chr1\nACGT\n>chr2\nTTTT\n")), write(t, dir, "genes.gtf", []byte(openGTF+"\n"+openGTF+"\n")))
	for _, f := range once.Files {
		if f.Status != StatusVerified {
			t.Errorf("%s: %s %v", f.Name, f.Status, failed(f))
		}
	}
}

func TestADownloadThatDidNotFinishIsNamedAsOne(t *testing.T) {
	dir := t.TempDir()
	whole := gzipped(t, fastqText("SRR1", 20, "ACGT"))
	for base, data := range map[string][]byte{"cut.fastq.gz.part": whole[:len(whole)/2], "whole.fastq.gz.part": whole, "empty.fastq.gz.part": nil} {
		for _, opts := range []Options{{}, {Quick: true}, {StructureOnly: true}} {
			f := run(t, opts, write(t, dir, base, data)).Files[0]
			if f.Status != StatusInvalid || strings.Join(failed(f), " ") != diagnoses.InputPartial {
				t.Errorf("%s %+v: %s %v", base, opts, f.Status, failed(f))
			}
		}
	}
}

func TestBlockGzipUnderAGzNameIsNotAMismatch(t *testing.T) {
	dir := t.TempDir()
	data := fastqText("SRR1", 20, "ACGT")
	f := run(t, Options{}, write(t, dir, "s.fastq.gz", bgzfOf(t, data))).Files[0]
	if f.Container != format.ContainerBgzf || len(failed(f)) != 0 {
		t.Errorf("%s: %v", f.Container, failed(f))
	}
	f = run(t, Options{}, write(t, dir, "s.fastq.bgz", gzipped(t, data))).Files[0]
	if strings.Join(failed(f), " ") != diagnoses.ExtensionMismatch {
		t.Errorf("a plain gzip named .bgz: %v", failed(f))
	}
}
