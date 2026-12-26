package fetch

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
)

type fileRow struct {
	id, status, path, supersedes, md5, root, url string
	run                                          int64
}

func (s *study) reader(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(s.root, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (s *study) rows(t *testing.T) []fileRow {
	t.Helper()
	db := s.reader(t)
	rows, err := db.Query(`SELECT id, status, path, coalesce(supersedes, ''), coalesce(md5_expected, ''), coalesce(blake3_root, ''), url,
		coalesce((SELECT run_id FROM file_events WHERE file_id = files.id AND to_status = 'superseded'), 0)
		FROM files ORDER BY created_at, rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []fileRow
	for rows.Next() {
		var r fileRow
		if err := rows.Scan(&r.id, &r.status, &r.path, &r.supersedes, &r.md5, &r.root, &r.url, &r.run); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (s *study) disk(t *testing.T, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (s *study) lastRun(t *testing.T) int64 {
	t.Helper()
	var id int64
	if err := s.query(`SELECT max(id) FROM tool_runs`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func openSwaps(t *testing.T, s *study) []string {
	t.Helper()
	var out []string
	rows, err := s.reader(t).Query(`SELECT field || ' ' || resolved FROM discrepancies WHERE field LIKE 'swapped_%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func subdirOf(id string) string { return "ena/PRJEB0001/" + id[:8] + "/" + single }

func TestASwappedDoneFileIsSupersededAndTheNewOneDownloadedBesideIt(t *testing.T) {
	s := newStudy(t)
	old := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: old})
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("first fetch complete %v (%v)", res.Complete, err)
	}
	first := s.rows(t)[0]
	fresh := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T'))
	s.reupload(single, fresh)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK {
		t.Fatalf("complete %v code %d, permissive %d: the run that finds a swap is blocking, even with the new file done", res.Complete, res.ExitCode(false), res.ExitCode(true))
	}
	rows := s.rows(t)
	if len(rows) != 2 {
		t.Fatalf("rows %+v: the swap is a new row", rows)
	}
	was, now := rows[0], rows[1]
	endpoint, err := secret.NewEndpoint(first.url)
	if err != nil {
		t.Fatal(err)
	}
	wantID := string(store.FileIDFor(store.SampleIDFor("PRJEB0001", "SRR0000002"), endpoint, store.FileID(first.id)))
	switch {
	case was.id != first.id || was.status != "superseded" || was.path != first.path || was.root != first.root || was.md5 != md5Of(old):
		t.Fatalf("old row %+v, was %+v: it is superseded and keeps its root, path and declaration", was, first)
	case was.run != s.lastRun(t):
		t.Fatalf("done → superseded recorded by run %d, want %d", was.run, s.lastRun(t))
	case now.id != wantID || now.supersedes != first.id || now.status != "done" || now.md5 != md5Of(fresh) || now.path != subdirOf(now.id):
		t.Fatalf("new row %+v, want id %s superseding %s at %s", now, wantID, first.id, subdirOf(wantID))
	}
	if !bytes.Equal(s.disk(t, was.path), old) {
		t.Fatal("the superseded file changed on disk")
	}
	if !bytes.Equal(s.disk(t, now.path), fresh) {
		t.Fatal("the new file is not the one the source serves")
	}
	if requests := s.ena.Requests(); len(requests) != 1 {
		t.Fatalf("file requests %v: only the new file is downloaded", requests)
	}
	var swapped *SwappedError
	if len(res.Files) != 2 || res.Files[0].Status != model.StatusSuperseded || !errors.As(res.Files[0].Err, &swapped) || res.Files[1].Status != model.StatusDone || res.Files[1].Err != nil {
		t.Fatalf("files %+v: the old file is superseded and reports the swap, the new one is done", res.Files)
	}
	msg := swapped.Error()
	for _, want := range []string{"swapped", md5Of(fresh), md5Of(old), filepath.FromSlash(was.path), filepath.FromSlash(now.path), "must run again"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q does not say %q", msg, want)
		}
	}
	if got, want := openSwaps(t, s), []string{"swapped_size 1", "swapped_md5 1"}; len(fresh) == len(old) && strings.Join(got, ",") != "swapped_md5 1" || len(fresh) != len(old) && strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("swapped discrepancies %q: recorded and resolved once the new file is done", got)
	}
	if res.Report.Source == nil || res.Report.ExitCode(false) != verifier.ExitOK || len(res.Report.Files) != 1 || res.Report.Files[0].Name.String() != res.Files[1].Name.String() {
		t.Fatalf("report %+v: the run is judged again over the file the source declares now, whose 31 reads match the new base_count", res.Report.Files)
	}
}

func TestTheRunAfterASwapIsCompleteAndTheSetUnchanged(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("first fetch complete %v (%v)", res.Complete, err)
	}
	s.ena.Swap("SRR0000001", "SRR0000001_1.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'T')))
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || res.Complete || res.SetChanged != nil {
		t.Fatalf("the swap: complete %v set %+v (%v)", res.Complete, res.SetChanged, err)
	}
	requests := len(s.ena.Requests())
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK || res.SetChanged != nil {
		t.Fatalf("the run after: complete %v code %d set %+v (%v) files %+v", res.Complete, res.ExitCode(false), res.SetChanged, err, res.Files)
	}
	if len(res.Files) != 3 || len(s.ena.Requests()) != requests {
		t.Fatalf("files %d, requests %v: the run after reads the three files the source declares and requests none", len(res.Files), s.ena.Requests()[requests:])
	}
	var open int
	if err := s.query(`SELECT count(*) FROM discrepancies WHERE resolved = 0`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d discrepancies open (%v)", open, err)
	}
	pairs := 0
	for _, f := range res.Report.Files {
		for _, a := range f.Assertions {
			if a.ID == "pair_order" && a.Passed {
				pairs++
			}
		}
	}
	if pairs != 2 {
		t.Fatalf("pair_order passed on %d mates: the new R1 in its own directory still pairs with R2", pairs)
	}
}

func TestASwapThatBreaksAPairIsFoundInTheFilesTheStudyHoldsNow(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete {
		t.Fatalf("first fetch complete %v (%v)", res.Complete, err)
	}
	s.ena.Swap("SRR0000001", "SRR0000001_2.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000001", 39, 50, 'T')))
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil {
		t.Fatal(err)
	}
	var fresh string
	if err := s.query(`SELECT path FROM files WHERE supersedes IS NOT NULL`).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	fresh = strings.TrimPrefix(fresh, "ena/PRJEB0001/")
	want := []string{"SRR0000001_1.fastq.gz pair_count 40 39 blocking", fresh + " pair_count 40 39 blocking"}
	slices.Sort(want)
	if got := s.openChecks(t); !slices.Equal(got, want) || len(res.Failures()) != 2 {
		t.Fatalf("open %q, want %q; failures %+v", got, want, res.Failures())
	}
}

func TestASecondSwapSupersedesTheFileThatReplacedTheFirst(t *testing.T) {
	s := newStudy(t)
	versions := [][]byte{
		enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G')),
		enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T')),
		enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'C')),
	}
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: versions[0]})
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	for _, v := range versions[1:] {
		s.ena.Swap("SRR0000002", single, v)
		if res, err := s.run(s.enaRequest("PRJEB0001")); err != nil || res.ExitCode(false) != verifier.ExitIncomplete {
			t.Fatalf("swap: code %d (%v)", res.ExitCode(false), err)
		}
	}
	rows := s.rows(t)
	if len(rows) != 3 {
		t.Fatalf("rows %+v", rows)
	}
	for i, r := range rows {
		status := "superseded"
		if i == 2 {
			status = "done"
		}
		switch {
		case r.status != status:
			t.Fatalf("row %d status %s, want %s", i, r.status, status)
		case i > 0 && (r.supersedes != rows[i-1].id || r.path != subdirOf(r.id)):
			t.Fatalf("row %d %+v: it supersedes row %d from a directory of its own", i, r, i-1)
		case !bytes.Equal(s.disk(t, r.path), versions[i]):
			t.Fatalf("row %d: the bytes at %s are not version %d", i, r.path, i)
		}
	}
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || len(res.Files) != 1 || res.Files[0].Name.String() != filepath.Join(s.root, filepath.FromSlash(rows[2].path)) {
		t.Fatalf("the run after: complete %v files %+v (%v)", res.Complete, res.Files, err)
	}
	if got := openSwaps(t, s); strings.Contains(strings.Join(got, ","), " 0") {
		t.Fatalf("swaps still open %q", got)
	}
}

func TestASwapWhoseNewFileFailsKeepsItsRowForTheNextRun(t *testing.T) {
	s := newStudy(t)
	old := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: old})
	if _, err := s.run(s.enaRequest("PRJEB0001")); err != nil {
		t.Fatal(err)
	}
	fresh := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T'))
	s.reupload(single, fresh)
	s.ena.Fail("SRR0000002", single, 404)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || res.ExitCode(false) == verifier.ExitOK {
		t.Fatalf("code %d (%v)", res.ExitCode(false), err)
	}
	rows := s.rows(t)
	if len(rows) != 2 || rows[0].status != "superseded" || rows[1].status == "done" {
		t.Fatalf("rows %+v", rows)
	}
	if got := openSwaps(t, s); strings.Join(got, ",") != "swapped_md5 0" && strings.Join(got, ",") != "swapped_size 0,swapped_md5 0" {
		t.Fatalf("swaps %q: open while the new file is not done", got)
	}
	s.reupload(single, fresh)
	res, err = s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || len(s.rows(t)) != 2 {
		t.Fatalf("the next run: complete %v rows %+v (%v)", res.Complete, s.rows(t), err)
	}
	if got := openSwaps(t, s); strings.Contains(strings.Join(got, ","), " 0") {
		t.Fatalf("swaps %q: resolved once the new file is done", got)
	}
}

func TestSupersedeChildProcess(t *testing.T) {
	address := os.Getenv("COLLIGO_SUPERSEDE_CHILD")
	if address == "" {
		t.Skip("run only as the child of TestAKilledDownloadOfASwappedFileResumesInItsDirectory")
	}
	to, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv("COLLIGO_SUPERSEDE_ROOT")
	st, err := store.Open(context.Background(), secret.NewName(filepath.Join(root, "study.db")), store.WithStudy("test", "public"))
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <accession>"})
	if err != nil {
		t.Fatal(err)
	}
	net := client(t, &http.Client{Transport: stopsWithOneGroupHeld(to, 1)})
	_, err = Fetch(context.Background(), run, net, Request{Source: ena.New(ena.WithTransport(net)), Accession: "SRR0000009", Classification: "public"}, Options{Root: secret.NewName(root), Jobs: 1})
	t.Fatalf("the child was not killed: %v", err)
}

func TestAKilledDownloadOfASwappedFileResumesInItsDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a child process")
	}
	s := newStudy(t)
	base := "SRR0000009.fastq.gz"
	old := enafake.Gzip(t, enafake.FASTQ("SRR0000009", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0009", "SRR0000009", "SINGLE", enafake.File{Base: base, Data: old})
	if res, err := s.run(s.enaRequest("SRR0000009")); err != nil || !res.Complete {
		t.Fatalf("first fetch complete %v (%v)", res.Complete, err)
	}
	fresh := enafake.Large(t, "SRR0000009", 3)
	s.ena.Swap("SRR0000009", base, fresh)

	child := exec.Command(os.Args[0], "-test.run=^TestSupersedeChildProcess$", "-test.v")
	child.Env = append(os.Environ(), "COLLIGO_SUPERSEDE_CHILD="+s.ena.Address(), "COLLIGO_SUPERSEDE_ROOT="+s.root)
	var output bytes.Buffer
	child.Stdout, child.Stderr = &output, &output
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		var verified int
		err := s.query(`SELECT count(*) FROM file_groups g JOIN files f ON f.id = g.file_id WHERE f.supersedes IS NOT NULL AND g.state = 'verified'`).Scan(&verified)
		if err == nil && verified >= 1 {
			break
		}
		if time.Now().After(deadline) {
			child.Process.Kill()
			t.Fatalf("no group of the new file was verified in time:\n%s", output.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := child.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	child.Wait()
	rows := s.rows(t)
	if len(rows) != 2 || rows[0].status != "superseded" || rows[1].status == "done" {
		t.Fatalf("rows after the kill %+v", rows)
	}
	newPath := "ena/SRR0000009/" + rows[1].id[:8] + "/" + base
	if rows[1].path != newPath {
		t.Fatalf("new path %s, want %s", rows[1].path, newPath)
	}
	if info, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(newPath)) + ".part"); err != nil || info.Size() == 0 {
		t.Fatalf("the killed fetch left no .part beside the new file: %v", err)
	}

	st, run := s.open()
	if in := st.Interrupted(); in == nil || in.NotDone != 1 {
		t.Fatalf("the killed fetch was reported as %+v: the superseded file is not a file left to download", in)
	}
	before := len(s.ena.Requests())
	res, err := Fetch(context.Background(), run, s.net, s.enaRequest("SRR0000009"), Options{Root: secret.NewName(s.root), Jobs: 1})
	if err != nil || !res.Complete {
		t.Fatalf("the resumed fetch: complete %v, %v, files %+v", res.Complete, err, res.Files)
	}
	if err := run.End(res.ExitCode(false)); err != nil {
		t.Fatal(err)
	}
	if len(s.ena.Requests()) != before+1 {
		t.Fatalf("the resume made %d requests", len(s.ena.Requests())-before)
	}
	if last := s.ena.Ranges()[before]; !strings.HasPrefix(last, "bytes=") || strings.HasPrefix(last, "bytes=0-") {
		t.Fatalf("the resume asked for %q: it must start after the groups the killed fetch verified", last)
	}
	if md5.Sum(s.disk(t, newPath)) != md5.Sum(fresh) {
		t.Fatal("the new file differs from the source")
	}
	if !bytes.Equal(s.disk(t, rows[0].path), old) {
		t.Fatal("the superseded file changed")
	}
	if got := s.rows(t); len(got) != 2 || got[1].status != "done" {
		t.Fatalf("rows %+v", got)
	}
	if swaps := openSwaps(t, s); strings.Contains(strings.Join(swaps, ","), " 0") {
		t.Fatalf("swaps %q", swaps)
	}
}

func TestOnlyASwappedFileIsSuperseded(t *testing.T) {
	other := errors.New("the file is not a swap")
	res := &Result{Files: []acquire.File{{Name: secret.NewName("/study/a.fastq.gz"), Err: other}}}
	err := (&declaration{}).supersede(context.Background(), nil, nil, Options{}, res, []int{0}, source.Fetched{})
	if !errors.Is(err, other) || !strings.Contains(err.Error(), "only a file the source swapped is superseded") {
		t.Fatalf("%v: a file whose error is not a SwappedError must be refused, not superseded", err)
	}
	if res.Files[0].Status == model.StatusSuperseded {
		t.Fatal("the file was marked superseded")
	}
}
