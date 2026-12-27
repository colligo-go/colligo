package custody

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Custody is the custody state of a file (RELIABILITY.md §3). It is derived
// each time from the status of the file, its last read that passed, its
// baseline, the open findings of verify and the window; no column holds it.
type Custody string

const (
	CustodyVerified   Custody = "verified"
	CustodyAdopted    Custody = "adopted"
	CustodyStale      Custody = "stale"
	CustodyUnverified Custody = "unverified"
	CustodyInvalid    Custody = "invalid"
)

var Custodies = []Custody{CustodyVerified, CustodyAdopted, CustodyStale, CustodyUnverified, CustodyInvalid}

// FileCustody is the custody of one file. Gone says that it left its path, Current
// that nothing tells it from its last read and no check failed, Signals what Scribo
// observed of its content (CONTRACT.md §4), and Parents what it was made from.
type FileCustody struct {
	store.FileRecord
	Custody Custody
	Reason  string
	Gone    bool
	Current bool
	Signals []store.Signal
	Parents []Parent
}

// SourceChecksum returns manifest.WeakChecksum or manifest.NoChecksum when f is
// held as verified and that is all its source gave to compare it with: its
// content is the one that came, and little or nothing says that it arrived whole.
func (f FileCustody) SourceChecksum() string {
	if f.Custody != CustodyVerified {
		return ""
	}
	return manifest.SourceChecksum(f.Expected.MD5, f.Expected.SHA256, f.Expected.BSDSum)
}

// SupersededFile is a file the source swapped under the same URL
// (RELIABILITY.md M2): it stays at Path, outside custody. By is the path of
// the file that superseded it, empty when none does.
type SupersededFile struct {
	ID         store.FileID
	Source     string
	Experiment string
	Sample     string
	Path       secret.Name
	By         secret.Name
}

// Duplicate is one content held under two or more accessions
// (RELIABILITY.md M19): counted as replicates, they inflate the evidence.
type Duplicate struct {
	Root  string
	Files []store.FileRecord
}

// SampleSummary is the funnel of one sample: the files declared, those done or
// adopted and those verified, but for the superseded. When the configuration names
// results, they are Expected of it, and Unprocessed is why it does not have them.
type SampleSummary struct {
	Accession   string
	IsReference bool
	Declared    int
	Downloaded  int
	Verified    int
	Expected    bool
	Unprocessed string
}

// ExperimentSummary is the funnel of an experiment, with the Reason it is not
// Complete. ExpectedFileCount is -1 when no fetch recorded it. Swapped files are
// declared anew, Outside ones LeftOut, and RecheckDue is why to ask again.
type ExperimentSummary struct {
	Source            string
	ID                string
	Type              string
	AskedAt           string
	RecheckDue        string
	ExpectedFileCount int
	Adopted           int
	Declared          int
	Downloaded        int
	Verified          int
	Complete          bool
	Reason            string
	Samples           []SampleSummary
	Empty             []string
	Rejected          []string
	Unlisted          []string
	Swapped           []secret.Name
	LeftOut           []manifest.LeftOut
	Outside           []secret.Name
}

// Report is the state of the study at At, under a window of Window. Files
// holds the files under custody, Superseded the ones the source swapped, and
// Open the discrepancies not resolved, the most severe first.
type Report struct {
	At          time.Time
	Window      time.Duration
	Experiments []ExperimentSummary
	Files       []FileCustody
	Superseded  []SupersededFile
	Duplicates  []Duplicate
	Open        []store.OpenDiscrepancy
	Interrupted *store.Interruption
}

// Processed counts the samples that have their results, and the ones they are
// expected of.
func (e ExperimentSummary) Processed() (processed, expected int) {
	for _, s := range e.Samples {
		if s.Expected {
			expected++
			if s.Unprocessed == "" {
				processed++
			}
		}
	}
	return processed, expected
}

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

func (r Report) OpenBySeverity() map[model.Severity]int {
	out := map[model.Severity]int{model.Fatal: 0, model.Blocking: 0, model.Advisory: 0}
	for _, d := range r.Open {
		out[d.Severity]++
	}
	return out
}

// Fatal reports whether something in the study is fatal: an open fatal
// discrepancy, or a file under custody gone from its path.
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

// LeftOut is what the configuration leaves out of every experiment.
func (r Report) LeftOut() []manifest.LeftOut {
	var out []manifest.LeftOut
	for _, e := range r.Experiments {
		out = append(out, e.LeftOut...)
	}
	return out
}

// Shortfalls is why each experiment that is not complete is not.
func (r Report) Shortfalls() []manifest.Shortfall {
	var out []manifest.Shortfall
	for _, e := range r.Experiments {
		if !e.Complete {
			out = append(out, manifest.Shortfall{Experiment: e.ID, Reason: e.Reason})
		}
	}
	return out
}

// Lacking reports whether an experiment is known to lack something. One that
// only adopt made is not complete, since nobody counted its files, and that
// alone is not known to be a lack.
func (r Report) Lacking() bool {
	return slices.ContainsFunc(r.Shortfalls(), func(s manifest.Shortfall) bool { return s.Reason != uncounted })
}

// Complete reports whether the study holds files and every experiment is
// complete (RELIABILITY.md M6).
func (r Report) Complete() bool { return r.Incomplete() == "" }

// Incomplete is why the study is not complete, as the first of its experiments
// that is not gives it, and empty when the study is.
func (r Report) Incomplete() string {
	for _, e := range r.Experiments {
		if !e.Complete {
			return e.Reason
		}
	}
	switch {
	case len(r.Experiments) == 0:
		return "no experiment is recorded"
	case len(r.Files) == 0:
		return "the configuration leaves out the whole study"
	}
	return ""
}

// ExitCode is 2 when something is fatal, 3 when the study has to be complete
// and is not, and 0 otherwise.
func (r Report) ExitCode(requireComplete bool) int {
	switch {
	case r.Fatal():
		return verifier.ExitFatal
	case requireComplete && !r.Complete():
		return verifier.ExitIncomplete
	}
	return verifier.ExitOK
}

// StatusOptions configures Status. A RecheckWindow of 0 is no window, Results
// without a Table expects none, and Now is the clock both windows are measured
// with, time.Now when nil.
type StatusOptions struct {
	Window        time.Duration
	RecheckWindow time.Duration
	Results       Results
	Now           func() time.Time
}

// Status derives the custody of every file and the funnel of every
// experiment from the store and the stat of each file under custody. It reads
// no content and writes nothing.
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
	all, err := st.Files(ctx)
	if err != nil {
		return report, err
	}
	var files []store.FileRecord
	outside := map[string][]secret.Name{}
	for _, f := range all {
		if f.LeftOut {
			outside[f.Experiment] = append(outside[f.Experiment], f.Path)
			continue
		}
		files = append(files, f)
	}
	report.Open, err = st.OpenDiscrepancies(ctx)
	if err != nil {
		return report, err
	}
	signals, err := st.Signals(ctx)
	if err != nil {
		return report, err
	}
	found := findings(report.Open)
	by := map[store.FileID]secret.Name{}
	holding := map[string]bool{}
	for _, f := range files {
		if f.Supersedes != "" {
			by[f.Supersedes] = f.Path
		}
		holding[sampleKey(f.Experiment, f.Sample)] = true
	}
	parents := parentsOf(all)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if f.Status == model.StatusSuperseded {
			report.Superseded = append(report.Superseded, SupersededFile{ID: f.ID, Source: f.Source, Experiment: f.Experiment, Sample: f.Sample, Path: f.Path, By: by[f.ID]})
			continue
		}
		c := FileCustody{FileRecord: f, Signals: signals[f.Root], Parents: parents[f.ID]}
		c.Custody, c.Reason, c.Gone = notCurrent(f, found[f.ID])
		if c.Custody == "" {
			c.Custody, c.Reason = ofAnother(c.Signals)
		}
		if c.Custody == "" {
			c.Current = true
			c.Custody, c.Reason = byAge(f, report.At, opts.Window)
		}
		report.Files = append(report.Files, c)
	}
	report.Experiments = summarize(experiments, report.Files, holding, outside, report.Open)
	for i := range report.Experiments {
		e := &report.Experiments[i]
		if e.AskedAt != "" && opts.RecheckWindow > 0 {
			e.RecheckDue = outOfWindow("the last answer of its source", e.AskedAt, report.At, opts.RecheckWindow)
		}
	}
	report.Duplicates = Duplicates(files)
	if opts.Results.Table != "" {
		err = expectResults(ctx, st, opts.Results, report.Experiments, all, signals)
	}
	conceal(st, &report)
	return report, err
}

// Duplicates returns each content that files done or adopted under two or more
// accessions share, but for a file out of the study and for a reference: two
// releases may well publish the same file.
func Duplicates(files []store.FileRecord) []Duplicate {
	index := map[string]int{}
	var all []Duplicate
	for _, f := range files {
		if f.LeftOut || f.Root == "" || f.Role == "reference" || (f.Status != model.StatusDone && f.Status != model.StatusAdopted) {
			continue
		}
		i, seen := index[f.Root]
		if !seen {
			i = len(all)
			index[f.Root] = i
			all = append(all, Duplicate{Root: f.Root})
		}
		all[i].Files = append(all[i].Files, f)
	}
	return slices.DeleteFunc(all, func(d Duplicate) bool {
		return !slices.ContainsFunc(d.Files, func(f store.FileRecord) bool { return f.Sample != d.Files[0].Sample })
	})
}

func findings(open []store.OpenDiscrepancy) map[store.FileID][]store.OpenDiscrepancy {
	out := map[store.FileID][]store.OpenDiscrepancy{}
	for _, d := range open {
		if d.File != "" && d.Severity != model.Advisory && failedCheck(d) {
			out[d.File] = append(out[d.File], d)
		}
	}
	return out
}

func failedCheck(d store.OpenDiscrepancy) bool {
	if d.Step != "fetch" && d.Step != "recheck" {
		return true
	}
	_, isCheck := diagnoses.Lookup(d.Field)
	return isCheck || d.Severity == model.Fatal
}

func declaredOf(field string, open []store.OpenDiscrepancy) map[string][]string {
	out := map[string][]string{}
	for _, d := range open {
		if d.Field == field && !slices.Contains(out[d.Experiment], d.Declared) {
			out[d.Experiment] = append(out[d.Experiment], d.Declared)
		}
	}
	return out
}

func repair(f store.FileRecord) string {
	if f.Origin == store.OriginAdopted {
		return "colligo adopt takes it again once the content it had is back at its path"
	}
	return "removing it lets fetch download it again"
}

func notCurrent(f store.FileRecord, found []store.OpenDiscrepancy) (Custody, string, bool) {
	adopted := f.Origin == store.OriginAdopted
	verified := "downloaded"
	if adopted {
		verified = "adopted"
	}
	switch {
	case f.Status == model.StatusStale:
		return CustodyInvalid, "a read found that it no longer matches what was verified when it was " + verified + "; it stays where it is, and " + repair(f), false
	case f.Status == model.StatusInvalid && !adopted:
		return CustodyInvalid, "its download failed a check; fetch names it", false
	case len(found) > 0:
		return CustodyInvalid, fmt.Sprintf("the last %s found %s (%s)", found[0].Step, found[0].Field, found[0].Severity), false
	case adopted && f.Status == model.StatusPending:
		return CustodyUnverified, "colligo adopt did not read it yet; run the same colligo adopt again", false
	case f.Status != model.StatusDone && f.Status != model.StatusAdopted:
		return CustodyUnverified, fmt.Sprintf("not downloaded (%s)", f.Status), false
	case f.LastVerifiedAt == "" || f.Baseline == nil:
		return CustodyUnverified, fmt.Sprintf("%s but never read by content; colligo verify reads it", f.Status), false
	}
	current, err := store.StatBaseline(f.Name)
	switch {
	case errors.Is(err, fs.ErrNotExist) && adopted:
		return CustodyStale, "it is gone from its path; put it back, since no source can send it again", true
	case errors.Is(err, fs.ErrNotExist):
		return CustodyStale, "it is gone from its path; fetch downloads it again", true
	case err != nil:
		return CustodyStale, fmt.Sprintf("its stat cannot be taken: %v", err), false
	case current != *f.Baseline:
		return CustodyStale, "its stat changed since its last read; colligo verify reads it", false
	}
	return "", "", false
}

func ofAnother(signals []store.Signal) (Custody, string) {
	for _, s := range signals {
		if s.Kind == store.SignalIdentityMismatch {
			return CustodyInvalid, fmt.Sprintf("its content is the one verified, but its results are not of the individual that the study declares (%s by %s): %s", s.Kind, s.Source, s.Detail)
		}
	}
	return "", ""
}

func outOfWindow(what, moment string, at time.Time, window time.Duration) string {
	last, err := store.ParseTime(moment)
	if err != nil {
		return fmt.Sprintf("%s has an unreadable time (%s)", what, moment)
	}
	age := at.Sub(last)
	switch {
	case age < 0:
		return fmt.Sprintf("%s is dated %s, after the clock of this machine: that clock was wrong or this one is", what, moment)
	case age > window:
		return fmt.Sprintf("%s was %s ago, beyond the window of %s", what, roundAge(age), Days(window))
	}
	return ""
}

func byAge(f store.FileRecord, at time.Time, window time.Duration) (Custody, string) {
	if why := outOfWindow("its last read", f.LastVerifiedAt, at, window); why != "" {
		return CustodyStale, why + "; colligo verify --deep reads it"
	}
	switch {
	case f.Status != model.StatusAdopted:
		return CustodyVerified, ""
	case f.Derivation != nil:
		return CustodyAdopted, "its content is the one adopted, and it was made from others of the study"
	}
	return CustodyAdopted, "its content is the one adopted, and no checksum was given to compare it with"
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

func summarize(experiments []store.ExperimentRecord, files []FileCustody, holding map[string]bool, outside map[string][]secret.Name, open []store.OpenDiscrepancy) []ExperimentSummary {
	rejected, unlisted := declaredOf(diagnoses.SourceRowRejected, open), declaredOf(diagnoses.SourceAccessionUnlisted, open)
	swapped, pending := map[store.FileID]bool{}, map[string][]store.OpenDiscrepancy{}
	for _, d := range open {
		swapped[d.File] = swapped[d.File] || strings.HasPrefix(d.Field, "swapped_")
		if d.Severity != model.Advisory {
			pending[d.Experiment] = append(pending[d.Experiment], d)
		}
	}
	out := make([]ExperimentSummary, 0, len(experiments))
	for _, e := range experiments {
		s := ExperimentSummary{Source: e.Source, ID: e.ID, Type: e.Type, AskedAt: e.FetchedAt, ExpectedFileCount: e.ExpectedFileCount, Rejected: rejected[e.ID], Unlisted: unlisted[e.ID], Outside: outside[e.ID]}
		runsOut := map[string]bool{}
		for _, l := range e.LeftOut {
			s.LeftOut = append(s.LeftOut, manifest.LeftOut{Experiment: e.ID, Run: l.Run, File: l.File, Reason: l.Reason})
			if l.Run != "" {
				runsOut[l.Run] = true
			}
		}
		samples := map[string]int{}
		var held []FileCustody
		for _, f := range files {
			if f.Experiment != e.ID {
				continue
			}
			held = append(held, f)
			i, ok := samples[f.Sample]
			if !ok {
				i = len(s.Samples)
				samples[f.Sample] = i
				s.Samples = append(s.Samples, SampleSummary{Accession: f.Sample, IsReference: f.Role == "reference"})
			}
			sample := &s.Samples[i]
			sample.Declared++
			s.Declared++
			if f.Origin == store.OriginAdopted {
				s.Adopted++
			}
			if f.Status == model.StatusDone || f.Status == model.StatusAdopted {
				sample.Downloaded++
				s.Downloaded++
			}
			if f.Custody == CustodyVerified {
				sample.Verified++
				s.Verified++
			}
			if swapped[f.ID] {
				s.Swapped = append(s.Swapped, f.Path)
			}
		}
		for _, accession := range e.Samples {
			if _, ok := samples[accession]; ok || holding[sampleKey(e.ID, accession)] || runsOut[accession] {
				continue
			}
			samples[accession] = len(s.Samples)
			s.Samples = append(s.Samples, SampleSummary{Accession: accession})
			s.Empty = append(s.Empty, accession)
		}
		s.Reason = shortfall(s, held, pending[e.ID])
		s.Complete = s.Reason == ""
		out = append(out, s)
	}
	return out
}

const uncounted = "no source has declared how many files the experiment has"

func shortfall(s ExperimentSummary, held []FileCustody, pending []store.OpenDiscrepancy) string {
	fetched := s.Declared - s.Adopted
	some := func(is func(FileCustody) bool) bool { return slices.ContainsFunc(held, is) }
	open := func(field string) bool {
		return slices.ContainsFunc(pending, func(d store.OpenDiscrepancy) bool { return strings.HasPrefix(d.Field, field) })
	}
	switch {
	case slices.ContainsFunc(pending, func(d store.OpenDiscrepancy) bool { return diagnoses.Misdeclared(d.Field) }):
		return "a run of the study does not fit the type or the chemistry that its experiment declares"
	case open(diagnoses.SourceRunReplaced):
		return "the study has a run and the one that the source put in its place, with the same reads"
	case fetched < s.ExpectedFileCount || some(func(f FileCustody) bool { return f.Origin != store.OriginAdopted && f.Status != model.StatusDone }):
		return "not every declared file is downloaded"
	case len(s.Empty) > 0:
		return "a sample has no file the source lists to download"
	case len(s.Unlisted) > 0:
		return "the source no longer lists part of the study"
	case open(diagnoses.SourceStatus):
		return "the source has withdrawn part of the study"
	case len(s.Rejected) > 0:
		return "the source returned a record that could not be used"
	case len(s.Swapped) > 0:
		return "the source has swapped a file of the study, and colligo fetch downloads the new one beside it"
	case s.ExpectedFileCount >= 0 && fetched > s.ExpectedFileCount:
		return "the study holds a file that the source does not declare"
	case s.Downloaded < s.Declared:
		return "not every adopted file is under custody"
	case some(func(f FileCustody) bool { return f.Gone }):
		return "a file is gone from its path"
	case some(func(f FileCustody) bool { return f.Custody == CustodyInvalid }):
		return "a file failed a check"
	case some(func(f FileCustody) bool { return !f.Current }):
		return "a file may have changed since its last read, and colligo verify reads it"
	case open("source_set_"):
		return "the source has changed the set of its files, and colligo recheck --upstream confirms that the study holds them"
	case open("release_unconfirmed"):
		return "a reference is not the file that its release was published with"
	case len(pending) > 0:
		return "a blocking finding is open"
	case s.ExpectedFileCount < 0 && (len(held) == 0 || some(func(f FileCustody) bool { return f.Derivation == nil })):
		return uncounted
	case len(held) == 0 && !slices.ContainsFunc(s.LeftOut, func(l manifest.LeftOut) bool { return l.Run != "" }):
		return "the experiment holds no file"
	}
	return ""
}
