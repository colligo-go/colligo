// Package fetch is colligo fetch: what a source declares for an accession
// becomes rows of the study database, and its files are downloaded by the
// rules of get (acquire.Download) with their journal in the store.
package fetch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

// Request is one accession of one source, with what the configuration declares:
// the Classification of the source, Type, Chemistry and LeftOut of the experiment,
// and Assembly and Release, which a file of any genome has to be of.
type Request struct {
	Source         source.Source
	Accession      string
	Classification string
	Type           string
	Chemistry      string
	LeftOut        []store.LeftOut
	Assembly       string
	Release        string
}

// Options of a fetch. Root is the directory of the study, where each
// experiment has its directory, <source>/<experiment>. Permissive downloads what
// is not as the study declares too. The rest are those of acquire.Options.
type Options struct {
	Root       secret.Name
	Jobs       int
	Permissive bool
	FS         fsaccess.FS
	Logger     downloader.Logger
	Progress   func(done, total int64)
	Downloader []downloader.Option
}

type Asset struct {
	Name       secret.Name
	Kind       string
	Assembly   string
	Release    string
	Confidence string
}

// Result of a fetch: the files as acquire judged them, and what keeps the study
// from being complete (RELIABILITY.md M6), which the runs SetAside by the source
// do not. HeldBack says that no file was asked for until a run is left out.
type Result struct {
	Source     string
	Experiment string
	Dir        secret.Name
	Files      []acquire.File
	Empty      []string
	Rejected   []model.ValidationIssue
	Unlisted   []store.UnlistedRun
	Undeclared []secret.Name
	SetAside   []model.Sample
	LeftOut    []store.LeftOut
	Report     verifier.Report
	Assets     []Asset
	SetChanged *SourceSetError
	HeldBack   bool
	Complete   bool
}

// Failure is a blocking or fatal check that a file, a pair or a run failed.
// Files are the ones it condemns, and Run is empty when it is not of a run.
type Failure struct {
	Run   string
	Files []secret.Name
	Check model.Assertion
}

// Failures returns the checks failed by what arrived, those of the runs first,
// and by a done file that has the content verified and fails one now. A file
// that did not arrive or that changed is named by Files, with its error.
func (r Result) Failures() []Failure {
	var out []Failure
	add := func(run string, files []secret.Name, as []model.Assertion) {
		for _, a := range as {
			if a.Passed || a.Skipped || a.Severity.Rank() < model.Blocking.Rank() || a.ID == diagnoses.SourceFileMissing || a.ID == diagnoses.SourceRunFailed {
				continue
			}
			failure := Failure{Run: run, Files: files, Check: a}
			if ofTheRun(a.ID) {
				failure.Files = nil
			}
			out = append(out, failure)
		}
	}
	if r.Report.Source != nil {
		for _, run := range r.Report.Source.Runs {
			var files []secret.Name
			for _, f := range run.Files {
				if f.Local != nil {
					files = append(files, *f.Local)
				}
			}
			add(run.Accession, files, run.Assertions)
		}
	}
	for _, f := range r.Report.Files {
		add("", []secret.Name{f.Name}, f.Assertions)
	}
	for _, f := range r.Files {
		var recheck *downloader.RecheckError
		if errors.As(f.Err, &recheck) && recheck.Change == "" {
			add("", []secret.Name{f.Name}, f.Assertions)
		}
	}
	return out
}

func ofTheRun(id string) bool {
	return diagnoses.Misdeclared(id) || id == diagnoses.SourceRunReplaced
}

// SourceSetError is an experiment whose source declares another set of files
// than at the last fetch or recheck (RELIABILITY.md M6). Each file added or
// removed is a blocking discrepancy.
type SourceSetError struct {
	Experiment string
	Added      []secret.Name
	Removed    []secret.Name
}

func (e *SourceSetError) Error() string {
	var parts []string
	if len(e.Added) > 0 {
		parts = append(parts, "added "+joinNames(e.Added))
	}
	if len(e.Removed) > 0 {
		parts = append(parts, "no longer declared "+joinNames(e.Removed))
	}
	if len(parts) == 0 {
		parts = append(parts, "a file it had dropped is declared again")
	}
	return fmt.Sprintf("%s: the source set changed since the last fetch or recheck: %s", e.Experiment, strings.Join(parts, "; "))
}

func (*SourceSetError) Severity() model.Severity { return model.Blocking }

func joinNames(names []secret.Name) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n.String()
	}
	return strings.Join(out, ", ")
}

// UnconfirmedError is a reference file that its source lists today with
// another MD5 than the one it published the Release with, by the identity
// table: the source changed a release, or serves another file in its place.
type UnconfirmedError struct {
	Name    secret.Name
	Release string
}

func (e *UnconfirmedError) Error() string {
	return fmt.Sprintf("%s: the source published %s with another MD5 for this file, so only the directory it was downloaded from says that it is of this release", e.Name, e.Release)
}

func (*UnconfirmedError) Severity() model.Severity { return model.Blocking }

// ReferenceError is a file that is not the one declared: What is the release or
// assembly of a reference, or the entry or revision of a structure. Name is empty
// when the release asked for already differs from [reference] (SPEC §14).
type ReferenceError struct {
	Name     secret.Name
	What     string
	Declared string
	Observed string
}

func (e *ReferenceError) Error() string {
	if e.Name == (secret.Name{}) {
		return fmt.Sprintf("[reference] %s declares %s, and this is %s; nothing of it was downloaded", e.What, e.Declared, e.Observed)
	}
	return fmt.Sprintf("%s: its header says %s %s, and it was downloaded as %s", e.Name, e.What, e.Observed, e.Declared)
}

func (*ReferenceError) Severity() model.Severity { return model.Fatal }

// SwappedError is a done file whose source now declares, under the same URL,
// values its bytes do not have (RELIABILITY.md M2). The file is kept;
// Replacement is where the new one goes, empty when it has no row.
type SwappedError struct {
	Name        secret.Name
	Replacement secret.Name
	Changes     []store.Change
}

func (e *SwappedError) Error() string {
	var parts []string
	for _, c := range e.Changes {
		recorded := c.Recorded
		if recorded == "" {
			recorded = "none"
		}
		parts = append(parts, fmt.Sprintf("%s %s (it declared %s when the file was downloaded)", c.Field, c.Declared, recorded))
	}
	msg := fmt.Sprintf("%s: the source now declares %s for the same URL, which the file does not have; the source swapped the file", e.Name, strings.Join(parts, ", "))
	if e.Replacement == (secret.Name{}) {
		return msg + ". The one downloaded stays as it is, and colligo fetch downloads the new one beside it"
	}
	return fmt.Sprintf("%s, and the one downloaded is kept as it is, unchanged and still matching what was declared then. It stays at %s, now superseded, and the file the source declares now goes to %s; every result that used the old file is stale and must run again", msg, e.Name, e.Replacement)
}

func (*SwappedError) Severity() model.Severity { return model.Blocking }

// ReplacedError is a file the source replaced before its download ended:
// what arrived of the old one stays in its .part, and the next fetch
// downloads the new one beside it.
type ReplacedError struct {
	Name secret.Name
	Err  error
}

func (e *ReplacedError) Error() string {
	return fmt.Sprintf("%v; what arrived of the old one stays in %s, and the next colligo fetch downloads the new one beside it", e.Err, e.Name.WithSuffix(".part"))
}

func (e *ReplacedError) Unwrap() error { return e.Err }

func (*ReplacedError) Severity() model.Severity { return model.Blocking }

// ChangedError is a done file whose content on disk is no longer the one
// verified. The study holds it as stale, and nothing was written or deleted.
type ChangedError struct {
	Err error
}

func (e *ChangedError) Error() string {
	return fmt.Sprintf("%v; it is now stale, and every result that used it is stale with it; it stays where it is, and removing it lets fetch download it again", e.Err)
}

func (e *ChangedError) Unwrap() error { return e.Err }

func (*ChangedError) Severity() model.Severity { return model.Fatal }

// SourceFailedError is a source whose metadata could not be read: nothing
// was downloaded.
type SourceFailedError struct {
	Source    string
	Accession string
	Err       error
}

func (e *SourceFailedError) Error() string {
	return fmt.Sprintf("%s %s: %v", e.Source, e.Accession, e.Err)
}

func (e *SourceFailedError) Unwrap() error { return e.Err }

// LeftOutError is a file that the configuration leaves out while the source
// declares it: a run is judged with all its files, so only the whole run can be.
type LeftOutError struct {
	Name secret.Name
	Run  string
}

func (e *LeftOutError) Error() string {
	return fmt.Sprintf("left_out names %s, and the source declares it: take it off left_out, or leave out its whole run, %s", e.Name, e.Run)
}

func (*LeftOutError) Severity() model.Severity { return model.Blocking }

// Fetch records what req.Source declares for req.Accession, downloads the files
// and keeps their facts, unless a run is not as declared (M17) or is there twice
// (M19). An error is only for what could not be judged; progress is always kept.
func Fetch(ctx context.Context, run *store.Run, net transport.Transport, req Request, opts Options) (Result, error) {
	res, fetched, err := ask(ctx, run, &req, opts.Root)
	if err != nil {
		return res, err
	}
	if err := fsaccess.MkdirAll(res.Dir); err != nil {
		return res, &downloader.DiskError{Name: res.Dir, Op: "mkdir", Err: err}
	}
	release, err := acquire.Hold(acquire.Options{Dir: res.Dir, FS: opts.FS, Logger: opts.Logger})
	if err != nil {
		return res, err
	}
	defer release()
	declared, err := declare(ctx, run, req, fetched, &res)
	if err != nil {
		return res, err
	}
	asRecorded := slices.DeleteFunc(slices.Clone(declared.recorded), func(r recordedFile) bool { return len(r.Changes) > 0 })
	if err := declared.judgeRuns(ctx, run, asRecorded, &res); err != nil {
		return res, err
	}
	undecided := slices.ContainsFunc(res.Failures(), func(f Failure) bool { return ofTheRun(f.Check.ID) })
	if res.HeldBack = undecided && !opts.Permissive; res.HeldBack {
		for _, r := range declared.recorded {
			res.Files = append(res.Files, r.file())
		}
		return res, declared.saveMisdeclared(ctx, run, res)
	}
	if err := declared.makeDirs(); err != nil {
		return res, err
	}
	got, err := acquire.Download(ctx, net, declared.declares(declared.samples, fetched.Issues), declared.options(ctx, opts, run))
	res.Files, res.Report = shown(run.Study(), got.Files), got.Report
	res.Complete = res.Complete && (got.Complete || len(fetched.Samples) == 0)
	if err := errors.Join(err, declared.markChanged(context.WithoutCancel(ctx), run, res.Files)); err != nil {
		return res, err
	}
	swapped, err := declared.settle(ctx, run, &res, 0, fetched)
	if err == nil {
		err = run.SaveSwaps(ctx, res.Experiment, declared.judged, declared.swaps)
	}
	if err == nil && len(swapped) > 0 {
		err = declared.supersede(ctx, run, net, opts, &res, swapped, fetched)
	}
	if err == nil {
		err = declared.saveMisdeclared(ctx, run, res)
	}
	if err != nil {
		return res, err
	}
	return res, declared.saveChecks(ctx, run, res)
}

// Recheck asks req.Source again and records its answer as Fetch does, but it
// downloads nothing and reads no file (RELIABILITY.md M16): a done file has the
// content that the study kept of its last read. Report judges only the runs.
func Recheck(ctx context.Context, run *store.Run, req Request, root secret.Name) (Result, error) {
	res, fetched, err := ask(ctx, run, &req, root)
	if err != nil {
		return res, err
	}
	declared, err := declare(ctx, run, req, fetched, &res)
	if err != nil {
		return res, err
	}
	for _, r := range declared.recorded {
		f := r.file()
		if f.Status == model.StatusDone {
			if len(r.Changes) > 0 {
				stored, err := run.Facts(ctx, r.Root)
				if err != nil {
					return res, err
				}
				kept, err := facts.Kept(r.Root, stored)
				if err != nil {
					return res, fmt.Errorf("%s: %w; colligo fetch reads the file again", f.Name, err)
				}
				f.Facts = &kept
			}
			declared.compare(&f, r.Redeclaration)
		}
		res.Complete = res.Complete && f.Status == model.StatusDone && f.Err == nil
		res.Files = append(res.Files, f)
	}
	if err := declared.judgeRuns(ctx, run, declared.recorded, &res); err != nil {
		return res, err
	}
	if err := declared.saveMisdeclared(ctx, run, res); err != nil {
		return res, err
	}
	return res, run.SaveSwaps(ctx, res.Experiment, declared.judged, declared.swaps)
}

func (d *declaration) declares(samples []model.Sample, issues []model.ValidationIssue) verifier.Declaration {
	return verifier.Declaration{Source: d.source, Accession: d.accession, Type: d.typ, Chemistry: d.chemistry, Samples: samples, Issues: issues}
}

func (d *declaration) judgeRuns(ctx context.Context, run *store.Run, held []recordedFile, res *Result) error {
	kept, err := d.barcodeReads(ctx, run, held)
	if err != nil {
		return err
	}
	res.Report = verifier.CheckRuns(d.declares(d.current, nil), kept)
	res.Complete = res.Complete && len(res.Failures()) == 0
	return nil
}

func (d *declaration) barcodeReads(ctx context.Context, run *store.Run, held []recordedFile) (map[string]facts.Result, error) {
	if d.chemistry == "" {
		return nil, nil
	}
	wanted := map[placeKey]bool{}
	for _, s := range d.current {
		if i, ok := verifier.BarcodeRead(s); ok {
			wanted[placeOf(s.Accession, s.Artifacts[i].Name)] = true
		}
	}
	kept := map[string]facts.Result{}
	for _, r := range held {
		if r.Status != model.StatusDone || !wanted[placeOf(r.run, r.declared.Name)] {
			continue
		}
		stored, err := run.Facts(ctx, r.Root)
		if err != nil {
			return nil, err
		}
		kept[r.run] = facts.Result{Facts: facts.Newest(stored)}
	}
	return kept, nil
}

func (d *declaration) saveMisdeclared(ctx context.Context, run *store.Run, res Result) error {
	var found []store.Discrepancy
	for _, f := range res.Failures() {
		if !ofTheRun(f.Check.ID) {
			continue
		}
		observed := fmt.Sprintf("%s: %s, and the study declares %s", f.Run, f.Check.Observed, f.Check.Declared)
		if f.Check.ID == diagnoses.SourceRunReplaced {
			observed = fmt.Sprintf("%s: the source archived it and lists %s in its place, with the same reads", f.Run, f.Check.Declared)
		}
		found = append(found, store.Discrepancy{Experiment: d.experiment, Field: f.Check.ID, Declared: f.Run, Observed: observed, Severity: f.Check.Severity})
	}
	return run.SaveMisdeclaredRuns(ctx, d.experiment, found)
}

func ask(ctx context.Context, run *store.Run, req *Request, root secret.Name) (Result, source.Fetched, error) {
	res := Result{Source: req.Source.ID(), LeftOut: req.LeftOut}
	held, recorded, err := req.held(ctx, run, req.Accession)
	if err != nil {
		return res, source.Fetched{}, err
	}
	answer, err := upstream.Fetch(ctx, req.Source, req.Accession, accessions(held))
	if errors.Is(err, context.Canceled) {
		return res, source.Fetched{}, err
	}
	if answer.Absent != nil && !recorded {
		var failed error
		if held, recorded, failed = req.held(ctx, run, answer.Experiment.ID); failed != nil {
			return res, source.Fetched{}, failed
		}
		answer.Missing = accessions(held)
	}
	if err := run.SaveSource(ctx, store.Source{ID: res.Source, Classification: req.Classification}); err != nil {
		return res, source.Fetched{}, err
	}
	for _, raw := range answer.Raw {
		if err := run.SaveRawResponse(ctx, req.Accession, raw); err != nil {
			return res, source.Fetched{}, err
		}
	}
	if err != nil && (answer.Absent == nil || !recorded) {
		return res, source.Fetched{}, &SourceFailedError{Source: res.Source, Accession: run.Study().Shown(req.Accession), Err: err}
	}
	req.tellRuns(runsNamed(answer.Fetched))
	res.LeftOut = req.LeftOut
	fetched, err := without(run.Study(), req.LeftOut, runsOf(req.LeftOut), answer.Fetched)
	if err == nil {
		err = req.heldToReference(fetched)
	}
	if err != nil {
		return res, fetched, err
	}
	res.Experiment, res.Unlisted, res.SetAside = fetched.Experiment.ID, unlisted(answer, held), fetched.SetAside
	res.Dir, err = experimentDir(root, res.Source, res.Experiment)
	return res, fetched, err
}

func (r *Request) held(ctx context.Context, run *store.Run, experiment string) (held []store.Sample, recorded bool, err error) {
	all, err := run.RunsHeld(ctx, experiment)
	if err != nil {
		return nil, false, err
	}
	r.tellRuns(accessions(all))
	left := runsOf(r.LeftOut)
	for _, s := range all {
		if !slices.Contains(left, s.Accession) {
			held = append(held, s)
		}
	}
	return held, len(all) > 0, nil
}

func (r *Request) tellRuns(runs []string) {
	ids := map[fsaccess.Key]string{}
	for _, id := range runs {
		ids[fsaccess.KeyOf(secret.NewName(id).Raw)] = id
	}
	r.LeftOut = slices.Clone(r.LeftOut)
	for i, l := range r.LeftOut {
		if id := ids[fsaccess.KeyOf(l.File.Raw)]; l.Run == "" && id != "" {
			r.LeftOut[i] = store.LeftOut{Run: id, Reason: l.Reason}
		}
	}
}

func runsNamed(fetched source.Fetched) []string {
	var out []string
	for _, s := range slices.Concat(fetched.Samples, fetched.SetAside) {
		out = append(out, s.Accession)
	}
	for _, issue := range fetched.Issues {
		out = append(out, issue.Subject)
	}
	return out
}

func (r Request) heldToReference(fetched source.Fetched) error {
	reference, ok := r.Source.(source.Reference)
	if !ok {
		return nil
	}
	for _, s := range fetched.Samples {
		for _, a := range s.Artifacts {
			asset, ok := reference.Asset(fetched, a.Name)
			switch {
			case !ok || asset.Assembly == "":
			case r.Release != "" && !strings.EqualFold(asset.Release, r.Release):
				return &ReferenceError{What: "release", Declared: r.Release, Observed: asset.Release}
			case r.Assembly != "" && !strings.EqualFold(asset.Assembly, r.Assembly):
				return &ReferenceError{What: "assembly", Declared: r.Assembly, Observed: asset.Assembly}
			}
		}
	}
	return nil
}

func headerAgainst(f *acquire.File, asset Asset) error {
	fact, ok := f.Facts.Fact(identity.GTFHeaderKind)
	if !ok {
		return nil
	}
	var header identity.GTFHeader
	if err := json.Unmarshal(fact.Value, &header); err != nil {
		return nil
	}
	says, ok := identity.ParseGencode(header)
	switch {
	case !ok:
		return nil
	case says.Label != asset.Release:
		return &ReferenceError{Name: f.Name, What: "release", Declared: asset.Release, Observed: says.Label}
	case says.Assembly != "" && !strings.EqualFold(says.Assembly, asset.Assembly):
		return &ReferenceError{Name: f.Name, What: "assembly", Declared: asset.Assembly, Observed: says.Assembly}
	}
	return nil
}

func contentAgainst(f *acquire.File, declared source.Entry) error {
	says := identity.Entry{ID: "none"}
	if fact, ok := f.Facts.Fact(identity.EntryKind); ok {
		if err := json.Unmarshal(fact.Value, &says); err != nil {
			return err
		}
	}
	switch {
	case !says.Is(declared.ID):
		return &ReferenceError{Name: f.Name, What: "entry", Declared: declared.ID, Observed: says.ID}
	case says.Revision != declared.Revision:
		return &ReferenceError{Name: f.Name, What: "revision", Declared: declared.Revision, Observed: cmp.Or(says.Revision, "none")}
	}
	return nil
}

func runsOf(left []store.LeftOut) []string {
	var out []string
	for _, l := range left {
		if l.Run != "" {
			out = append(out, l.Run)
		}
	}
	return out
}

func without(study *store.Store, left []store.LeftOut, runs []string, fetched source.Fetched) (source.Fetched, error) {
	named := func(s model.Sample) bool { return slices.Contains(runs, s.Accession) }
	fetched.Samples, fetched.SetAside = slices.DeleteFunc(fetched.Samples, named), slices.DeleteFunc(fetched.SetAside, named)
	fetched.Issues = slices.DeleteFunc(fetched.Issues, func(i model.ValidationIssue) bool { return slices.Contains(runs, i.Subject) })
	files := map[fsaccess.Key]bool{}
	for _, l := range left {
		files[fsaccess.KeyOf(l.File.Raw)] = true
	}
	for _, s := range fetched.Samples {
		for _, a := range s.Artifacts {
			if files[fsaccess.KeyOf(a.Name.Raw)] {
				return fetched, &LeftOutError{Name: study.Conceal(a.Name), Run: study.Shown(s.Accession)}
			}
		}
	}
	return fetched, nil
}

func accessions(runs []store.Sample) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.Accession
	}
	return out
}

func unlisted(answer upstream.Answer, held []store.Sample) []store.UnlistedRun {
	missing := map[string]bool{}
	for _, run := range answer.Missing {
		missing[run] = true
	}
	var out []store.UnlistedRun
	for _, r := range held {
		if !missing[r.Accession] {
			continue
		}
		word := answer.Withdrawn[r.Accession]
		unconfirmed := word == "" && answer.Unconfirmed != nil
		if unconfirmed && !strings.EqualFold(r.SourceStatus, "public") {
			word = r.SourceStatus
		}
		reason := "the source no longer lists it"
		if answer.AskedArchive {
			reason += ": " + upstream.Why(word, answer.Unconfirmed)
		}
		out = append(out, store.UnlistedRun{Accession: r.Accession, Status: word, Reason: reason, Unconfirmed: unconfirmed})
	}
	return out
}

func (d *declaration) markChanged(ctx context.Context, run *store.Run, files []acquire.File) error {
	for i := range files {
		f := &files[i]
		var recheck *downloader.RecheckError
		if !errors.As(f.Err, &recheck) || recheck.Change == "" {
			continue
		}
		finding := store.Finding{Field: "groups_diverged", Declared: "the content verified when it was downloaded", Observed: recheck.Change}
		if err := run.MarkStale(ctx, d.files[fsaccess.KeyOf(f.Name.Raw)].ID(), recheck.Diverging, finding); err != nil {
			return err
		}
		f.Status, f.Err = model.StatusStale, &ChangedError{Err: f.Err}
	}
	return nil
}

func (d *declaration) saveChecks(ctx context.Context, run *store.Run, res Result) error {
	failed := map[store.FileID][]model.Assertion{}
	for _, f := range res.Files {
		if f.Facts == nil || f.Status == model.StatusSuperseded {
			continue
		}
		id := d.files[fsaccess.KeyOf(f.Name.Raw)].ID()
		failed[id] = nil
		var release *UnconfirmedError
		if errors.As(f.Err, &release) {
			failed[id] = append(failed[id], model.Assertion{ID: "release_unconfirmed", Declared: release.Release, Observed: f.Facts.MD5Hex(), Severity: model.Blocking})
		}
		var other *ReferenceError
		if errors.As(f.Err, &other) {
			failed[id] = append(failed[id], model.Assertion{ID: "reference_mismatch", Declared: other.Declared, Observed: other.Observed, Severity: model.Fatal})
		}
	}
	for _, failure := range res.Failures() {
		for _, name := range failure.Files {
			id := d.files[fsaccess.KeyOf(name.Raw)].ID()
			failed[id] = append(failed[id], failure.Check)
		}
	}
	return run.SaveChecks(ctx, failed)
}

func (d *declaration) options(ctx context.Context, opts Options, run *store.Run) acquire.Options {
	return acquire.Options{
		Dir:        d.dir,
		Jobs:       opts.Jobs,
		FS:         opts.FS,
		Logger:     opts.Logger,
		Progress:   opts.Progress,
		Downloader: opts.Downloader,
		Place: func(sample string, a model.Artifact) secret.Name {
			if name, ok := d.places[placeOf(sample, a.Name)]; ok {
				return name
			}
			return d.dir.Join(a.Name)
		},
		Journal: func(sample string, a model.Artifact, name secret.Name) downloader.Journal {
			if f, ok := d.files[fsaccess.KeyOf(name.Raw)]; ok {
				return run.Journal(f.ID(), name)
			}
			return run.Journal(store.IdentityFor(store.SampleIDFor(d.experiment, sample), a.URL), name)
		},
		Finished: func(f acquire.File) error {
			ctx := context.WithoutCancel(ctx)
			if err := run.SaveFacts(ctx, *f.Facts); err != nil || f.Status != model.StatusDone {
				return err
			}
			return run.MarkVerified(ctx, d.files[fsaccess.KeyOf(f.Name.Raw)].ID(), f.Facts.RootHex(), store.BaselineOf(f.Stamp))
		},
	}
}

type placeKey struct {
	sample   string
	declared fsaccess.Key
}

func placeOf(sample string, declared secret.Name) placeKey {
	return placeKey{sample, fsaccess.KeyOf(declared.Raw)}
}

func (d *declaration) settle(ctx context.Context, run *store.Run, res *Result, from int, fetched source.Fetched) ([]int, error) {
	var swapped []int
	for i := from; i < len(res.Files); i++ {
		f := &res.Files[i]
		if f.Status == model.StatusSuperseded && f.Err != nil {
			f.Err = &ReplacedError{Name: f.Name, Err: f.Err}
		}
		if f.Facts == nil || f.Status != model.StatusDone {
			continue
		}
		file := d.files[fsaccess.KeyOf(f.Name.Raw)]
		if re, ok := d.done[fsaccess.KeyOf(f.Name.Raw)]; ok {
			d.compare(f, re)
			if f.Err != nil {
				res.Complete = false
				swapped = append(swapped, i)
				continue
			}
		}
		if d.reference != nil {
			asset, ok, err := d.recordAsset(ctx, run, file, f, fetched)
			if err != nil {
				return swapped, err
			}
			if ok {
				res.Assets = append(res.Assets, asset)
			}
		}
		if d.structures != nil {
			if entry, ok := d.structures.Entry(fetched, declaredAs(f.Declared.Name, fetched)); ok && f.Err == nil {
				f.Err = contentAgainst(f, entry)
			}
		}
		res.Complete = res.Complete && f.Err == nil
	}
	return swapped, nil
}

func (d *declaration) supersede(ctx context.Context, run *store.Run, net transport.Transport, opts Options, res *Result, swapped []int, fetched source.Fetched) error {
	var samples []model.Sample
	index := map[string]int{}
	for _, i := range swapped {
		old := &res.Files[i]
		var why *SwappedError
		if !errors.As(old.Err, &why) {
			return fmt.Errorf("%s: only a file the source swapped is superseded, and its error is another: %w", old.Name, old.Err)
		}
		recorded := d.files[fsaccess.KeyOf(old.Name.Raw)]
		sample, a, ok := d.declaredNow(old.Run, old.Declared.Name)
		if !ok {
			return fmt.Errorf("%s: the source no longer declares the file it swapped", old.Name)
		}
		beside := d.dir.Join(a.Name)
		f := store.File{Sample: recorded.Sample, URL: recorded.URL, Name: beside, Format: a.Format, Size: a.Size, MD5: a.MD5, SHA256: a.SHA256, BSDSum: a.BSDSum, PairID: a.PairID}.InPlaceOf(recorded.ID())
		sub := f.Name.Dir()
		if err := fsaccess.MkdirAll(sub); err != nil {
			return &downloader.DiskError{Name: sub, Op: "mkdir", Err: err}
		}
		if err := run.Supersede(ctx, f, swapReason(why, f.ID())); err != nil {
			return err
		}
		name, _, err := run.Study().Locate(f.Name)
		if err != nil {
			return err
		}
		f.Name = name
		why.Replacement = f.Name
		old.Status = model.StatusSuperseded
		d.files[fsaccess.KeyOf(f.Name.Raw)] = f
		d.places[placeOf(old.Run, a.Name)] = f.Name
		k, seen := index[sample.Accession]
		if !seen {
			k = len(samples)
			index[sample.Accession] = k
			sample.Artifacts = nil
			samples = append(samples, sample)
		}
		samples[k].Artifacts = append(samples[k].Artifacts, a)
	}
	from := len(res.Files)
	got, err := acquire.Download(ctx, net, d.declares(samples, nil), d.options(ctx, opts, run))
	res.Files = append(res.Files, shown(run.Study(), got.Files)...)
	if err != nil {
		return err
	}
	if _, err := d.settle(ctx, run, res, from, fetched); err != nil {
		return err
	}
	var current []acquire.File
	for _, f := range res.Files {
		if f.Status != model.StatusSuperseded {
			current = append(current, f)
		}
	}
	res.Report = acquire.Judge(current, d.declares(d.current, fetched.Issues)).Report
	res.Complete = false
	return nil
}

func (d *declaration) declaredNow(run string, name secret.Name) (model.Sample, model.Artifact, bool) {
	for _, s := range d.current {
		if s.Accession != run {
			continue
		}
		for _, a := range s.Artifacts {
			if fsaccess.KeyOf(a.Name.Raw) == fsaccess.KeyOf(name.Raw) {
				return s, a, true
			}
		}
	}
	return model.Sample{}, model.Artifact{}, false
}

func swapReason(why *SwappedError, by store.FileID) string {
	var parts []string
	if why != nil {
		for _, c := range why.Changes {
			parts = append(parts, c.Field+" "+c.Declared)
		}
	}
	return fmt.Sprintf("the source swapped the file under the same URL (it now declares %s); superseded by %s", strings.Join(parts, ", "), by)
}

func experimentDir(root secret.Name, sourceID, experiment string) (secret.Name, error) {
	base := strings.ReplaceAll(experiment, " ", "_")
	switch {
	case base == "" || base == "." || base == "..":
		return secret.Name{}, errors.New("the name that the source gives to the experiment cannot be that of a folder")
	case strings.ContainsAny(base, "/\\\x00") || !utf8.ValidString(base) || len(base) > 255:
		return secret.Name{}, errors.New("the name that the source gives to the experiment cannot be that of a folder")
	}
	return root.Join(secret.NewName(sourceID)).Join(secret.NewName(base)), nil
}

func experimentType(req Request) string {
	if req.Type != "" {
		return req.Type
	}
	switch req.Source.(type) {
	case source.Reference:
		return "reference"
	case source.Structures:
		return "structure"
	}
	return "unknown"
}

type declaration struct {
	reference  source.Reference
	structures source.Structures
	source     string
	experiment string
	accession  string
	typ        string
	chemistry  string
	dir        secret.Name
	files      map[fsaccess.Key]store.File
	places     map[placeKey]secret.Name
	done       map[fsaccess.Key]store.Redeclaration
	recorded   []recordedFile
	judged     []store.FileID
	swaps      []store.Discrepancy
	samples    []model.Sample
	current    []model.Sample
}

type recordedFile struct {
	run      string
	declared model.Artifact
	err      error
	store.Redeclaration
}

func (r recordedFile) file() acquire.File {
	return acquire.File{Run: r.run, Declared: r.declared, Name: r.Recorded.Name, Status: r.Status, Err: r.err}
}

func declare(ctx context.Context, run *store.Run, req Request, fetched source.Fetched, res *Result) (*declaration, error) {
	exp, dir, study := fetched.Experiment, res.Dir, run.Study()
	out := &declaration{source: res.Source, experiment: exp.ID, accession: req.Accession, typ: req.Type, chemistry: req.Chemistry, dir: dir, files: map[fsaccess.Key]store.File{}, places: map[placeKey]secret.Name{}, done: map[fsaccess.Key]store.Redeclaration{}}
	out.reference, _ = req.Source.(source.Reference)
	out.structures, _ = req.Source.(source.Structures)
	var members []store.SetMember
	for _, s := range fetched.Samples {
		sample := store.SampleIDFor(exp.ID, s.Accession)
		for _, a := range s.Artifacts {
			members = append(members, store.SetMember{Identity: store.IdentityFor(sample, a.URL), Sample: sample, Label: secret.NewName(s.Accession).Join(a.Name)})
		}
	}
	if err := run.SaveExperiment(ctx, store.Experiment{ID: exp.ID, Source: req.Source.ID(), Type: experimentType(req), ExpectedFileCount: len(members)}); err != nil {
		return out, err
	}
	set, err := run.SaveSourceSet(ctx, exp.ID, members, req.LeftOut)
	if err != nil {
		return out, err
	}
	if set.Changed {
		for i, label := range set.Added {
			set.Added[i] = study.Conceal(label)
		}
		res.SetChanged = &SourceSetError{Experiment: study.Shown(exp.ID), Added: set.Added, Removed: set.Removed}
	}
	settled := runsOf(req.LeftOut)
	res.Complete = len(fetched.Samples)+len(settled) > 0
	for _, s := range fetched.Samples {
		if len(s.Artifacts) == 0 {
			res.Empty = append(res.Empty, s.Accession)
		} else {
			settled = append(settled, s.Accession)
		}
	}
	if err := run.SaveRunsWithoutFiles(ctx, exp.ID, res.Empty, settled); err != nil {
		return out, err
	}
	for _, issue := range fetched.Issues {
		if issue.Severity == model.Blocking {
			res.Rejected = append(res.Rejected, issue)
		}
	}
	if err := run.SaveRejectedRecords(ctx, exp.ID, res.Rejected); err != nil {
		return out, err
	}
	for _, s := range fetched.Samples {
		sample := store.Sample{Experiment: exp.ID, Accession: s.Accession, Role: roleOf(s), Paired: pairedOf(s), SourceStatus: s.SourceStatus}
		if err := run.SaveSample(ctx, sample); err != nil {
			return out, err
		}
		s.Artifacts = concealed(study, s.Artifacts)
		out.current = append(out.current, s)
		s.Artifacts = slices.Clone(s.Artifacts)
		for i, a := range s.Artifacts {
			if err := fsaccess.CheckFileName(a.Name.Raw); err != nil {
				refused := store.Redeclaration{Status: model.StatusPending, Recorded: store.File{Name: a.Name}}
				out.recorded = append(out.recorded, recordedFile{s.Accession, a, &acquire.NameError{Run: study.Shown(s.Accession), Name: a.Name, Reason: err.Error()}, refused})
				continue
			}
			name := dir.Join(a.Name)
			f := store.File{Sample: sample.ID(), URL: a.URL, Name: name, Format: a.Format, Size: a.Size, MD5: a.MD5, SHA256: a.SHA256, BSDSum: a.BSDSum, PairID: a.PairID}
			re, err := run.SaveFile(ctx, f)
			if err != nil {
				return out, err
			}
			name = re.Recorded.Name
			out.recorded = append(out.recorded, recordedFile{s.Accession, a, nil, re})
			out.files[fsaccess.KeyOf(name.Raw)] = re.Recorded
			out.places[placeOf(s.Accession, a.Name)] = name
			if re.Status == model.StatusDone && len(re.Changes) > 0 {
				out.done[fsaccess.KeyOf(name.Raw)] = re
				s.Artifacts[i].Size, s.Artifacts[i].MD5, s.Artifacts[i].SHA256, s.Artifacts[i].BSDSum = re.Recorded.Size, re.Recorded.MD5, re.Recorded.SHA256, re.Recorded.BSDSum
			}
		}
		out.samples = append(out.samples, s)
	}
	gone := map[store.SampleID]bool{}
	for _, u := range res.Unlisted {
		gone[store.SampleIDFor(exp.ID, u.Accession)] = true
	}
	for _, f := range set.Undeclared {
		if !gone[f.Sample] && out.reference == nil {
			res.Undeclared = append(res.Undeclared, f.Path)
		}
	}
	res.Complete = res.Complete && !set.Changed && len(res.Empty)+len(res.Rejected)+len(res.Unlisted)+len(res.Undeclared) == 0
	return out, run.SaveUnlistedRuns(ctx, exp.ID, res.Unlisted)
}

func concealed(study *store.Store, declared []model.Artifact) []model.Artifact {
	if !study.Restricted() {
		return declared
	}
	out := slices.Clone(declared)
	for i, a := range out {
		out[i].Name, out[i].URL = study.Conceal(a.Name), a.URL.Restrict()
	}
	return out
}

func shown(study *store.Store, files []acquire.File) []acquire.File {
	for i := range files {
		var bad *acquire.NameError
		if errors.As(files[i].Err, &bad) {
			files[i].Err = &acquire.NameError{Run: study.Shown(bad.Run), Name: bad.Name, Reason: bad.Reason}
		}
	}
	return files
}

func declaredAs(name secret.Name, fetched source.Fetched) secret.Name {
	for _, s := range fetched.Samples {
		for _, a := range s.Artifacts {
			if fsaccess.KeyOf(a.Name.Raw) == fsaccess.KeyOf(name.Raw) {
				return a.Name
			}
		}
	}
	return secret.Name{}
}

func (d *declaration) makeDirs() error {
	for _, f := range d.files {
		if dir := f.Name.Dir(); fsaccess.KeyOf(dir.Raw) != fsaccess.KeyOf(d.dir.Raw) {
			if err := fsaccess.MkdirAll(dir); err != nil {
				return &downloader.DiskError{Name: dir, Op: "mkdir", Err: err}
			}
		}
	}
	return nil
}

func (d *declaration) compare(f *acquire.File, re store.Redeclaration) {
	id := re.Recorded.ID()
	d.judged = append(d.judged, id)
	var swapped []store.Change
	for _, c := range re.Changes {
		held := heldBy(*f.Facts, c.Field)
		if held == c.Declared {
			continue
		}
		swapped = append(swapped, c)
		d.swaps = append(d.swaps, store.Discrepancy{Experiment: d.experiment, File: id, Field: "swapped_" + c.Field, Declared: c.Declared, Observed: held, Severity: model.Blocking})
	}
	if len(swapped) > 0 {
		f.Err = &SwappedError{Name: f.Name, Changes: swapped}
	}
}

func heldBy(content facts.Result, field string) string {
	switch field {
	case "size":
		return strconv.FormatInt(content.Size, 10)
	case "md5":
		return content.MD5Hex()
	case "bsd_sum":
		return content.BSDSum()
	}
	return content.SHA256Hex()
}

func roleOf(s model.Sample) string {
	if s.Layout == "REFERENCE" {
		return "reference"
	}
	return "run"
}

func pairedOf(s model.Sample) *bool {
	var paired bool
	switch s.Layout {
	case "PAIRED":
		paired = true
	case "SINGLE":
	default:
		return nil
	}
	return &paired
}

func (d *declaration) recordAsset(ctx context.Context, run *store.Run, file store.File, f *acquire.File, fetched source.Fetched) (Asset, bool, error) {
	published := declaredAs(f.Declared.Name, fetched)
	described, ok := d.reference.Asset(fetched, published)
	if !ok {
		return Asset{}, false, nil
	}
	asset := Asset{Name: f.Name, Kind: described.Kind, Assembly: described.Assembly, Release: described.Release, Confidence: "confirmed"}
	f.Err = headerAgainst(f, asset)
	if f.Err == nil && republished(f.Facts.MD5Hex(), published.String(), asset.Release) {
		f.Err = &UnconfirmedError{Name: f.Name, Release: asset.Release}
	}
	if f.Err != nil {
		asset.Confidence = "inferred"
	}
	saved := store.ReferenceAsset{File: file.ID(), Experiment: d.experiment, Kind: asset.Kind, Assembly: asset.Assembly, Release: asset.Release, Confidence: asset.Confidence}
	if convention := verifier.ConventionOf(*f.Facts); convention != "unknown" {
		saved.Convention = convention
	}
	if seqcol, ok := verifier.CollectionOf(*f.Facts); ok {
		saved.Seqcol, saved.Coordinates = seqcol.Digest, seqcol.CoordDigest
	}
	return asset, true, run.SaveReferenceAsset(ctx, saved)
}

func republished(md5, asset, release string) bool {
	known, err := identity.KnownChecksums()
	if err != nil {
		return true
	}
	label := verifier.LockRelease(release)
	return slices.ContainsFunc(known, func(c identity.Checksum) bool {
		return verifier.LockRelease(c.Label) == label && c.Asset == asset && c.MD5 != md5
	})
}

// ExitCode is the exit code of RELIABILITY.md §1 for the fetch: 0 when
// every file is done and nothing blocking is pending, 2 for a fatal file,
// 3 when something blocking is pending, as get decides.
func (r Result) ExitCode(permissive bool) int {
	if r.Complete && len(r.Files) == 0 {
		return verifier.ExitOK
	}
	code := acquire.Result{Files: r.Files, Report: r.Report}.ExitCode(permissive)
	if code == verifier.ExitOK && !permissive && !r.Complete {
		return verifier.ExitIncomplete
	}
	return code
}
