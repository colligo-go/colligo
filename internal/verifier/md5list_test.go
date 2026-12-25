package verifier

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func listOf(published map[string][]byte) string {
	var text string
	for _, name := range slices.Sorted(maps.Keys(published)) {
		text += md5Of(published[name]) + "  " + name + "\n"
	}
	return text
}

func listCheck(t *testing.T, dir string, published, here map[string][]byte, given ...string) Report {
	t.Helper()
	for name, data := range here {
		write(t, dir, name, data)
	}
	list := write(t, dir, "md5sum.txt", []byte(listOf(published)))
	in := request.Inputs{MD5List: &list}
	for _, name := range given {
		in.Paths = append(in.Paths, list.Dir().Join(secret.NewName(name)))
	}
	report, err := Check(context.Background(), requestOf(t, in), neverFetch(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !report.FromMD5List {
		t.Fatal("the report does not say that it comes from a list")
	}
	return report
}

func compared(rep *FileReport) []model.Assertion {
	return slices.DeleteFunc(slices.Clone(rep.Assertions), func(a model.Assertion) bool { return a.ID != diagnoses.ChecksumMismatch })
}

func TestAFileIsHeldToTheMD5ThatTheListGives(t *testing.T) {
	data := gzipped(t, fastqText("SRR1", 20, "ACGTACGT"))
	other := gzipped(t, fastqText("SRR1", 20, "ACGTACGA"))
	for name, c := range map[string]struct {
		here   []byte
		code   int
		status string
		failed string
	}{
		"the file it names":      {data, ExitOK, StatusVerified, ""},
		"another good file":      {other, ExitFatal, StatusInvalid, diagnoses.ChecksumMismatch},
		"a download that is cut": {data[:len(data)/2], ExitFatal, StatusInvalid, diagnoses.ChecksumMismatch},
		"a web page":             {[]byte("<!DOCTYPE html><html></html>"), ExitFatal, StatusInvalid, diagnoses.HTMLBody},
		"no file":                {nil, ExitFatal, StatusUnreadable, diagnoses.ReadFailed},
	} {
		here := map[string][]byte{}
		if c.here != nil {
			here["a.fastq.gz"] = c.here
		}
		rep := listCheck(t, t.TempDir(), map[string][]byte{"a.fastq.gz": data}, here)
		f := rep.Files[0]
		if rep.ExitCode(true) != c.code || f.Status != c.status || rep.ListedElsewhere != 0 {
			t.Errorf("%s: exit %d, %s, %d elsewhere", name, rep.ExitCode(true), f.Status, rep.ListedElsewhere)
		}
		if got := failed(f); c.failed == "" && len(got) != 0 || c.failed != "" && !slices.Equal(got, []string{c.failed}) {
			t.Errorf("%s: failed %v, want %q", name, got, c.failed)
		}
	}
}

func TestTheLineOfAFileThatIsNotThereIsNamed(t *testing.T) {
	data := fastqText("SRR1", 5, "ACGT")
	rep := listCheck(t, t.TempDir(), map[string][]byte{"a.fastq": data, "b.fastq": data}, map[string][]byte{"a.fastq": data})
	if rep.Files[0].Status != StatusVerified {
		t.Errorf("the file that is there was not checked: %+v", rep.Files[0])
	}
	if got := failures(rep, diagnoses.ReadFailed); len(got) != 1 || !strings.Contains(got[0].Observation, "listed in list line 2") {
		t.Errorf("%+v", got)
	}
}

func TestOnlyTheFilesGivenAreComparedAndWhatTheListLeavesOutIsSaid(t *testing.T) {
	one, two := fastqText("SRR1", 20, "ACGTACGT"), fastqText("SRR9", 20, "TTTTACGT")
	published := map[string][]byte{"a.fastq": one, "a.sra": two, "b.fastq": two, "c.sra": one}
	rep := listCheck(t, t.TempDir(), published, map[string][]byte{"a.fastq": one, "extra.fastq": two, "cut.fastq": two[:35]}, "a.fastq", "extra.fastq", "cut.fastq", "gone.fastq")
	if rep.ListedElsewhere != 3 {
		t.Errorf("%d files of the list were not given, want 3", rep.ListedElsewhere)
	}
	if got := compared(rep.Files[0]); len(got) != 1 || !got[0].Passed || got[0].Declared != md5Of(one) {
		t.Errorf("the file of the list: %+v", got)
	}
	for i, status := range map[int]string{1: StatusVerified, 2: StatusInvalid} {
		f := rep.Files[i]
		if got := compared(f); f.Status != status || len(got) != 1 || !got[0].Skipped || got[0].SkippedBy != NotListed {
			t.Errorf("%s, that the list does not name: %s, %+v", f.Name, f.Status, got)
		}
	}
	if f := rep.Files[3]; f.Status != StatusUnreadable || !slices.Equal(failed(f), []string{diagnoses.ReadFailed}) || len(compared(f)) != 0 {
		t.Errorf("a file that is not there: %s, %+v", f.Status, f.Assertions)
	}
}

func TestTheMatesOfAListAreStillComparedWithEachOther(t *testing.T) {
	here := map[string][]byte{"a_1.fastq": fastqText("SRR1", 20, "ACGTACGT"), "a_2.fastq": asSecondMate(fastqText("SRR1", 21, "TTTTACGT"))}
	rep := listCheck(t, t.TempDir(), here, here)
	if len(failures(rep, diagnoses.PairCount)) == 0 || rep.ExitCode(false) != ExitIncomplete {
		t.Fatalf("exit %d: %+v", rep.ExitCode(false), rep.Files[0].Assertions)
	}
}

func TestAnMD5HoldsAFileThatColligoDoesNotRead(t *testing.T) {
	page := []byte("<!DOCTYPE html><html><body>FastQC report</body></html>")
	for name, c := range map[string]struct {
		data   []byte
		failed string
	}{
		"x.bam":             {bamBytes(t), ""},
		"x.sra":             {[]byte("NCBI.sra and the rest"), ""},
		"report.pdf":        {[]byte("%PDF-1.7 and the rest"), ""},
		"a_fastqc.html":     {page, ""},
		"a_fastqc.zip":      {[]byte("PK\x03\x04 and the rest"), ""},
		"login.fastq.gz":    {page, diagnoses.HTMLBody},
		"login":             {page, diagnoses.HTMLBody},
		"reads.fastq":       {bamBytes(t), diagnoses.InputAlignment},
		"nothing.h5ad":      {nil, diagnoses.FormatUnknown},
		"a table.csv":       {[]byte("sample,group\nS1,control\n"), ""},
		"noeof.fastq.bgz":   {withoutEOFBlock(bgzfOf(t, fastqText("SRR1", 5, "ACGT"))), ""},
		"open.fa":           {[]byte(">chr1\nACGT"), ""},
		"a_1.fastq.gz.html": {page, ""},
		"contigs.fasta.gz":  {[]byte(">MR11\r\nCATGCTTA\r\n\r\n"), ""},
		"matrix.mtx.gz":     {[]byte("%%MatrixMarket matrix\n"), ""},
		"cut.fastq.gz":      {fastqText("SRR1", 5, "ACGT")[:35], diagnoses.StructureInvalid},
		"zeros.fastq.gz":    {make([]byte, 64), diagnoses.FormatUnknown},
	} {
		here := map[string][]byte{name: c.data}
		rep := listCheck(t, t.TempDir(), here, here)
		if got := failed(rep.Files[0]); c.failed == "" && rep.ExitCode(false) != ExitOK || c.failed != "" && !slices.Contains(got, c.failed) {
			t.Errorf("%s: exit %d, failed %v, want %q", name, rep.ExitCode(false), got, c.failed)
		}
	}
	plain := map[string][]byte{"matrix.mtx.gz": []byte("%%MatrixMarket matrix\n")}
	if notes := failures(listCheck(t, t.TempDir(), plain, plain), diagnoses.ExtensionMismatch); len(notes) != 1 || notes[0].Observed != "not compressed" {
		t.Errorf("a plain file named .gz: %+v", notes)
	}
	if f := run(t, Options{}, write(t, t.TempDir(), "report.html", page)).Files[0]; !slices.Equal(failed(f), []string{diagnoses.HTMLBody}) {
		t.Errorf("without a list or a lock, a web page is not data: %v", failed(f))
	}
}

func TestAListOfAnotherFolderIsNotTheOneOfTheseFiles(t *testing.T) {
	data := fastqText("SRR1", 5, "ACGT")
	list := write(t, t.TempDir(), "md5sum.txt", []byte(listOf(map[string][]byte{"a.fastq": data})))
	name := write(t, t.TempDir(), "a.fastq", bytes.ToLower(data))
	if _, err := request.Resolve(context.Background(), request.Inputs{MD5List: &list, Paths: []secret.Name{name}}); err == nil {
		t.Fatal("the file has the name of one of the list and is in another folder")
	}
}
