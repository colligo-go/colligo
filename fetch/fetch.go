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
	Complete   bool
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
	files, err := declare(ctx, run, req, fetched, dir)
	if err != nil {
		return res, err
	}
	decl := verifier.Declaration{Source: id, Accession: req.Accession, Samples: fetched.Samples, Issues: fetched.Issues}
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
		if err := run.SetRoot(ctx, file.ID(), f.Facts.RootHex()); err != nil {
			return res, err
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

func declare(ctx context.Context, run *store.Run, req Request, fetched source.Fetched, dir secret.Name) (map[string]store.File, error) {
	count := 0
	for _, s := range fetched.Samples {
		count += len(s.Artifacts)
	}
	exp := fetched.Experiment
	if err := run.SaveExperiment(ctx, store.Experiment{ID: exp.ID, Source: req.Source.ID(), Type: experimentType(req), ExpectedFileCount: count}); err != nil {
		return nil, err
	}
	files := map[string]store.File{}
	for _, s := range fetched.Samples {
		sample := store.Sample{Experiment: exp.ID, Accession: s.Accession, Role: roleOf(s), Paired: pairedOf(s), SourceStatus: s.SourceStatus}
		if err := run.SaveSample(ctx, sample); err != nil {
			return nil, err
		}
		for _, a := range s.Artifacts {
			base := a.Name.String()
			if strings.ContainsAny(base, "/\\\x00") || base == "" || base == "." || base == ".." {
				continue
			}
			name := secret.NewName(fsaccess.Within(dir.Raw, base))
			f := store.File{Sample: sample.ID(), URL: a.URL, Name: name, Format: a.Format, Size: a.Size, MD5: a.MD5, SHA256: a.SHA256, PairID: a.PairID}
			if err := run.SaveFile(ctx, f); err != nil {
				return nil, err
			}
			files[name.String()] = f
		}
	}
	return files, nil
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
	var artifacts []model.Artifact
	for _, s := range fetched.Samples {
		artifacts = append(artifacts, s.Artifacts...)
	}
	described, ok := gencode.AssetOf(f.Declared.Name.String(), release, gencode.AssemblyOf(artifacts))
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
