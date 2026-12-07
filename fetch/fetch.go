// Package fetch is colligo fetch, the acquisition of the heavy door: what a
// source declares for an accession becomes rows of the study database, its
// files are downloaded with their progress journal in the store, and the
// facts of each single read are kept by root. The downloads follow the
// rules of get (acquire.Download): the same parallelism and limits, the
// same resume and the same fail-closed judgement.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/colligo-go/colligo/acquire"
	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/identity"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/gencode"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"
)

// Request is one accession of one source. Classification is the one the
// configuration declares for the source; Type is the experiment type of
// [experiments.<accession>], empty for the default of the source.
type Request struct {
	Source         source.Source
	Accession      string
	Classification string
	Type           string
}

// Options of a fetch. Root is the directory of the study, where each
// experiment has its directory, <source>/<experiment>. The rest are those
// of acquire.Options.
type Options struct {
	Root       secret.Name
	Jobs       int
	FS         fsaccess.FS
	Logger     downloader.Logger
	Progress   func(done, total int64)
	Downloader []downloader.Option
}

// Asset is the reference_assets row written for a file of a reference.
type Asset struct {
	Name       secret.Name
	Kind       string
	Assembly   string
	Release    string
	Confidence string
}

// Result of a fetch: the files as acquire judged them, and the assets of a
// reference with the confidence of their release.
type Result struct {
	Source     string
	Experiment string
	Dir        secret.Name
	Files      []acquire.File
	Report     verifier.Report
	Assets     []Asset
	SetChanged *SourceSetError
	Complete   bool
}

// SourceSetError is an experiment whose source declares another set of
// files than at the last fetch (RELIABILITY.md M6): the files added, and
// the files the study holds that the source no longer declares. Each is a
// blocking row of discrepancies.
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
	return fmt.Sprintf("%s: the source set changed since the last fetch: %s", e.Experiment, strings.Join(parts, "; "))
}

func (*SourceSetError) Severity() model.Severity { return model.Blocking }

func joinNames(names []secret.Name) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n.String()
	}
	return strings.Join(out, ", ")
}

// UnconfirmedError is a reference file whose release nothing in the file
// confirms: its MD5 is not the one the identity table holds for that file
// of that release.
type UnconfirmedError struct {
	Name    secret.Name
	Release string
}

func (e *UnconfirmedError) Error() string {
	return fmt.Sprintf("%s: nothing in the file confirms that it is %s; the release comes only from the directory it was downloaded from", e.Name, e.Release)
}

func (*UnconfirmedError) Severity() model.Severity { return model.Blocking }

// SwappedError is a file done in the study whose source now declares, under
// the same URL, values its bytes do not have (RELIABILITY.md M2). The file
// is kept as it was downloaded and is still checked against the
// declaration it was downloaded against; the study no longer matches the
// source until the new file is fetched beside it.
type SwappedError struct {
	Name    secret.Name
	Changes []store.Change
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
	return fmt.Sprintf("%s: the source now declares %s for the same URL, which the file does not have; the source swapped the file, and the one downloaded is kept as it is, unchanged and still matching what was declared then", e.Name, strings.Join(parts, ", "))
}

func (*SwappedError) Severity() model.Severity { return model.Blocking }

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

// Fetch reads what req.Source declares for req.Accession, records the
// source, the experiment, its samples and files and the responses read,
// downloads the files and keeps their facts. It returns an error only when
// nothing could be judged: the source failed, the run could not write, the
// space does not cover the download, or ctx was cancelled, in which case
// every file keeps its progress in the store.
func Fetch(ctx context.Context, run *store.Run, net transport.Transport, req Request, opts Options) (Result, error) {
	id := req.Source.ID()
	res := Result{Source: id}
	fetched, err := req.Source.Fetch(ctx, req.Accession)
	if errors.Is(err, context.Canceled) {
		return res, err
	}
	if err := run.SaveSource(ctx, store.Source{ID: id, Classification: req.Classification}); err != nil {
		return res, err
	}
	for _, raw := range fetched.Raw {
		if err := run.SaveRawResponse(ctx, req.Accession, raw); err != nil {
			return res, err
		}
	}
	if err != nil {
		return res, &SourceFailedError{Source: id, Accession: req.Accession, Err: err}
	}
	res.Experiment = fetched.Experiment.ID
	dir, err := experimentDir(opts.Root, id, res.Experiment)
	if err != nil {
		return res, err
	}
	res.Dir = dir
	if err := fsaccess.MkdirAll(dir.Raw); err != nil {
		return res, &downloader.DiskError{Name: dir, Op: "mkdir", Err: err}
	}
	declared, err := declare(ctx, run, req, fetched, dir)
	if err != nil {
		return res, err
	}
	files := declared.files
	decl := verifier.Declaration{Source: id, Accession: req.Accession, Samples: declared.samples, Issues: fetched.Issues}
	got, err := acquire.Download(ctx, net, decl, acquire.Options{
		Dir:        dir,
		Jobs:       opts.Jobs,
		FS:         opts.FS,
		Logger:     opts.Logger,
		Progress:   opts.Progress,
		Downloader: opts.Downloader,
		Journal: func(sample string, declared model.Artifact, name secret.Name) downloader.Journal {
			return run.Journal(store.FileIDFor(store.SampleIDFor(res.Experiment, sample), declared.URL, ""), name)
		},
	})
	res.Files, res.Report, res.Complete = got.Files, got.Report, got.Complete
	if declared.set.Changed {
		res.SetChanged = &SourceSetError{Experiment: res.Experiment, Added: declared.set.Added, Removed: declared.set.Removed}
		res.Complete = false
	}
	if err != nil {
		return res, err
	}
	for i := range res.Files {
		f := &res.Files[i]
		if f.Facts == nil {
			continue
		}
		file := files[f.Name.String()]
		if err := run.SaveFacts(ctx, *f.Facts); err != nil {
			return res, err
		}
		if f.Status != model.StatusDone || f.Err != nil {
			continue
		}
		baseline, err := store.StatBaseline(f.Name)
		if err != nil {
			return res, &downloader.DiskError{Name: f.Name, Op: "stat", Err: err}
		}
		if err := run.MarkVerified(ctx, file.ID(), f.Facts.RootHex(), baseline); err != nil {
			return res, err
		}
		if re, ok := declared.done[f.Name.String()]; ok {
			if err := recordSwap(ctx, run, res.Experiment, file, f, re); err != nil {
				return res, err
			}
			if f.Err != nil {
				res.Complete = false
				continue
			}
		}
		if id == "gencode" {
			asset, err := recordAsset(ctx, run, res.Experiment, file, f, fetched)
			if err != nil {
				return res, err
			}
			res.Assets = append(res.Assets, asset)
			if asset.Confidence != "confirmed" {
				f.Err = &UnconfirmedError{Name: f.Name, Release: asset.Release}
				res.Complete = false
			}
		}
	}
	return res, nil
}

func experimentDir(root secret.Name, sourceID, experiment string) (secret.Name, error) {
	base := strings.ReplaceAll(experiment, " ", "_")
	switch {
	case base == "" || base == "." || base == "..":
		return secret.Name{}, fmt.Errorf("the experiment %q cannot name a directory", experiment)
	case strings.ContainsAny(base, "/\\\x00") || !utf8.ValidString(base) || len(base) > 255:
		return secret.Name{}, fmt.Errorf("the experiment %q cannot name a directory", experiment)
	}
	return secret.NewName(fsaccess.Within(secret.NewName(fsaccess.Within(root.Raw, sourceID)).Raw, base)), nil
}

func experimentType(req Request) string {
	switch {
	case req.Type != "":
		return req.Type
	case req.Source.ID() == "gencode":
		return "reference"
	}
	return "unknown"
}

type declaration struct {
	files   map[string]store.File
	done    map[string]store.Redeclaration
	samples []model.Sample
	set     store.SetChange
}

func declare(ctx context.Context, run *store.Run, req Request, fetched source.Fetched, dir secret.Name) (declaration, error) {
	out := declaration{files: map[string]store.File{}, done: map[string]store.Redeclaration{}}
	exp := fetched.Experiment
	var members []store.SetMember
	for _, s := range fetched.Samples {
		sample := store.SampleIDFor(exp.ID, s.Accession)
		for _, a := range s.Artifacts {
			members = append(members, store.SetMember{ID: store.FileIDFor(sample, a.URL, ""), Label: secret.NewName(s.Accession + "/" + a.Name.String())})
		}
	}
	if err := run.SaveExperiment(ctx, store.Experiment{ID: exp.ID, Source: req.Source.ID(), Type: experimentType(req), ExpectedFileCount: len(members)}); err != nil {
		return out, err
	}
	set, err := run.SaveSourceSet(ctx, exp.ID, members)
	if err != nil {
		return out, err
	}
	out.set = set
	for _, s := range fetched.Samples {
		sample := store.Sample{Experiment: exp.ID, Accession: s.Accession, Role: roleOf(s), Paired: pairedOf(s), SourceStatus: s.SourceStatus}
		if err := run.SaveSample(ctx, sample); err != nil {
			return out, err
		}
		s.Artifacts = slices.Clone(s.Artifacts)
		for i, a := range s.Artifacts {
			base := a.Name.String()
			if strings.ContainsAny(base, "/\\\x00") || base == "" || base == "." || base == ".." {
				continue
			}
			name := secret.NewName(fsaccess.Within(dir.Raw, base))
			f := store.File{Sample: sample.ID(), URL: a.URL, Name: name, Format: a.Format, Size: a.Size, MD5: a.MD5, SHA256: a.SHA256, PairID: a.PairID}
			re, err := run.SaveFile(ctx, f)
			if err != nil {
				return out, err
			}
			out.files[name.String()] = f
			if re.Done && len(re.Changes) > 0 {
				out.done[name.String()] = re
				s.Artifacts[i].Size, s.Artifacts[i].MD5, s.Artifacts[i].SHA256 = re.Recorded.Size, re.Recorded.MD5, re.Recorded.SHA256
			}
		}
		out.samples = append(out.samples, s)
	}
	return out, nil
}

func recordSwap(ctx context.Context, run *store.Run, experiment string, file store.File, f *acquire.File, re store.Redeclaration) error {
	held := map[string]string{"size": strconv.FormatInt(f.Facts.Size, 10), "md5": f.Facts.MD5Hex(), "sha256": f.Facts.SHA256Hex()}
	var swapped []store.Change
	for _, c := range re.Changes {
		if held[c.Field] == c.Declared {
			continue
		}
		swapped = append(swapped, c)
		if err := run.SaveDiscrepancy(ctx, store.Discrepancy{Experiment: experiment, File: file.ID(), Field: "swapped_" + c.Field, Declared: c.Declared, Observed: held[c.Field], Severity: model.Blocking}); err != nil {
			return err
		}
	}
	if len(swapped) > 0 {
		f.Err = &SwappedError{Name: f.Name, Changes: swapped}
	}
	return nil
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

func recordAsset(ctx context.Context, run *store.Run, experiment string, file store.File, f *acquire.File, fetched source.Fetched) (Asset, error) {
	release, _ := gencode.ParseRelease(experiment)
	described, ok := gencode.AssetOf(f.Declared.Name.String(), release, gencode.AssemblyOf(fetched))
	if !ok {
		return Asset{}, fmt.Errorf("%s is not a file this release declares", f.Declared.Name)
	}
	asset := Asset{Name: f.Name, Kind: described.Kind, Assembly: described.Assembly, Release: release.Label(), Confidence: "inferred"}
	if confirmed(f.Facts.MD5Hex(), f.Declared.Name.String(), release) {
		asset.Confidence = "confirmed"
	}
	if err := run.SaveReferenceAsset(ctx, store.ReferenceAsset{File: file.ID(), Experiment: experiment, Kind: asset.Kind, Assembly: asset.Assembly, Release: asset.Release, Confidence: asset.Confidence}); err != nil {
		return asset, err
	}
	if asset.Confidence == "confirmed" {
		return asset, nil
	}
	return asset, run.SaveDiscrepancy(ctx, store.Discrepancy{Experiment: experiment, File: file.ID(), Field: "release_unconfirmed", Declared: asset.Release, Observed: f.Facts.MD5Hex(), Severity: model.Blocking})
}

func confirmed(md5, asset string, release gencode.Release) bool {
	known, err := identity.KnownChecksums()
	if err != nil {
		return false
	}
	entry, ok := identity.RecognizeChecksum(md5, known)
	return ok && entry.Asset == asset && entry.Label == "GENCODE "+release.Organism()+" "+release.Number
}

// ExitCode is the exit code of RELIABILITY.md §1 for the fetch: 0 when
// every file is done and nothing blocking is pending, 2 for a fatal file,
// 3 when something blocking is pending, as get decides.
func (r Result) ExitCode(permissive bool) int {
	code := acquire.Result{Files: r.Files, Report: r.Report}.ExitCode(permissive)
	if code == verifier.ExitOK && !permissive && !r.Complete {
		return verifier.ExitIncomplete
	}
	return code
}
