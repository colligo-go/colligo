// Package acquire is colligo get: from what a source declares for an
// accession to verified files, an nf-core samplesheet and colligo.lock, with
// no database (SPEC §16). Each file is fetched by the downloader to a .part
// next to its final name, with its progress in a state file beside it, so a
// new run resumes where the last one stopped. The report is built from the
// facts of the single read of each download (verifier.CheckComputedAgainstSource),
// never from a second read. It never imports store or source/*: the caller
// hands it the declaration.
package acquire

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/manifest"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/samplesheet"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"
)

const (
	SamplesheetName = "samplesheet.csv"
	defaultJobs     = 4
	maxNameBytes    = 255
)

// Options of one run. Dir is the directory the files, their state files,
// the samplesheet and the lock go to; it must be absolute, since the
// samplesheet names the files by absolute path. Downloader options (an
// AIMD, a clock) are added to the ones acquire sets itself. Progress, when
// set, is called from the goroutines that write with the bytes written so
// far and the bytes the run had still to download when it began. Journal,
// when set, gives the progress journal of each file; without it each file
// has its state file beside it, as get keeps it. Finished, when set, is
// called with each file that has facts as soon as it ends, from the
// goroutine that downloaded it; its error ends the run.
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
	return secret.NewName(fsaccess.Within(dir.Raw, base))
}

// File is where one declared file stands after the run. Err is what ended
// it in this run, nil when it is done and read again without a problem or
// invalid with its assertions in Assertions. Facts are those of the single
// read of a done file, or of the bytes an invalid file kept, so that the
// report says why it failed, and Stamp the stat taken with that read. PairAs is the name it pairs under with its
// mates, Dir/<the name the source gives it>: Name, unless Place put the
// file elsewhere.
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

// Result of a run. Complete means every declared file is done and the
// comparison with the source found nothing blocking: only then are the
// samplesheet and the lock written, unless the run was permissive. Written
// names what was written, Removed the outputs of an earlier run that no
// longer hold and were taken away. Empty lists the runs the source declares
// without any file to download: each is blocking, so a run that holds one
// is never complete (RELIABILITY.md M6).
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

// Get downloads every file decl lists into opts.Dir and reports on them.
// It returns an error only when nothing could be judged: the free space
// does not cover the download (RELIABILITY.md M10), the disk cannot be
// read, or ctx was cancelled, in which case the files keep their progress
// and the Result holds what was reached.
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
	if out.Complete || opts.Permissive {
		err = writeOutputs(opts, &out)
	} else {
		err = removeStale(opts, &out)
	}
	return out, err
}

// Download is Get without the samplesheet and the lock: every file decl
// lists is downloaded into opts.Dir with the parallelism, the shared
// limits, the resume rules and the free-space guard of get, and judged
// from the facts of its single read. It returns an error only when nothing
// could be judged, as Get does.
func Download(ctx context.Context, net transport.Transport, decl verifier.Declaration, opts Options) (Result, error) {
	opts = opts.settled()
	plan := planFiles(decl, opts)
	need, err := stillToWrite(opts.FS, plan)
	if err != nil {
		return Result{}, err
	}
	guard := downloader.NewSpaceGuard(opts.FS, within(opts.Dir, SamplesheetName), need, opts.Logger)
	if err := guard.Check(); err != nil {
		return Result{}, err
	}
	own := []downloader.Option{downloader.WithFS(opts.FS), downloader.WithLogger(opts.Logger), downloader.WithSpaceGuard(guard)}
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
		g.Go(func() error {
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
	count := map[string]int{}
	for _, s := range decl.Samples {
		for _, a := range s.Artifacts {
			count[a.Name.String()]++
		}
	}
	var plan []planned
	for _, s := range decl.Samples {
		for _, a := range s.Artifacts {
			base := a.Name.String()
			beside := within(opts.Dir, base)
			name := beside
			if opts.Place != nil {
				name = opts.Place(s.Accession, a)
			}
			f := File{Run: s.Accession, Declared: a, Name: name, PairAs: beside, Status: model.StatusPending}
			if reason := unsafeName(base); reason != "" {
				f.Err = &NameError{Run: s.Accession, Name: a.Name, Reason: reason}
			} else if count[base] > 1 {
				f.Err = &NameError{Run: s.Accession, Name: a.Name, Reason: "the source lists more than once"}
			}
			plan = append(plan, planned{file: f, request: requestFor(a, name)})
		}
	}
	return plan
}

func unsafeName(base string) string {
	switch {
	case base == "" || base == "." || base == "..":
		return "is not a file name"
	case strings.ContainsAny(base, "/\\\x00"):
		return "holds a separator or a NUL byte"
	case len(base) > maxNameBytes:
		return fmt.Sprintf("is longer than %d bytes", maxNameBytes)
	case !utf8.ValidString(base):
		return "is not UTF-8"
	case base == SamplesheetName || base == manifest.LockFileName || base == fsaccess.LockFileName:
		return "is the name of a file get writes"
	}
	for _, own := range []string{".part", ".colligo.json", ".colligo.json.tmp", ".tmp"} {
		if strings.HasSuffix(base, own) {
			return "ends as a file get writes for its own progress"
		}
	}
	return ""
}

func requestFor(a model.Artifact, name secret.Name) downloader.Request {
	container, content := format.FromName(name)
	declared := content
	if container != format.ContainerNone {
		declared = container
	}
	exp := verifier.Expected{MD5: a.MD5, SHA256: a.SHA256}
	if a.Size > 0 {
		size := a.Size
		exp.Size = &size
	}
	return downloader.Request{URL: a.URL, Name: name, Format: declared, Expected: exp}
}

func stillToWrite(fsys fsaccess.FS, plan []planned) (int64, error) {
	var need int64
	for _, p := range plan {
		if p.file.Err != nil || p.file.Declared.Size <= 0 {
			continue
		}
		there, err := fsys.Exists(p.file.Name.Raw)
		if err != nil {
			return 0, &downloader.DiskError{Name: p.file.Name, Op: "stat", Err: err}
		}
		if there {
			continue
		}
		have, err := sizeOf(fsys, p.file.Name.WithSuffix(".part"))
		if err != nil {
			return 0, err
		}
		need += max(p.file.Declared.Size-have, 0)
	}
	return need, nil
}

func sizeOf(fsys fsaccess.FS, name secret.Name) (int64, error) {
	f, err := fsys.Open(name.Raw)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, &downloader.DiskError{Name: name, Op: "open", Err: err}
	}
	defer f.Close()
	size, err := f.Size()
	if err != nil {
		return 0, &downloader.DiskError{Name: name, Op: "stat", Err: err}
	}
	return size, nil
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

func fileReports(r verifier.Report) map[string]*verifier.FileReport {
	out := map[string]*verifier.FileReport{}
	for _, f := range r.Files {
		out[f.Name.String()] = f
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
	for _, s := range decl.Samples {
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
		entry, note := entryOf(s.Accession, files)
		if note != "" {
			excluded = append(excluded, Excluded{Run: s.Accession, Reason: note})
		}
		if entry != nil {
			out = append(out, *entry)
		}
	}
	return out, excluded
}

func notDone(files []File, reports map[string]*verifier.FileReport) string {
	for _, f := range files {
		switch {
		case f.Status == model.StatusInvalid && f.Err == nil:
			return fmt.Sprintf("%s fails its checks", f.Declared.Name)
		case f.Status != model.StatusDone || f.Err != nil || reports[f.Name.String()] == nil:
			return fmt.Sprintf("%s is not done", f.Declared.Name)
		}
	}
	return ""
}

func failsCheck(files []File, reports map[string]*verifier.FileReport) string {
	for _, f := range files {
		if rep := reports[f.Name.String()]; rep.Status == verifier.StatusInvalid || rep.Status == verifier.StatusUnreadable {
			return fmt.Sprintf("%s fails a check", f.Declared.Name)
		}
	}
	return ""
}

func entryOf(run string, files []File) (*samplesheet.Entry, string) {
	if len(files) == 1 {
		return &samplesheet.Entry{Sample: run, Fastq1: files[0].Name}, ""
	}
	mates := map[string][3]*File{}
	var stems []string
	for i := range files {
		stem, mate, ok := format.PairKey(files[i].Declared.Name)
		if !ok {
			continue
		}
		slot, seen := mates[stem]
		if !seen {
			stems = append(stems, stem)
		}
		slot[mate] = &files[i]
		mates[stem] = slot
	}
	var pairs [][3]*File
	for _, stem := range stems {
		if slot := mates[stem]; slot[1] != nil && slot[2] != nil {
			pairs = append(pairs, slot)
		}
	}
	if len(pairs) != 1 {
		return nil, fmt.Sprintf("its %d files do not form one pair, and an nf-core/rnaseq line takes one file or one pair", len(files))
	}
	second := pairs[0][2].Name
	entry := &samplesheet.Entry{Sample: run, Fastq1: pairs[0][1].Name, Fastq2: &second}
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

func writeOutputs(opts Options, r *Result) error {
	reports := fileReports(r.Report)
	var locked []manifest.LockEntry
	for _, f := range r.Files {
		rep := reports[f.Name.String()]
		if f.Status != model.StatusDone || f.Facts == nil || rep == nil || rep.Status == verifier.StatusInvalid {
			continue
		}
		locked = append(locked, manifest.LockEntryFor(f.Declared.Name, rep))
	}
	var sheet, lock bytes.Buffer
	if err := samplesheet.WriteRnaseq(&sheet, r.Entries); err != nil {
		return err
	}
	if err := manifest.WriteLock(&lock, locked); err != nil {
		return err
	}
	for _, out := range []struct {
		base string
		data []byte
		keep bool
	}{{SamplesheetName, sheet.Bytes(), len(r.Entries) > 0}, {manifest.LockFileName, lock.Bytes(), len(locked) > 0}} {
		name := within(opts.Dir, out.base)
		if !out.keep {
			if err := removeIfThere(opts.FS, name, r); err != nil {
				return err
			}
			continue
		}
		if err := writeAtomically(opts.FS, name, out.data); err != nil {
			return err
		}
		r.Written = append(r.Written, name)
	}
	return nil
}

func removeStale(opts Options, r *Result) error {
	for _, base := range []string{SamplesheetName, manifest.LockFileName} {
		if err := removeIfThere(opts.FS, within(opts.Dir, base), r); err != nil {
			return err
		}
	}
	return nil
}

func removeIfThere(fsys fsaccess.FS, name secret.Name, r *Result) error {
	there, err := fsys.Exists(name.Raw)
	if err != nil {
		return &downloader.DiskError{Name: name, Op: "stat", Err: err}
	}
	if !there {
		return nil
	}
	if err := fsys.Remove(name.Raw); err != nil {
		return &downloader.DiskError{Name: name, Op: "remove", Err: err}
	}
	r.Removed = append(r.Removed, name)
	return nil
}

func writeAtomically(fsys fsaccess.FS, name secret.Name, data []byte) (err error) {
	temp := name.WithSuffix(".tmp")
	f, err := fsys.OpenWrite(temp.Raw)
	if err != nil {
		return &downloader.DiskError{Name: temp, Op: "open", Err: err}
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = &downloader.DiskError{Name: temp, Op: "close", Err: closeErr}
		}
	}()
	if err := f.Truncate(0); err != nil {
		return &downloader.DiskError{Name: temp, Op: "truncate", Err: err}
	}
	if n, err := f.WriteAt(data, 0); err != nil || n != len(data) {
		return &downloader.DiskError{Name: temp, Op: "write", Err: errors.Join(err, errShort(n, len(data)))}
	}
	if err := f.Sync(); err != nil {
		return &downloader.DiskError{Name: temp, Op: "fsync", Err: err}
	}
	if err := fsys.Replace(temp.Raw, name.Raw); err != nil {
		return &downloader.DiskError{Name: name, Op: "rename", Err: err}
	}
	if err := fsys.SyncDir(name.Raw); err != nil {
		return &downloader.DiskError{Name: name, Op: "sync the directory of", Err: err}
	}
	return nil
}

func errShort(n, want int) error {
	if n == want {
		return nil
	}
	return fmt.Errorf("wrote %d of %d bytes", n, want)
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

// ExitCode follows RELIABILITY.md §1 over the files and the comparison with
// the source: 2 for anything fatal, 3 for anything blocking or for a
// source that declares no file for a run, 0 otherwise.
// permissive turns 3 into 0 and never touches 2.
func (r Result) ExitCode(permissive bool) int {
	code := r.Report.ExitCode(permissive)
	if (len(r.Files) == 0 || len(r.Empty) > 0) && !permissive && code == verifier.ExitOK {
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
