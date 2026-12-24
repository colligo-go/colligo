package fetch

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/transport"
)

func (s *study) interruptAfterAGroup(t *testing.T, data []byte) {
	t.Helper()
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: data})
	reached, resume := s.ena.Pause("SRR0000002", single, 9<<20)
	defer resume()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, run := s.open()
	first := s.start(ctx, run, "PRJEB0001")
	<-reached
	deadline := time.Now().Add(60 * time.Second)
	for verified := 0; verified == 0; time.Sleep(5 * time.Millisecond) {
		if err := s.query(`SELECT count(*) FROM file_groups WHERE state = 'verified'`).Scan(&verified); err != nil || time.Now().After(deadline) {
			t.Fatalf("no group was verified in time (%v)", err)
		}
	}
	cancel()
	if got := <-first; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("the interrupted fetch: %v", got.err)
	}
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAFileReplacedWhileItDownloadedIsDownloadedByTheNextFetch(t *testing.T) {
	s := newStudy(t)
	s.interruptAfterAGroup(t, enafake.Large(t, "SRR0000002", 2))
	fresh := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 31, 70, 'T'))
	s.reupload(single, fresh)

	res, err := s.run(s.enaRequest("PRJEB0001"))
	var why *ReplacedError
	var resized *downloader.SizeChangedError
	var swapped *transport.SupersededError
	if err != nil || res.Complete || len(res.Files) != 1 || res.Files[0].Status != model.StatusSuperseded || !errors.As(res.Files[0].Err, &why) {
		t.Fatalf("the fetch that finds the file replaced: complete %v (%v) %+v", res.Complete, err, res.Files)
	}
	if !errors.As(why, &resized) && !errors.As(why, &swapped) {
		t.Errorf("it does not say what changed: %v", why)
	}
	if !strings.Contains(why.Error(), "the next colligo fetch downloads the new one beside it") {
		t.Errorf("message: %v", why)
	}
	kept := s.disk(t, "ena/PRJEB0001/"+single+".part")

	res, err = s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || res.ExitCode(false) != 0 {
		t.Fatalf("the next fetch: complete %v (%v) %+v", res.Complete, err, res.Files)
	}
	rows := s.rows(t)
	if len(rows) != 2 {
		t.Fatalf("%d rows for one file replaced once", len(rows))
	}
	i := slices.IndexFunc(rows, func(r fileRow) bool { return r.status == "done" })
	if i < 0 || rows[1-i].status != "superseded" || rows[i].supersedes != rows[1-i].id {
		t.Fatalf("rows %+v", rows)
	}
	if rel := subdirOf(rows[i].id); rows[i].path != rel || !bytes.Equal(s.disk(t, rel), fresh) {
		t.Errorf("the new file is at %s, want %s with the content of the source now", rows[i].path, rel)
	}
	if !bytes.Equal(s.disk(t, "ena/PRJEB0001/"+single+".part"), kept) || len(kept) == 0 {
		t.Error("what had arrived of the old file changed")
	}
	requests := len(s.ena.Requests())
	if res, err = s.run(s.enaRequest("PRJEB0001")); err != nil || !res.Complete || len(s.ena.Requests()) != requests || len(s.rows(t)) != 2 {
		t.Errorf("a fetch with nothing left to do: complete %v (%v), %d new requests, %d rows", res.Complete, err, len(s.ena.Requests())-requests, len(s.rows(t)))
	}
}

func TestAFileServedWithAnotherSizeIsAskedForAgainUnderTheSameRow(t *testing.T) {
	s := newStudy(t)
	declared, served := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G')), enafake.Gzip(t, enafake.FASTQ("SRR0000002", 90, 70, 'T'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: declared})
	s.ena.Replace("SRR0000002", single, served)
	for _, fetch := range []string{"first", "second"} {
		res, err := s.run(s.enaRequest("PRJEB0001"))
		var size *downloader.DeclaredSizeError
		if err != nil || res.Complete || res.Files[0].Status != model.StatusFailed || !errors.As(res.Files[0].Err, &size) {
			t.Fatalf("%s fetch: complete %v (%v) %+v", fetch, res.Complete, err, res.Files)
		}
	}
	s.reupload(single, served)
	res, err := s.run(s.enaRequest("PRJEB0001"))
	if err != nil || !res.Complete || len(s.rows(t)) != 1 || !bytes.Equal(s.disk(t, "ena/PRJEB0001/"+single), served) {
		t.Fatalf("once the source declares what it serves: complete %v (%v), %d rows, %+v", res.Complete, err, len(s.rows(t)), res.Files)
	}
}
