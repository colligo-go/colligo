package adopt

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/csvtable"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func reasons(t *testing.T, err error) []string {
	t.Helper()
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Severity() != model.Blocking {
		t.Fatalf("got %v", err)
	}
	out := make([]string, len(refused.Problems))
	for i, p := range refused.Problems {
		out[i] = p.String()
	}
	return out
}

func TestEveryProblemOfARequestIsNamedAndNothingIsRecorded(t *testing.T) {
	s := newStudy(t)
	outside := filepath.Join(t.TempDir(), "x.fastq.gz")
	if err := os.WriteFile(outside, []byte("@r"), 0o644); err != nil {
		t.Fatal(err)
	}
	good := s.write("good.fastq.gz", reads(t, "SRR0000001", 'A'))
	page := s.write("page", []byte("<!DOCTYPE html><html><body>404</body></html>"))
	s.records()
	files := []File{
		{Line: 2, Name: good, Sample: "S1"},
		{Line: 3, Name: secret.NewName(outside), Sample: "S1"},
		{Line: 4, Name: s.name("absent.fastq.gz"), Sample: "S1"},
		{Line: 5, Name: s.name("."), Sample: "S1"},
		{Line: 6, Name: s.write("empty.fastq.gz", nil), Sample: "S1"},
		{Line: 7, Name: s.write("half.fastq.gz.part", []byte("x")), Sample: "S1"},
		{Line: 8, Name: s.db, Sample: "S1", Format: "db"},
		{Line: 9, Name: s.name("study.db-mutex"), Sample: "S1", Format: "db"},
		{Line: 10, Name: s.write("notes", []byte("dear diary\n")), Sample: "S1"},
		{Line: 11, Name: page, Sample: "S1"},
		{Line: 12, Name: good, Sample: "S2"},
		{Line: 13, Name: s.write("b.fastq.gz", []byte("x")), Sample: "S 1"},
		{Line: 14, Name: s.write("c.fastq.gz", []byte("x")), Sample: "S1", MD5: "abc"},
		{Line: 15, Name: s.write("reads/.colligo-mutex", []byte("x")), Sample: "S1", Format: "txt"},
		{Line: 16, Name: s.write("reads/c.fastq.gz.colligo.json", []byte("{}")), Sample: "S1", Format: "json"},
		{Line: 17, Name: s.write(".colligo-canary", []byte("x")), Sample: "S1", Format: "txt"},
	}
	_, err := s.try(context.Background(), files...)
	got := reasons(t, err)
	want := []string{
		"line 3: " + outside + ": it is outside the folder of the study, " + s.root,
		"line 4: " + s.name("absent.fastq.gz").String() + ": no file is there",
		"line 5: " + s.root + ": it is a folder",
		"line 6: " + s.name("empty.fastq.gz").String() + ": it is empty",
		"line 7: " + s.name("half.fastq.gz.part").String() + ": its name ends in .part",
		"line 8: " + s.db.String() + ": colligo writes it itself",
		"line 9: " + s.name("study.db-mutex").String() + ": colligo writes it itself",
		"line 10: " + s.name("notes").String() + ": nothing says what it holds; give its format",
		"line 11: " + page.String() + ": it is a web page",
		"line 12: " + good.String() + ": it is on line 2 too",
		"line 13: " + s.name("b.fastq.gz").String() + ": its sample must be a name without spaces",
		"line 14: " + s.name("c.fastq.gz").String() + ": its MD5 must have 32 hex digits",
		"line 15: " + s.name("reads/.colligo-mutex").String() + ": colligo writes it itself",
		"line 16: " + s.name("reads/c.fastq.gz.colligo.json").String() + ": colligo writes it itself",
		"line 17: " + s.name(".colligo-canary").String() + ": colligo writes it itself",
	}
	if len(got) != len(want) {
		t.Fatalf("%d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("got  %s\nwant %s", got[i], want[i])
		}
	}
	if held := s.records(); len(held) != 0 {
		t.Fatalf("recorded %v", held)
	}
	if err := Check(s.db, Request{Experiment: "EGAD1", Files: files[:1]}); err != nil {
		t.Fatalf("the file without a problem: %v", err)
	}
	if got := reasons(t, Check(s.db, Request{Experiment: "EGAD1", Files: []File{{Name: good, Sample: "S1"}, {Name: good, Sample: "S1"}}})); !strings.HasSuffix(got[0], ": it is given twice") {
		t.Fatalf("got %q", got)
	}
}

func TestAnExperimentWithoutAUsableNameIsRefused(t *testing.T) {
	s := newStudy(t)
	for _, id := range []string{"", " ", " EGAD1", "EGAD1\n", "EG\x1bAD1"} {
		if got := reasons(t, Check(s.db, Request{Experiment: id})); !strings.Contains(got[0], "the name of an experiment cannot be empty") {
			t.Errorf("%q: %q", id, got)
		}
	}
}

func TestALongListOfProblemsSaysHowManyMoreThereAre(t *testing.T) {
	var e RefusedError
	for i := range 23 {
		e.Problems = append(e.Problems, Problem{Line: i + 2, Name: secret.NewName("x"), Reason: "no file is there"})
	}
	lines := strings.Split(e.Error(), "\n")
	if len(lines) != 21 || lines[20] != "and 3 more" {
		t.Fatalf("%d lines, the last %q", len(lines), lines[len(lines)-1])
	}
}

func TestWhatTheStudyAlreadyHoldsIsNotTakenAgainAsAnotherThing(t *testing.T) {
	s := newStudy(t)
	ctx := context.Background()
	data := reads(t, "SRR0000001", 'A')
	mine := s.write("mine.fastq.gz", data)
	s.adopt(File{Name: mine, Sample: "S1", MD5: md5Of(data)})
	fetched := s.write("ena/x.fastq.gz", data)
	s.during("fetch", func(_ *store.Store, run *store.Run) {
		if err := run.SaveSource(ctx, store.Source{ID: "ena", Classification: "public"}); err != nil {
			t.Fatal(err)
		}
		if err := run.SaveExperiment(ctx, store.Experiment{ID: "PRJEB1", Source: "ena", Type: "unknown"}); err != nil {
			t.Fatal(err)
		}
		sample := store.Sample{Experiment: "PRJEB1", Accession: "SRR0000001", Role: "run"}
		if err := run.SaveSample(ctx, sample); err != nil {
			t.Fatal(err)
		}
		url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/x.fastq.gz")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.SaveFile(ctx, store.File{Sample: sample.ID(), URL: url, Name: fetched}); err != nil {
			t.Fatal(err)
		}
	})
	_, err := s.try(ctx,
		File{Name: mine, Sample: "S2"},
		File{Name: fetched, Sample: "S1"})
	got := reasons(t, err)
	if len(got) != 2 || !strings.HasSuffix(got[0], ": the study already holds it as the sample S1 of EGAD1") || !strings.Contains(got[1], "colligo fetch downloaded it into this study") {
		t.Fatalf("got %q", got)
	}
	_, err = s.try(ctx, File{Name: mine, Sample: "S1", MD5: strings.Repeat("0", 32)})
	if got := reasons(t, err); len(got) != 1 || !strings.Contains(got[0], "verified it against the MD5 "+md5Of(data)) {
		t.Fatalf("got %q", got)
	}
	s.during("adopt", func(st *store.Store, run *store.Run) {
		_, err := Adopt(ctx, st, run, Request{Source: "ega", Classification: "public", Experiment: "PRJEB1", Files: []File{{Name: mine, Sample: "S1"}}}, Options{DB: s.db})
		if got := reasons(t, err); got[0] != "the study holds PRJEB1 from the source ena, not from ega" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestTheMD5OfEachFileComesFromTheListOfItsDownload(t *testing.T) {
	s := newStudy(t)
	first, second := reads(t, "CRR1", 'A'), reads(t, "CRR1", 'C')
	one, two, extra := s.write("CRR1/CRR1_f1.fq.gz", first), s.write("CRR1/CRR1_r2.fq.gz", second), s.write("extra.fq.gz", first)
	list := s.write("md5sum.txt", []byte(md5Of(first)+"\t/CRA1/CRR1/CRR1_f1.fq.gz\n"+md5Of(second)+"\t/CRA1/CRR1/CRR1_r2.fq.gz\n"+md5Of(nil)+"\t/CRA1/CRR1/CRR1.sra\n"))

	files := []File{{Name: one, Sample: "S1"}, {Name: two, Sample: "S1", MD5: strings.ToUpper(md5Of(second))}}
	if err := TakeMD5(files, list); err != nil || files[0].MD5 != md5Of(first) || files[1].MD5 != md5Of(second) {
		t.Fatalf("%v: %+v", err, files)
	}
	for _, f := range s.adopt(files...).Files {
		if f.Outcome != Done {
			t.Errorf("%s: %s", f.Name, f.Outcome)
		}
	}

	got := reasons(t, TakeMD5([]File{{Line: 2, Name: extra}, {Line: 3, Name: one, MD5: md5Of(second)}, {Line: 4, Name: two}}, list))
	want := []string{"line 2: " + extra.String() + ": the list of MD5 does not name it", "line 3: " + one.String() + ": the list of MD5 has another MD5 for it"}
	if len(got) != 2 || !strings.HasPrefix(got[0], want[0]) || got[1] != want[1] {
		t.Errorf("got %q, want %q", got, want)
	}
	if err := TakeMD5(files, s.write("broken.txt", []byte("one two\n"))); err == nil || !strings.Contains(err.Error(), "broken.txt: line 1: it is not an MD5") {
		t.Errorf("a list that is not understood: %v", err)
	}
	if err := TakeMD5(files, s.name("gone.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a list that is not there: %v", err)
	}
}

func TestTheListOfFilesToAdopt(t *testing.T) {
	dir := t.TempDir()
	list := secret.NewName(filepath.Join(dir, "sub", "list.csv"))
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	read := func(text string) ([]File, error) {
		if err := os.WriteFile(list.String(), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return ReadList(list)
	}
	files, err := read("\ufeffmd5,sample,path,format\r\n,S1,a_1.fastq.gz,\r\n00112233445566778899AABBCCDDEEFF, S2 ,../b.sra,sra\r\n\r\n,S3,/data/c.bam,bam\r\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []File{
		{Line: 2, Name: secret.NewName(filepath.Join(dir, "sub", "a_1.fastq.gz")), Sample: "S1"},
		{Line: 3, Name: secret.NewName(filepath.Join(dir, "b.sra")), Sample: "S2", Format: "sra", MD5: "00112233445566778899AABBCCDDEEFF"},
		{Line: 5, Name: secret.NewName("/data/c.bam"), Sample: "S3", Format: "bam"},
	}
	if fmt.Sprintf("%+v", files) != fmt.Sprintf("%+v", want) {
		t.Fatalf("got  %+v\nwant %+v", files, want)
	}
	if files, err := read("sample,path\nS1,x\n"); err != nil || len(files) != 1 {
		t.Fatalf("%+v (%v)", files, err)
	}
	for text, reason := range map[string]string{
		"":                                 "the file is empty",
		"path,sample\n":                    "line 1: it has a header and no file",
		"path;sample\nx;S1\n":              `line 1: the column "path;sample" is not one of path, sample, format and md5`,
		"path,sample,checksum\nx,S1,a\n":   `line 1: the column "checksum" is not one of path, sample, format and md5`,
		"path,md5\nx,\n":                   `line 1: it needs the column "sample"`,
		"sample,md5\nS1,\n":                `line 1: it needs the column "path"`,
		"path,sample\nx,S1\n,S2\n":         "line 3: path is empty",
		"path,sample\nx,S1\ny\n":           "line 3: malformed CSV",
		"path,sample,path\nx,S1,y\n":       `line 1: the column "path" appears twice`,
		"PK\x03\x04 a workbook of a sheet": "this is a spreadsheet",
	} {
		_, err := read(text)
		var bad *csvtable.Error
		if !errors.As(err, &bad) || !strings.HasPrefix(err.Error(), "list "+list.String()+": "+reason) {
			t.Errorf("%q: got %v, want %s", text, err, reason)
		}
	}
	if _, err := ReadList(secret.NewName(filepath.Join(dir, "absent.csv"))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
}
