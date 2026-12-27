package adopt

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"

	_ "modernc.org/sqlite"
)

type study struct {
	t    *testing.T
	root string
	db   secret.Name
}

func newStudy(t *testing.T) *study {
	t.Helper()
	root := t.TempDir()
	return &study{t: t, root: root, db: secret.NewName(filepath.Join(root, "study.db"))}
}

func (s *study) name(rel string) secret.Name {
	return secret.NewName(filepath.Join(s.root, filepath.FromSlash(rel)))
}

func (s *study) write(rel string, data []byte) secret.Name {
	s.t.Helper()
	path := s.name(rel).String()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		s.t.Fatal(err)
	}
	return s.name(rel)
}

func (s *study) damage(rel string, offset int64) {
	s.t.Helper()
	path := s.name(rel).String()
	info, err := os.Stat(path)
	if err != nil {
		s.t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	one := make([]byte, 1)
	if _, err := f.ReadAt(one, offset); err != nil {
		s.t.Fatal(err)
	}
	one[0] ^= 0x01
	if _, err := f.WriteAt(one, offset); err != nil {
		s.t.Fatal(err)
	}
	if err := errors.Join(f.Close(), os.Chtimes(path, info.ModTime(), info.ModTime())); err != nil {
		s.t.Fatal(err)
	}
}

func (s *study) edit(statement string) {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+s.db.String())
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		s.t.Fatal(err)
	}
}

func (s *study) text(query string) string {
	s.t.Helper()
	db, err := sql.Open("sqlite", "file:"+s.db.String())
	if err != nil {
		s.t.Fatal(err)
	}
	defer db.Close()
	var out string
	if err := db.QueryRow(query).Scan(&out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func (s *study) during(step string, work func(*store.Store, *store.Run)) {
	s.t.Helper()
	st, err := store.Open(context.Background(), s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: step, ArgvShape: step})
	if err != nil {
		s.t.Fatal(err)
	}
	work(st, run)
	if err := run.End(0); err != nil {
		s.t.Fatal(err)
	}
}

func (s *study) try(ctx context.Context, files ...File) (Result, error) {
	s.t.Helper()
	var res Result
	var err error
	s.during("adopt", func(st *store.Store, run *store.Run) {
		res, err = Adopt(ctx, st, run, Request{Source: "ega", Classification: "public", Experiment: "EGAD1", Type: "unknown", Files: files}, Options{DB: s.db, Workers: 2})
	})
	return res, err
}

func (s *study) adopt(files ...File) Result {
	s.t.Helper()
	res, err := s.try(context.Background(), files...)
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func (s *study) verify(mode custody.Mode) custody.Result {
	s.t.Helper()
	var res custody.Result
	s.during("verify", func(st *store.Store, run *store.Run) {
		var err error
		if res, err = custody.Verify(context.Background(), st, run, custody.Options{Mode: mode}); err != nil {
			s.t.Fatal(err)
		}
	})
	return res
}

func (s *study) records() map[string]store.FileRecord {
	s.t.Helper()
	out := map[string]store.FileRecord{}
	s.during("status", func(st *store.Store, _ *store.Run) {
		files, err := st.Files(context.Background())
		if err != nil {
			s.t.Fatal(err)
		}
		for _, f := range files {
			out[f.Path.String()] = f
		}
	})
	return out
}

func (s *study) open() []store.OpenDiscrepancy {
	s.t.Helper()
	var open []store.OpenDiscrepancy
	s.during("status", func(st *store.Store, _ *store.Run) {
		var err error
		if open, err = st.OpenDiscrepancies(context.Background()); err != nil {
			s.t.Fatal(err)
		}
	})
	return open
}

func md5Of(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func reads(t *testing.T, accession string, base byte) []byte {
	t.Helper()
	return enafake.Gzip(t, enafake.FASTQ(accession, 20, 50, base))
}

func TestAnAdoptedFileThatIsDamagedLaterIsNamedByItsGroup(t *testing.T) {
	s := newStudy(t)
	archive := append([]byte("NCBI.sra"), bytes.Repeat([]byte("colligo "), 2*facts.GroupSize/8+1)...)
	raw := s.write("sra/SRR0000009.sra", archive)
	res := s.adopt(File{Name: raw, Sample: "SRR0000009"})
	if f := res.Files[0]; f.Outcome != Adopted || f.Format != "sra" || !f.Unchecked || f.BytesRead != int64(len(archive)) || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("adopted %+v", f)
	}
	if v := s.verify(custody.Deep); v.Files[0].Outcome != custody.Verified {
		t.Fatalf("the file as it was adopted: %+v", v.Files[0])
	}
	s.damage("sra/SRR0000009.sra", facts.GroupSize+77)
	v := s.verify(custody.Deep)
	if f := v.Files[0]; f.Outcome != custody.Stale || f.Severity != model.Fatal || !slices.Equal(f.Diverging, []int{1}) || !strings.Contains(f.Reason, "group 1 of 3 no longer matches the chaining value verified when the file was adopted") {
		t.Fatalf("after one byte of group 1 changed: %+v", f)
	}
}

func TestAnAdoptedFileIsReadWhereItIsAndNotTouched(t *testing.T) {
	s := newStudy(t)
	data := reads(t, "SRR0000001", 'A')
	raw := s.write("from-a-disk/x.fastq.gz", data)
	before, err := os.Stat(raw.String())
	if err != nil {
		t.Fatal(err)
	}
	s.adopt(File{Name: raw, Sample: "S1", MD5: strings.ToUpper(md5Of(data))})
	after, err := os.Stat(raw.String())
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Fatalf("before %v, after %v (%v)", before, after, err)
	}
	if got, err := os.ReadFile(raw.String()); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("its content changed (%v)", err)
	}
	entries, err := os.ReadDir(filepath.Dir(raw.String()))
	if err != nil || len(entries) != 1 {
		t.Fatalf("beside it: %v (%v)", entries, err)
	}
	f := s.records()["from-a-disk/x.fastq.gz"]
	if f.Status != model.StatusDone || f.Origin != store.OriginAdopted || f.Source != "ega" || f.Experiment != "EGAD1" || f.Sample != "S1" || f.Expected.MD5 != md5Of(data) || f.Baseline == nil {
		t.Fatalf("recorded %+v", f)
	}
}

func TestALinkInsideTheStudyIsAFileOfItsOwn(t *testing.T) {
	s := newStudy(t)
	outside := filepath.Join(t.TempDir(), "archive.fastq.gz")
	if err := os.WriteFile(outside, reads(t, "SRR0000001", 'A'), 0o644); err != nil {
		t.Fatal(err)
	}
	link := s.name("linked.fastq.gz")
	if err := os.Symlink(outside, link.String()); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if res := s.adopt(File{Name: link, Sample: "S1"}); res.Files[0].Outcome != Adopted || res.Files[0].Path.String() != "linked.fastq.gz" {
		t.Fatalf("%+v", res.Files[0])
	}
	if err := os.WriteFile(outside, reads(t, "SRR0000001", 'C'), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := s.verify(custody.Gated); res.Files[0].Outcome != custody.Stale {
		t.Fatalf("the file behind the link changed: %+v", res.Files[0])
	}
}

func TestWhatAnAdoptionEndsIn(t *testing.T) {
	whole := reads(t, "SRR0000001", 'A')
	cut := whole[:len(whole)/2]
	plain := []byte(">MR11\r\nCATGCTTA\r\n\r\n")
	for name, c := range map[string]struct {
		file     string
		data     []byte
		md5      string
		format   string
		outcome  Outcome
		status   model.Status
		exit     int
		recorded string
		checked  bool
	}{
		"with its MD5":                      {"x.fastq.gz", whole, md5Of(whole), "", Done, model.StatusDone, verifier.ExitOK, "fastq", true},
		"without one":                       {"x.fastq.gz", whole, "", "", Adopted, model.StatusAdopted, verifier.ExitOK, "fastq", true},
		"with another MD5":                  {"x.fastq.gz", whole, md5Of(cut), "", Failed, model.StatusFailed, verifier.ExitFatal, "fastq", true},
		"cut":                               {"x.fastq.gz", cut, "", "", Invalid, model.StatusInvalid, verifier.ExitIncomplete, "fastq", true},
		"cut before its MD5 was taken":      {"x.fastq.gz", cut, md5Of(cut), "", Invalid, model.StatusInvalid, verifier.ExitIncomplete, "fastq", true},
		"a format told by its content":      {"reads", whole, "", "", Adopted, model.StatusAdopted, verifier.ExitOK, "fastq", true},
		"a format no extractor reads":       {"calls.vcf", []byte("##fileformat=VCFv4.3\n"), "", ".VCF", Adopted, model.StatusAdopted, verifier.ExitOK, "vcf", false},
		"a web page said to be one":         {"a_fastqc.html", []byte("<!DOCTYPE html><html></html>"), "", "html", Adopted, model.StatusAdopted, verifier.ExitOK, "html", false},
		"a format written with its gz":      {"calls", whole, "", "FQ.gz", Adopted, model.StatusAdopted, verifier.ExitOK, "fastq", true},
		"declared as what it is not":        {"x.dat", whole, "", "sra", Invalid, model.StatusInvalid, verifier.ExitIncomplete, "sra", false},
		"declared as what colligo can read": {"x.dat", []byte("not a sequence\n"), "", "fasta", Invalid, model.StatusInvalid, verifier.ExitIncomplete, "fasta", true},
		"plain under a gz name":             {"x.fasta.gz", plain, "", "", Invalid, model.StatusInvalid, verifier.ExitFatal, "fasta", true},
		"plain, and its source named it gz": {"x.fasta.gz", plain, md5Of(plain), "", Done, model.StatusDone, verifier.ExitOK, "fasta", true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStudy(t)
			res := s.adopt(File{Name: s.write(c.file, c.data), Sample: "S1", MD5: c.md5, Format: c.format})
			f := res.Files[0]
			if f.Outcome != c.outcome || f.Unchecked == c.checked || res.ExitCode(false) != c.exit || res.Counts()[c.outcome] != 1 {
				t.Fatalf("exit %d, %+v", res.ExitCode(false), f)
			}
			if (f.Reason != "") != (len(f.Failed) > 0) || (len(f.Failed) > 0) != (c.exit != 0) {
				t.Fatalf("reason %q for %v", f.Reason, f.Failed)
			}
			r := s.records()[c.file]
			if r.Status != c.status || r.Format != c.recorded || (r.Baseline == nil) != (c.exit != 0) {
				t.Fatalf("recorded %+v", r)
			}
			if got, want := s.text(`SELECT format_confidence FROM files`), map[bool]string{true: "inferred", false: "declared"}[c.format == ""]; got != want {
				t.Fatalf("the format is %s, want %s", got, want)
			}
			if open := s.open(); len(open) != len(f.Failed) {
				t.Fatalf("open %+v for %v", open, f.Failed)
			}
			if v := s.verify(custody.Deep); v.Counts()[custody.Verified] != 1 && c.exit == 0 {
				t.Fatalf("verify does not agree: %+v", v.Files)
			}
		})
	}
}

func TestAdoptingAgainReadsOnlyWhatIsNotUnderCustody(t *testing.T) {
	s := newStudy(t)
	good, late := reads(t, "SRR0000001", 'A'), reads(t, "SRR0000002", 'C')
	list := []File{{Name: s.write("a.fastq.gz", good), Sample: "S1"}, {Name: s.write("b.fastq.gz", late[:40]), Sample: "S2", MD5: md5Of(late)}}
	if res := s.adopt(list...); res.Files[0].Outcome != Adopted || res.Files[1].Outcome != Failed {
		t.Fatalf("first %+v", res.Files)
	}
	s.write("b.fastq.gz", late)
	res := s.adopt(list...)
	if res.Files[0].Outcome != Unchanged || res.Files[0].BytesRead != 0 || res.Files[0].Root == "" || res.Files[1].Outcome != Done || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("again %+v", res.Files)
	}
	if open := s.open(); len(open) != 0 {
		t.Fatalf("the file came whole, and its old failure is still open: %+v", open)
	}
	list[0].MD5 = md5Of(good)
	if res := s.adopt(list...); res.Files[0].Outcome != Done || res.Files[0].BytesRead == 0 || res.Files[1].Outcome != Unchanged {
		t.Fatalf("with the MD5 that came later: %+v", res.Files)
	}
	list[0].MD5 = ""
	if res := s.adopt(list...); res.Files[0].Outcome != Unchanged || s.records()["a.fastq.gz"].Status != model.StatusDone {
		t.Fatalf("a list without the MD5 does not take it back: %+v", res.Files)
	}
	list[0].Format = "sra"
	if res := s.adopt(list...); res.Files[0].Outcome != Invalid {
		t.Fatalf("a new declaration is judged on a new read: %+v", res.Files)
	}
}

func TestWhatWasDeclaredOfAFileHoldsUntilItIsDeclaredAgain(t *testing.T) {
	s := newStudy(t)
	data := reads(t, "SRR0000001", 'A')
	list := []File{
		{Name: s.write("proteins.txt", []byte(">p1\nMKV\n")), Sample: "S1", Format: "proteome"},
		{Name: s.write("x.fastq.gz", data), Sample: "S2", MD5: strings.ToUpper(md5Of(data))},
	}
	s.adopt(list...)
	list[0].Format = ""
	res := s.adopt(list...)
	if f := res.Files[0]; f.Outcome != Unchanged || f.Format != "proteome" || s.records()["proteins.txt"].Format != "proteome" {
		t.Errorf("a list without the format does not take it back: %+v", f)
	}
	if f := res.Files[1]; f.Outcome != Unchanged {
		t.Errorf("the same MD5 in capital letters: %+v", f)
	}
}

func TestAContentThatIsNotTheOneTheStudyTookIsNeverTakenInItsPlace(t *testing.T) {
	s := newStudy(t)
	first, second := reads(t, "SRR0000001", 'A'), reads(t, "SRR0000001", 'G')
	file := File{Name: s.write("x.fastq.gz", first), Sample: "S1"}
	s.adopt(file)
	root := s.records()["x.fastq.gz"].Root
	s.write("x.fastq.gz", second)
	for range 2 {
		res := s.adopt(file)
		if f := res.Files[0]; f.Outcome != Stale || f.Severity != model.Fatal || !slices.Equal(f.Diverging, []int{0}) || !strings.Contains(f.Reason, "adopt the new one under another name") || res.ExitCode(true) != verifier.ExitFatal {
			t.Fatalf("got %+v", f)
		}
		if r := s.records()["x.fastq.gz"]; r.Status != model.StatusStale || r.Root != root {
			t.Fatalf("recorded %+v", r)
		}
		if open := s.open(); len(open) != 1 || open[0].Field != "groups_diverged" {
			t.Fatalf("open %+v", open)
		}
	}
	s.write("x.fastq.gz", first)
	if res := s.adopt(file); res.Files[0].Outcome != Adopted || len(s.open()) != 0 {
		t.Fatalf("the content is back: %+v, open %+v", res.Files[0], s.open())
	}
}

func TestMatesAdoptedOnDifferentDaysAreCompared(t *testing.T) {
	s := newStudy(t)
	one := File{Name: s.write("lane1/x_1.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "S1"}
	other := bytes.ReplaceAll(enafake.FASTQ("SRR0000002", 20, 50, 'C'), []byte("/1\n"), []byte("/2\n"))
	two := File{Name: s.write("lane1/x_2.fastq.gz", enafake.Gzip(t, other)), Sample: "S1"}
	if res := s.adopt(one); res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("one mate alone: %+v", res.Files[0])
	}
	res := s.adopt(two)
	if f := res.Files[0]; f.Outcome != Invalid || !strings.Contains(f.Reason, "pair_ids") || res.ExitCode(false) == verifier.ExitOK {
		t.Fatalf("the second mate names other reads: %+v", f)
	}
	fields := map[string]int{}
	for _, d := range s.open() {
		fields[d.Field]++
	}
	if fields["pair_ids"] != 2 {
		t.Fatalf("open %v: both mates have the finding", fields)
	}
	if r := s.records()["lane1/x_2.fastq.gz"]; r.Status != model.StatusAdopted {
		t.Fatalf("recorded %+v", r)
	}
	if res := s.adopt(one, two); res.Files[0].Outcome != Invalid || res.Files[1].Outcome != Invalid || len(s.open()) != 2 {
		t.Fatalf("again: %+v, open %+v", res.Files, s.open())
	}
}

func TestAnAdoptedMateIsComparedWithTheDownloadedOne(t *testing.T) {
	s := newStudy(t)
	s.adopt(File{Name: s.write("x_1.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "S1"})
	s.edit(`UPDATE files SET origin = 'fetched', url = 'https://ftp.sra.ebi.ac.uk/x_1.fastq.gz', status = 'done'`)
	other := bytes.ReplaceAll(enafake.FASTQ("SRR0000002", 20, 50, 'C'), []byte("/1\n"), []byte("/2\n"))
	res := s.adopt(File{Name: s.write("x_2.fastq.gz", enafake.Gzip(t, other)), Sample: "S1"})
	if f := res.Files[0]; f.Outcome != Invalid || !strings.Contains(f.Reason, "pair_ids") || len(s.open()) != 2 {
		t.Fatalf("the mate brought by hand names other reads: %+v, open %+v", f, s.open())
	}
}

func TestWhatFetchDownloadedOfARunLeftOutTakesNoPartInAnAdoption(t *testing.T) {
	s := newStudy(t)
	one := File{Name: s.write("x_1.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "S1"}
	s.adopt(one)
	s.edit(`UPDATE files SET origin = 'fetched', url = 'https://ftp.sra.ebi.ac.uk/x_1.fastq.gz', status = 'done'`)
	s.during("fetch", func(_ *store.Store, run *store.Run) {
		if _, err := run.SaveSourceSet(context.Background(), "EGAD1", nil, []store.LeftOut{{Run: "S1", Reason: "why"}}); err != nil {
			t.Fatal(err)
		}
	})
	other := bytes.ReplaceAll(enafake.FASTQ("SRR0000002", 20, 50, 'C'), []byte("/1\n"), []byte("/2\n"))
	res := s.adopt(File{Name: s.write("x_2.fastq.gz", enafake.Gzip(t, other)), Sample: "S1"}, File{Name: s.write("copy.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "S3"})
	if res.ExitCode(false) != verifier.ExitOK || res.Files[0].Outcome != Adopted || len(res.Duplicates) != 0 {
		t.Fatalf("%+v, duplicates %+v", res.Files, res.Duplicates)
	}
	_, err := s.try(context.Background(), one)
	if got := reasons(t, err); len(got) != 1 || !strings.HasSuffix(got[0], ": colligo fetch downloaded it, and the configuration leaves it out of the study: adopt a copy of it at another path") {
		t.Fatalf("got %q", got)
	}
}

func TestFilesOfDifferentSamplesAreNoPair(t *testing.T) {
	s := newStudy(t)
	other := bytes.ReplaceAll(enafake.FASTQ("SRR0000002", 20, 50, 'C'), []byte("/1\n"), []byte("/2\n"))
	two := File{Name: s.write("control_2.fastq.gz", enafake.Gzip(t, other)), Sample: "C2"}
	res := s.adopt(File{Name: s.write("control_1.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "C1"}, two)
	if res.ExitCode(false) != verifier.ExitOK || len(res.Files[0].Notes)+len(res.Files[1].Notes) != 0 {
		t.Fatalf("%+v", res.Files)
	}
	s.during("adopt", func(st *store.Store, run *store.Run) {
		alone := File{Name: s.write("control_1.fastq", enafake.FASTQ("SRR0000003", 20, 50, 'G')), Sample: "C2"}
		res, err := Adopt(context.Background(), st, run, Request{Source: "ega", Classification: "public", Experiment: "EGAD2", Type: "unknown", Files: []File{alone}}, Options{DB: s.db})
		if err != nil || res.ExitCode(false) != verifier.ExitOK || res.Files[0].NotCompared != "" {
			t.Fatalf("the sample C2 of another experiment: %+v (%v)", res, err)
		}
	})
}

func TestAMateReadByAnOlderVersionIsSaidAndThenCompared(t *testing.T) {
	s := newStudy(t)
	two := bytes.ReplaceAll(enafake.FASTQ("SRR0000001", 20, 50, 'C'), []byte("/1\n"), []byte("/2\n"))
	first := File{Name: s.write("x_1.fastq.gz", reads(t, "SRR0000001", 'A')), Sample: "S1"}
	second := File{Name: s.write("x_2.fastq.gz", enafake.Gzip(t, two)), Sample: "S1"}
	s.adopt(first)
	s.edit(`UPDATE facts SET extractor_version = 'fastq-5', value = CAST(json_remove(CAST(value AS TEXT), '$.reads', '$.mate') AS BLOB) WHERE extractor_version = 'fastq-6'`)
	if res := s.adopt(second); !strings.Contains(res.Files[0].NotCompared, "colligo verify --deep") || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("%+v", res.Files[0])
	}
	if res := s.adopt(first, second); res.Files[0].Outcome != Adopted || res.Files[1].Outcome != Unchanged || res.Files[0].NotCompared+res.Files[1].NotCompared != "" {
		t.Fatalf("the facts of an older extractor are taken again, and the pair compared: %+v", res.Files)
	}
}

func TestAPairThatWasNotComparedIsSaid(t *testing.T) {
	s := newStudy(t)
	one, two := enafake.FASTQ("SRR0000001", 20, 50, 'A'), enafake.FASTQ("SRR0000001", 20, 50, 'C')
	res := s.adopt(
		File{Name: s.write("x_1.fastq.gz", enafake.Gzip(t, one)), Sample: "S1"},
		File{Name: s.write("x_1.fastq", one), Sample: "S1"},
		File{Name: s.write("x_2.fastq.gz", enafake.Gzip(t, two)), Sample: "S1"})
	for _, f := range res.Files {
		if !strings.Contains(f.NotCompared, "more than one copy") {
			t.Errorf("%s: %q", f.Name, f.NotCompared)
		}
	}
}

func TestTheSameContentUnderTwoSamplesIsSaid(t *testing.T) {
	s := newStudy(t)
	data := reads(t, "SRR0000001", 'A')
	first := s.adopt(File{Name: s.write("a.fastq.gz", data), Sample: "S1"}, File{Name: s.write("copy/a.fastq.gz", data), Sample: "S1"})
	if len(first.Duplicates) != 0 {
		t.Fatalf("two copies of one sample: %+v", first.Duplicates)
	}
	res := s.adopt(File{Name: s.write("b.fastq.gz", data), Sample: "S2"})
	if len(res.Duplicates) != 1 || len(res.Duplicates[0].Files) != 3 || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("%+v", res.Duplicates)
	}
	other := s.adopt(File{Name: s.write("c.fastq.gz", reads(t, "SRR0000003", 'T')), Sample: "S3"})
	if len(other.Duplicates) != 0 {
		t.Fatalf("a batch that has none of them: %+v", other.Duplicates)
	}
}

func TestAnAdoptionThatStopsKeepsWhatItReadAndGoesOnFromThere(t *testing.T) {
	s := newStudy(t)
	var list []File
	for _, sample := range []string{"S1", "S2", "S3"} {
		list = append(list, File{Name: s.write(sample+".fastq.gz", reads(t, sample, 'A')), Sample: sample})
	}
	s.adopt(list[0])
	ctx, cancel := context.WithCancel(context.Background())
	s.during("adopt", func(st *store.Store, run *store.Run) {
		if _, err := run.DeclareAdopted(ctx, store.Experiment{ID: "EGAD1", Source: "ega", Type: "unknown"},
			[]store.Sample{{Experiment: "EGAD1", Accession: "S2", Role: "run"}}, []store.AdoptedFile{{Sample: store.Sample{Experiment: "EGAD1", Accession: "S2", Role: "run"}.ID(), Name: list[1].Name}}); err != nil {
			t.Fatal(err)
		}
		cancel()
		res, err := Adopt(ctx, st, run, Request{Source: "ega", Classification: "public", Experiment: "EGAD1", Type: "unknown", Files: list}, Options{DB: s.db})
		if !errors.Is(err, context.Canceled) || len(res.Files) != 0 {
			t.Fatalf("%+v (%v)", res, err)
		}
	})
	if r := s.records(); r["S1.fastq.gz"].Status != model.StatusAdopted || r["S2.fastq.gz"].Status != model.StatusPending {
		t.Fatalf("recorded %+v", r)
	}
	res := s.adopt(list...)
	if got := res.Counts(); got[Unchanged] != 1 || got[Adopted] != 2 {
		t.Fatalf("counts %v", got)
	}
}

func TestAnAdoptionTheStudyCannotRecordSaysOnlyWhatItRecorded(t *testing.T) {
	s := newStudy(t)
	var list []File
	for _, sample := range []string{"S1", "S2", "S3"} {
		list = append(list, File{Name: s.write(sample+".fastq.gz", reads(t, sample, 'A')), Sample: sample})
	}
	s.records()
	s.edit(`CREATE TRIGGER full BEFORE UPDATE ON files WHEN NEW.path = 'S2.fastq.gz' BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	ctx := context.Background()
	st, err := store.Open(ctx, s.db, store.WithStudy("test", "public"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "adopt", ArgvShape: "adopt"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Adopt(ctx, st, run, Request{Source: "ega", Classification: "public", Experiment: "EGAD1", Type: "unknown", Files: list}, Options{DB: s.db, Workers: 1})
	if err == nil || len(res.Files) != 1 || res.Files[0].Sample != "S1" || res.Files[0].Outcome != Adopted {
		t.Fatalf("%+v (%v)", res.Files, err)
	}
}

func TestAFileThatVanishesOrIsWrittenDuringItsReadIsNotTaken(t *testing.T) {
	s := newStudy(t)
	raw := s.write("x.fastq.gz", reads(t, "SRR0000001", 'A'))
	s.during("adopt", func(st *store.Store, run *store.Run) {
		files, err := check(s.db, Request{Experiment: "EGAD1", Files: []File{{Name: raw, Sample: "S1"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(raw.String()); err != nil {
			t.Fatal(err)
		}
		out, err := take(context.Background(), st, run, "none", files[0])
		if err != nil || out.Outcome != Unreadable || out.Severity != model.Fatal || out.Reason == "" {
			t.Fatalf("%+v (%v)", out, err)
		}
		const growing = "/proc/self/status"
		if _, err := os.Stat(growing); err != nil {
			t.Skip("no file here has more bytes than its stat says")
		}
		files[0].Name = secret.NewName(growing)
		out, err = take(context.Background(), st, run, "none", files[0])
		if err != nil || out.Outcome != Unreadable || out.Severity != model.Blocking || !strings.Contains(out.Reason, "adopt it when nothing writes it any more") {
			t.Fatalf("%+v (%v)", out, err)
		}
	})
}
