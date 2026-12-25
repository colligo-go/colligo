package fetch

import (
	"context"
	"slices"
	"testing"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
)

const (
	tooShortForV3 = "chemistry_mismatch SRR0000002 SRR0000002: 26 bases, too few for a barcode of 16 and a UMI of 12, and the study declares SC3Pv3 blocking"
	notV2         = "chemistry_mismatch SRR0000001 SRR0000001: a UMI of 12 bases, as SC3Pv3, SC3Pv4, SC5P-PE-v3, SC5P-R2-v3 and ARC-v1 have, and not of 10, and the study declares SC3Pv2 blocking"
	oneReadOnly   = "barcode_read_missing SRR0000002 SRR0000002: only SRR0000002.fastq.gz, and the study declares SC3Pv3 blocking"
)

func (s *study) cells(run string, readOne int) {
	s.ena.AddRun("PRJEB0001", run, "PAIRED",
		enafake.File{Base: run + "_1.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(run, 40, readOne, 'A'))},
		enafake.File{Base: run + "_2.fastq.gz", Data: enafake.Gzip(s.t, enafake.FASTQ(run, 40, 91, 'C'))})
}

func (s *study) made(chemistry string, left ...store.LeftOut) Request {
	req := s.enaRequest("PRJEB0001")
	req.Chemistry, req.LeftOut = chemistry, left
	return req
}

func (s *study) ofTwoKits() {
	s.cells("SRR0000001", 28)
	s.cells("SRR0000002", 26)
}

func TestARunOfAnotherChemistryIsFoundWhenItsReadsArriveAndHoldsTheExperiment(t *testing.T) {
	for name, right := range map[string]func(*study) Request{
		"no chemistry is declared": func(s *study) Request { return s.made("") },
		"the run is left out": func(s *study) Request {
			return s.made("SC3Pv3", store.LeftOut{Run: "SRR0000002", Reason: "made with 3' v2"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStudy(t)
			s.ofTwoKits()
			res, err := s.run(s.made("SC3Pv3"))
			if err != nil {
				t.Fatal(err)
			}
			failures := res.Failures()
			if _, done := statuses(res); done != 4 || res.Complete || res.ExitCode(false) != verifier.ExitIncomplete || len(failures) != 1 || failures[0].Run != "SRR0000002" || len(failures[0].Files) != 0 {
				t.Fatalf("%d done, complete %v, exit %d, failures %+v", done, res.Complete, res.ExitCode(false), failures)
			}
			if got := s.openRows(); !slices.Equal(got, []string{tooShortForV3}) {
				t.Fatalf("open %q", got)
			}
			s.cells("SRR0000003", 28)
			asked := len(s.ena.Requests())
			if res, err = s.run(s.made("SC3Pv3")); err != nil {
				t.Fatal(err)
			}
			if pending, done := statuses(res); pending != 2 || done != 4 || res.ExitCode(false) != verifier.ExitIncomplete || len(s.ena.Requests()) != asked {
				t.Fatalf("again: %d pending, %d done, exit %d, asked for %v", pending, done, res.ExitCode(false), s.ena.Requests()[asked:])
			}
			if got := s.openRows(); !slices.Contains(got, tooShortForV3) {
				t.Fatalf("open %q", got)
			}
			if res, err = s.run(right(s)); err != nil || !res.Complete || res.ExitCode(false) != verifier.ExitOK || len(s.ena.Requests()) != asked+2 {
				t.Fatalf("complete %v, exit %d (%v), asked for %v", res.Complete, res.ExitCode(false), err, s.ena.Requests()[asked:])
			}
			if got := s.openRows(); slices.Contains(got, tooShortForV3) {
				t.Errorf("still open: %q", got)
			}
		})
	}
}

func TestNothingIsDownloadedOfAChemistryWhoseRunsHaveOnlyOneRead(t *testing.T) {
	s := newStudy(t)
	s.pairedAndSingle()
	res, err := s.run(s.made("SC3Pv3"))
	if err != nil {
		t.Fatal(err)
	}
	if pending, _ := statuses(res); pending != 3 || res.ExitCode(false) != verifier.ExitIncomplete || len(s.ena.Requests()) != 0 {
		t.Fatalf("%d pending, exit %d, asked for %v", pending, res.ExitCode(false), s.ena.Requests())
	}
	if got := s.openRows(); !slices.Equal(got, []string{oneReadOnly}) {
		t.Fatalf("open %q", got)
	}
	_, run := s.open()
	res, err = Fetch(context.Background(), run, s.net, s.made("SC3Pv3"), Options{Root: s.dir, Jobs: 2, Permissive: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.End(res.ExitCode(true)); err != nil {
		t.Fatal(err)
	}
	failures := res.Failures()
	if _, done := statuses(res); done != 3 || res.Complete || len(failures) != 1 || len(failures[0].Files) != 0 {
		t.Fatalf("permissive: %d done, complete %v, failures %+v", done, res.Complete, failures)
	}
	if got := s.openRows(); !slices.Equal(got, []string{oneReadOnly}) {
		t.Errorf("permissive: open %q", got)
	}
}

func TestARecheckHoldsTheRunsToTheChemistryByWhatTheStudyKept(t *testing.T) {
	s := newStudy(t)
	s.ofTwoKits()
	s.fetched("PRJEB0001")
	for _, step := range []struct {
		chemistry string
		open      []string
	}{
		{"SC3Pv3", []string{tooShortForV3}},
		{"SC3Pv2", []string{notV2}},
		{"", nil},
	} {
		asked := len(s.ena.Requests())
		res, err := s.askAgain(s.made(step.chemistry))
		if err != nil {
			t.Fatal(err)
		}
		if res.Complete != (step.open == nil) || (res.ExitCode(false) == verifier.ExitOK) != (step.open == nil) || len(s.ena.Requests()) != asked {
			t.Errorf("%q: complete %v, exit %d, asked for %v", step.chemistry, res.Complete, res.ExitCode(false), s.ena.Requests()[asked:])
		}
		if got := s.openRows(); !slices.Equal(got, step.open) {
			t.Errorf("%q: open %q", step.chemistry, got)
		}
	}
}

func (s *study) chemistryCheck(res Result, run int) model.Assertion {
	s.t.Helper()
	for _, a := range res.Report.Source.Runs[run].Assertions {
		if a.ID == diagnoses.ChemistryMismatch {
			return a
		}
	}
	s.t.Fatalf("the chemistry of run %d was not looked at: %+v", run, res.Report.Source.Runs[run].Assertions)
	return model.Assertion{}
}

func TestAStudyOfAnOlderVersionIsHeldToTheChemistryAfterTheNextFetch(t *testing.T) {
	s := newStudy(t)
	s.cells("SRR0000002", 26)
	s.fetched("PRJEB0001")
	s.exec(`DELETE FROM facts WHERE kind = 'barcode'`)
	res, err := s.askAgain(s.made("SC3Pv3"))
	if err != nil || !res.Complete {
		t.Fatalf("complete %v (%v)", res.Complete, err)
	}
	if a := s.chemistryCheck(res, 0); !a.Skipped || a.SkippedBy != verifier.NoBarcodeFact || a.Declared != "SC3Pv3" {
		t.Errorf("%+v", a)
	}
	for i, ask := range []func(Request) (Result, error){s.run, s.askAgain} {
		if res, err = ask(s.made("SC3Pv3")); err != nil || res.Complete {
			t.Fatalf("%d: complete %v (%v)", i, res.Complete, err)
		}
		if got := s.openRows(); !slices.Equal(got, []string{tooShortForV3}) {
			t.Errorf("%d: open %q", i, got)
		}
	}
}

func TestAReadOneThatDidNotArriveSaysNothingOfTheChemistry(t *testing.T) {
	s := newStudy(t)
	s.cells("SRR0000002", 26)
	s.ena.Fail("SRR0000002", "SRR0000002_1.fastq.gz", 404)
	if res, err := s.run(s.made("SC3Pv3")); err != nil || res.Complete {
		t.Fatalf("complete %v (%v)", res.Complete, err)
	}
	res, err := s.askAgain(s.made("SC3Pv3"))
	if err != nil {
		t.Fatal(err)
	}
	if checks := res.Report.Source.Runs[0].Assertions; slices.ContainsFunc(checks, func(a model.Assertion) bool { return a.ID == diagnoses.ChemistryMismatch }) {
		t.Errorf("%+v", checks)
	}
}

func TestOnlyTheNewestFactOfReadOneJudgesItsRun(t *testing.T) {
	s := newStudy(t)
	s.cells("SRR0000001", 28)
	s.fetched("PRJEB0001")
	s.exec(`INSERT INTO facts (root, kind, extractor_version, value, extracted_at)
		SELECT root, kind, 'fastq-barcode-0', CAST('{"after_umi_10":{"reads":40,"t":40},"after_umi_12":{"reads":0,"t":0}}' AS BLOB), extracted_at FROM facts WHERE kind = 'barcode'`)
	if res, err := s.askAgain(s.made("SC3Pv3")); err != nil || !res.Complete {
		t.Errorf("complete %v, open %q (%v)", res.Complete, s.openRows(), err)
	}
}

func TestAReadOneThatTheSourceSwappedIsJudgedByWhatItHoldsNow(t *testing.T) {
	s := newStudy(t)
	s.cells("SRR0000002", 26)
	if res, err := s.run(s.made("SC3Pv3")); err != nil || res.Complete {
		t.Fatalf("complete %v (%v)", res.Complete, err)
	}
	s.ena.Swap("SRR0000002", "SRR0000002_1.fastq.gz", enafake.Gzip(t, enafake.FASTQ("SRR0000002", 40, 28, 'A')))
	res, err := s.run(s.made("SC3Pv3"))
	if err != nil || res.HeldBack {
		t.Fatalf("held back by the content that the source took away (%v)", err)
	}
	if got := s.openRows(); slices.Contains(got, tooShortForV3) {
		t.Errorf("open %q", got)
	}
	if res, err = s.run(s.made("SC3Pv3")); err != nil || !res.Complete {
		t.Errorf("complete %v, failures %+v (%v)", res.Complete, res.Failures(), err)
	}
}
