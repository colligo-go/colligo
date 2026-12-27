package fetch

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/source"
)

type summed struct {
	source.Source
	publishes *string
}

func (s summed) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched, err := s.Source.Fetch(ctx, accession)
	for _, sample := range fetched.Samples {
		for i := range sample.Artifacts {
			sample.Artifacts[i].Size, sample.Artifacts[i].MD5, sample.Artifacts[i].BSDSum = 0, "", *s.publishes
		}
	}
	return fetched, err
}

func bsdSumOf(t *testing.T, data []byte) string {
	t.Helper()
	res, err := facts.Compute(context.Background(), bytes.NewReader(data), facts.Options{ComputeBSDSum: true})
	if err != nil {
		t.Fatal(err)
	}
	return res.BSDSum()
}

func TestAFileThatOnlyItsBSDSumTellsFromTheNewOneIsSuperseded(t *testing.T) {
	s := newStudy(t)
	old, fresh := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G')), enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'T'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: old})
	published := bsdSumOf(t, old)
	req := s.enaRequest("PRJEB0001")
	req.Source = summed{req.Source, &published}
	for _, what := range []string{"downloaded", "read again"} {
		if res, err := s.run(req); err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
			t.Fatalf("%s: complete %v (%v)", what, res.Complete, err)
		}
	}
	if res, err := s.askAgain(req); err != nil || !res.Complete {
		t.Fatalf("nothing changed: complete %v (%v)", res.Complete, err)
	}
	if got := discrepancies(t, s); len(got) != 0 {
		t.Fatalf("nothing changed, and the study has %q", got)
	}

	s.ena.Swap("SRR0000002", single, fresh)
	was := published
	published = bsdSumOf(t, fresh)
	res, err := s.askAgain(req)
	var swapped *SwappedError
	if err != nil || res.Complete || len(res.Files) != 1 || !errors.As(res.Files[0].Err, &swapped) || !slices.Equal(swapped.Changes, []store.Change{{Field: "bsd_sum", Recorded: was, Declared: published}}) {
		t.Fatalf("the recheck: complete %v, files %+v (%v)", res.Complete, res.Files, err)
	}
	if got, want := s.openRows(), []string{"swapped_bsd_sum " + published + " " + was + " blocking"}; !slices.Equal(got, want) {
		t.Errorf("open %q, want %q", got, want)
	}
	if res, err := s.run(req); err != nil || len(res.Files) != 2 || res.Files[0].Status != model.StatusSuperseded || res.Files[1].Status != model.StatusDone || res.Files[1].Facts.BSDSum() != published {
		t.Fatalf("the fetch: files %+v (%v)", res.Files, err)
	}
	if rows := s.rows(t); len(rows) != 2 || !bytes.Equal(s.disk(t, rows[0].path), old) || !bytes.Equal(s.disk(t, rows[1].path), fresh) {
		t.Errorf("rows %+v: the old file stays where it is, and the new one is beside it", rows)
	}
	if res, err := s.run(req); err != nil || !res.Complete {
		t.Errorf("after the swap: complete %v (%v)", res.Complete, err)
	}
}

func TestADoneFileOfASourceThatBeganToPublishABSDSumIsHeldToIt(t *testing.T) {
	s := newStudy(t)
	data := enafake.Gzip(t, enafake.FASTQ("SRR0000002", 30, 70, 'G'))
	s.ena.AddRun("PRJEB0001", "SRR0000002", "SINGLE", enafake.File{Base: single, Data: data})
	published := ""
	req := s.enaRequest("PRJEB0001")
	req.Source = summed{req.Source, &published}
	if res, err := s.run(req); err != nil || !res.Complete {
		t.Fatalf("without a sum: complete %v (%v)", res.Complete, err)
	}
	published = "00001 1"
	if res, err := s.askAgain(req); err != nil || !res.Complete {
		t.Errorf("a recheck reads no file, so it has nothing to compare: complete %v (%v)", res.Complete, err)
	}
	var recheck *downloader.RecheckError
	if res, err := s.run(req); err != nil || res.Complete || len(res.Files) != 1 || !errors.As(res.Files[0].Err, &recheck) {
		t.Errorf("another sum: complete %v, files %+v (%v)", res.Complete, res.Files, err)
	}
	published = bsdSumOf(t, data)
	if res, err := s.run(req); err != nil || !res.Complete || res.Files[0].Facts.BSDSum() != published {
		t.Errorf("its sum: complete %v (%v)", res.Complete, err)
	}
	if got := s.openRows(); len(got) != 0 {
		t.Errorf("open %q", got)
	}
}
