package fetch

import (
	"context"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

const notRNA = "library_mismatch SRR0000002 SRR0000002: Hi-C (GENOMIC), and the study declares rnaseq blocking"

func (s *study) mixedLibraries() {
	s.pairedAndSingle()
	s.ena.Declare("SRR0000002", "library_strategy", "Hi-C")
	s.ena.Declare("SRR0000002", "library_source", "GENOMIC")
}

func (s *study) typed(typ string, left ...store.LeftOut) Request {
	req := s.enaRequest("PRJEB0001")
	req.Type, req.LeftOut = typ, left
	return req
}

func (s *study) recordedType() (typ string) {
	s.t.Helper()
	if err := s.query(`SELECT type FROM experiments`).Scan(&typ); err != nil {
		s.t.Fatal(err)
	}
	return typ
}

func statuses(res Result) (pending, done int) {
	for _, f := range res.Files {
		switch f.Status {
		case model.StatusPending:
			pending++
		case model.StatusDone:
			done++
		}
	}
	return pending, done
}

func TestNothingIsDownloadedOfAnExperimentThatHoldsAnotherLibraryThanItsType(t *testing.T) {
	for name, right := range map[string]func(*study) Request{
		"the type is corrected": func(s *study) Request { return s.typed("generic") },
		"no type is declared":   func(s *study) Request { return s.typed("") },
		"the run is left out": func(s *study) Request {
			return s.typed("rnaseq", store.LeftOut{Run: "SRR0000002", Reason: "Hi-C"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStudy(t)
			s.mixedLibraries()
			for range 2 {
				res, err := s.run(s.typed("rnaseq"))
				if err != nil {
					t.Fatal(err)
				}
				failures := res.Failures()
				if pending, _ := statuses(res); pending != 3 || res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || len(failures) != 1 || failures[0].Run != "SRR0000002" || len(failures[0].Files) != 0 {
					t.Fatalf("%d pending, complete %v, exit %d, failures %+v", pending, res.Complete, res.ExitCode(false), failures)
				}
				if asked := s.ena.Requests(); len(asked) != 0 {
					t.Fatalf("asked for %v", asked)
				}
				if got := s.openRows(); !slices.Equal(got, []string{notRNA}) || s.recordedType() != "rnaseq" {
					t.Fatalf("type %s, open %q", s.recordedType(), got)
				}
			}
			req := right(s)
			res, err := s.run(req)
			if err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK {
				t.Fatalf("complete %v, exit %d (%v)", res.Complete, res.ExitCode(false), err)
			}
			if got := s.openRows(); slices.Contains(got, notRNA) {
				t.Errorf("still open: %q", got)
			}
		})
	}
}

func TestAPermissiveFetchDownloadsWhatContradictsTheTypeAndCondemnsNoFile(t *testing.T) {
	s := newStudy(t)
	s.mixedLibraries()
	_, run := s.open()
	res, err := Fetch(context.Background(), run, s.net, s.typed("rnaseq"), Options{Root: s.dir, Jobs: 2, Permissive: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(res.ExitCode(true)); err != nil {
		t.Fatal(err)
	}
	if _, done := statuses(res); done != 3 || res.Complete || res.ExitCode(true) != verifier.ExitOK || len(res.Failures()) != 1 {
		t.Fatalf("%d done, complete %v, exit %d, failures %+v", done, res.Complete, res.ExitCode(true), res.Failures())
	}
	if got := s.openRows(); !slices.Equal(got, []string{notRNA}) {
		t.Errorf("open %q", got)
	}
}

func TestARecheckHoldsTheRunsToTheTypeThatIsDeclaredNow(t *testing.T) {
	s := newStudy(t)
	s.mixedLibraries()
	s.fetched("PRJEB0001")
	if typ := s.recordedType(); typ != "unknown" {
		t.Fatalf("type %s", typ)
	}
	for _, step := range []struct {
		typ, recorded string
		open          []string
	}{
		{"rnaseq", "rnaseq", []string{notRNA}},
		{"generic", "generic", nil},
		{"", "generic", nil},
	} {
		res, err := s.askAgain(s.typed(step.typ))
		if err != nil {
			t.Fatal(err)
		}
		if _, done := statuses(res); done != 3 || res.Complete != (step.open == nil) || (res.ExitCode(false) == verifier.ExitOK) != (step.open == nil) {
			t.Errorf("%q: %d done, complete %v, exit %d", step.typ, done, res.Complete, res.ExitCode(false))
		}
		if got := s.openRows(); !slices.Equal(got, step.open) || s.recordedType() != step.recorded {
			t.Errorf("%q: type %s, open %q", step.typ, s.recordedType(), got)
		}
	}
}
