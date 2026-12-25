package custody

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func emptyStudy(t *testing.T) *study {
	t.Helper()
	root := t.TempDir()
	return &study{t: t, root: root, db: secret.NewName(filepath.Join(root, "study.db"))}
}

func (s *study) adopt(source, experiment, sample, rel string, status model.Status) {
	s.t.Helper()
	ctx := context.Background()
	name := secret.NewName(s.path(rel))
	if err := os.WriteFile(name.String(), enafake.Gzip(s.t, enafake.FASTQ(sample, 10, 50, 'A')), 0o644); err != nil {
		s.t.Fatal(err)
	}
	read, baseline, err := ReadOnce(ctx, name, "fastq", false)
	if err != nil {
		s.t.Fatal(err)
	}
	st, run := s.open("adopt")
	defer st.Close()
	if err := run.SaveSource(ctx, store.Source{ID: source, Classification: "public"}); err != nil {
		s.t.Fatal(err)
	}
	of := store.Sample{Experiment: experiment, Accession: sample, Role: "run"}
	ids, err := run.DeclareAdopted(ctx, store.Experiment{ID: experiment, Source: source, Type: "unknown"}, []store.Sample{of}, []store.AdoptedFile{{Sample: of.ID(), Name: name}})
	if err != nil {
		s.t.Fatal(err)
	}
	if status != model.StatusPending {
		a := store.Adoption{Status: status, Format: "fastq", Read: read, Baseline: baseline}
		if status == model.StatusDone {
			a.MD5 = read.MD5Hex()
		}
		if err := run.SaveAdoption(ctx, ids[0], a); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := run.End(0); err != nil {
		s.t.Fatal(err)
	}
}

func TestTheCustodyOfAnAdoptedFile(t *testing.T) {
	const rel = "x.fastq.gz"
	for name, c := range map[string]struct {
		status  model.Status
		change  func(*study)
		later   time.Duration
		custody Custody
		reason  string
		gone    bool
	}{
		"without a checksum": {model.StatusAdopted, nil, 0, CustodyAdopted, "no checksum was given", false},
		"with its checksum":  {model.StatusDone, nil, 0, CustodyVerified, "", false},
		"read long ago":      {model.StatusAdopted, nil, 48 * time.Hour, CustodyStale, "beyond the window", false},
		"not read yet":       {model.StatusPending, nil, 0, CustodyUnverified, "run the same colligo adopt again", false},
		"gone":               {model.StatusAdopted, func(s *study) { os.Remove(s.path(rel)) }, 0, CustodyStale, "no source can send it again", true},
		"touched":            {model.StatusAdopted, func(s *study) { s.touch(rel) }, 0, CustodyStale, "its stat changed", false},
		"cut when it came": {model.StatusInvalid, func(s *study) {
			s.exec(`INSERT INTO discrepancies (run_id, file_id, field, severity, created_at) SELECT (SELECT max(id) FROM tool_runs), id, 'structure_invalid', 'blocking', '' FROM files`)
		}, 0, CustodyInvalid, "the last adopt found structure_invalid", false},
		"damaged, and verify knew": {model.StatusAdopted, func(s *study) { s.flipKeepingStat(rel, 30); s.verify(Options{Mode: Deep}) }, 0, CustodyInvalid, "was adopted; it stays where it is, and colligo adopt takes it again", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := emptyStudy(t)
			s.adopt("ega", "EGAD1", "S1", rel, c.status)
			if c.change != nil {
				c.change(s)
			}
			r := s.status(StatusOptions{Window: 24 * time.Hour, Now: func() time.Time { return time.Now().Add(c.later) }})
			f := custodyByPath(r)[rel]
			if f.Custody != c.custody || !strings.Contains(f.Reason, c.reason) || (c.reason == "") != (f.Reason == "") || f.Gone != c.gone || f.Origin != store.OriginAdopted {
				t.Fatalf("got %+v", f)
			}
			if r.Counts()[c.custody] != 1 || r.Fatal() != (c.gone || f.Status == model.StatusStale) {
				t.Fatalf("counts %v, fatal %v", r.Counts(), r.Fatal())
			}
		})
	}
}

func TestVerifyReadsAdoptedFilesAsTheDownloadedOnes(t *testing.T) {
	s := emptyStudy(t)
	s.adopt("ega", "EGAD1", "S1", "x", model.StatusAdopted)
	s.adopt("ega", "EGAD1", "S2", "y", model.StatusPending)
	before := s.lastVerified()["x"]
	time.Sleep(2 * time.Millisecond)
	res := s.verify(Options{Mode: Deep})
	if len(res.Files) != 1 || res.Files[0].Outcome != Verified || res.NotDone != 1 || s.lastVerified()["x"] <= before {
		t.Fatalf("%+v, read at %s and then at %s", res, before, s.lastVerified()["x"])
	}
	if f := custodyByPath(s.status(StatusOptions{Window: time.Hour}))["x"]; f.Custody != CustodyAdopted {
		t.Fatalf("%+v: a read that passes is no checksum of the source", f)
	}
}

func TestAnExperimentThatNoSourceCountedIsNeverComplete(t *testing.T) {
	s := emptyStudy(t)
	s.adopt("ega", "EGAD1", "S1", "x.fastq.gz", model.StatusDone)
	r := s.status(StatusOptions{Window: time.Hour})
	if e := r.Experiments[0]; e.Complete || r.Complete() || e.Adopted != 1 || e.Declared != 1 || e.Downloaded != 1 || e.Verified != 1 || e.ExpectedFileCount != -1 {
		t.Fatalf("%+v", e)
	}
}

func TestAnAdoptedFileBesideTheDownloadedOnes(t *testing.T) {
	s := fetched(t)
	s.adopt("ena", "PRJEB0001", "S1", "extra.fastq.gz", model.StatusAdopted)
	r := s.status(StatusOptions{Window: time.Hour})
	if e := r.Experiments[0]; !e.Complete || e.Adopted != 1 || e.Declared != 4 || e.Downloaded != 4 || e.ExpectedFileCount != 3 {
		t.Fatalf("%+v: the three files the source declared are there", e)
	}
	s.adopt("ena", "PRJEB0001", "S2", "late.fastq.gz", model.StatusPending)
	if e := s.status(StatusOptions{Window: time.Hour}).Experiments[0]; e.Complete || e.Downloaded != 4 || e.Declared != 5 {
		t.Fatalf("%+v with a file not read yet", e)
	}
	s.exec(`DELETE FROM file_events WHERE file_id IN (SELECT id FROM files WHERE path = 'late.fastq.gz')`)
	s.exec(`DELETE FROM files WHERE path = 'late.fastq.gz'`)
	s.exec(`UPDATE files SET status = 'failed' WHERE path = ?`, mateOne)
	if e := s.status(StatusOptions{Window: time.Hour}).Experiments[0]; e.Complete {
		t.Fatalf("%+v: an adopted file does not stand for one the source declared", e)
	}
}

func TestOnlyOneContentUnderTwoAccessionsIsADuplicate(t *testing.T) {
	file := func(root, sample, role string, status model.Status) store.FileRecord {
		return store.FileRecord{Root: root, Sample: sample, Role: role, Status: status, Path: secret.NewName(sample)}
	}
	out := file("r", "S2", "run", model.StatusDone)
	out.LeftOut = true
	for name, c := range map[string]struct {
		files []store.FileRecord
		want  string
	}{
		"two runs":                       {[]store.FileRecord{file("r", "S1", "run", model.StatusDone), file("q", "S3", "run", model.StatusDone), file("r", "S2", "run", model.StatusAdopted)}, "r:S1,S2"},
		"two copies of one run":          {[]store.FileRecord{file("r", "S1", "run", model.StatusDone), file("r", "S1", "run", model.StatusDone)}, ""},
		"one file in two releases":       {[]store.FileRecord{file("r", "S1", "reference", model.StatusDone), file("r", "S2", "reference", model.StatusDone)}, ""},
		"one of them no longer the same": {[]store.FileRecord{file("r", "S1", "run", model.StatusDone), file("r", "S2", "run", model.StatusStale)}, ""},
		"one of them out of the study":   {[]store.FileRecord{file("r", "S1", "run", model.StatusDone), out}, ""},
		"files that were never read":     {[]store.FileRecord{file("", "S1", "run", model.StatusDone), file("", "S2", "run", model.StatusDone)}, ""},
	} {
		var got []string
		for _, d := range Duplicates(c.files) {
			var samples []string
			for _, f := range d.Files {
				samples = append(samples, f.Sample)
			}
			got = append(got, fmt.Sprintf("%s:%s", d.Root, strings.Join(samples, ",")))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
