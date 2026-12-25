package fetch

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/gencode"
)

func (s *study) askAgain(req Request) (Result, error) {
	s.t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, s.db, store.WithStudy("test", "public"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "recheck", ArgvShape: "recheck --upstream"})
	if err != nil {
		s.t.Fatal(err)
	}
	res, err := Recheck(ctx, st, run, req, s.dir)
	code := 2
	if err == nil {
		code = res.ExitCode(false)
	}
	if endErr := run.End(code); endErr != nil {
		s.t.Fatal(endErr)
	}
	return res, err
}

func (s *study) rechecked(accession string) Result {
	s.t.Helper()
	res, err := s.askAgain(s.enaRequest(accession))
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func (s *study) onDisk() []string {
	s.t.Helper()
	var out []string
	err := filepath.WalkDir(s.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || strings.HasPrefix(entry.Name(), "study.db") {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		line := path + " " + info.ModTime().String()
		if !entry.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += " " + md5Of(data)
		}
		if path != s.root {
			out = append(out, line)
		}
		return nil
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func outline(res Result) string {
	var set, failures, files []string
	if res.SetChanged != nil {
		set = append(set, res.SetChanged.Error())
	}
	for _, f := range res.Failures() {
		failures = append(failures, f.Run+" "+f.Check.ID+" "+f.Check.Observed)
	}
	for _, f := range res.Files {
		var named *acquire.NameError
		files = append(files, f.Run+" "+f.Declared.Name.String())
		if errors.As(f.Err, &named) {
			files = append(files, named.Error())
		}
	}
	var rejected []string
	for _, issue := range res.Rejected {
		rejected = append(rejected, issue.Subject+" "+issue.Message)
	}
	return strings.Join([]string{
		res.Experiment, strings.Join(files, "\n"), "empty " + strings.Join(res.Empty, " "), "rejected " + strings.Join(rejected, " "), "unlisted " + words(res),
		"not declared " + joinNames(res.Undeclared), "failures " + strings.Join(failures, " "), "set " + strings.Join(set, " "),
	}, "\n")
}

func TestARecheckRecordsWhatAFetchWouldAndTouchesNoFile(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*study)
		held   bool
	}{
		"nothing changed":             {func(*study) {}, true},
		"a run withdrawn":             {change: func(s *study) { s.ena.Withdraw("SRR0000002", "suppressed") }},
		"a run in no list":            {change: func(s *study) { s.ena.Withdraw("SRR0000002", "") }},
		"the archives out of reach":   {change: func(s *study) { s.ena.Withdraw("SRR0000002", "suppressed"); s.ena.ServeRunMembers(listOutOfReach) }},
		"a run suppressed and listed": {change: func(s *study) { s.ena.Declare("SRR0000002", "status", "suppressed") }},
		"one run more":                {change: func(s *study) { s.single("SRR0000003") }},
		"a file less": {change: func(s *study) {
			s.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))})
		}},
		"a run without files":          {change: func(s *study) { s.ena.Publish("SRR0000002") }},
		"a record that cannot be used": {change: func(s *study) { s.ena.Declare("SRR0000002", "base_count", "many") }},
		"one run more, without files":  {change: func(s *study) { s.ena.AddRun("PRJEB0001", "ERR0000009", "SINGLE") }},
		"one record more, no use":      {change: func(s *study) { s.single("SRR0000003"); s.ena.Declare("SRR0000003", "base_count", "many") }},
		"a name that no file can have": {change: func(s *study) {
			s.ena.AddRun("PRJEB0001", "SRR0000003", "SINGLE", enafake.File{Base: "..", Data: enafake.Gzip(s.t, enafake.FASTQ("SRR0000003", 4, 50, 'G'))})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			asked, fetched := newStudy(t), newStudy(t)
			for _, s := range []*study{asked, fetched} {
				s.pairedAndSingle()
				s.fetched("PRJEB0001")
				c.change(s)
			}
			disk, downloads := asked.onDisk(), len(asked.ena.Requests())
			for i := range 2 {
				if name == "one run more" && i > 0 {
					break
				}
				got, want := asked.rechecked("PRJEB0001"), fetched.fetched("PRJEB0001")
				if strings.ReplaceAll(outline(got), asked.root, "") != strings.ReplaceAll(outline(want), fetched.root, "") {
					t.Errorf("time %d: the recheck says\n%s\nand the fetch\n%s", i, outline(got), outline(want))
				}
				if got.Complete != c.held || got.ExitCode(false) == verifier.ExitOK != c.held || got.ExitCode(true) != verifier.ExitOK {
					t.Errorf("time %d: complete %v, exit %d", i, got.Complete, got.ExitCode(false))
				}
			}
			rows, others := asked.openRows(), fetched.openRows()
			slices.Sort(rows)
			if slices.Sort(others); !slices.Equal(rows, others) || (len(rows) == 0) != c.held {
				t.Errorf("open after the recheck\n%s\nand after the fetch\n%s", strings.Join(rows, "\n"), strings.Join(others, "\n"))
			}
			if asked.sourceStatus("SRR0000002") != fetched.sourceStatus("SRR0000002") || asked.expected() != fetched.expected() {
				t.Errorf("source_status %s, %d files expected; a fetch records %s and %d", asked.sourceStatus("SRR0000002"), asked.expected(), fetched.sourceStatus("SRR0000002"), fetched.expected())
			}
			if after := asked.onDisk(); !slices.Equal(after, disk) || len(asked.ena.Requests()) != downloads {
				t.Errorf("asked for %v; on disk\n%s\nand before\n%s", asked.ena.Requests()[downloads:], strings.Join(after, "\n"), strings.Join(disk, "\n"))
			}
		})
	}
}

func TestARecheckFindsASwappedFileAndOnlyAFetchReplacesIt(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	old, fresh := s.disk(t, "ena/PRJEB0001/"+single), enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T'))
	disk, downloads := s.onDisk(), len(s.ena.Requests())
	s.ena.Swap("SRR0000002", single, fresh)
	for i := range 2 {
		res := s.rechecked("PRJEB0001")
		file := res.Files[len(res.Files)-1]
		var swapped *SwappedError
		if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.SetChanged != nil || file.Status != model.StatusDone || !errors.As(file.Err, &swapped) {
			t.Fatalf("time %d: complete %v, exit %d, file %+v", i, res.Complete, res.ExitCode(false), file)
		}
		for _, want := range []string{"declares size", md5Of(fresh), md5Of(old), "stays as it is, and colligo fetch downloads the new one beside it"} {
			if !strings.Contains(swapped.Error(), want) {
				t.Errorf("time %d: %q does not say %q", i, swapped, want)
			}
		}
		if got := openSwaps(t, s); !slices.Equal(got, []string{"swapped_size 0", "swapped_md5 0"}) {
			t.Fatalf("time %d: swaps %q", i, got)
		}
	}
	if after := s.onDisk(); !slices.Equal(after, disk) || len(s.ena.Requests()) != downloads {
		t.Errorf("asked for %v; on disk\n%s", s.ena.Requests()[downloads:], strings.Join(after, "\n"))
	}
	s.ena.Swap("SRR0000002", single, old)
	if res := s.rechecked("PRJEB0001"); !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Errorf("the source went back: complete %v, exit %d", res.Complete, res.ExitCode(false))
	}
	if got := openSwaps(t, s); !slices.Equal(got, []string{"swapped_size 1", "swapped_md5 1"}) {
		t.Errorf("the source went back: swaps %q", got)
	}
	s.ena.Swap("SRR0000002", single, fresh)
	s.rechecked("PRJEB0001")
	if res := s.fetched("PRJEB0001"); res.ExitCode(false) != verifier.ExitIncomplete || len(res.Files) != 4 || len(s.ena.Requests()) != downloads+1 {
		t.Errorf("the fetch after: exit %d, %d files, asked for %v", res.ExitCode(false), len(res.Files), s.ena.Requests()[downloads:])
	}
	if got := openSwaps(t, s); !slices.Equal(got, []string{"swapped_size 1", "swapped_md5 1", "swapped_size 1", "swapped_md5 1"}) {
		t.Errorf("the fetch after: swaps %q", got)
	}
	if res := s.rechecked("PRJEB0001"); !res.Complete || len(res.Files) != 3 {
		t.Errorf("the recheck after the fetch: complete %v, %d files", res.Complete, len(res.Files))
	}
}

func TestAFileThatOnlyARecheckSawIsDownloadedByTheNextFetch(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.single("SRR0000003")
	if res := s.rechecked("PRJEB0001"); res.SetChanged == nil || len(res.Files) != 4 || res.Files[3].Status != model.StatusPending || res.Files[3].Err != nil {
		t.Fatalf("set %+v, files %+v", res.SetChanged, res.Files)
	}
	if res := s.rechecked("PRJEB0001"); res.SetChanged != nil || res.Complete {
		t.Fatalf("again: complete %v, set %+v", res.Complete, res.SetChanged)
	}
	if res := s.fetched("PRJEB0001"); !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(res.Files) != 4 {
		t.Errorf("the fetch: complete %v, exit %d, files %+v", res.Complete, res.ExitCode(false), res.Files)
	}
	if got := s.openRows(); len(got) != 0 || s.expected() != 4 {
		t.Errorf("%d files expected, open %q", s.expected(), got)
	}
}

func TestAFetchThatCannotReadAFileKeepsTheSwapThatARecheckFound(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.ena.Swap("SRR0000002", single, enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T')))
	s.rechecked("PRJEB0001")
	path := filepath.Join(s.root, "ena", "PRJEB0001", single)
	if err := errors.Join(os.Remove(path), os.Mkdir(path, 0o755)); err != nil {
		t.Fatal(err)
	}
	found := openSwaps(t, s)
	res := s.fetched("PRJEB0001")
	if file := res.Files[len(res.Files)-1]; file.Facts != nil || file.Err == nil || res.Complete {
		t.Fatalf("complete %v, file %+v", res.Complete, file)
	}
	if got := openSwaps(t, s); !slices.Equal(got, found) || !strings.HasSuffix(got[0], " 0") {
		t.Errorf("swaps %q, before the fetch %q", got, found)
	}
}

func TestARecheckKnowsAFileByWhatTheStudyKeptOfIt(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	if err := os.Remove(filepath.Join(s.root, "ena", "PRJEB0001", single)); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE files SET md5_expected = NULL, size_expected = NULL`)
	if res := s.rechecked("PRJEB0001"); !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(discrepancies(t, s)) != 0 {
		t.Fatalf("complete %v, exit %d, %q", res.Complete, res.ExitCode(false), discrepancies(t, s))
	}
}

func TestARecheckNeedsTheDigestsOnlyOfAFileDeclaredAnew(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.exec(`DELETE FROM facts`)
	if res := s.rechecked("PRJEB0001"); !res.Complete {
		t.Errorf("nothing changed: files %+v", res.Files)
	}
	s.exec(`UPDATE files SET md5_expected = NULL`)
	if _, err := s.askAgain(s.enaRequest("PRJEB0001")); err == nil || !strings.Contains(err.Error(), "the study kept no digest for") || !strings.Contains(err.Error(), "colligo fetch reads the file again") {
		t.Errorf("nothing says whether the file has the MD5 declared: %v", err)
	}
}

func TestARecheckGoesWithoutWhatTheConfigurationLeavesOut(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	s.fetched("PRJEB0001")
	s.ena.Withdraw("SRR0000002", "suppressed")
	if res := s.rechecked("PRJEB0001"); res.Complete || len(res.Unlisted) != 1 {
		t.Fatalf("complete %v, unlisted %+v", res.Complete, res.Unlisted)
	}
	req := s.enaRequest("PRJEB0001")
	req.LeftOut = []store.LeftOut{{Run: "SRR0000002", Reason: "why"}}
	if res, err := s.askAgain(req); err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(res.Files) != 2 || !slices.Equal(res.LeftOut, req.LeftOut) {
		t.Errorf("complete %v, exit %d, left out %+v (%v)", res.Complete, res.ExitCode(false), res.LeftOut, err)
	}
	if got := s.openRows(); !slices.Equal(got, []string{singleLeftOut}) {
		t.Errorf("open %q", got)
	}
	req.LeftOut = append(req.LeftOut, store.LeftOut{Run: "SRR0000001", Reason: "why"})
	if res, err := s.askAgain(req); err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(res.Files) != 0 {
		t.Errorf("without any run: complete %v, exit %d, %d files (%v)", res.Complete, res.ExitCode(false), len(res.Files), err)
	}
}

func TestARecheckOfAnAccessionThatNoArchiveListsIsAFailure(t *testing.T) {
	s := newStudy(t)
	var failed *SourceFailedError
	if res, err := s.askAgain(s.enaRequest("SRR0000009")); !errors.As(err, &failed) || len(res.Files) != 0 {
		t.Errorf("%d files, %v", len(res.Files), err)
	}
}

func TestARecheckOfAReleaseSaysOnlyWhetherItsSourceChanged(t *testing.T) {
	s := newStudy(t)
	const gtf = "gencode.v44.annotation.gtf.gz"
	files := map[string][]byte{gtf: gz(t, "##provider: GENCODE\nchr1\tHAVANA\tgene\t11869\t14409\t.\t+\t.\tgene_id \"ENSG00000290825.1\"; gene_type \"lncRNA\";\n"), "GRCh38.primary_assembly.genome.fa.gz": gz(t, ">chr1\nACGT\n")}
	srv := httptest.NewServer(release{files: files})
	defer srv.Close()
	base, err := secret.NewEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.net = client(t, srv.Client())
	req := Request{Source: gencode.New(gencode.WithTransport(s.net), gencode.WithBaseURL(base), gencode.WithAssets(gencode.KindGTF)), Accession: "44", Classification: "public"}
	if res, err := s.run(req); err != nil || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("nothing confirms the release: exit %d (%v)", res.ExitCode(false), err)
	}
	if res, err := s.askAgain(req); err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Errorf("complete %v, exit %d (%v)", res.Complete, res.ExitCode(false), err)
	}
	if got := s.openRows(); len(got) != 1 || !strings.HasPrefix(got[0], "release_unconfirmed") {
		t.Errorf("open %q: what the fetch found in the file is still open", got)
	}
	files[gtf] = gz(t, "##provider: GENCODE\n")
	if res, err := s.askAgain(req); err != nil || res.Complete || len(res.Files) != 1 || res.Files[0].Err == nil {
		t.Errorf("the source swapped the file: complete %v, files %+v (%v)", res.Complete, res.Files, err)
	}
}

func TestASwapIsEveryValueThatTheContentDoesNotHave(t *testing.T) {
	content := facts.Result{Size: 42, MD5: [16]byte{1}, SHA256: [32]byte{2}}
	of := func(size, md5, sha256 string) []store.Change {
		return []store.Change{{Field: "size", Declared: size}, {Field: "md5", Declared: md5}, {Field: "sha256", Declared: sha256}}
	}
	for want, changes := range map[string][]store.Change{
		"":                                  of("42", content.MD5Hex(), content.SHA256Hex()),
		"swapped_size 43 42":                of("43", content.MD5Hex(), content.SHA256Hex()),
		"swapped_md5 b " + content.MD5Hex(): of("42", "b", content.SHA256Hex()),
		"swapped_sha256 c " + content.SHA256Hex(): of("42", content.MD5Hex(), "c"),
	} {
		d := &declaration{experiment: "PRJ1"}
		f := acquire.File{Facts: &content}
		d.compare(&f, store.Redeclaration{Changes: changes})
		var got []string
		for _, s := range d.swaps {
			got = append(got, s.Field+" "+s.Declared+" "+s.Observed)
		}
		if strings.Join(got, ", ") != want || (f.Err != nil) != (want != "") || len(d.judged) != 1 {
			t.Errorf("swaps %q, error %v, %d judged, want %q", got, f.Err, len(d.judged), want)
		}
	}
}
