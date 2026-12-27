package verifier

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func pinOf(t *testing.T, data []byte) string {
	t.Helper()
	res, err := facts.Compute(context.Background(), bytes.NewReader(data), facts.Options{ComputeHashes: true, SkipExtractors: true})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("blake3=%s size=%d", res.RootHex(), res.Size)
}

func lockWith(t *testing.T, dir string, lines map[string]string, files map[string][]byte, table identity.Table) Report {
	t.Helper()
	for name, data := range files {
		write(t, dir, name, data)
	}
	text := "colligo-lock 1\n"
	for _, name := range slices.Sorted(maps.Keys(lines)) {
		text += name + " " + lines[name] + "\n"
	}
	lock := write(t, dir, lockfile.FileName, []byte(text))
	req, err := request.Resolve(context.Background(), request.Inputs{Lock: &lock})
	if err != nil {
		t.Fatal(err)
	}
	report, err := Check(context.Background(), req, neverFetch(t), Options{Identity: &table})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func lockCheck(t *testing.T, dir string, lines map[string]string, files map[string][]byte) Report {
	t.Helper()
	return lockWith(t, dir, lines, files, identity.Table{})
}

func lockAssertions(rep *FileReport, id string) []model.Assertion {
	return slices.DeleteFunc(slices.Clone(rep.Assertions), func(a model.Assertion) bool { return a.ID != id })
}

func TestAFileIsHeldToTheBytesTheLockPins(t *testing.T) {
	data := fastqText("SRR1", 20, "ACGTACGT")
	flipped := bytes.Replace(data, []byte("ACGTACGT"), []byte("ACGTACGA"), 1)
	for name, c := range map[string]struct {
		pinned string
		held   []byte
		code   int
		status string
	}{
		"the pinned file":     {pinOf(t, data) + " format=fastq reads=20 bases=160", data, ExitOK, StatusVerified},
		"one letter changed":  {pinOf(t, data) + " format=fastq reads=20 bases=160", flipped, ExitFatal, StatusInvalid},
		"a file cut":          {pinOf(t, data), data[:len(data)/2], ExitFatal, StatusInvalid},
		"a size that is not":  {strings.Replace(pinOf(t, data), "size=", "size=1", 1), data, ExitFatal, StatusInvalid},
		"a page in its place": {pinOf(t, data), []byte("<!DOCTYPE html><html></html>"), ExitFatal, StatusInvalid},
		"no file":             {pinOf(t, data), nil, ExitFatal, StatusUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string][]byte{}
			if c.held != nil {
				files["a.fastq"] = c.held
			}
			rep := lockCheck(t, t.TempDir(), map[string]string{"a.fastq": c.pinned}, files)
			f := rep.Files[0]
			if !rep.FromLock || rep.ExitCode(true) != c.code || f.Status != c.status {
				t.Fatalf("exit %d, %s: %+v", rep.ExitCode(true), f.Status, f.Assertions)
			}
			if held := lockAssertions(f, diagnoses.LockMismatch); c.held != nil && (len(held) != 1 || held[0].Passed != (c.code == ExitOK)) {
				t.Fatalf("%+v", held)
			}
		})
	}
}

func TestWhatALockSaysOfAFileIsHeldToItsContent(t *testing.T) {
	gtf := gencodeGTF()
	fasta := []byte(">chr1\nACGTACGT\n>chr2\nTTTT\n")
	reads := gzipped(t, fastqText("SRR1", 20, "ACGTACGT"))
	table := checksumTable("GENCODE human 44", gtf)
	collection := identify(t, write(t, t.TempDir(), "x.fa", fasta)).Seqcol
	seqcol, coord := collection.Digest, collection.CoordDigest
	for name, c := range map[string]struct {
		file, fields string
		data         []byte
		says, holds  string
		unknown      string
	}{
		"all it says of the reads": {"a.fastq.gz", "format=fastq/gzip reads=20 bases=160", reads, "", "", ""},
		"a count":                  {"a.fastq.gz", "format=fastq/gzip reads=21 bases=161", reads, "reads=21 bases=161", "reads=20 bases=160", ""},
		"a format":                 {"a.fastq.gz", "format=fastq/bgzf", reads, "format=fastq/bgzf", "format=fastq/gzip", ""},
		"a release":                {"a.gtf", "format=gtf release=gencode-44", gtf, "", "", ""},
		"another release":          {"a.gtf", "release=gencode-45", gtf, "release=gencode-45", "release=gencode-44", ""},
		"a collection":             {"a.fa", "format=fasta seqcol=" + seqcol, fasta, "", "", ""},
		"another collection":       {"a.fa", "seqcol=x", fasta, "seqcol=x", "seqcol=" + seqcol, ""},
		"its coordinates":          {"a.fa", "seqcol=" + seqcol + " coord=" + coord, fasta, "", "", ""},
		"other coordinates":        {"a.fa", "seqcol=" + seqcol + " coord=x", fasta, "coord=x", "coord=" + coord, ""},
		"what this version cannot": {"a.fa", "format=fasta reads=5 release=gencode-99", fasta, "", "", "reads=5 release=gencode-99"},
		"both":                     {"a.fa", "format=gtf reads=5", fasta, "format=gtf", "format=fasta", "reads=5"},
		"nothing but the bytes":    {"a.fa", "", fasta, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			rep := lockWith(t, t.TempDir(), map[string]string{c.file: strings.TrimSpace(pinOf(t, c.data) + " " + c.fields)}, map[string][]byte{c.file: c.data}, table)
			want := ExitOK
			if c.says != "" {
				want = ExitIncomplete
			}
			if rep.ExitCode(false) != want {
				t.Fatalf("exit %d: %+v", rep.ExitCode(false), rep.Files[0].Assertions)
			}
			var failed, unknown, agreed model.Assertion
			for _, a := range lockAssertions(rep.Files[0], diagnoses.LockFieldMismatch) {
				switch {
				case a.Skipped && a.SkippedBy == NotDerived:
					unknown = a
				case a.Passed:
					agreed = a
				default:
					failed = a
				}
			}
			if failed.Declared != c.says || failed.Observed != c.holds || unknown.Declared != c.unknown {
				t.Errorf("failed %q against %q, unknown %q", failed.Declared, failed.Observed, unknown.Declared)
			}
			if whole := c.says == "" && c.unknown == ""; whole && agreed.Declared != c.fields {
				t.Errorf("compared %q, want %q", agreed.Declared, c.fields)
			}
		})
	}
}

func TestTheReleaseOfAnEditableHeaderIsNeverPinned(t *testing.T) {
	name := write(t, t.TempDir(), "a.gtf", gencodeGTF())
	for want, table := range map[string]identity.Table{"": {}, "gencode-44": checksumTable("GENCODE human 44", gencodeGTF()), "gencode-M33": checksumTable("GENCODE mouse M33", gencodeGTF())} {
		rep := run(t, Options{Identity: &table}, name).Files[0]
		if got := LockEntry(name, rep.Result, rep.Identity); got.Release != want || got.Format != "gtf" || got.Reads != nil {
			t.Errorf("%+v, want the release %q", got, want)
		}
	}
	for label, want := range map[string]string{"GENCODE 44": "gencode-44", "GENCODE human 44": "gencode-44", "GENCODE M33": "gencode-M33", "GENCODE": "gencode", "": ""} {
		if got := LockRelease(label); got != want {
			t.Errorf("%q gives %q, want %q", label, got, want)
		}
	}
}

func TestALockPinsAFileColligoCannotRead(t *testing.T) {
	bam, sra := bamBytes(t), []byte("NCBI.sra and the rest")
	matrix := gzipped(t, []byte("%%MatrixMarket matrix coordinate\n"))
	dir := t.TempDir()
	files := map[string][]byte{"x.bam": bam, "x.sra": sra, "matrix.mtx.gz": matrix, "x.h5ad": []byte("\x89HDF\r\n and the rest"), "a_fastqc.html": []byte("<!DOCTYPE html><html></html>")}
	lines := map[string]string{}
	for name, data := range files {
		lines[name] = pinOf(t, data)
	}
	rep := lockCheck(t, dir, lines, files)
	if rep.ExitCode(false) != ExitOK {
		t.Fatalf("exit %d: %v", rep.ExitCode(false), rep.Files)
	}
	for _, f := range rep.Files {
		said := lockAssertions(f, diagnoses.FormatUnknown)
		if len(said) != 1 || !said[0].Skipped || said[0].SkippedBy != NoExtractor {
			t.Errorf("%s: %+v does not say that the content was not checked", f.Name, said)
		}
	}
	entries := map[string]string{"x.bam": "bgzf", "x.sra": "", "matrix.mtx.gz": "gzip", "x.h5ad": "", "a_fastqc.html": ""}
	for name, want := range entries {
		f := run(t, Options{Unread: true}, secret.NewName(filepath.Join(dir, name))).Files[0]
		if got := LockEntry(f.Name, f.Result, nil); got.Format != want || f.Status != StatusVerified {
			t.Errorf("%s: format %q, want %q (%s)", name, got.Format, want, f.Status)
		}
	}
	for name, data := range map[string][]byte{"named.fastq": bam, "named.fa.gz": gzipped(t, []byte("\x00\x01\x02")), "empty.h5ad": nil} {
		if f := run(t, Options{Unread: true}, write(t, dir, name, data)).Files[0]; f.Status != StatusInvalid {
			t.Errorf("%s is %s: a name that promises a format, or a file with nothing in it, is not another format", name, f.Status)
		}
	}
}

func TestAFileThatOnlyItsHashShowsToBeWholeStaysThePinnedOne(t *testing.T) {
	fasta := []byte(">chr1\nACGTACGT\n>chr2\nTTTT")
	blocks := withoutEOFBlock(bgzfOf(t, fastqText("SRR1", 5, "ACGT")))
	rep := lockCheck(t, t.TempDir(), map[string]string{"open.fa": pinOf(t, fasta), "noeof.fastq.bgz": pinOf(t, blocks), "plain.fa.gz": pinOf(t, fasta)},
		map[string][]byte{"open.fa": fasta, "noeof.fastq.bgz": blocks, "plain.fa.gz": fasta})
	if rep.ExitCode(false) != ExitOK {
		t.Fatalf("exit %d: %+v", rep.ExitCode(false), rep.Files)
	}
	for _, f := range rep.Files {
		for _, a := range f.Assertions {
			if a.ID == diagnoses.BGZFEOFMissing && (!a.Passed || a.Observed != "absent; the file is the one the lock pins") {
				t.Errorf("%+v", a)
			}
		}
	}
}

func TestTheMatesOfALockAreStillComparedWithEachOther(t *testing.T) {
	one, two := fastqText("SRR1", 20, "ACGTACGT"), asSecondMate(fastqText("SRR1", 21, "TTTTACGT"))
	rep := lockCheck(t, t.TempDir(), map[string]string{"a_1.fastq": pinOf(t, one), "a_2.fastq": pinOf(t, two)}, map[string][]byte{"a_1.fastq": one, "a_2.fastq": two})
	if len(failures(rep, diagnoses.PairCount)) == 0 || rep.ExitCode(false) != ExitIncomplete {
		t.Fatalf("exit %d: %+v", rep.ExitCode(false), rep.Files[0].Assertions)
	}
}
