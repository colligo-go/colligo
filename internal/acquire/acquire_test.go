package acquire

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/internal/samplesheet"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

type study struct {
	t   *testing.T
	ena *enafake.Server
	mem *fsfake.Mem
	net *transport.Client
}

func newStudy(t *testing.T) *study {
	t.Helper()
	s := &study{t: t, ena: enafake.New(t), mem: fsfake.NewMem()}
	c, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(s.ena.HTTPClient()),
		transport.WithDefaultRate(1000),
		transport.WithRate("ebi.ac.uk", 1000),
		transport.WithRate("ncbi.nlm.nih.gov", 1000),
		transport.WithMaxAttempts(1),
		transport.WithJitter(func(time.Duration) time.Duration { return 0 }),
	)
	if err != nil {
		t.Fatal(err)
	}
	s.net = c
	return s
}

func (s *study) pairedRun(accession string, reads int) {
	s.t.Helper()
	s.ena.AddRun("PRJEB0001", accession, "PAIRED",
		enafake.File{Base: accession + "_1.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(accession, reads, 50, 'A'))},
		enafake.File{Base: accession + "_2.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(accession, reads, 50, 'C'))})
}

func (s *study) singleRun(accession string, reads int) {
	s.t.Helper()
	s.ena.AddRun("PRJEB0001", accession, "SINGLE",
		enafake.File{Base: accession + ".fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(accession, reads, 70, 'G'))})
}

func (s *study) declaration(accession string) verifier.Declaration {
	s.t.Helper()
	fetched, err := ena.New(ena.WithTransport(s.net)).Fetch(context.Background(), accession)
	if err != nil {
		s.t.Fatal(err)
	}
	return verifier.Declaration{Source: "ena", Accession: accession, Samples: fetched.Samples, Issues: fetched.Issues}
}

func (s *study) get(permissive bool) Result {
	s.t.Helper()
	res, err := Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{
		Dir: secret.NewName("/study"), Permissive: permissive, FS: s.mem,
		Downloader: []downloader.Option{downloader.WithRetryDelay(time.Millisecond, time.Millisecond), downloader.WithMaxAttempts(1)},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func (s *study) file(base string) (string, bool) {
	data, ok := s.mem.View(fsaccess.Path(secret.NewName("/study/" + base).Raw))
	return string(data), ok
}

func TestStudyArrivesAsASamplesheetAndALock(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	s.singleRun("SRR0000002", 15)
	res := s.get(false)
	if !res.Complete || res.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("complete %v, exit %d, files %+v", res.Complete, res.ExitCode(false), res.Files)
	}
	sheet, ok := s.file(SamplesheetName)
	want := "sample,fastq_1,fastq_2,strandedness\n" +
		"SRR0000001,/study/SRR0000001_1.fastq.gz,/study/SRR0000001_2.fastq.gz,auto\n" +
		"SRR0000002,/study/SRR0000002.fastq.gz,,auto\n"
	if !ok || sheet != want {
		t.Fatalf("samplesheet:\n%s", sheet)
	}
	lock, ok := s.file("colligo.lock")
	lines := strings.Split(strings.TrimSuffix(lock, "\n"), "\n")
	if !ok || len(lines) != 4 || lines[0] != "colligo-lock 1" {
		t.Fatalf("lock:\n%s", lock)
	}
	for i, prefix := range []string{"SRR0000001_1.fastq.gz blake3=", "SRR0000001_2.fastq.gz blake3=", "SRR0000002.fastq.gz blake3="} {
		if !strings.HasPrefix(lines[i+1], prefix) || !strings.Contains(lines[i+1], " format=fastq/gzip reads=") {
			t.Fatalf("lock line %d: %q", i+1, lines[i+1])
		}
	}
	if !strings.Contains(lines[3], " reads=15 bases=1050") {
		t.Fatalf("lock line %q", lines[3])
	}
	if len(res.Report.Files) != 3 || len(res.Report.Source.Runs) != 2 {
		t.Fatalf("report of %d files and %d runs", len(res.Report.Files), len(res.Report.Source.Runs))
	}
	if n := len(s.ena.Requests()); n != 3 {
		t.Fatalf("%d file requests", n)
	}
}

func TestIncompleteStudyWritesNothingAndRemovesWhatNoLongerHolds(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	s.singleRun("SRR0000002", 15)
	s.get(false)
	if _, ok := s.file(SamplesheetName); !ok {
		t.Fatal("the complete run wrote no samplesheet")
	}
	if err := s.mem.Remove(fsaccess.Path(secret.NewName("/study/SRR0000002.fastq.gz").Raw)); err != nil {
		t.Fatal(err)
	}
	s.ena.Fail("SRR0000002", "SRR0000002.fastq.gz", 404)
	res := s.get(false)
	if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("complete %v, exit %d", res.Complete, res.ExitCode(false))
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("a samplesheet stayed for a study that is no longer complete")
	}
	if _, ok := s.file("colligo.lock"); ok {
		t.Fatal("a lock stayed for a study that is no longer complete")
	}
	if len(res.Removed) != 2 || len(res.Written) != 0 {
		t.Fatalf("removed %v, written %v", res.Removed, res.Written)
	}
	var notFound *transport.NotFoundError
	missing := res.Files[2]
	if missing.Status == model.StatusDone || !errors.As(missing.Err, &notFound) {
		t.Fatalf("file %s: %s %v", missing.Name, missing.Status, missing.Err)
	}
	if !failedRun(res.Report, "SRR0000002", diagnoses.SourceFileMissing) {
		t.Fatal("the report does not say the file of the run is missing")
	}
}

func failedRun(r verifier.Report, accession, id string) bool {
	for _, run := range r.Source.Runs {
		if run.Accession != accession {
			continue
		}
		for _, a := range run.Assertions {
			if a.ID == id && !a.Passed && !a.Skipped {
				return true
			}
		}
	}
	return false
}

func TestPermissiveWritesOnlyTheRunsWhoseFilesAreAllDone(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	s.pairedRun("SRR0000003", 12)
	s.ena.Fail("SRR0000003", "SRR0000003_2.fastq.gz", 403)
	res := s.get(true)
	if res.Complete || res.ExitCode(true) != verifier.ExitOK || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("complete %v, exit %d / %d", res.Complete, res.ExitCode(true), res.ExitCode(false))
	}
	sheet, _ := s.file(SamplesheetName)
	if strings.Contains(sheet, "SRR0000003") || !strings.Contains(sheet, "SRR0000001,") {
		t.Fatalf("samplesheet:\n%s", sheet)
	}
	lock, _ := s.file("colligo.lock")
	if !strings.Contains(lock, "SRR0000003_1.fastq.gz") || strings.Contains(lock, "SRR0000003_2.fastq.gz") {
		t.Fatalf("lock:\n%s", lock)
	}
	if len(res.Excluded) != 1 || res.Excluded[0].Run != "SRR0000003" || !strings.Contains(res.Excluded[0].Reason, "not done") {
		t.Fatalf("excluded %+v", res.Excluded)
	}
}

func TestSecondRunReadsEveryFileAgainAndRequestsNone(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	s.get(false)
	before := len(s.ena.Requests())
	res := s.get(false)
	if !res.Complete || len(s.ena.Requests()) != before {
		t.Fatalf("complete %v, %d new requests", res.Complete, len(s.ena.Requests())-before)
	}
	for _, f := range res.Files {
		if f.Facts == nil {
			t.Fatalf("%s: done without the facts of a new read", f.Name)
		}
	}

	if !s.mem.Damage(fsaccess.Path(secret.NewName("/study/SRR0000001_2.fastq.gz").Raw), 40) {
		t.Fatal("cannot damage the file")
	}
	res = s.get(false)
	var recheck *downloader.RecheckError
	if res.Complete || res.ExitCode(false) != verifier.ExitFatal || !errors.As(res.Files[1].Err, &recheck) {
		t.Fatalf("complete %v, exit %d, error %v", res.Complete, res.ExitCode(false), res.Files[1].Err)
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("the samplesheet stayed over a file that changed on disk")
	}
}

func TestAFileServedWithAnotherSizeThanDeclaredStopsAlone(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	decl := s.declaration("PRJEB0001")
	s.ena.Replace("SRR0000001", "SRR0000001_2.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000001", 21, 50, 'C')))
	res, err := Get(context.Background(), s.net, decl, Options{Dir: secret.NewName("/study"), FS: s.mem})
	if err != nil {
		t.Fatal(err)
	}
	var size *downloader.DeclaredSizeError
	if res.Files[1].Status != model.StatusFailed || !errors.As(res.Files[1].Err, &size) || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("status %s, error %v, exit %d", res.Files[1].Status, res.Files[1].Err, res.ExitCode(false))
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("a samplesheet was written with a file that did not arrive")
	}
}

func TestNotEnoughSpaceStopsBeforeAnyRequest(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 200)
	s.mem.SetSpace(fsaccess.Space{Free: 100, Total: 1 << 40})
	_, err := Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{Dir: secret.NewName("/study"), FS: s.mem})
	var low *downloader.LowSpaceError
	if !errors.As(err, &low) {
		t.Fatalf("error %v", err)
	}
	if n := len(s.ena.Requests()); n != 0 {
		t.Fatalf("%d requests with no room for the files", n)
	}
}

func TestAFolderThatRefusesAFileStopsBeforeAnyRequest(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 200)
	refuses := true
	fsys := fsfake.NewFaulty(s.mem, func(op fsfake.Op) error {
		if refuses && op.Kind == fsfake.OpRename {
			return syscall.EINVAL
		}
		return nil
	})
	get := func() (Result, error) {
		return Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{Dir: secret.NewName("/study"), FS: fsys})
	}
	_, err := get()
	var disk *downloader.DiskError
	if !errors.As(err, &disk) || disk.Severity() != model.Fatal || !strings.Contains(err.Error(), "cannot take a download: cannot give a file its final name in it: invalid argument") {
		t.Fatalf("error %v", err)
	}
	if n := len(s.ena.Requests()); n != 0 {
		t.Fatalf("%d requests for files that could not take their final name", n)
	}
	refuses = false
	if res, err := get(); err != nil || !res.Complete {
		t.Fatalf("%v\n%+v", err, res.Files)
	}
	writes := len(fsys.Ops())
	if res, err := get(); err != nil || !res.Complete {
		t.Fatalf("%v\n%+v", err, res.Files)
	}
	for _, op := range fsys.Ops()[writes:] {
		if strings.HasPrefix(op.Base, ".colligo-probe-") {
			t.Errorf("%s of %s, and nothing was left to download", op.Kind, op.Base)
		}
	}
}

func TestSpaceAlreadyDownloadedIsNotAskedForAgain(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 200)
	s.get(false)
	s.mem.SetSpace(fsaccess.Space{Free: 0, Total: 1 << 40})
	if res := s.get(false); !res.Complete {
		t.Fatalf("a study already on disk needed space: %+v", res.Files)
	}
}

func TestUnsafeAndRepeatedNamesAreRefusedBeforeAnyRequest(t *testing.T) {
	cases := map[string]string{
		"..":                     "is not a file name",
		"../SRR1_1.fastq.gz":     "a separator",
		"samplesheet.csv":        "the name of a file get writes",
		".colligo-mutex":         "the name of a file get writes",
		".colligo-outputs.json":  "the name of a file get writes",
		"x.fastq.gz.part":        "progress",
		strings.Repeat("a", 256): "longer than 255",
		"bad\xffname":            "not UTF-8",
		"a\x1b[2Kname.fastq":     "a control character",
		"two\nlines.fastq":       "a control character",
	}
	for name, reason := range cases {
		for _, n := range []secret.Name{secret.NewName(name), secret.RestrictedName(name, "file-7")} {
			if got := unsafeName(n); !strings.Contains(got, reason) {
				t.Errorf("%q, which prints %s: %q", name, n, got)
			}
		}
	}
	if unsafeName(secret.NewName("SRR1_1.fastq.gz")) != "" {
		t.Error("an ordinary name was refused")
	}
	decl := verifier.Declaration{Samples: []model.Sample{
		{Accession: "SRR1", Artifacts: []model.Artifact{{Name: secret.NewName("same.fastq.gz")}}},
		{Accession: "SRR2", Artifacts: []model.Artifact{{Name: secret.RestrictedName("same.fastq.gz", "file-2")}}},
	}}
	plan := planFiles(decl, Options{Dir: secret.NewName("/study")})
	var refused *NameError
	for _, p := range plan {
		if !errors.As(p.file.Err, &refused) || refused.Severity() != model.Blocking || !strings.Contains(refused.Error(), "more than once") {
			t.Fatalf("%s: %v", p.file.Name, p.file.Err)
		}
	}
}

func TestRunWithAnUnpairedFileKeepsItsPairInTheSamplesheet(t *testing.T) {
	s := newStudy(t)
	s.ena.AddRun("PRJEB0001", "SRR0000004", "PAIRED",
		enafake.File{Base: "SRR0000004.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000004", 1, 30, 'T'))},
		enafake.File{Base: "SRR0000004_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000004", 9, 50, 'A'))},
		enafake.File{Base: "SRR0000004_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000004", 9, 50, 'C'))})
	res := s.get(false)
	if len(res.Entries) != 1 || res.Entries[0].Fastq2 == nil || !strings.HasSuffix(res.Entries[0].Fastq1.String(), "_1.fastq.gz") {
		t.Fatalf("entries %+v", res.Entries)
	}
	if len(res.Excluded) != 1 || !strings.Contains(res.Excluded[0].Reason, "SRR0000004.fastq.gz is not") || strings.Contains(res.Excluded[0].Reason, "incomplete") {
		t.Fatalf("excluded %+v", res.Excluded)
	}
	lock, _ := s.file("colligo.lock")
	if !strings.Contains(lock, "SRR0000004.fastq.gz ") {
		t.Fatalf("the unpaired file is not in the lock:\n%s", lock)
	}
}

func TestAllFilesDoneButARunThatDisagreesWithTheSourceIsNotComplete(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	s.singleRun("SRR0000002", 15)
	s.ena.Declare("SRR0000002", "base_count", "999")
	res := s.get(false)
	for _, f := range res.Files {
		if f.Status != model.StatusDone || f.Err != nil {
			t.Fatalf("%s: %s %v", f.Name, f.Status, f.Err)
		}
	}
	if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("complete %v, exit %d", res.Complete, res.ExitCode(false))
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("a samplesheet was written for a study whose run disagrees with the source")
	}
	res = s.get(true)
	sheet, _ := s.file(SamplesheetName)
	if strings.Contains(sheet, "SRR0000002") || !strings.Contains(sheet, "SRR0000001,") {
		t.Fatalf("permissive samplesheet:\n%s", sheet)
	}
	if len(res.Excluded) != 1 || res.Excluded[0].Run != "SRR0000002" || !strings.Contains(res.Excluded[0].Reason, "does not match") {
		t.Fatalf("excluded %+v", res.Excluded)
	}
}

func TestStudyThatListsNoFileIsNeverComplete(t *testing.T) {
	s := newStudy(t)
	s.ena.AddRun("PRJEB0001", "SRR0000005", "SINGLE")
	res := s.get(false)
	if res.Complete || len(res.Files) != 0 || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK {
		t.Fatalf("complete %v, %d files, exit %d / %d", res.Complete, len(res.Files), res.ExitCode(false), res.ExitCode(true))
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("a samplesheet was written for a study with no file")
	}
}

func TestNeedIsWhatNoFinalNameAndNoPartHoldsYet(t *testing.T) {
	mem := fsfake.NewMem()
	decl := verifier.Declaration{Samples: []model.Sample{{Accession: "SRR1", Artifacts: []model.Artifact{
		{Name: secret.NewName("a.fastq.gz"), Size: 1000},
		{Name: secret.NewName("b.fastq.gz"), Size: 500},
		{Name: secret.NewName("c.fastq.gz"), Size: 200},
		{Name: secret.NewName("of-no-declared-size.fastq.gz")},
	}}}}
	mem.Put(fsaccess.Path(secret.NewName("/study/a.fastq.gz.part").Raw), make([]byte, 300))
	mem.Put(fsaccess.Path(secret.NewName("/study/b.fastq.gz").Raw), make([]byte, 500))
	need, files, err := stillToWrite(mem, planFiles(decl, Options{Dir: secret.NewName("/study")}))
	if err != nil || need != 700+200 || files != 3 {
		t.Fatalf("need %d in %d files, %v", need, files, err)
	}
}

func TestPlanRefusesAnUnsafeNameFromTheSource(t *testing.T) {
	decl := verifier.Declaration{Samples: []model.Sample{{Accession: "SRR1", Artifacts: []model.Artifact{
		{Name: secret.NewName("../escape.fastq.gz")}, {Name: secret.RestrictedName("../escape.fastq.gz", "file-2")}, {Name: secret.NewName("ok.fastq.gz")},
	}}}}
	plan := planFiles(decl, Options{Dir: secret.NewName("/study")})
	var refused, hidden *NameError
	if !errors.As(plan[0].file.Err, &refused) || !errors.As(plan[1].file.Err, &hidden) || plan[2].file.Err != nil {
		t.Fatalf("errors %v / %v / %v", plan[0].file.Err, plan[1].file.Err, plan[2].file.Err)
	}
	if hidden.Reason != refused.Reason || strings.Contains(hidden.Error(), "escape") {
		t.Errorf("a restricted name is refused with %q", hidden)
	}
}

func TestRunOfTwoPairsHasNoLineInTheSamplesheet(t *testing.T) {
	var files []File
	for _, base := range []string{"S_1_001.fastq.gz", "S_2_001.fastq.gz", "S_1_002.fastq.gz", "S_2_002.fastq.gz"} {
		files = append(files, File{Declared: model.Artifact{Name: secret.NewName(base)}, Name: secret.NewName("/study/" + base)})
	}
	entry, note := entryOf("SRR1", files)
	if entry != nil || !strings.Contains(note, "do not form one pair") {
		t.Fatalf("entry %+v, note %q", entry, note)
	}
}

func TestInvalidDownloadIsReportedByItsFailedCheckInEveryRun(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	plain := enafake.FASTQ("SRR0000003", 20, 50, 'A')
	s.ena.AddRun("PRJEB0001", "SRR0000003", "SINGLE", enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, plain[:len(plain)-30])})
	for run := 1; run <= 2; run++ {
		requests := len(s.ena.Requests())
		res := s.get(true)
		var invalid *verifier.FileReport
		for _, f := range res.Report.Files {
			if strings.HasSuffix(f.Name.String(), "SRR0000003.fastq.gz") {
				invalid = f
			}
		}
		if invalid == nil || invalid.Status != verifier.StatusInvalid || !failedAssertion(invalid.Assertions, diagnoses.StructureInvalid) {
			t.Fatalf("run %d: report of the invalid file %+v", run, invalid)
		}
		if failedRun(res.Report, "SRR0000003", diagnoses.SourceFileMissing) {
			t.Fatalf("run %d: a downloaded invalid file is reported as missing", run)
		}
		if len(res.Excluded) != 1 || !strings.Contains(res.Excluded[0].Reason, "fails its checks") {
			t.Fatalf("run %d: excluded %+v", run, res.Excluded)
		}
		if lock, _ := s.file("colligo.lock"); strings.Contains(lock, "SRR0000003") || !strings.Contains(lock, "SRR0000001_1") {
			t.Fatalf("run %d: lock:\n%s", run, lock)
		}
		if run == 2 && len(s.ena.Requests()) != requests {
			t.Fatal("the second run requested a file again")
		}
	}
}

func failedAssertion(as []model.Assertion, id string) bool {
	for _, a := range as {
		if a.ID == id && !a.Passed && !a.Skipped {
			return true
		}
	}
	return false
}

func TestInvalidFileNeverEntersTheLock(t *testing.T) {
	mem := fsfake.NewMem()
	root := strings.Repeat("ab", 32)
	good, bad := secret.NewName("/study/good.fastq.gz"), secret.NewName("/study/bad.fastq.gz")
	diverged := secret.NewName("/study/diverged.fastq.gz")
	r := Result{
		Files: []File{
			{Declared: model.Artifact{Name: secret.NewName("good.fastq.gz")}, Name: good, Status: model.StatusDone, Facts: &facts.Result{}},
			{Declared: model.Artifact{Name: secret.NewName("bad.fastq.gz")}, Name: bad, Status: model.StatusDone, Facts: &facts.Result{}},
			{Declared: model.Artifact{Name: secret.NewName("diverged.fastq.gz")}, Name: diverged, Status: model.StatusInvalid, Facts: &facts.Result{}},
		},
		Report: verifier.Report{Files: []*verifier.FileReport{
			{Name: good, Status: verifier.StatusVerified, BLAKE3: root},
			{Name: bad, Status: verifier.StatusInvalid, BLAKE3: root},
			{Name: diverged, Status: verifier.StatusVerified, BLAKE3: root},
		}},
	}
	if err := settleOutputs(Options{Dir: secret.NewName("/study"), FS: mem, Permissive: true}, &r); err != nil {
		t.Fatal(err)
	}
	lock, _ := mem.View(fsaccess.Path(secret.NewName("/study/colligo.lock").Raw))
	if !strings.Contains(string(lock), "good.fastq.gz") || strings.Contains(string(lock), "bad.fastq.gz") || strings.Contains(string(lock), "diverged") {
		t.Fatalf("lock:\n%s", lock)
	}
}

func cleanReport() verifier.Report {
	return verifier.Report{Files: []*verifier.FileReport{{Name: secret.NewName("/study/a.fastq.gz"), Status: verifier.StatusVerified}}}
}

func TestFileThatIsNotDoneIsBlockingWhateverTheReportSays(t *testing.T) {
	r := Result{Files: []File{{Status: model.StatusFailed}}, Report: cleanReport()}
	if r.Report.ExitCode(false) != verifier.ExitOK {
		t.Fatalf("the report alone exits %d", r.Report.ExitCode(false))
	}
	if r.ExitCode(false) != verifier.ExitIncomplete || r.ExitCode(true) != verifier.ExitOK || complete(r) {
		t.Fatalf("exit %d / %d, complete %v", r.ExitCode(false), r.ExitCode(true), complete(r))
	}
}

func TestRunWithAFileThatFailsItsChecksHasNoLine(t *testing.T) {
	name := secret.NewName("/study/SRR1.fastq.gz")
	decl := verifier.Declaration{Samples: []model.Sample{{Accession: "SRR1"}}}
	r := Result{
		Files:  []File{{Run: "SRR1", Declared: model.Artifact{Name: secret.NewName("SRR1.fastq.gz")}, Name: name, Status: model.StatusDone, Facts: &facts.Result{}}},
		Report: verifier.Report{Files: []*verifier.FileReport{{Name: name, Status: verifier.StatusInvalid}}},
	}
	got, excluded := entries(decl, r)
	if len(got) != 0 || len(excluded) != 1 || !strings.Contains(excluded[0].Reason, "fails a check") {
		t.Fatalf("entries %+v, excluded %+v", got, excluded)
	}
}

func TestTheLinesOfTheSamplesheetAreInTheOrderOfTheNumberOfTheSample(t *testing.T) {
	runs := []model.Sample{
		{Accession: "SRR9999997"},
		{Accession: "SRR9999998", GEOSample: "GSM10000000"},
		{Accession: "SRR9999999", GEOSample: "GSM9999999"},
		{Accession: "SRR10000000", GEOSample: "GSM10000000"},
	}
	file := func(run string) secret.Name { return secret.NewName("/study/" + run + ".fastq.gz") }
	var r Result
	for _, run := range runs {
		r.Files = append(r.Files, File{Run: run.Accession, Declared: model.Artifact{Name: secret.NewName(run.Accession + ".fastq.gz")}, Name: file(run.Accession), Status: model.StatusDone})
		r.Report.Files = append(r.Report.Files, &verifier.FileReport{Name: file(run.Accession), Status: verifier.StatusVerified})
	}
	for _, c := range []struct {
		asked string
		want  []samplesheet.Entry
	}{
		{"PRJNA1", []samplesheet.Entry{
			{Sample: "SRR9999997", Fastq1: file("SRR9999997")},
			{Sample: "SRR9999998", Fastq1: file("SRR9999998")},
			{Sample: "SRR9999999", Fastq1: file("SRR9999999")},
			{Sample: "SRR10000000", Fastq1: file("SRR10000000")},
		}},
		{"GSE1", []samplesheet.Entry{
			{Sample: "GSM9999999", Fastq1: file("SRR9999999")},
			{Sample: "SRR9999997", Fastq1: file("SRR9999997")},
			{Sample: "GSM10000000", Fastq1: file("SRR9999998")},
			{Sample: "GSM10000000", Fastq1: file("SRR10000000")},
		}},
	} {
		got, excluded := entries(verifier.Declaration{Accession: c.asked, Samples: runs}, r)
		if len(excluded) != 0 || !slices.Equal(got, c.want) {
			t.Errorf("%s: lines %+v and excluded %+v, want %+v", c.asked, got, excluded, c.want)
		}
	}
}

func TestOutputsSurviveAPowerLossOnceWritten(t *testing.T) {
	mem := fsfake.NewMem()
	name := secret.NewName("/study/samplesheet.csv")
	if err := writeAtomically(mem, name, []byte("sample,fastq_1,fastq_2,strandedness\n")); err != nil {
		t.Fatal(err)
	}
	mem.PowerLoss()
	if data, ok := mem.Content(fsaccess.Path(name.Raw)); !ok || string(data) != "sample,fastq_1,fastq_2,strandedness\n" {
		t.Fatalf("after a power loss: %q, %v", data, ok)
	}
}

func TestProgressCountsTheBytesWrittenAgainstWhatWasStillToWrite(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	var mu sync.Mutex
	var last, total int64
	res, err := Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{
		Dir: secret.NewName("/study"), FS: s.mem,
		Progress: func(done, need int64) { mu.Lock(); last, total = max(last, done), need; mu.Unlock() },
	})
	if err != nil || !res.Complete {
		t.Fatalf("complete %v, %v", res.Complete, err)
	}
	var declared int64
	for _, f := range res.Files {
		declared += f.Declared.Size
	}
	if total != declared || last != declared {
		t.Fatalf("progress %d of %d, declared %d", last, total, declared)
	}
}

func TestInterruptedGetWritesNothingAndSaysSo(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 20)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Get(ctx, s.net, s.declaration("PRJEB0001"), Options{Dir: secret.NewName("/study"), FS: s.mem})
	if !errors.Is(err, context.Canceled) || res.Complete || len(res.Written) != 0 {
		t.Fatalf("complete %v, written %d, %v", res.Complete, len(res.Written), err)
	}
	if _, ok := s.mem.Content(fsaccess.Path(secret.NewName("/study/samplesheet.csv").Raw)); ok {
		t.Fatal("an interrupted get wrote a samplesheet")
	}
}

func TestAFileThatCannotBeRecordedEndsTheRun(t *testing.T) {
	s := newStudy(t)
	s.pairedRun("SRR0000001", 10)
	noRoom := errors.New("no room for its record")
	res, err := Get(context.Background(), s.net, s.declaration("PRJEB0001"), Options{
		Dir: secret.NewName("/study"), FS: s.mem, Finished: func(File) error { return noRoom },
	})
	if !errors.Is(err, noRoom) || res.Complete || len(res.Written) != 0 {
		t.Fatalf("complete %v, wrote %v, error %v", res.Complete, res.Written, err)
	}
}

func TestARunWithoutFilesIsBlockingAndLeftOutOfTheSamplesheet(t *testing.T) {
	s := newStudy(t)
	s.singleRun("SRR0000002", 15)
	s.ena.AddRun("PRJEB0001", "ERR0000009", "SINGLE")
	res := s.get(false)
	if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || len(res.Empty) != 1 || res.Empty[0] != "ERR0000009" {
		t.Fatalf("complete %v, exit %d, empty %v: a run the source declares without files is never complete", res.Complete, res.ExitCode(false), res.Empty)
	}
	if _, ok := s.file(SamplesheetName); ok {
		t.Fatal("a samplesheet was written for a study with a run that has no file")
	}
	if len(res.Excluded) != 1 || res.Excluded[0].Run != "ERR0000009" || res.Excluded[0].Reason != NoFileListed {
		t.Fatalf("excluded %+v", res.Excluded)
	}
	res = s.get(true)
	if res.Complete || res.ExitCode(true) != verifier.ExitOK || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Fatalf("complete %v, exit %d / %d", res.Complete, res.ExitCode(true), res.ExitCode(false))
	}
	sheet, _ := s.file(SamplesheetName)
	lock, _ := s.file("colligo.lock")
	if !strings.Contains(sheet, "SRR0000002,") || strings.Contains(sheet, "ERR0000009") || strings.Contains(lock, "ERR0000009") {
		t.Fatalf("permissive samplesheet:\n%s\nlock:\n%s", sheet, lock)
	}
}
