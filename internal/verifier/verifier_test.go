package verifier

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func fastqText(prefix string, reads int, seq string) []byte {
	var b bytes.Buffer
	for i := 0; i < reads; i++ {
		fmt.Fprintf(&b, "@%s.%d/1\n%s\n+\n%s\n", prefix, i+1, seq, strings.Repeat("F", len(seq)))
	}
	return b.Bytes()
}

var otherBases = strings.NewReplacer("A", "C", "C", "G", "G", "T", "T", "A")

func asSecondMate(first []byte) []byte {
	lines := strings.SplitAfter(string(first), "\n")
	for i := range lines {
		switch i % 4 {
		case 0:
			lines[i] = strings.NewReplacer("/1\n", "/2\n", " 1:N", " 2:N").Replace(lines[i])
		case 1:
			lines[i] = otherBases.Replace(lines[i])
		}
	}
	return []byte(strings.Join(lines, ""))
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func write(t *testing.T, dir, base string, data []byte) secret.Name {
	t.Helper()
	p := filepath.Join(dir, base)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return secret.NewName(p)
}

func run(t *testing.T, opts Options, names ...secret.Name) Report {
	t.Helper()
	rep, err := CheckAll(context.Background(), names, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func failed(rep *FileReport) []string {
	var ids []string
	for _, a := range rep.Assertions {
		if !a.Passed && !a.Skipped {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func has(ids []string, id string) bool {
	for _, i := range ids {
		if i == id {
			return true
		}
	}
	return false
}

func TestCleanPairIsVerified(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "s_1.fastq.gz", gzipped(t, fastqText("SRR1", 500, "ACGTACGT")))
	r2 := write(t, dir, "s_2.fastq.gz", gzipped(t, asSecondMate(fastqText("SRR1", 500, "ACGTACGT"))))
	rep := run(t, Options{}, r1, r2)
	for _, f := range rep.Files {
		if f.Status != StatusVerified || len(failed(f)) != 0 {
			t.Fatalf("%s: %s %v", f.Name, f.Status, failed(f))
		}
	}
	if rep.ExitCode(false) != ExitOK {
		t.Fatal("exit code")
	}
}

func TestMissingReadInR2IsBlockingExit3(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "s_R1.fastq.gz", gzipped(t, fastqText("SRR1", 500, "ACGTACGT")))
	r2 := write(t, dir, "s_R2.fastq.gz", gzipped(t, fastqText("SRR1", 499, "ACGTACGT")))
	rep := run(t, Options{}, r1, r2)
	for _, f := range rep.Files {
		if !has(failed(f), diagnoses.PairCount) || f.Status != StatusInvalid {
			t.Fatalf("%s: %s %v", f.Name, f.Status, failed(f))
		}
	}
	if rep.ExitCode(false) != ExitIncomplete {
		t.Fatalf("exit code %d", rep.ExitCode(false))
	}
	if rep.ExitCode(true) != ExitOK {
		t.Fatal("permissive must exit 0")
	}
}

func TestPairWithSameCountButDifferentIDs(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "s_1.fastq", fastqText("SRR1", 100, "ACGT"))
	r2 := write(t, dir, "s_2.fastq", fastqText("SRR2", 100, "ACGT"))
	rep := run(t, Options{}, r1, r2)
	if !has(failed(rep.Files[0]), diagnoses.PairIDs) || rep.ExitCode(false) != ExitIncomplete {
		t.Fatalf("%v", failed(rep.Files[0]))
	}
}

func TestTruncatedGzipIsBlockingAndSkipsWhatDependsOnIt(t *testing.T) {
	dir := t.TempDir()
	data := gzipped(t, fastqText("SRR1", 2000, "ACGTACGT"))
	n := write(t, dir, "s.fastq.gz", data[:len(data)/2])
	expected := int64(2000)
	rep := run(t, Options{Expected: Expected{Reads: &expected}}, n)
	f := rep.Files[0]
	if f.Status != StatusInvalid || !has(failed(f), diagnoses.StructureInvalid) {
		t.Fatalf("%s %v", f.Status, failed(f))
	}
	var skipped []string
	for _, a := range f.Assertions {
		if a.Skipped {
			skipped = append(skipped, a.ID)
			if a.SkippedBy != diagnoses.StructureInvalid {
				t.Errorf("%s skipped by %s", a.ID, a.SkippedBy)
			}
		}
	}
	if !has(skipped, diagnoses.CountMismatch) {
		t.Fatalf("count assertion must be skipped: %v", skipped)
	}
	if rep.ExitCode(false) != ExitIncomplete {
		t.Fatal("exit code")
	}
}

func TestHTMLRenamedAsGTFGzIsFatal(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "annotation.gtf.gz", []byte("<!DOCTYPE html><html><body>403</body></html>"))
	rep := run(t, Options{}, n)
	f := rep.Files[0]
	if !has(failed(f), diagnoses.HTMLBody) || rep.ExitCode(false) != ExitFatal {
		t.Fatalf("%v exit %d", failed(f), rep.ExitCode(false))
	}
}

func TestPlainTextNamedGzIsFatalByMagic(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "reads.fastq.gz", fastqText("SRR1", 10, "ACGT"))
	rep := run(t, Options{}, n)
	if !has(failed(rep.Files[0]), diagnoses.MagicMismatch) || rep.ExitCode(false) != ExitFatal {
		t.Fatalf("%v", failed(rep.Files[0]))
	}
}

func TestExpectedChecksum(t *testing.T) {
	dir := t.TempDir()
	data := fastqText("SRR1", 50, "ACGT")
	n := write(t, dir, "s.fastq", data)
	sum := md5.Sum(data)
	good := run(t, Options{Expected: Expected{MD5: hex.EncodeToString(sum[:])}}, n)
	if len(failed(good.Files[0])) != 0 {
		t.Fatalf("%v", failed(good.Files[0]))
	}
	bad := run(t, Options{Expected: Expected{MD5: strings.Repeat("0", 32)}}, n)
	if !has(failed(bad.Files[0]), diagnoses.ChecksumMismatch) || bad.ExitCode(false) != ExitFatal {
		t.Fatalf("%v", failed(bad.Files[0]))
	}
	size := int64(len(data) + 1)
	wrongSize := run(t, Options{Expected: Expected{Size: &size}}, n)
	if !has(failed(wrongSize.Files[0]), diagnoses.SizeMismatch) {
		t.Fatalf("%v", failed(wrongSize.Files[0]))
	}
}

func TestDeclaredCountIsBlocking(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "s.fastq", fastqText("SRR1", 50, "ACGT"))
	reads, bases := int64(50), int64(1000)
	rep := run(t, Options{Expected: Expected{Reads: &reads, Bases: &bases}}, n)
	f := rep.Files[0]
	if got := failed(f); len(got) != 1 || got[0] != diagnoses.CountMismatch {
		t.Fatalf("%v", got)
	}
	if rep.ExitCode(false) != ExitIncomplete {
		t.Fatal("exit code")
	}
}

func TestExtensionDivergenceIsAdvisory(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "genome.fasta", fastqText("SRR1", 5, "ACGT"))
	rep := run(t, Options{}, n)
	f := rep.Files[0]
	if got := failed(f); len(got) != 1 || got[0] != diagnoses.ExtensionMismatch {
		t.Fatalf("%v", got)
	}
	if f.Status != StatusVerified || rep.ExitCode(false) != ExitOK {
		t.Fatalf("advisory must not fail the file: %s", f.Status)
	}
}

func TestDeclaredFormatMismatchIsBlocking(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "x.dat", fastqText("SRR1", 5, "ACGT"))
	rep := run(t, Options{Format: "fasta"}, n)
	if !has(failed(rep.Files[0]), diagnoses.FormatDeclared) && !has(failed(rep.Files[0]), diagnoses.StructureInvalid) {
		t.Fatalf("%v", failed(rep.Files[0]))
	}
	if rep.ExitCode(false) != ExitIncomplete {
		t.Fatal("exit code")
	}
}

func TestUnreadableFileIsFatal(t *testing.T) {
	rep := run(t, Options{}, secret.NewName(filepath.Join(t.TempDir(), "missing.fastq")))
	f := rep.Files[0]
	if f.Status != StatusUnreadable || rep.ExitCode(false) != ExitFatal {
		t.Fatalf("%s", f.Status)
	}
	if strings.Contains(f.Assertions[0].Observation, os.TempDir()) {
		t.Fatalf("observation leaks the path: %s", f.Assertions[0].Observation)
	}
}

func TestValidateSkipsHashesPairsAndCounts(t *testing.T) {
	dir := t.TempDir()
	r1 := write(t, dir, "s_1.fastq", fastqText("SRR1", 10, "ACGT"))
	r2 := write(t, dir, "s_2.fastq", fastqText("SRR1", 9, "ACGT"))
	reads := int64(1)
	rep := run(t, Options{StructureOnly: true, Expected: Expected{Reads: &reads}}, r1, r2)
	for _, f := range rep.Files {
		if f.Status != StatusValid || f.MD5 != "" || len(failed(f)) != 0 {
			t.Fatalf("%s %v", f.Status, failed(f))
		}
	}
}

func TestQuickIsNeverVerified(t *testing.T) {
	dir := t.TempDir()
	good := write(t, dir, "a.fastq", fastqText("SRR1", 10, "ACGT"))
	cut := write(t, dir, "b.fastq", fastqText("SRR1", 10, "ACGT")[:50])
	rep := run(t, Options{Quick: true}, good, cut)
	if rep.Files[0].Status != StatusQuick {
		t.Fatalf("%s", rep.Files[0].Status)
	}
	if rep.Files[1].Status != StatusInvalid {
		t.Fatalf("incomplete last line must be caught: %s %v", rep.Files[1].Status, failed(rep.Files[1]))
	}
}

func withoutEOFBlock(data []byte) []byte {
	return data[:len(data)-len(format.BGZFEOFBlock())]
}

func TestQuickBGZFTellsAMissingEOFBlockFromACut(t *testing.T) {
	dir := t.TempDir()
	withEOF := bgzfOf(t, fastqText("SRR1", 50, "ACGTACGT"))
	whole := withoutEOFBlock(withEOF)
	header := []byte{0x1f, 0x8b, 8, 4, 0, 0, 0, 0, 0, 0xff, 6, 0, 'B', 'C', 2, 0, 0x1b, 0}
	rep := run(t, Options{Quick: true},
		write(t, dir, "a.fastq.bgz", withEOF),
		write(t, dir, "b.fastq.bgz", whole),
		write(t, dir, "c.fastq.bgz", whole[:len(whole)-5]),
		write(t, dir, "d.bgz", append(append([]byte{}, header...), bytes.Repeat([]byte{7}, 200)...)))
	a, b, c, d := rep.Files[0], rep.Files[1], rep.Files[2], rep.Files[3]
	if len(failed(a)) != 0 {
		t.Fatalf("EOF block present: %v", failed(a))
	}
	if got := failed(b); !has(got, diagnoses.BGZFEOFMissing) || has(got, diagnoses.StructureInvalid) || b.Status != StatusQuick {
		t.Fatalf("a whole last block without the EOF block must be the advisory: %s %v", b.Status, got)
	}
	for _, f := range []*FileReport{c, d} {
		if !has(failed(f), diagnoses.StructureInvalid) {
			t.Fatalf("%s: a file that ends inside a block must stay invalid: %v", f.Name, failed(f))
		}
	}
}

func TestAFileThatItsSourceNamedGzIsJudgedByItsContent(t *testing.T) {
	data := []byte(">MR11\r\nCATGCTTA\r\n\r\n")
	name := write(t, t.TempDir(), "CRR075613.fasta.gz", data)
	size := int64(len(data))
	read := run(t, Options{}, name).Files[0]
	const bsdSum = "45683 1"
	notGzip := "no gzip magic bytes (1f 8b) at the start"
	settled := notGzip + "; the whole file matches its checksum"
	for label, c := range map[string]struct {
		expected Expected
		status   string
		failed   string
		observed string
	}{
		"nothing to compare": {Expected{}, StatusInvalid, diagnoses.MagicMismatch, notGzip},
		"its size alone":     {Expected{Size: &size}, StatusInvalid, diagnoses.MagicMismatch, notGzip},
		"another MD5":        {Expected{MD5: strings.Repeat("0", 32)}, StatusInvalid, diagnoses.MagicMismatch, notGzip},
		"its MD5":            {Expected{MD5: read.MD5}, StatusVerified, diagnoses.ExtensionMismatch, settled},
		"its SHA-256":        {Expected{SHA256: strings.ToUpper(read.SHA256)}, StatusVerified, diagnoses.ExtensionMismatch, settled},
		"its BSD sum":        {Expected{BSDSum: bsdSum}, StatusVerified, diagnoses.ExtensionMismatch, settled},
		"another BSD sum":    {Expected{BSDSum: "00001 1"}, StatusInvalid, diagnoses.MagicMismatch, notGzip},
	} {
		f := run(t, Options{Expected: c.expected}, name).Files[0]
		if f.Status != c.status || !slices.Equal(failed(f), []string{c.failed}) {
			t.Errorf("%s: %s, failed %v", label, f.Status, failed(f))
		}
		for _, a := range f.Assertions {
			if a.ID == diagnoses.MagicMismatch && a.Observed != c.observed {
				t.Errorf("%s: %+v", label, a)
			}
		}
	}
}

func TestAChecksumOrSizeOfTheWholeFileSettlesAMissingEOFBlock(t *testing.T) {
	dir := t.TempDir()
	data := withoutEOFBlock(bgzfOf(t, fastqText("SRR1", 50, "ACGTACGT")))
	name := write(t, dir, "s.fastq.bgz", data)
	sum := md5.Sum(data)
	size := int64(len(data))
	cases := []struct {
		label    string
		expected Expected
		passed   bool
		observed string
	}{
		{"nothing to compare", Expected{}, false, "absent"},
		{"md5", Expected{MD5: hex.EncodeToString(sum[:])}, true, "absent; the whole file matches its checksum"},
		{"size", Expected{Size: &size}, true, "absent; the file has the declared size"},
	}
	for _, tc := range cases {
		f := run(t, Options{Expected: tc.expected}, name).Files[0]
		var eof *model.Assertion
		for i := range f.Assertions {
			if f.Assertions[i].ID == diagnoses.BGZFEOFMissing {
				eof = &f.Assertions[i]
			}
		}
		if eof == nil || eof.Passed != tc.passed || eof.Observed != tc.observed {
			t.Fatalf("%s: %+v", tc.label, eof)
		}
		if f.Status != StatusVerified {
			t.Fatalf("%s: an advisory must not fail the file: %s %v", tc.label, f.Status, failed(f))
		}
	}
	wrong := strings.Repeat("0", 32)
	f := run(t, Options{Expected: Expected{MD5: wrong}}, name).Files[0]
	if !has(failed(f), diagnoses.ChecksumMismatch) || has(failed(f), diagnoses.BGZFEOFMissing) {
		t.Fatalf("a checksum that does not match is the failure, and the structure checks are skipped: %v", failed(f))
	}
}

func TestEveryAssertionHasACatalogueEntry(t *testing.T) {
	for _, id := range AssertionIDs() {
		e, ok := diagnoses.Lookup(id)
		if !ok {
			t.Errorf("%s has no catalogue entry", id)
			continue
		}
		if e.Mode == "" || e.Observation == "" || e.Cause == "" || e.Action == "" || e.Severity == "" {
			t.Errorf("%s: incomplete entry %+v", id, e)
		}
	}
	for _, id := range diagnoses.IDs() {
		found := false
		for _, a := range AssertionIDs() {
			found = found || a == id
		}
		if !found {
			t.Errorf("catalogue entry %s is never produced", id)
		}
	}
}

func TestReportEncodesTheFailedAssertionWithItsDiagnosis(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "s.fastq", fastqText("SRR1", 5, "ACGT")[:40])
	rep := run(t, Options{}, n)
	encoded, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Files []struct {
			Path       string            `json:"path"`
			Assertions []model.Assertion `json:"assertions"`
		} `json:"files"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if rep.ExitCode(false) != ExitIncomplete || decoded.Files[0].Path != n.String() {
		t.Fatalf("%+v", decoded)
	}
	var diagnosed bool
	for _, a := range decoded.Files[0].Assertions {
		if a.ID == "structure_invalid" && !a.Passed && a.Cause != "" && a.Action != "" {
			diagnosed = true
		}
	}
	if !diagnosed {
		t.Fatalf("the failed assertion carries no cause or action: %+v", decoded.Files[0].Assertions)
	}
}

func TestFactsDoNotDependOnNamePathOrMtime(t *testing.T) {
	data := gzipped(t, fastqText("SRR1", 300, "ACGTACGT"))
	a := write(t, t.TempDir(), "first_name.fastq.gz", data)
	b := write(t, t.TempDir(), "completely-different.dat", data)
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(b.String(), old, old); err != nil {
		t.Fatal(err)
	}
	rep := run(t, Options{}, a, b)
	first, second := rep.Files[0].Result, rep.Files[1].Result
	ja, _ := json.Marshal(first.Facts)
	jb, _ := json.Marshal(second.Facts)
	if !bytes.Equal(ja, jb) || first.Root != second.Root {
		t.Fatal("facts changed with the name, the path or the mtime")
	}
}

func TestTrailingBlankLinesAreAdvisoryAndDoNotFailTheFile(t *testing.T) {
	dir := t.TempDir()
	n := write(t, dir, "s.fastq", append(fastqText("SRR1", 5, "ACGT"), '\n', '\n'))
	rep := run(t, Options{}, n)
	f := rep.Files[0]
	if got := failed(f); len(got) != 1 || got[0] != diagnoses.TrailingBlankLines {
		t.Fatalf("%v", got)
	}
	if f.Status != StatusVerified || rep.ExitCode(false) != ExitOK {
		t.Fatalf("%s exit %d", f.Status, rep.ExitCode(false))
	}
}
