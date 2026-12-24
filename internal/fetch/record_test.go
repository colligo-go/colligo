package fetch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

type fetched struct {
	res Result
	err error
}

func (s *study) start(ctx context.Context, run *store.Run, accession string) <-chan fetched {
	out := make(chan fetched, 1)
	go func() {
		res, err := Fetch(ctx, run, s.net, s.enaRequest(accession), Options{Root: secret.NewName(s.root), Jobs: 1})
		out <- fetched{res, err}
	}()
	return out
}

func TestEachFileIsRecordedAsSoonAsItIsDone(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	reached, resume := s.ena.Pause("SRR0000002", single, 0)
	defer resume()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, run := s.open()
	first := s.start(ctx, run, "PRJEB0001")
	<-reached
	cancel()
	got := <-first
	if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("the interrupted fetch: %v", got.err)
	}
	if err := run.End(4); err != nil {
		t.Fatal(err)
	}
	var done, rooted, based, withFacts int
	if err := s.query(`SELECT count(*), count(blake3_root), count(verified_mtime), count((SELECT 1 FROM facts WHERE root = f.blake3_root LIMIT 1)) FROM files f WHERE status = 'done'`).Scan(&done, &rooted, &based, &withFacts); err != nil {
		t.Fatal(err)
	}
	if done != 2 || rooted != 2 || based != 2 || withFacts != 2 {
		t.Fatalf("%d files done when the fetch was interrupted, %d with a root, %d with a baseline, %d with facts", done, rooted, based, withFacts)
	}
}

type interruptsAt struct {
	message string
	cancel  context.CancelFunc
}

func (i interruptsAt) Debug(message string, _ ...logf.Field) {
	if message == i.message {
		i.cancel()
	}
}

func (interruptsAt) Warn(string, ...logf.Field) {}

func TestAFileDoneAtTheMomentOfAnInterruptionIsRecorded(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, run := s.open()
	_, err := Fetch(ctx, run, s.net, s.enaRequest("PRJEB0001"), Options{Root: secret.NewName(s.root), Jobs: 1, Logger: interruptsAt{"file finished", cancel}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted fetch: %v", err)
	}
	var done, based int
	if err := s.query(`SELECT count(*), count(verified_mtime) FROM files WHERE status = 'done'`).Scan(&done, &based); err != nil {
		t.Fatal(err)
	}
	if done != 1 || based != 1 {
		t.Fatalf("%d files done when the fetch was interrupted, %d with a baseline", done, based)
	}
}

func TestTheBaselineIsTheOneOfTheReadThatVerifiedTheFile(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	reached, resume := s.ena.Pause("SRR0000002", single, 0)
	defer resume()
	_, run := s.open()
	first := s.start(context.Background(), run, "PRJEB0001")
	<-reached
	rel := "ena/PRJEB0001/SRR0000001_1.fastq.gz"
	path := filepath.Join(s.root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[40] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	resume()
	if got := <-first; got.err != nil || !got.res.Complete {
		t.Fatalf("complete %v (%v)", got.res.Complete, got.err)
	}
	now, err := store.StatBaseline(secret.NewName(path))
	if err != nil {
		t.Fatal(err)
	}
	if recorded, _ := s.baseline(rel); recorded == now || recorded.MTime == "" {
		t.Fatalf("a change made after the read is in the baseline %+v, so verify would never read the file", recorded)
	}
	if untouched, _ := s.baseline("ena/PRJEB0001/SRR0000001_2.fastq.gz"); untouched.MTime == "" {
		t.Fatal("the other file has no baseline")
	}
}

func TestTwoStudiesNeverDownloadTheSameExperimentAtTheSameTime(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	reached, resume := s.ena.Pause("SRR0000002", single, 0)
	defer resume()
	_, run := s.open()
	first := s.start(context.Background(), run, "PRJEB0001")
	<-reached
	other := *s
	other.db = secret.NewName(filepath.Join(s.root, "other.db"))
	requests := len(s.ena.Requests())
	_, err := other.run(other.enaRequest("PRJEB0001"))
	var busy *acquire.BusyError
	if !errors.As(err, &busy) || busy.Severity() != model.Blocking || !strings.Contains(err.Error(), filepath.Join("ena", "PRJEB0001")) {
		t.Fatalf("a second study fetched into the same directory: %v", err)
	}
	if n := len(s.ena.Requests()); n != requests {
		t.Fatalf("the refused fetch requested %d files", n-requests)
	}
	resume()
	if got := <-first; got.err != nil || !got.res.Complete {
		t.Fatalf("the first fetch: complete %v (%v)", got.res.Complete, got.err)
	}
	if res, err := other.run(other.enaRequest("PRJEB0001")); err != nil || res.Complete {
		t.Fatalf("after the first ended, the files are there and not of this study: complete %v (%v)", res.Complete, err)
	}
}
