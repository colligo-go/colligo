// Package acquire is colligo get, with no database (SPEC §16): from what a
// source declares to verified files, an nf-core samplesheet and colligo.lock.
// It never imports store or source/*: the caller hands it the declaration.
package acquire

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/samplesheet"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const (
	SamplesheetName = "samplesheet.csv"
	defaultJobs     = 4
)

// Options of one run. Dir must be absolute, as the paths of the samplesheet are.
// Without Journal each file has its state file beside it. Progress and Finished
// run on the goroutines that download; an error of Finished ends the run.
type Options struct {
	Dir        secret.Name
	Jobs       int
	Permissive bool
	FS         fsaccess.FS
	Logger     downloader.Logger
	Progress   func(done, total int64)
	Downloader []downloader.Option
	Journal    func(run string, declared model.Artifact, name secret.Name) downloader.Journal
	Place      func(run string, declared model.Artifact) secret.Name
	Finished   func(File) error
}

func (o Options) settled() Options {
	if o.FS == nil {
		o.FS = fsaccess.OS{}
	}
	if o.Jobs <= 0 {
		o.Jobs = defaultJobs
	}
	if o.Logger == nil {
		o.Logger = silent{}
	}
	return o
}

func within(dir secret.Name, base string) secret.Name {
	return dir.Join(secret.NewName(base))
}

// File is where one declared file stands after the run. Err is what ended it;
// an invalid file has the reasons in Assertions. PairAs is the name it pairs
// under when Place put it elsewhere.
type File struct {
	Run        string
	Declared   model.Artifact
	Name       secret.Name
	PairAs     secret.Name
	Status     model.Status
	Err        error
	Facts      *facts.Result
	Stamp      fsaccess.Stamp
	Assertions []model.Assertion
}

// Excluded is a run that holds files but has no line in the samplesheet,
// and why.
type Excluded struct {
	Run    string
	Reason string
}

// Result of a run. Complete means every file is done and nothing blocking was
// found against the source: only then are the samplesheet and the lock written,
// unless the run is permissive. Empty lists the runs without a file.
type Result struct {
	Accession string
	Files     []File
	Empty     []string
	Report    verifier.Report
	Complete  bool
	Entries   []samplesheet.Entry
	Excluded  []Excluded
	Written   []secret.Name
	Removed   []secret.Name
	Kept      []Kept
}

// NameError is a file name from the source that cannot be a file of this
// directory: empty, a path, too long, not UTF-8, or the name of a file get
// writes itself (SPEC §17).
type NameError struct {
	Run    string
	Name   secret.Name
	Reason string
}

func (e *NameError) Error() string {
	return fmt.Sprintf("%s: the source names a file %s, which %s; it was not downloaded", e.Run, e.Name, e.Reason)
}

func (*NameError) Severity() model.Severity { return model.Blocking }

type planned struct {
	file    File
	request downloader.Request
}

// Get downloads every file decl lists into opts.Dir and reports on them. It
// returns an error only when nothing could be judged; after a cancellation the
// files keep their progress.
func Get(ctx context.Context, net transport.Transport, decl verifier.Declaration, opts Options) (Result, error) {
	opts = opts.settled()
	release, err := Hold(opts)
	if err != nil {
		return Result{}, err
	}
	defer release()
	out, err := Download(ctx, net, decl, opts)
	if err != nil {
		return out, err
	}
	out.Entries, out.Excluded = entries(decl, out)
	return out, settleOutputs(opts, &out)
}

// Download is Get without the samplesheet and the lock.
func Download(ctx context.Context, net transport.Transport, decl verifier.Declaration, opts Options) (Result, error) {
	opts = opts.settled()
	plan := planFiles(decl, opts)
	need, missing, err := stillToWrite(opts.FS, plan)
	if err != nil {
		return Result{}, err
	}
	space := downloader.NewSpaceGuard(opts.FS, within(opts.Dir, SamplesheetName), need, opts.Logger)
	if err := space.Check(); err != nil {
		return Result{}, err
	}
	if missing > 0 {
		if err := fsaccess.Probe(opts.FS, opts.Dir); err != nil {
			return Result{}, &downloader.DiskError{Name: opts.Dir, Op: "take a download", Err: err}
		}
	}
	own := []downloader.Option{downloader.WithFS(opts.FS), downloader.WithLogger(opts.Logger), downloader.WithSpaceGuard(space)}
	if opts.Progress != nil {
		var done atomic.Int64
		own = append(own, downloader.WithProgress(func(n int64) { opts.Progress(done.Add(n), need) }))
	}
	d, err := downloader.New(net, append(own, opts.Downloader...)...)
	if err != nil {
		return Result{}, err
	}

	var g errgroup.Group
	g.SetLimit(opts.Jobs)
	for i := range plan {
		p := &plan[i]
		if p.file.Err != nil {
			continue
		}
		guard.Go(&g, func() error {
			res, err := d.Get(ctx, p.request, journalFor(opts, p.file))
			p.file.Status, p.file.Err, p.file.Assertions = res.Status, err, res.Assertions
			opts.Logger.Debug("file finished", logf.Name("file", p.file.Name), logf.Str("status", string(res.Status)), logf.Err(err))
			if (res.Status != model.StatusDone && res.Status != model.StatusInvalid) || err != nil {
				return nil
			}
			p.file.Facts, p.file.Stamp = &res.Facts, res.Stamp
			if opts.Finished == nil {
				return nil
			}
			return opts.Finished(p.file)
		})
	}
	unrecorded := g.Wait()

	var files []File
	for _, p := range plan {
		files = append(files, p.file)
	}
	if err := errors.Join(ctx.Err(), unrecorded); err != nil {
		return Result{Accession: decl.Accession, Files: files}, err
	}
	return Judge(files, decl), nil
}

// Judge compares files with what decl declares, from the facts of their
// single read, and says whether the run is complete: every file done and
// nothing blocking against the source. It reads nothing.
func Judge(files []File, decl verifier.Declaration) Result {
	out := Result{Accession: decl.Accession, Files: files, Empty: emptyRuns(decl)}
	out.Report = report(out.Files, decl)
	out.Complete = complete(out)
	return out
}

func journalFor(opts Options, f File) downloader.Journal {
	if opts.Journal != nil {
		return opts.Journal(f.Run, f.Declared, f.Name)
	}
	return downloader.NewStateFile(opts.FS, downloader.StateFileFor(f.Name))
}

func planFiles(decl verifier.Declaration, opts Options) []planned {
	count := map[fsaccess.Key]int{}
	for _, s := range decl.Samples {
		for _, a := range s.Artifacts {
			count[fsaccess.KeyOf(a.Name.Raw)]++
		}
	}
	var plan []planned
	for _, s := range decl.Samples {
		for _, a := range s.Artifacts {
			beside := opts.Dir.Join(a.Name)
			name := beside
			if opts.Place != nil {
				name = opts.Place(s.Accession, a)
			}
			f := File{Run: s.Accession, Declared: a, Name: name, PairAs: beside, Status: model.StatusPending}
			if reason := unsafeName(a.Name); reason != "" {
				f.Err = &NameError{Run: s.Accession, Name: a.Name, Reason: reason}
			} else if count[fsaccess.KeyOf(a.Name.Raw)] > 1 {
				f.Err = &NameError{Run: s.Accession, Name: a.Name, Reason: "the source lists more than once"}
			}
			plan = append(plan, planned{file: f, request: requestFor(s, a, name)})
		}
	}
	return plan
}

func unsafeName(name secret.Name) string {
	if err := fsaccess.CheckFileName(name.Raw); err != nil {
		return err.Error()
	}
	for _, own := range []string{SamplesheetName, lockfile.FileName, fsaccess.LockFileName, recordName} {
		if fsaccess.HasBase(name.Raw, own) {
			return "is the name of a file get writes"
		}
	}
	for _, own := range []string{".part", ".colligo.json", ".colligo.json.tmp", ".tmp"} {
		if fsaccess.HasSuffix(name.Raw, own) {
			return "ends as a file get writes for its own progress"
		}
	}
	return ""
}

func requestFor(s model.Sample, a model.Artifact, name secret.Name) downloader.Request {
	container, content := format.FromName(name)
	declared := content
	if container != format.ContainerNone {
		declared = container
	}
	exp := verifier.Expected{MD5: a.MD5, SHA256: a.SHA256, BSDSum: a.BSDSum}
	if a.Size > 0 {
		size := a.Size
		exp.Size = &size
	}
	return downloader.Request{URL: a.URL, Name: name, Format: declared, Expected: exp, Identify: s.Layout == "REFERENCE"}
}

func stillToWrite(fsys fsaccess.FS, plan []planned) (need int64, missing int, err error) {
	for _, p := range plan {
		if p.file.Err != nil {
			continue
		}
		there, err := fsys.Exists(p.file.Name.Raw)
		if err != nil {
			return 0, 0, &downloader.DiskError{Name: p.file.Name, Op: "stat", Err: err}
		}
		if there {
			continue
		}
		part := p.file.Name.WithSuffix(".part")
		have, err := fsaccess.SizeOf(fsys, part.Raw)
		if err != nil {
			return 0, 0, &downloader.DiskError{Name: part, Op: "stat", Err: err}
		}
		missing++
		need += max(p.file.Declared.Size-have, 0)
	}
	return need, missing, nil
}

func report(files []File, decl verifier.Declaration) verifier.Report {
	var computed []verifier.Computed
	for _, f := range files {
		if f.Facts != nil {
			computed = append(computed, verifier.Computed{Name: f.Name, Result: *f.Facts, PairAs: f.PairAs})
		}
	}
	return verifier.CheckComputedAgainstSource(computed, decl, verifier.Options{})
}

// NoFileListed is what get and fetch say of a run the source declares
// without any file to download.
const NoFileListed = "the source lists no FASTQ file to download"

func emptyRuns(decl verifier.Declaration) []string {
	var out []string
	for _, s := range decl.Samples {
		if len(s.Artifacts) == 0 {
			out = append(out, s.Accession)
		}
	}
	return out
}

func complete(r Result) bool {
	if len(r.Files) == 0 || len(r.Empty) > 0 {
		return false
	}
	for _, f := range r.Files {
		if f.Status != model.StatusDone || f.Err != nil {
			return false
		}
	}
	return r.Report.ExitCode(false) == verifier.ExitOK
}

func fileReports(r verifier.Report) map[fsaccess.Key]*verifier.FileReport {
	out := map[fsaccess.Key]*verifier.FileReport{}
	for _, f := range r.Files {
		out[fsaccess.KeyOf(f.Name.Raw)] = f
	}
	return out
}

func entries(decl verifier.Declaration, r Result) ([]samplesheet.Entry, []Excluded) {
	reports := fileReports(r.Report)
	byRun := map[string][]File{}
	for _, f := range r.Files {
		byRun[f.Run] = append(byRun[f.Run], f)
	}
	failedRuns := map[string]bool{}
	if r.Report.Source != nil {
		for _, run := range r.Report.Source.Runs {
			for _, a := range run.Assertions {
				if !a.Passed && !a.Skipped && a.Severity.Rank() >= model.Blocking.Rank() {
					failedRuns[run.Accession] = true
				}
			}
		}
	}
	var out []samplesheet.Entry
	var excluded []Excluded
	samples, written := map[string]string{}, map[string]bool{}
	for _, s := range decl.Samples {
		samples[s.Accession] = sampleOf(s, decl.Accession)
		files := byRun[s.Accession]
		if len(files) == 0 {
			if len(s.Artifacts) == 0 {
				excluded = append(excluded, Excluded{Run: s.Accession, Reason: NoFileListed})
			}
			continue
		}
		reason := notDone(files, reports)
		if reason == "" && failedRuns[s.Accession] {
			reason = "the run does not match what the source declares"
		}
		if reason == "" {
			reason = failsCheck(files, reports)
		}
		if reason != "" {
			excluded = append(excluded, Excluded{Run: s.Accession, Reason: reason})
			continue
		}
		entry, note := entryOf(samples[s.Accession], files)
		if note != "" {
			excluded = append(excluded, Excluded{Run: s.Accession, Reason: note})
		}
		if entry != nil {
			out = append(out, *entry)
			written[s.Accession], written[entry.Sample] = true, true
		}
	}
	slices.SortStableFunc(out, func(a, b samplesheet.Entry) int {
		return cmp.Or(cmp.Compare(len(a.Sample), len(b.Sample)), strings.Compare(a.Sample, b.Sample))
	})
	for i, e := range excluded {
		if sample := samples[e.Run]; written[sample] && !written[e.Run] {
			excluded[i].Reason += fmt.Sprintf("; without it the sample %s is incomplete", sample)
		}
	}
	return out, excluded
}

func sampleOf(run model.Sample, asked string) string {
	if strings.HasPrefix(asked, "GS") && run.GEOSample != "" {
		return run.GEOSample
	}
	return run.Accession
}

func notDone(files []File, reports map[fsaccess.Key]*verifier.FileReport) string {
	for _, f := range files {
		switch {
		case f.Status == model.StatusInvalid && f.Err == nil:
			return fmt.Sprintf("%s fails its checks", f.Declared.Name)
		case f.Status != model.StatusDone || f.Err != nil || reports[fsaccess.KeyOf(f.Name.Raw)] == nil:
			return fmt.Sprintf("%s is not done", f.Declared.Name)
		}
	}
	return ""
}

func failsCheck(files []File, reports map[fsaccess.Key]*verifier.FileReport) string {
	for _, f := range files {
		if rep := reports[fsaccess.KeyOf(f.Name.Raw)]; rep.Status == verifier.StatusInvalid || rep.Status == verifier.StatusUnreadable {
			return fmt.Sprintf("%s fails a check", f.Declared.Name)
		}
	}
	return ""
}

func entryOf(sample string, files []File) (*samplesheet.Entry, string) {
	if len(files) == 1 {
		return &samplesheet.Entry{Sample: sample, Fastq1: files[0].Name}, ""
	}
	mates := map[fsaccess.Key][3]*File{}
	var stems []fsaccess.Key
	for i := range files {
		stem, mate, ok := format.PairKey(files[i].Declared.Name)
		if !ok {
			continue
		}
		key := fsaccess.KeyOf(stem.Raw)
		slot, seen := mates[key]
		if !seen {
			stems = append(stems, key)
		}
		slot[mate] = &files[i]
		mates[key] = slot
	}
	var pairs [][3]*File
	for _, key := range stems {
		if slot := mates[key]; slot[1] != nil && slot[2] != nil {
			pairs = append(pairs, slot)
		}
	}
	if len(pairs) != 1 {
		return nil, fmt.Sprintf("its %d files do not form one pair, and an nf-core/rnaseq line takes one file or one pair", len(files))
	}
	second := pairs[0][2].Name
	entry := &samplesheet.Entry{Sample: sample, Fastq1: pairs[0][1].Name, Fastq2: &second}
	if len(files) == 2 {
		return entry, ""
	}
	var left []string
	for _, f := range files {
		if f.Name != pairs[0][1].Name && f.Name != second {
			left = append(left, f.Declared.Name.String())
		}
	}
	return entry, fmt.Sprintf("its pair is in the samplesheet, but %s is not: an nf-core/rnaseq line takes one file or one pair (the file is downloaded and in colligo.lock)", strings.Join(left, ", "))
}

func settleOutputs(opts Options, r *Result) error {
	out, err := openOutputs(opts, r)
	if err != nil {
		return err
	}
	if !r.Complete && !opts.Permissive {
		return errors.Join(out.remove(SamplesheetName), out.remove(lockfile.FileName))
	}
	reports := fileReports(r.Report)
	var locked []lockfile.Entry
	for _, f := range r.Files {
		rep := reports[fsaccess.KeyOf(f.Name.Raw)]
		if f.Status != model.StatusDone || f.Facts == nil || rep == nil || rep.Status == verifier.StatusInvalid {
			continue
		}
		locked = append(locked, verifier.LockEntry(f.Declared.Name, *f.Facts, nil))
	}
	var sheet, lock bytes.Buffer
	if err := samplesheet.WriteRnaseq(&sheet, r.Entries); err != nil {
		return err
	}
	if err := lockfile.Write(&lock, locked); err != nil {
		return err
	}
	for _, output := range []struct {
		base  string
		data  []byte
		holds bool
	}{{SamplesheetName, sheet.Bytes(), len(r.Entries) > 0}, {lockfile.FileName, lock.Bytes(), len(locked) > 0}} {
		if !output.holds {
			if err := out.remove(output.base); err != nil {
				return err
			}
			continue
		}
		if err := out.write(output.base, output.data); err != nil {
			return err
		}
	}
	return nil
}

func writeAtomically(fsys fsaccess.FS, name secret.Name, data []byte) error {
	if err := fsaccess.WriteAtomically(fsys, name, data); err != nil {
		return &downloader.DiskError{Name: name, Op: "write", Err: err}
	}
	return nil
}

type silent struct{}

func (silent) Debug(string, ...logf.Field) {}
func (silent) Warn(string, ...logf.Field)  {}

type severe interface{ Severity() model.Severity }

// Severity is how much the state of the file weighs on the run: that of the
// error that ended it, fatal for an error that names none, blocking for a
// file that is not done, and none for a done file.
func (f File) Severity() model.Severity {
	if f.Err != nil {
		var s severe
		if errors.As(f.Err, &s) {
			return s.Severity()
		}
		return model.Fatal
	}
	if f.Status != model.StatusDone {
		return model.Blocking
	}
	return ""
}

// ExitCode follows RELIABILITY.md §1 over the files, the comparison with the
// source and the outputs. permissive turns 3 into 0 and never touches 2.
func (r Result) ExitCode(permissive bool) int {
	code := r.Report.ExitCode(permissive)
	missing := slices.ContainsFunc(r.Kept, func(k Kept) bool { return !k.Edited })
	if (len(r.Files) == 0 || len(r.Empty) > 0 || missing) && !permissive && code == verifier.ExitOK {
		code = verifier.ExitIncomplete
	}
	for _, f := range r.Files {
		switch f.Severity() {
		case model.Fatal:
			return verifier.ExitFatal
		case model.Blocking:
			if !permissive && code == verifier.ExitOK {
				code = verifier.ExitIncomplete
			}
		}
	}
	return code
}
