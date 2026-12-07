package custody

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/verifier"
)

// Custody is the custody state of a file (RELIABILITY.md §3). It is derived
// each time from the status of the file, its last read that passed, its
// baseline, the open findings of verify and the window; no column holds it.
type Custody string

const (
	CustodyVerified   Custody = "verified"
	CustodyStale      Custody = "stale"
	CustodyUnverified Custody = "unverified"
	CustodyInvalid    Custody = "invalid"
)

// Custodies lists the custody states in the order they are reported.
var Custodies = []Custody{CustodyVerified, CustodyStale, CustodyUnverified, CustodyInvalid}

// FileCustody is the custody of one file of the study. Gone says a done
// file is no longer under its path.
type FileCustody struct {
	ID             store.FileID
	Source         string
	Experiment     string
	Sample         string
	Path           secret.Name
	Status         model.Status
	Custody        Custody
	Reason         string
	LastVerifiedAt string
	Gone           bool
}

// SupersededFile is a file the source swapped under the same URL
// (RELIABILITY.md M2): it stays at Path, outside custody and the funnel,
// and By is the path of the file that superseded it, empty when no row
// supersedes it.
type SupersededFile struct {
	ID         store.FileID
	Source     string
	Experiment string
	Sample     string
	Path       secret.Name
	By         secret.Name
}

// SampleSummary is the funnel of one sample: the files declared, those
// done and those whose custody is verified. A superseded file is in none.
type SampleSummary struct {
	Accession  string
	Declared   int
	Downloaded int
	Verified   int
}

// ExperimentSummary is the funnel of one experiment, with a line for every
// sample recorded, one without any file included. ExpectedFileCount is the
// number of files the source declared at the last fetch, -1 when none
// recorded it. Empty lists the samples that hold no file. Complete follows
// RELIABILITY.md M6: every file done, as many files as the source declared,
// and no sample without a file.
type ExperimentSummary struct {
	Source            string
	ID                string
	Type              string
	ExpectedFileCount int
	Declared          int
	Downloaded        int
	Verified          int
	Complete          bool
	Samples           []SampleSummary
	Empty             []string
}

// Report is the state of the study at At, under a window of Window.
// Files holds every file under custody; Superseded the files the source
// swapped, which have none. Open holds every discrepancy not resolved, the
// most severe first.
type Report struct {
	At          time.Time
	Window      time.Duration
	Experiments []ExperimentSummary
	Files       []FileCustody
	Superseded  []SupersededFile
	Open        []store.OpenDiscrepancy
	Interrupted *store.Interruption
}

// Counts returns the number of files in each custody state.
func (r Report) Counts() map[Custody]int {
	out := map[Custody]int{}
	for _, c := range Custodies {
		out[c] = 0
	}
	for _, f := range r.Files {
		out[f.Custody]++
	}
	return out
}

// OpenBySeverity returns the number of open discrepancies of each severity.
func (r Report) OpenBySeverity() map[model.Severity]int {
	out := map[model.Severity]int{model.Fatal: 0, model.Blocking: 0, model.Advisory: 0}
	for _, d := range r.Open {
		out[d.Severity]++
	}
	return out
}

// Fatal reports whether something in the study is fatal: an open fatal
// discrepancy, or a done file gone from its path.
func (r Report) Fatal() bool {
	if r.OpenBySeverity()[model.Fatal] > 0 {
		return true
	}
	for _, f := range r.Files {
		if f.Gone {
			return true
		}
	}
	return false
}

// Complete reports whether the study has an experiment and every one is
// complete.
func (r Report) Complete() bool {
	for _, e := range r.Experiments {
		if !e.Complete {
			return false
		}
	}
	return len(r.Experiments) > 0
}

// ExitCode is 2 when something is fatal and 0 otherwise: status only
// reads, and an incomplete study is for --require-complete (Slice 5).
func (r Report) ExitCode() int {
	if r.Fatal() {
		return verifier.ExitFatal
	}
	return verifier.ExitOK
}

// StatusOptions configures Status. Now is the clock the window is measured
// with, time.Now when nil.
type StatusOptions struct {
	Window time.Duration
	Now    func() time.Time
}

// Status derives the custody of every file and the funnel of every
// experiment from the store and the stat of each done file. It reads no
// content and writes nothing.
func Status(ctx context.Context, st *store.Store, opts StatusOptions) (Report, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	report := Report{At: now(), Window: opts.Window, Interrupted: st.Interrupted()}
	experiments, err := st.Experiments(ctx)
	if err != nil {
		return report, err
	}
	files, err := st.Files(ctx)
	if err != nil {
		return report, err
	}
	report.Open, err = st.OpenDiscrepancies(ctx)
	if err != nil {
		return report, err
	}
	findings := map[store.FileID]store.OpenDiscrepancy{}
	for _, d := range report.Open {
		if d.Step != "verify" || d.File == "" || d.Severity == model.Advisory {
			continue
		}
		if _, ok := findings[d.File]; !ok {
			findings[d.File] = d
		}
	}
	by := map[store.FileID]secret.Name{}
	holding := map[string]bool{}
	for _, f := range files {
		if f.Supersedes != "" {
			by[f.Supersedes] = f.Path
		}
		holding[sampleKey(f.Experiment, f.Sample)] = true
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if f.Status == model.StatusSuperseded {
			report.Superseded = append(report.Superseded, SupersededFile{ID: f.ID, Source: f.Source, Experiment: f.Experiment, Sample: f.Sample, Path: f.Path, By: by[f.ID]})
			continue
		}
		c := FileCustody{ID: f.ID, Source: f.Source, Experiment: f.Experiment, Sample: f.Sample, Path: f.Path, Status: f.Status, LastVerifiedAt: f.LastVerifiedAt}
		finding, found := findings[f.ID]
		c.Custody, c.Reason, c.Gone = classify(f, finding, found, report.At, opts.Window)
		report.Files = append(report.Files, c)
	}
	report.Experiments = summarize(experiments, report.Files, holding)
	return report, nil
}

func classify(f store.FileRecord, finding store.OpenDiscrepancy, found bool, at time.Time, window time.Duration) (Custody, string, bool) {
	switch {
	case f.Status == model.StatusStale:
		return CustodyInvalid, "verify found it no longer matches what was verified when it was downloaded; it stays where it is, and removing it lets fetch download it again", false
	case f.Status == model.StatusInvalid:
		return CustodyInvalid, "its download failed a check; fetch names it", false
	case found:
		return CustodyInvalid, fmt.Sprintf("the last verify found %s (%s)", finding.Field, finding.Severity), false
	case f.Status != model.StatusDone:
		return CustodyUnverified, fmt.Sprintf("not downloaded (%s)", f.Status), false
	case f.LastVerifiedAt == "" || f.Baseline == nil:
		return CustodyUnverified, "done but never read by content; colligo verify reads it", false
	}
	current, err := store.StatBaseline(f.Name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return CustodyStale, "it is gone from its path; fetch downloads it again", true
	case err != nil:
		return CustodyStale, fmt.Sprintf("its stat cannot be taken: %v", err), false
	case current != *f.Baseline:
		return CustodyStale, "its stat changed since its last read; colligo verify reads it", false
	}
	last, err := store.ParseTime(f.LastVerifiedAt)
	if err != nil {
		return CustodyStale, fmt.Sprintf("its last read has an unreadable time (%s)", f.LastVerifiedAt), false
	}
	if age := at.Sub(last); age > window {
		return CustodyStale, fmt.Sprintf("its last read was %s ago, beyond the window of %s; colligo verify --deep reads it", roundAge(age), Days(window)), false
	}
	return CustodyVerified, "", false
}

func roundAge(d time.Duration) string {
	if d >= 48*time.Hour {
		return Days(d)
	}
	return d.Round(time.Second).String()
}

// Days writes a duration of whole days as the configuration does ("90d"),
// and any other as Go does.
func Days(d time.Duration) string {
	const day = 24 * time.Hour
	if d >= day && d%day == 0 || d >= 48*time.Hour {
		return fmt.Sprintf("%dd", d/day)
	}
	return d.String()
}

func sampleKey(experiment, sample string) string { return experiment + "\x00" + sample }

func summarize(experiments []store.ExperimentRecord, files []FileCustody, holding map[string]bool) []ExperimentSummary {
	out := make([]ExperimentSummary, 0, len(experiments))
	for _, e := range experiments {
		s := ExperimentSummary{Source: e.Source, ID: e.ID, Type: e.Type, ExpectedFileCount: e.ExpectedFileCount}
		samples := map[string]int{}
		for _, f := range files {
			if f.Experiment != e.ID {
				continue
			}
			i, ok := samples[f.Sample]
			if !ok {
				i = len(s.Samples)
				samples[f.Sample] = i
				s.Samples = append(s.Samples, SampleSummary{Accession: f.Sample})
			}
			sample := &s.Samples[i]
			sample.Declared++
			s.Declared++
			if f.Status == model.StatusDone {
				sample.Downloaded++
				s.Downloaded++
			}
			if f.Custody == CustodyVerified {
				sample.Verified++
				s.Verified++
			}
		}
		for _, accession := range e.Samples {
			if _, ok := samples[accession]; ok || holding[sampleKey(e.ID, accession)] {
				continue
			}
			samples[accession] = len(s.Samples)
			s.Samples = append(s.Samples, SampleSummary{Accession: accession})
			s.Empty = append(s.Empty, accession)
		}
		s.Complete = s.Declared > 0 && s.Declared == s.ExpectedFileCount && s.Downloaded == s.Declared && len(s.Empty) == 0
		out = append(out, s)
	}
	return out
}
