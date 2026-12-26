package fetch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/encodefake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/source/encode"
)

const (
	portalExperiment = "ENCSR000AAA"
	portalPair       = "ENCFF001AAA"
	portalSingle     = "ENCFF003AAA"
	portalNew        = "ENCFF009AAA"
)

func portalFile(t *testing.T, accession string, reads int, base byte) encodefake.File {
	return encodefake.File{Experiment: portalExperiment, Accession: accession, Library: "ENCLB" + accession[5:], Data: enafake.Gzip(t, enafake.FASTQ(accession, reads, 50, base))}
}

func portalStudy(t *testing.T) (*study, *encodefake.Server) {
	t.Helper()
	s, portal := newStudy(t), encodefake.New(t)
	s.net = client(t, portal.HTTPClient())
	first, second := portalFile(t, portalPair, 40, 'A'), portalFile(t, "ENCFF002AAA", 40, 'C')
	second.Data = enafake.Gzip(t, enafake.FASTQ(portalPair, 40, 50, 'C'))
	first.End, first.Mate, second.End, second.Mate = "1", second.Accession, "2", first.Accession
	portal.Put(first, second, portalFile(t, portalSingle, 30, 'G'))
	return s, portal
}

func (s *study) encodeRequest(left ...store.LeftOut) Request {
	return Request{Source: encode.New(encode.WithTransport(s.net)), Accession: portalExperiment, Classification: "public", LeftOut: left}
}

func (s *study) fromPortal(left ...store.LeftOut) Result {
	s.t.Helper()
	res, err := s.run(s.encodeRequest(left...))
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func (s *study) recheckedAtPortal(left ...store.LeftOut) Result {
	s.t.Helper()
	res, err := s.askAgain(s.encodeRequest(left...))
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

func withStatus(status string) func(*encodefake.File) {
	return func(f *encodefake.File) { f.Status = status }
}

func noted(res Result, id string) []string {
	var out []string
	for _, run := range res.Report.Source.Runs {
		for _, a := range run.Assertions {
			if a.ID == id && !a.Passed && !a.Skipped {
				out = append(out, run.Accession+" "+a.Observed)
			}
		}
	}
	return out
}

func (s *study) filesOnDisk() []string {
	return slices.DeleteFunc(s.onDisk(), func(line string) bool { return !strings.Contains(line, ".fastq.gz ") })
}

func TestAFileThatThePortalRevokesIsABlockingDiscrepancy(t *testing.T) {
	for name, again := range map[string]func(*study, ...store.LeftOut) Result{"fetch": (*study).fromPortal, "recheck": (*study).recheckedAtPortal} {
		for _, revoked := range []string{portalPair, "ENCFF002AAA"} {
			t.Run(name+" "+revoked, func(t *testing.T) {
				s, portal := portalStudy(t)
				if res := s.fromPortal(); !res.Complete || len(res.Files) != 3 || len(s.openRows()) != 0 {
					t.Fatalf("complete %v, %d files, open %q", res.Complete, len(res.Files), s.openRows())
				}
				before, asked := s.filesOnDisk(), len(portal.Requests())
				portal.Change(revoked, withStatus("revoked"))
				for range 2 {
					res := again(s)
					failures := res.Failures()
					if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.ExitCode(true) != verifier.ExitOK || len(res.Files) != 3 || res.SetChanged != nil || len(res.SetAside) != 0 {
						t.Fatalf("complete %v, exit %d, %d files, set %+v, set aside %+v", res.Complete, res.ExitCode(false), len(res.Files), res.SetChanged, res.SetAside)
					}
					if len(failures) != 1 || failures[0].Run != portalPair || failures[0].Check.ID != diagnoses.SourceStatus || failures[0].Check.Observed != "revoked" {
						t.Fatalf("failures %+v", failures)
					}
					if got := s.openRows(); !slices.Equal(got, []string{"source_status public revoked blocking", "source_status public revoked blocking"}) || s.sourceStatus(portalPair) != "revoked" {
						t.Fatalf("open %q, source_status %s", got, s.sourceStatus(portalPair))
					}
				}
				if res := again(s, store.LeftOut{Run: portalPair, Reason: "revoked"}); !res.Complete || len(res.Files) != 1 || len(res.SetAside) != 0 {
					t.Errorf("left out: complete %v, %d files, set aside %+v", res.Complete, len(res.Files), res.SetAside)
				}
				portal.Change(revoked, withStatus("released"))
				if res := again(s); !res.Complete || len(s.openRows()) != 0 {
					t.Errorf("released again: complete %v, open %q", res.Complete, s.openRows())
				}
				if len(before) != 3 || !slices.Equal(s.filesOnDisk(), before) || len(portal.Requests()) != asked {
					t.Errorf("a file changed, or was asked for: %q", portal.Requests()[asked:])
				}
			})
		}
	}
}

func TestARunThatThePortalArchivesStaysInTheStudyAndIsSaidToBeArchived(t *testing.T) {
	s, portal := portalStudy(t)
	s.fromPortal()
	asked := len(portal.Requests())
	portal.Change(portalSingle, withStatus("archived"))
	for name, res := range map[string]Result{"fetch": s.fromPortal(), "recheck": s.recheckedAtPortal()} {
		if !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(res.Files) != 3 || len(res.SetAside) != 0 || len(s.openRows()) != 0 {
			t.Errorf("%s: complete %v, exit %d, %d files, set aside %+v, open %q", name, res.Complete, res.ExitCode(false), len(res.Files), res.SetAside, s.openRows())
		}
		if got := noted(res, diagnoses.SourceArchived); !slices.Equal(got, []string{portalSingle + " archived"}) {
			t.Errorf("%s: noted %q", name, got)
		}
	}
	if len(portal.Requests()) != asked {
		t.Errorf("asked for %q", portal.Requests()[asked:])
	}
}

const replacedRow = "source_run_replaced ENCFF003AAA ENCFF003AAA: the source archived it and lists ENCFF009AAA in its place, with the same reads blocking"

func TestARunAndTheOneInItsPlaceAreNotBothTaken(t *testing.T) {
	for name, c := range map[string]struct {
		left       store.LeftOut
		files      []string
		downloaded int
	}{
		"the archived one is left out": {store.LeftOut{Run: portalSingle, Reason: "replaced"}, []string{portalPair, portalPair, portalNew}, 1},
		"the new one is left out":      {store.LeftOut{Run: portalNew, Reason: "the same reads"}, []string{portalPair, portalPair, portalSingle}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, portal := portalStudy(t)
			s.fromPortal()
			asked := len(portal.Requests())
			successor := portalFile(t, portalNew, 30, 'T')
			portal.Put(successor)
			portal.Change(portalSingle, func(f *encodefake.File) { f.Status, f.Successor = "archived", portalNew })
			for i, res := range []Result{s.fromPortal(), s.fromPortal(), s.recheckedAtPortal()} {
				failures := res.Failures()
				if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || res.HeldBack != (i < 2) || len(failures) != 1 || failures[0].Run != portalSingle || failures[0].Check.ID != diagnoses.SourceRunReplaced || len(failures[0].Files) != 0 {
					t.Fatalf("%d: complete %v, exit %d, held back %v, failures %+v", i, res.Complete, res.ExitCode(false), res.HeldBack, failures)
				}
				if got := s.openRows(); !slices.Contains(got, replacedRow) {
					t.Fatalf("%d: open %q", i, got)
				}
			}
			if got := portal.Requests()[asked:]; len(got) != 0 {
				t.Fatalf("asked for %q", got)
			}
			res := s.fromPortal(c.left)
			var files []string
			for _, f := range res.Files {
				files = append(files, f.Run)
			}
			if !res.Complete || res.ExitCode(false) != verifier.ExitOK || !slices.Equal(files, c.files) || len(portal.Requests()) != asked+c.downloaded {
				t.Errorf("complete %v, exit %d, files of %q, asked for %q", res.Complete, res.ExitCode(false), files, portal.Requests()[asked:])
			}
			if got := s.openRows(); !slices.Equal(got, []string{"run_left_out " + c.left.Run + " " + c.left.Reason + " advisory"}) || len(res.SetAside) != 0 {
				t.Errorf("open %q, set aside %+v", got, res.SetAside)
			}
		})
	}
}

func TestAPermissiveFetchTakesTheRunInThePlaceOfAnArchivedOneToo(t *testing.T) {
	s, portal := portalStudy(t)
	s.fromPortal()
	portal.Put(portalFile(t, portalNew, 30, 'T'))
	portal.Change(portalSingle, func(f *encodefake.File) { f.Status, f.Successor = "archived", portalNew })
	_, run := s.open()
	res, err := Fetch(context.Background(), run, s.net, s.encodeRequest(), Options{Root: s.dir, Jobs: 2, Permissive: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(res.ExitCode(true)); err != nil {
		t.Fatal(err)
	}
	if _, done := statuses(res); done != 4 || res.Complete || res.ExitCode(true) != verifier.ExitOK || !slices.Contains(s.openRows(), replacedRow) {
		t.Errorf("%d done, complete %v, exit %d, open %q", done, res.Complete, res.ExitCode(true), s.openRows())
	}
	if failures := res.Failures(); len(failures) != 1 || failures[0].Check.ID != diagnoses.SourceRunReplaced || len(failures[0].Files) != 0 {
		t.Errorf("nothing is wrong with a file of it, and %+v", failures)
	}
}

func TestAnExperimentThatThePortalRevokesWholeIsNoFailureOfTheSource(t *testing.T) {
	s, portal := portalStudy(t)
	s.fromPortal()
	for _, accession := range []string{portalPair, "ENCFF002AAA", portalSingle} {
		portal.Change(accession, withStatus("revoked"))
	}
	for name, res := range map[string]Result{"fetch": s.fromPortal(), "recheck": s.recheckedAtPortal()} {
		if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || len(res.Files) != 3 || len(res.Unlisted) != 0 || len(res.Failures()) != 2 || len(s.openRows()) != 3 {
			t.Errorf("%s: complete %v, exit %d, %d files, not listed %+v, failures %+v, open %q", name, res.Complete, res.ExitCode(false), len(res.Files), res.Unlisted, res.Failures(), s.openRows())
		}
	}
}

func TestARunThatTheSourceDeletedIsNamedWithNoWordOfAnArchive(t *testing.T) {
	for name, deleted := range map[string][]string{"one run": {portalSingle}, "the whole experiment": {portalPair, "ENCFF002AAA", portalSingle}} {
		t.Run(name, func(t *testing.T) {
			s, portal := portalStudy(t)
			s.fromPortal()
			portal.Remove(deleted...)
			for how, res := range map[string]Result{"fetch": s.fromPortal(), "recheck": s.recheckedAtPortal()} {
				if res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || len(res.Files) != 3-len(deleted) || len(res.Unlisted) != (len(deleted)+1)/2 {
					t.Fatalf("%s: complete %v, exit %d, %d files, not listed %+v", how, res.Complete, res.ExitCode(false), len(res.Files), res.Unlisted)
				}
				for _, u := range res.Unlisted {
					if u.Reason != "the source no longer lists it" || u.Status != "" || u.Unconfirmed {
						t.Errorf("%s: %+v", how, u)
					}
				}
			}
			if got := s.openRows(); !slices.Contains(got, "source_accession_unlisted ENCFF003AAA ENCFF003AAA: the source no longer lists it blocking") {
				t.Errorf("open %q", got)
			}
		})
	}
}

func TestAFirstFetchSaysWhichRunsTheSourceSetsAsideAndTakesNone(t *testing.T) {
	s, portal := portalStudy(t)
	for accession, status := range map[string]string{"ENCFF004AAA": "archived", "ENCFF005AAA": "revoked", "ENCFF006AAA": "archived"} {
		f := portalFile(t, accession, 20, 'T')
		f.Status = status
		portal.Put(f)
	}
	setAside := func(res Result) string { return upstream.Summary(res.SetAside) }
	const all = "2 archived (ENCFF004AAA, ENCFF006AAA), 1 revoked (ENCFF005AAA)"
	if res := s.fromPortal(); !res.Complete || len(res.Files) != 3 || setAside(res) != all || len(portal.Requests()) != 3 {
		t.Errorf("complete %v, %d files, set aside %q, asked for %q", res.Complete, len(res.Files), setAside(res), portal.Requests())
	}
	if res := s.recheckedAtPortal(); !res.Complete || setAside(res) != all {
		t.Errorf("recheck: complete %v, set aside %q", res.Complete, setAside(res))
	}
	if res := s.fromPortal(store.LeftOut{Run: "ENCFF005AAA", Reason: "revoked"}); !res.Complete || setAside(res) != "2 archived (ENCFF004AAA, ENCFF006AAA)" {
		t.Errorf("one of them named in left_out: complete %v, set aside %q", res.Complete, setAside(res))
	}
	var samples int
	if err := s.query(`SELECT count(*) FROM samples`).Scan(&samples); err != nil || samples != 2 {
		t.Errorf("%d samples (%v)", samples, err)
	}
}

func TestAnExperimentWithOnlyRunsSetAsideIsRefusedAndSaysWhichTheyAre(t *testing.T) {
	s, portal := portalStudy(t)
	for _, accession := range []string{portalPair, "ENCFF002AAA", portalSingle} {
		portal.Change(accession, withStatus("revoked"))
	}
	_, err := s.run(s.encodeRequest())
	var failed *SourceFailedError
	var absent *upstream.NotListedError
	if !errors.As(err, &failed) || !errors.As(err, &absent) || !strings.HasSuffix(err.Error(), "the source lists only runs that a study does not take: 2 revoked (ENCFF001AAA, ENCFF003AAA)") {
		t.Errorf("got %v", err)
	}
	if len(portal.Requests()) != 0 {
		t.Errorf("asked for %q", portal.Requests())
	}
}
