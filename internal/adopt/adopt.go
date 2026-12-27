// Package adopt takes files that are already on disk under the custody of a
// study (SPEC §6). Each one is read once, where it is: adoption records a file,
// and never copies, moves or changes it.
package adopt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// File is one file to adopt. Format and MD5 are what the person who has it
// declares, empty when not known. Line is its line in the list, 0 without one.
type File struct {
	Line   int
	Name   secret.Name
	Sample string
	Format string
	MD5    string
}

// Request is a set of files of one experiment of one source, whose
// classification is the one the configuration declares. Derivation is nil for
// files that were not made from others of the study.
type Request struct {
	Source         string
	Classification string
	Experiment     string
	Type           string
	Derivation     *Derivation
	Files          []File
}

// Options of an adoption. DB is the database of the study, whose folder holds
// the files, and Workers the number of files read at the same time.
type Options struct {
	DB      secret.Name
	Workers int
}

// Outcome is what adopt did with one file.
type Outcome string

const (
	// Done: read, and it has the MD5 it was given with.
	Done Outcome = "done"
	// Adopted: read and under custody, with no checksum to compare it with.
	Adopted Outcome = "adopted"
	// Unchanged: adopted before, with the stat of its last read; not read.
	Unchanged Outcome = "unchanged"
	// Invalid: read, and a check of its content or of its pair failed.
	Invalid Outcome = "invalid"
	// Failed: read, and its MD5 is not the one it was given with.
	Failed Outcome = "failed"
	// Stale: read, and it is not the content the study took at this path.
	Stale Outcome = "stale"
	// Unreadable: gone, not readable, or changed during the read.
	Unreadable Outcome = "unreadable"
)

var Outcomes = []Outcome{Done, Adopted, Unchanged, Invalid, Failed, Stale, Unreadable}

// FileResult is the outcome of one file. Unchecked says that no extractor
// reads its format, so its content was not looked at, and NotCompared why its
// mate was not compared with it, empty when it was or when it has none.
type FileResult struct {
	ID          store.FileID
	Name        secret.Name
	Path        secret.Name
	Sample      string
	Format      string
	Unchecked   bool
	NotCompared string
	Outcome     Outcome
	Severity    model.Severity
	Reason      string
	Diverging   []int
	Failed      []model.Assertion
	Notes       []model.Assertion
	Root        string
	BytesRead   int64
}

func (f *FileResult) fail(outcome Outcome, severity model.Severity, reason string) {
	f.Outcome, f.Severity, f.Reason = outcome, severity, reason
}

// Result is what adopt did with the files of a request. Derivation is how they
// were made, from Parents, and nil for files that came from outside.
type Result struct {
	Files      []FileResult
	Duplicates []custody.Duplicate
	Derivation *store.Derivation
	Parents    []custody.Parent
}

func (r Result) Counts() map[Outcome]int {
	out := map[Outcome]int{}
	for _, o := range Outcomes {
		out[o] = 0
	}
	for _, f := range r.Files {
		out[f.Outcome]++
	}
	return out
}

// ExitCode follows RELIABILITY.md §1: 2 for a fatal file, 3 for a blocking
// one, which permissive lowers to 0, and 0 when every file is under custody.
func (r Result) ExitCode(permissive bool) int {
	code := verifier.ExitOK
	for _, f := range r.Files {
		switch {
		case f.Severity == model.Fatal:
			return verifier.ExitFatal
		case f.Severity == model.Blocking && !permissive:
			code = verifier.ExitIncomplete
		}
	}
	return code
}

// Adopt declares every file in the study, then reads each one and records what
// it found. A RefusedError, a ParentError or a NamingError leaves nothing recorded;
// with another error the run cannot go on, and what was read until then is kept.
func Adopt(ctx context.Context, st *store.Store, run *store.Run, req Request, opts Options) (Result, error) {
	files, err := check(opts.DB, req)
	if err != nil {
		return Result{}, err
	}
	made, err := against(ctx, st, req, files)
	if err != nil {
		return Result{}, err
	}
	if err := run.SaveSource(ctx, store.Source{ID: req.Source, Classification: req.Classification}); err != nil {
		return Result{}, err
	}
	for i := range files {
		if files[i].Name, files[i].path, err = st.Locate(files[i].Name); err != nil {
			return Result{}, err
		}
	}
	var samples []store.Sample
	recorded := map[store.SampleID]bool{}
	declared := make([]store.AdoptedFile, len(files))
	role := "run"
	if made != nil && made.ofReferences {
		role = "reference"
	}
	for i, f := range files {
		sample := store.Sample{Experiment: req.Experiment, Accession: f.Sample, Role: role}
		declared[i] = store.AdoptedFile{Sample: sample.ID(), Name: f.Name}
		if made != nil {
			derivation := made.derivation
			derivation.BuiltAt = f.written
			declared[i].Derivation = &derivation
		}
		if !recorded[sample.ID()] {
			recorded[sample.ID()] = true
			samples = append(samples, sample)
		}
	}
	ids, err := run.DeclareAdopted(ctx, store.Experiment{ID: req.Experiment, Source: req.Source, Type: req.Type}, samples, declared)
	if err != nil {
		return Result{}, err
	}
	res := Result{Files: make([]FileResult, len(files))}
	if made != nil {
		res.Derivation, res.Parents = &made.derivation, made.parents
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(max(opts.Workers, 1))
	for i, f := range files {
		guard.Go(g, func() error {
			out, err := take(gctx, st, run, ids[i], f)
			if err != nil {
				return err
			}
			res.Files[i] = out
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		res.Files = slices.DeleteFunc(res.Files, func(f FileResult) bool { return f.Outcome == "" })
		return res.shownBy(st), err
	}
	err = compareMates(ctx, st, run, req.Experiment, &res)
	return res.shownBy(st), err
}

func (r Result) shownBy(st *store.Store) Result {
	for i := range r.Files {
		r.Files[i].Sample = st.Shown(r.Files[i].Sample)
	}
	custody.ConcealDuplicates(st, r.Duplicates)
	r.Derivation = custody.ShownDerivation(st, r.Derivation)
	return r
}

func against(ctx context.Context, st *store.Store, req Request, files []taken) (*provenance, error) {
	experiments, err := st.Experiments(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range experiments {
		if e.ID == req.Experiment && e.Source != req.Source {
			return nil, &RefusedError{Problems: []Problem{{Reason: fmt.Sprintf("the study holds %s from the source %s, not from %s", st.Shown(e.ID), e.Source, req.Source)}}}
		}
	}
	records, err := st.Files(ctx)
	if err != nil {
		return nil, err
	}
	held := map[fsaccess.Key]*store.FileRecord{}
	for i, r := range records {
		held[fsaccess.KeyOf(r.Path.Raw)] = &records[i]
	}
	var problems []Problem
	for i := range files {
		f := &files[i]
		f.recorded = held[fsaccess.KeyOf(f.path.Raw)]
		if reason := conflict(st, req.Experiment, *f); reason != "" {
			problems = append(problems, Problem{Line: f.Line, Name: f.Name, Reason: reason})
		}
	}
	switch {
	case len(problems) > 0:
		return nil, &RefusedError{Problems: problems}
	case req.Derivation == nil:
		return nil, nil
	}
	return provenanceOf(ctx, st, req, files, records)
}

func conflict(st *store.Store, experiment string, f taken) string {
	r := f.recorded
	switch {
	case r == nil:
		return ""
	case r.LeftOut:
		return "colligo fetch downloaded it, and the configuration leaves it out of the study: adopt a copy of it at another path"
	case r.Origin != store.OriginAdopted:
		return "colligo fetch downloaded it into this study, and colligo verify checks it"
	case r.Experiment != experiment || r.Sample != f.Sample:
		return fmt.Sprintf("the study already holds it as the sample %s of %s", st.Shown(r.Sample), st.Shown(r.Experiment))
	case r.Status == model.StatusDone && f.MD5 != "" && f.MD5 != r.Expected.MD5:
		return fmt.Sprintf("the study verified it against the MD5 %s, and this one is another", r.Expected.MD5)
	}
	return ""
}

func underCustody(r *store.FileRecord) bool {
	return r != nil && !r.LeftOut && (r.Status == model.StatusDone || r.Status == model.StatusAdopted)
}

func take(ctx context.Context, st *store.Store, run *store.Run, id store.FileID, f taken) (FileResult, error) {
	held := underCustody(f.recorded) || f.recorded != nil && f.recorded.Status == model.StatusStale
	if held && f.MD5 == "" {
		f.MD5 = f.recorded.Expected.MD5
	}
	if held && f.inferred {
		f.Format = f.recorded.Format
	}
	out := FileResult{ID: id, Name: f.Name, Path: f.path, Sample: f.Sample, Format: f.Format, Unchecked: !format.Known(f.Format)}
	same, err := unchanged(ctx, st, f)
	if err != nil {
		return out, err
	}
	if same {
		out.Outcome, out.Root = Unchanged, f.recorded.Root
		return out, nil
	}
	read, baseline, err := custody.ReadOnce(ctx, f.Name, f.Format, false)
	out.BytesRead = read.Size
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.Is(err, custody.ErrChanged):
		out.fail(Unreadable, model.Blocking, err.Error()+"; adopt it when nothing writes it any more")
		return out, nil
	case err != nil:
		out.fail(Unreadable, model.Fatal, err.Error())
		return out, nil
	}
	out.Root = read.RootHex()
	if held && f.recorded.Root != out.Root {
		return replaced(ctx, st, run, out, *f.recorded, read)
	}
	adoption := store.Adoption{Status: model.StatusAdopted, MD5: f.MD5, Format: f.Format, Inferred: f.inferred, Read: read, Baseline: baseline}
	out.Outcome = Adopted
	if f.MD5 != "" {
		adoption.Status, out.Outcome = model.StatusDone, Done
	}
	for _, a := range verifier.Evaluate(f.Name, read, verifier.Expected{MD5: f.MD5}, f.Format, true) {
		out.judge(a)
	}
	if len(out.Failed) > 0 {
		adoption.Status, out.Outcome = model.StatusInvalid, Invalid
		if out.Failed[0].ID == diagnoses.ChecksumMismatch {
			adoption.Status, out.Outcome = model.StatusFailed, Failed
		}
	}
	adoption.Failed = out.Failed
	return out, run.SaveAdoption(ctx, id, adoption)
}

func (f *FileResult) judge(a model.Assertion) {
	switch {
	case a.Skipped && a.SkippedBy == verifier.MateRepeated:
		f.NotCompared = "a mate is there in more than one copy, so no pair is certain"
	case a.Skipped && a.SkippedBy == verifier.NoReadOrder:
		f.NotCompared = "an earlier version of colligo read its mate; run colligo verify --deep, which reads it again, and then this command"
	case a.Passed || a.Skipped:
	case a.Severity == model.Advisory:
		f.Notes = append(f.Notes, a)
	default:
		f.Failed = append(f.Failed, a)
		if a.Severity.Rank() > f.Severity.Rank() {
			f.Severity = a.Severity
		}
		f.Reason = strings.TrimPrefix(f.Reason+"; "+a.ID+": "+a.Observation, "; ")
	}
}

func unchanged(ctx context.Context, st *store.Store, f taken) (bool, error) {
	r := f.recorded
	if !underCustody(r) || r.Baseline == nil || f.MD5 != r.Expected.MD5 || f.Format != r.Format {
		return false, nil
	}
	if current, err := store.StatBaseline(f.Name); err != nil || current != *r.Baseline {
		return false, nil
	}
	stored, err := st.Facts(ctx, r.Root)
	return !format.Known(r.Format) || facts.Reusable(stored), err
}

func replaced(ctx context.Context, st *store.Store, run *store.Run, out FileResult, r store.FileRecord, read facts.Result) (FileResult, error) {
	groups, size, err := st.Groups(ctx, r.ID)
	if err != nil {
		return out, err
	}
	finding, diverging := custody.Compare(r, groups, size, read)
	out.Diverging = diverging
	out.fail(Stale, model.Fatal, finding.Observed+"; put back the content the study took, or adopt the new one under another name")
	if r.Status == model.StatusStale {
		return out, nil
	}
	return out, run.MarkStale(ctx, r.ID, diverging, *finding)
}

func compareMates(ctx context.Context, st *store.Store, run *store.Run, experiment string, res *Result) error {
	records, err := st.Files(ctx)
	if err != nil {
		return err
	}
	given := map[store.FileID]*FileResult{}
	samples := map[string][]store.FileRecord{}
	for i := range res.Files {
		f := &res.Files[i]
		given[f.ID] = f
		samples[f.Sample] = nil
	}
	for _, r := range records {
		if _, touched := samples[r.Sample]; touched && r.Experiment == experiment && r.Format == format.ContentFastq && underCustody(&r) {
			samples[r.Sample] = append(samples[r.Sample], r)
		}
	}
	found := map[store.FileID][]model.Assertion{}
	for _, files := range samples {
		reports := make([]*verifier.FileReport, len(files))
		for i, r := range files {
			stored, err := st.Facts(ctx, r.Root)
			if err != nil {
				return err
			}
			read := facts.Result{Facts: stored}
			if facts.Reusable(stored) {
				read = facts.WithStored(facts.Result{}, stored)
			}
			reports[i] = &verifier.FileReport{Name: r.Path, Status: verifier.StatusVerified, Content: format.ContentFastq, Result: read}
		}
		verifier.EvaluatePairs(reports)
		for i, r := range files {
			var pair FileResult
			for _, a := range reports[i].Assertions {
				pair.judge(a)
			}
			found[r.ID] = pair.Failed
			if f := given[r.ID]; f != nil {
				f.addPair(pair)
			}
		}
	}
	for _, d := range custody.Duplicates(records) {
		if slices.ContainsFunc(d.Files, func(r store.FileRecord) bool { return given[r.ID] != nil }) {
			res.Duplicates = append(res.Duplicates, d)
		}
	}
	return run.SavePairs(ctx, found)
}

func (f *FileResult) addPair(pair FileResult) {
	f.Notes = append(f.Notes, pair.Notes...)
	f.NotCompared = pair.NotCompared
	f.Failed = append(f.Failed, pair.Failed...)
	if len(pair.Failed) > 0 {
		f.fail(Invalid, pair.Severity, pair.Reason)
	}
}
