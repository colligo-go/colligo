package fetch

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
)

func (s *study) without(accession string, left ...store.LeftOut) Result {
	s.t.Helper()
	req := s.enaRequest(accession)
	req.LeftOut = left
	res, err := s.run(req)
	if err != nil {
		s.t.Fatal(err)
	}
	if !slices.Equal(res.LeftOut, left) {
		s.t.Errorf("left out %+v, want %+v", res.LeftOut, left)
	}
	return res
}

func (s *study) expected() (files int) {
	s.t.Helper()
	if err := s.query(`SELECT expected_file_count FROM experiments`).Scan(&files); err != nil {
		s.t.Fatal(err)
	}
	return files
}

const singleLeftOut = "run_left_out SRR0000002 why advisory"

func TestAStudyIsCompleteWithoutTheRunThatTheConfigurationLeavesOut(t *testing.T) {
	left := store.LeftOut{Run: "SRR0000002", Reason: "why"}
	for name, change := range map[string]func(*study){
		"withdrawn":                  func(s *study) { s.ena.Withdraw("SRR0000002", "suppressed") },
		"listed as before":           func(*study) {},
		"without a file":             func(s *study) { s.ena.Publish("SRR0000002") },
		"in a record not usable":     func(s *study) { s.ena.Declare("SRR0000002", "base_count", "many") },
		"with a count it fails":      func(s *study) { s.ena.Declare("SRR0000002", "base_count", "31") },
		"listed under another study": func(s *study) { s.ena.RemoveRun("PRJEB0001", "SRR0000002") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStudy(t)
			s.pairedAndSingle()
			s.fetched("PRJEB0001")
			change(s)
			if res := s.fetched("PRJEB0001"); res.Complete != (name == "listed as before") {
				t.Fatalf("before: complete %v", res.Complete)
			}
			before := s.openRows()
			s.ena.ServeRunMembers(func(http.ResponseWriter, *http.Request) { t.Error("an archive was asked about a run that is left out") })
			for i := range 2 {
				asked := len(s.ena.Requests())
				res := s.without("PRJEB0001", left)
				if !res.Complete || res.ExitCode(false) != verifier.ExitOK || res.SetChanged != nil || len(res.Files) != 2 || len(res.Unlisted)+len(res.Undeclared)+len(res.Empty)+len(res.Rejected)+len(res.Failures()) != 0 {
					t.Fatalf("fetch %d: complete %v exit %d %+v", i, res.Complete, res.ExitCode(false), res)
				}
				if now := s.ena.Requests(); len(now) != asked {
					t.Errorf("fetch %d: asked for %v", i, now[asked:])
				}
				if got := s.openRows(); !slices.Equal(got, []string{singleLeftOut}) || s.expected() != 2 {
					t.Fatalf("fetch %d: %d files expected, open %q", i, s.expected(), got)
				}
			}
			s.ena.ServeRunMembers(nil)
			if _, err := os.Stat(filepath.Join(s.root, "ena", "PRJEB0001", single)); err != nil {
				t.Errorf("its file is no longer on disk: %v", err)
			}
			var status string
			if err := s.query(`SELECT status FROM files WHERE path LIKE '%SRR0000002.fastq.gz'`).Scan(&status); err != nil || status != "done" {
				t.Errorf("its file is %s (%v)", status, err)
			}
			if res := s.fetched("PRJEB0001"); res.Complete != (name == "listed as before") || res.SetChanged != nil {
				t.Errorf("it is back: complete %v, set %+v", res.Complete, res.SetChanged)
			}
			after := s.openRows()
			slices.Sort(before)
			if slices.Sort(after); !slices.Equal(after, before) {
				t.Errorf("open once it is back\n%s\nand before it was left out\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
			}
		})
	}
}

func TestARunLeftOutOfTheFirstFetchIsNeverDownloaded(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	if res := s.without("PRJEB0001", store.LeftOut{Run: "SRR0000002", Reason: "why"}); !res.Complete || len(res.Files) != 2 {
		t.Fatalf("complete %v, %d files", res.Complete, len(res.Files))
	}
	for _, request := range s.ena.Requests() {
		if strings.Contains(request, "SRR0000002") {
			t.Errorf("asked for %s", request)
		}
	}
	var samples int
	if err := s.query(`SELECT count(*) FROM samples`).Scan(&samples); err != nil || samples != 1 {
		t.Errorf("%d samples (%v)", samples, err)
	}
	if res := s.fetched("PRJEB0001"); !res.Complete || res.SetChanged != nil || len(res.Files) != 3 {
		t.Errorf("it is back: complete %v, %d files, set %+v", res.Complete, len(res.Files), res.SetChanged)
	}
}

func TestAnAccessionWhoseEveryRunIsLeftOutKeepsNoStudyIncomplete(t *testing.T) {
	for _, accession := range []string{"SRR0000003", "PRJEB0003"} {
		t.Run(accession, func(t *testing.T) {
			s := newStudy(t)
			s.ena.AddRun("PRJEB0003", "SRR0000003", "SINGLE", enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 60, 'G'))})
			s.fetched(accession)
			s.ena.Withdraw("SRR0000003", "suppressed")
			if res := s.fetched(accession); res.Complete {
				t.Fatal("complete while its only run is not listed")
			}
			for range 2 {
				res := s.without(accession, store.LeftOut{Run: "SRR0000003", Reason: "why"})
				if !res.Complete || res.ExitCode(false) != verifier.ExitOK || res.Experiment != accession || len(res.Files) != 0 {
					t.Fatalf("complete %v exit %d %+v", res.Complete, res.ExitCode(false), res)
				}
			}
			if got := s.openRows(); !slices.Equal(got, []string{"run_left_out SRR0000003 why advisory"}) {
				t.Errorf("open %q", got)
			}
			if res := s.without(accession, store.LeftOut{Run: "SRR0000009", Reason: "another run"}); res.Complete || len(res.Unlisted) != 1 {
				t.Errorf("complete %v, unlisted %+v", res.Complete, res.Unlisted)
			}
		})
	}
}

type listsNothing struct{ source.Source }

func (listsNothing) Fetch(context.Context, string) (source.Fetched, error) {
	return source.Fetched{Experiment: model.Experiment{ID: "PRJEB0009"}}, nil
}

func TestWhatIsLeftOutIsNoExcuseForAnythingElse(t *testing.T) {
	s := newStudy(t)
	s.ena.AddRun("PRJEB0003", "SRR0000003", "SINGLE", enafake.File{Base: "SRR0000003.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000003", 20, 60, 'G'))})
	s.ena.AddRun("PRJEB0003", "SRR0000004", "SINGLE", enafake.File{Base: "SRR0000004.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000004", 20, 60, 'C'))})
	s.ena.Declare("SRR0000004", "base_count", "many")
	if res := s.without("PRJEB0003", store.LeftOut{Run: "SRR0000003", Reason: "why"}); res.Complete || len(res.Rejected) != 1 || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Errorf("the record of the other run cannot be used: complete %v, exit %d, rejected %+v", res.Complete, res.ExitCode(false), res.Rejected)
	}
	req := s.enaRequest("PRJEB0009")
	req.Source = listsNothing{req.Source}
	if res, err := s.run(req); err != nil || res.Complete || res.ExitCode(false) != verifier.ExitIncomplete {
		t.Errorf("a source that lists nothing: complete %v, exit %d (%v)", res.Complete, res.ExitCode(false), err)
	}
}

func TestAFileIsLeftOutOnlyOnceTheSourceNoLongerDeclaresIt(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	left := store.LeftOut{File: secret.NewName("SRR0000001_2.fastq.gz"), Reason: "why"}
	refused := func(when string) {
		t.Helper()
		req := s.enaRequest("PRJEB0001")
		req.LeftOut = []store.LeftOut{left}
		_, err := s.run(req)
		var declared *LeftOutError
		if !errors.As(err, &declared) || declared.Name.String() != "SRR0000001_2.fastq.gz" || declared.Run != "SRR0000001" {
			t.Fatalf("%s: got %v", when, err)
		}
	}
	refused("the first fetch")
	var experiments int
	if err := s.query(`SELECT count(*) FROM experiments`).Scan(&experiments); err != nil || experiments != 0 || len(s.ena.Requests()) != 0 {
		t.Fatalf("%d experiments (%v), asked for %v", experiments, err, s.ena.Requests())
	}
	s.fetched("PRJEB0001")
	s.ena.Publish("SRR0000001", enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))})
	if res := s.fetched("PRJEB0001"); res.Complete {
		t.Fatal("complete with a file that the source no longer declares")
	}
	if res := s.without("PRJEB0001", left); !res.Complete || len(res.Undeclared) != 0 {
		t.Fatalf("complete %v, not declared %v", res.Complete, res.Undeclared)
	}
	if got := s.openRows(); !slices.Equal(got, []string{"file_left_out SRR0000001_2.fastq.gz why advisory"}) || s.expected() != 2 {
		t.Errorf("%d files expected, open %q", s.expected(), got)
	}
	if res := s.without("PRJEB0001", left, store.LeftOut{Run: "SRR0000001", Reason: "all of it"}); !res.Complete || len(res.Files) != 1 {
		t.Errorf("its run too: complete %v, %d files", res.Complete, len(res.Files))
	}
	s.ena.AddRun("PRJEB0001", "SRR0000001", "PAIRED",
		enafake.File{Base: "SRR0000001_1.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'A'))},
		enafake.File{Base: "SRR0000001_2.fastq.gz", Data: enafake.Gzip(t, enafake.FASTQ("SRR0000001", 40, 50, 'C'))})
	refused("the source declares it again")
}
