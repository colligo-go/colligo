// Package heavy holds the commands that keep a study database (SPEC §16). The
// commands of the light door never import it: only the dispatch of cmd/colligo
// does.
package heavy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/acquire"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/fetch"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/upstream"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

var Commands = []string{"fetch", "adopt", "verify", "recheck", "status", "lock", "manifest", "export", "doctor", "redact-report"}

// Run runs a command of the heavy door. A panic ends it as any other failure of
// colligo does.
func Run(command string, args []string, stdout, stderr io.Writer) int {
	return RunWith(nil, command, args, stdout, stderr)
}

// RunWith is Run with the adapters of another module beside those of colligo.
func RunWith(outside Adapters, command string, args []string, stdout, stderr io.Writer) int {
	code, err := guarded(outside, command, args, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
		return verifier.ExitFatal
	}
	return code
}

func guarded(outside Adapters, command string, args []string, stdout, stderr io.Writer) (code int, err error) {
	defer guard.Recover(&err)
	return run(outside, command, args, stdout, stderr), nil
}

func run(outside Adapters, command string, args []string, stdout, stderr io.Writer) int {
	switch command {
	case "adopt":
		return Adopt(args, stdout, stderr)
	case "verify":
		return Verify(args, stdout, stderr)
	case "recheck":
		return recheckFrom(outside, args, stdout, stderr, nil)
	case "status":
		return Status(args, stdout, stderr)
	case "lock":
		return Lock(args, stdout, stderr)
	case "manifest":
		return Manifest(args, stdout, stderr)
	case "export":
		return Export(args, stdout, stderr)
	case "doctor":
		return doctorFrom(outside, args, stdout, stderr, nil)
	case "redact-report":
		return redactFrom(outside, args, stdout, stderr)
	}
	return fetchFrom(outside, args, stdout, stderr, nil)
}

type fetchSettings struct {
	command     string
	configFile  string
	db          string
	journalMode string
	jobs        int
	connections int
	jsonOut     bool
	debug       bool
	quiet       bool
	permissive  bool
	loose       bool
	synced      bool
	restricted  bool
	study       *store.Store
}

func (s *fetchSettings) bindExposure(fs *flag.FlagSet) {
	fs.BoolVar(&s.loose, "allow-insecure-permissions", false, "open a restricted study that others may use; the run records it")
	fs.BoolVar(&s.synced, "allow-synced-path", false, "open a restricted study in a folder that is copied to a cloud; the run records it")
}

const fetchHelp = `usage: colligo fetch [flags] <source>:<accession>...

Downloads what a source declares for each accession into the study, with the
study database keeping the progress of every file, its facts and the
responses of the source: ena:<accession> (a run, experiment, sample or study,
or a series or sample of GEO, such as GSE12345), encode:<experiment>, such as
encode:ENCSR000AEM, gencode:<release> (GENCODE 44, 44, M33),
ensembl:<species>-<release>, such as ensembl:homo_sapiens-116, dfam:<release>,
the library of RepeatMasker, or its peptides, profiles or records with
dfam:4.0-peptides, dfam:4.0-hmm or dfam:4.0-embl, and pdb:<entry>, such as
pdb:4HHB, the mmCIF of its last revision. An accession of the first two may come
bare, or as the address of its page. Every source needs its classification in
the configuration:

  [sources.ena]
  classification = "public"

A new run resumes each file from the groups already verified. Without every
file done the exit code is not 0.

A run, a release, an entry or a file that the source no longer gives keeps the
study incomplete until the configuration says that the study goes without it, by
the name that colligo shows, and why:

  [experiments.PRJEB12345]
  left_out = ["ERR0000002: suppressed by the archive"]

An experiment may declare its type: rnaseq, singlecell, chipseq, tabular,
reference, structure or generic, which fits any run. One made with a kit of 10x
may declare its chemistry, by the name that Cell Ranger gives it: SC3Pv2, SC3Pv3,
SC3Pv4, SC5P-PE, SC5P-R2, SC5P-PE-v3, SC5P-R2-v3 or ARC-v1. While the source
calls a run another kind of library, or lists no read with its cell barcodes, or
a read 1 that arrived shows another UMI, nothing more of the experiment is
downloaded: correct what is declared, or leave the run out:

  [experiments.GSE12345]
  type      = "singlecell"
  chemistry = "SC3Pv3"
  left_out  = ["SRR0000002: ATAC-seq"]

ENCODE goes on listing the files that it revoked or archived. fetch takes none of
them, and says which there are; only an experiment that was archived whole is
taken as it is. A run that the study already has stays in it: a revoked one is
blocking, and an archived one is only said, since nothing is wrong with it. When
the run that took its place has the same reads, nothing more of the experiment is
downloaded until left_out names one of the two.

exit codes:
  0  every file is done and nothing blocking is pending
  1  usage or configuration error, left_out names a file that the source
     declares, or another colligo process is working on the study: nothing
     was downloaded
  2  fatal: a file, the disk or the database failed, or a reference is not of
     the release or the assembly of [reference]
  3  blocking: a file is not done, a check failed, the source no longer lists
     part of the study, a record of the source could not be used, a run does
     not fit the type or the chemistry declared, or is there beside the one
     that took its place, a release is not confirmed, or [reference] changed
     since the files of the study came
  4  interrupted: every file keeps its progress; run fetch again

flags:
`

// Fetch runs colligo fetch. net replaces the network in tests; nil uses
// the real one.
func Fetch(args []string, stdout, stderr io.Writer, net transport.Transport) int {
	return fetchFrom(nil, args, stdout, stderr, net)
}

func fetchFrom(outside Adapters, args []string, stdout, stderr io.Writer, net transport.Transport) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	s := &fetchSettings{command: "fetch"}
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.IntVar(&s.jobs, "jobs", 0, "files downloaded at the same time; overrides [download] workers")
	fs.IntVar(&s.connections, "connections", 0, "connections one file arrives over, within the limit of its server; overrides [download] connections")
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome as JSON")
	fs.BoolVar(&s.debug, "debug", false, "log each request and each step of each download to standard error; never a response body")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.BoolVar(&s.permissive, "permissive", false, "exit 0 on blocking failures, and download also the runs that do not fit the type or the chemistry declared, or that took the place of another; the study is still incomplete")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	accessions, err := doors.Parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, fetchHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %s\nrun colligo fetch -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	if len(accessions) == 0 {
		fmt.Fprintln(stderr, "colligo fetch: give at least one accession, such as ena:PRJEB12345, encode:ENCSR000AEM or gencode:44")
		return verifier.ExitUsage
	}
	cfg, err := settle(s, fs)
	if err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %v\nnothing was downloaded\n", err)
		return verifier.ExitUsage
	}
	if err := unsupported(cfg); err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %v\nnothing was downloaded\n", err)
		return verifier.ExitUsage
	}
	targets, err := outside.targetsOf(accessions, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %v\nnothing was downloaded\n", err)
		return verifier.ExitUsage
	}
	sources := outside.sourcesOf(targets, cfg)
	keys, err := keysOf(sources, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %v\nnothing was downloaded\n", err)
		return verifier.ExitUsage
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was downloaded\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	log := logf.NewLogger(stderr, cfg.LogLevel)
	net, limiter, err := doors.Network(net, sources, log, append(networkOf(cfg), keys...)...)
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	st, run, code := begin(ctx, cfg, s, argvShape(fs, "<accession>", len(accessions)), "nothing was downloaded", stderr)
	if code != verifier.ExitOK {
		return code
	}
	defer st.Close()
	opts := fetch.Options{Root: cfg.Study.DB.Dir(), Jobs: cfg.Download.Workers, Permissive: s.permissive, Logger: log, Downloader: []downloader.Option{downloader.WithAIMD(limiter), downloader.WithMaxAttempts(cfg.Download.RetryMax), downloader.WithConnections(cfg.Download.Connections)}}
	var results []outcome
	for _, t := range targets {
		res, err := fetch.Fetch(ctx, run, net, t.request(outside.adapter(t.source, net, cfg), cfg), opts)
		o := outcome{target: t, result: res, err: err}
		results = append(results, o)
		code = worse(code, o.code(s.permissive))
		if errors.Is(err, context.Canceled) {
			break
		}
	}
	if err := run.End(code); err != nil {
		fmt.Fprintf(stderr, "colligo fetch: %v\n", err)
		code = verifier.ExitFatal
	}
	if err := emit(stdout, results, code, s); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func begin(ctx context.Context, cfg config.Config, s *fetchSettings, shape, nothing string, stderr io.Writer) (*store.Store, *store.Run, int) {
	refuse := func(err error) (*store.Store, *store.Run, int) {
		fmt.Fprintf(stderr, "colligo %s: %v\n%s\n", s.command, err, nothing)
		var behind *store.ClockError
		if errors.As(err, &behind) {
			fmt.Fprintln(stderr, "correct the clock; if it is right now and was wrong then, --permissive goes on and says so")
		}
		return nil, nil, codeOf(err)
	}
	st, err := openStudy(ctx, cfg, s)
	if err != nil {
		return refuse(err)
	}
	hash, err := cfg.Hash()
	if err != nil {
		return refuse(errors.Join(err, st.Close()))
	}
	canonical, err := cfg.Canonical()
	if err != nil {
		return refuse(errors.Join(err, st.Close()))
	}
	if s.command == "fetch" || s.command == "adopt" {
		changed, err := changedSince(ctx, st, cfg)
		if changed != nil && len(changed.Binding) > 0 && !s.permissive {
			err = changed
		}
		if err != nil {
			return refuse(errors.Join(err, st.Close()))
		}
		if changed != nil {
			fmt.Fprintf(stderr, "colligo: %v\n", changed)
		}
	}
	run, err := st.BeginRun(ctx, store.RunMeta{Step: s.command, ArgvShape: shape, ConfigHash: hash, Configuration: canonical, Permissive: s.permissive})
	if err != nil {
		return refuse(errors.Join(err, st.Close()))
	}
	announce(st, s, stderr)
	if err := custody.Canary(ctx, cfg.Study.DB.Dir()); err != nil {
		code := verifier.ExitFatal
		if errors.Is(err, context.Canceled) {
			code = verifier.ExitInterrupted
		}
		_, _, _ = refuse(errors.Join(err, run.End(code), st.Close()))
		return nil, nil, code
	}
	return st, run, verifier.ExitOK
}

type configurationChanged struct {
	config.Change
	since      string
	restricted bool
}

func (e *configurationChanged) Error() string {
	other := e.Other
	if e.restricted && len(other) > 0 {
		other = []string{fmt.Sprintf("%d %s that may name an experiment", len(other), plural(len(other), "key", "keys"))}
	}
	msg := fmt.Sprintf("the configuration changed since the last fetch or adopt, of %s: %s", e.since, strings.Join(slices.Concat(e.Binding, other), ", "))
	if len(e.Binding) > 0 {
		msg += fmt.Sprintf("; with another %s the study holds files made for two references: use a new study, or --permissive to go on in this one", strings.Join(e.Binding, " and "))
	}
	return msg
}

func changedSince(ctx context.Context, st *store.Store, cfg config.Config) (*configurationChanged, error) {
	before, since, err := st.LastConfiguration(ctx)
	if err != nil || before == nil {
		return nil, err
	}
	change, err := cfg.Changed(before)
	if err != nil || len(change.Binding)+len(change.Other) == 0 {
		return nil, err
	}
	return &configurationChanged{Change: change, since: since, restricted: cfg.Restricted()}, nil
}

func announce(st *store.Store, s *fetchSettings, stderr io.Writer) {
	for _, w := range st.Warnings() {
		fmt.Fprintf(stderr, "colligo: %s\n", w)
	}
	if in := st.Interrupted(); in != nil {
		fmt.Fprintln(stderr, strings.Join(interruption(in, s), "\n"))
	}
}

func settle(s *fetchSettings, fs *flag.FlagSet) (config.Config, error) {
	cfg := config.Default()
	if s.configFile != "" {
		loaded, err := config.Load(secret.NewName(s.configFile))
		if err != nil {
			return cfg, err
		}
		cfg = loaded
	}
	if err := cfg.ApplyEnv(config.Getenv); err != nil {
		return cfg, err
	}
	flags := config.Flags{JournalMode: s.journalMode, Quiet: s.quiet, Debug: s.debug}
	if given(fs, "permissive") {
		flags.Mode = "strict"
		if s.permissive {
			flags.Mode = "permissive"
		}
	}
	if s.db != "" {
		flags.DB = secret.NewName(s.db)
	}
	jobsGiven := given(fs, "jobs")
	if jobsGiven && s.jobs < 1 {
		return cfg, errors.New("--jobs takes a number of files above 0")
	}
	if jobsGiven && s.command == "fetch" {
		flags.Jobs = s.jobs
	}
	if given(fs, "connections") {
		if s.connections < 1 {
			return cfg, errors.New("--connections takes a number of connections above 0")
		}
		flags.Connections = s.connections
	}
	if err := cfg.ApplyFlags(flags); err != nil {
		return cfg, err
	}
	s.permissive = cfg.Study.Mode == "permissive"
	if jobsGiven && s.command != "fetch" {
		cfg.Verify.Workers = s.jobs
	}
	db, err := cfg.Study.DB.Absolute()
	if err != nil {
		return cfg, err
	}
	cfg.Study.DB = db
	if s.restricted = cfg.Restricted(); s.restricted {
		return cfg, s.restrict(&cfg)
	}
	return cfg, nil
}

func (s *fetchSettings) restrict(cfg *config.Config) error {
	debug.SetTraceback("none")
	switch {
	case cfg.LogLevel < slog.LevelInfo:
		return errors.New("a restricted study has no debug log: it would show what is asked of the source, and when; take off --debug or COLLIGO_LOG_LEVEL")
	case cfg.Study.ID == "":
		return errors.New("a restricted study needs its name in the configuration, [study] name: it is shown in place of the path of the database, and goes in the manifest")
	}
	cfg.Study.DB = cfg.Study.DB.Restrict(cfg.Study.ID)
	return nil
}

func given(fs *flag.FlagSet, flagName string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) { found = found || f.Name == flagName })
	return found
}

func unsupported(cfg config.Config) error {
	if !cfg.Download.Resume {
		return errors.New("[download] resume = false is not supported: fetch always resumes from the bytes already verified")
	}
	if cfg.Reference.Release != "" && releaseOf(cfg.Reference.Release) == "" {
		return errors.New("[reference] release is not one of GENCODE nor of Ensembl: write it as 44, as M33 for the mouse, or as Ensembl 116")
	}
	for id, src := range cfg.Sources {
		if askedAt[id] == "" && src.RateLimit > 0 {
			return fmt.Errorf("[sources.%s] rate_limit has no effect: only ena, encode and pdb have a service of metadata, and a download adjusts its own connections", id)
		}
	}
	return nil
}

var askedAt = map[string]string{"ena": "ebi.ac.uk", "encode": "encodeproject.org", "pdb": "rcsb.org"}

func networkOf(cfg config.Config) []transport.Option {
	var opts []transport.Option
	if cfg.Restricted() {
		opts = append(opts, transport.WithRestricted())
	}
	for id, domain := range askedAt {
		if perSecond := cfg.Sources[id].RateLimit; perSecond > 0 {
			opts = append(opts, transport.WithRate(domain, perSecond))
		}
	}
	return opts
}

func keysOf(sources []source.Source, cfg config.Config) ([]transport.Option, error) {
	var opts []transport.Option
	for _, s := range sources {
		declared := cfg.Sources[s.ID()]
		if !declared.HasKey() {
			continue
		}
		keyed, ok := s.(source.Keyed)
		if !ok {
			return nil, fmt.Errorf("[sources.%s] the source takes no key: remove credential_file or credential_env", s.ID())
		}
		key, err := declared.Key(config.Getenv)
		if err != nil {
			return nil, fmt.Errorf("[sources.%s] %w", s.ID(), err)
		}
		goes := keyed.Key()
		opts = append(opts, transport.WithKey(goes.Host, goes.Header, key), transport.WithRate(goes.Host, goes.Rate))
	}
	return opts, nil
}

type target struct {
	source    string
	accession string
}

func (a Adapters) targetsOf(args []string, cfg config.Config) ([]target, error) {
	var out []target
	for i, arg := range args {
		t, err := a.targetOf(arg)
		if err != nil && cfg.Restricted() {
			return nil, fmt.Errorf("argument %d is no accession that a source of colligo has", i+1)
		}
		if err != nil {
			return nil, err
		}
		if err := classified(t.source, cfg); err != nil {
			return nil, err
		}
		wrong := slices.IndexFunc(cfg.Experiment(t.accession).LeftOut, func(l config.LeftOut) bool {
			_, ok := t.leavesOut(l)
			return !ok
		})
		if a[t.source] == nil && wrong >= 0 {
			run := "a run of " + t.source
			if _, ok := references[t.source]; ok {
				run = t.accession
			}
			return nil, fmt.Errorf("left_out of argument %d: entry %d is neither %s nor the name of a file: an entry is one of them, a colon, a space and why, such as \"SRR0000002: suppressed by the archive\"", i+1, wrong+1, run)
		}
		out = append(out, t)
	}
	return out, nil
}

func (a Adapters) sourcesOf(targets []target, cfg config.Config) []source.Source {
	var out []source.Source
	for _, t := range targets {
		if !slices.ContainsFunc(out, func(s source.Source) bool { return s.ID() == t.source }) {
			out = append(out, a.adapter(t.source, nil, cfg))
		}
	}
	return out
}

func (t target) leavesOut(l config.LeftOut) (config.LeftOut, bool) {
	if r, ok := references[t.source]; ok {
		return r.leavesOut(t.accession, l)
	}
	return l, l.OfPublicArchive()
}

func (t target) request(from source.Source, cfg config.Config) fetch.Request {
	declared := cfg.Experiment(t.accession)
	req := fetch.Request{Source: from, Accession: t.accession, Classification: cfg.Sources[t.source].Classification, Type: declared.Type, Chemistry: declared.Chemistry, Assembly: cfg.Reference.Assembly, Release: releaseOf(cfg.Reference.Release)}
	for _, l := range declared.LeftOut {
		named, _ := t.leavesOut(l)
		req.LeftOut = append(req.LeftOut, store.LeftOut(named))
	}
	return req
}

func classified(id string, cfg config.Config) error {
	_, ok := cfg.Sources[id]
	if !ok {
		return fmt.Errorf("source %s has no classification: declare it in the configuration, [sources.%s] classification = \"public\" or \"restricted\"", id, id)
	}
	return nil
}

func (a Adapters) targetOf(arg string) (target, error) {
	id, release, _ := strings.Cut(strings.TrimSpace(arg), ":")
	if a[id] != nil {
		if release == "" {
			return target{}, fmt.Errorf("give the accession to take from %s, as %s:<accession>", id, id)
		}
		return target{source: id, accession: release}, nil
	}
	id = strings.ToLower(id)
	if r, ok := references[id]; ok {
		release = strings.TrimSpace(release)
		if release == "" {
			return target{}, fmt.Errorf("%q does not say what to take, such as %s", arg, r.example)
		}
		return target{source: id, accession: r.accession(release)}, nil
	}
	ref, err := doors.Accession(arg)
	if err != nil {
		return target{}, fmt.Errorf("%w; a release of a reference is written gencode:44, ensembl:homo_sapiens-116 or dfam:4.0, and an entry of the PDB pdb:4HHB", err)
	}
	return target{source: ref.ID, accession: ref.Accession}, nil
}

func (a Adapters) adapter(id string, net transport.Transport, cfg config.Config) source.Source {
	if a[id] != nil {
		return a[id](net)
	}
	if r, ok := references[id]; ok {
		return r.adapter(net, cfg.Reference.Assets)
	}
	return doors.Adapter(id, net)
}

func studyID(cfg config.Config) string {
	if cfg.Study.ID != "" {
		return cfg.Study.ID
	}
	base := cfg.Study.DB.Base().String()
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func openStudy(ctx context.Context, cfg config.Config, s *fetchSettings) (*store.Store, error) {
	if err := fsaccess.MkdirAll(cfg.Study.DB.Dir()); err != nil {
		return nil, err
	}
	classification := store.Public
	if cfg.Restricted() {
		classification = store.Restricted
	}
	opts := []store.Option{store.WithStudy(studyID(cfg), classification), store.WithExposure(s.exposure())}
	if cfg.JournalMode != "" {
		opts = append(opts, store.WithJournalMode(store.JournalMode(cfg.JournalMode)))
	}
	st, err := store.Open(ctx, cfg.Study.DB, opts...)
	s.study = st
	return st, err
}

func (s *fetchSettings) exposure() store.Exposure {
	return store.Exposure{LoosePermissions: s.loose, SyncedFolder: s.synced, SyncedFolders: syncedFolders()}
}

func syncedFolders() []secret.Name {
	var out []secret.Name
	for _, folder := range filepath.SplitList(config.Getenv("COLLIGO_SYNC_DIRS")) {
		if folder != "" {
			out = append(out, secret.NewName(folder))
		}
	}
	return out
}

func codeOf(err error) int {
	var mode *store.JournalModeError
	var busy *store.BusyError
	var exposed *store.ExposedError
	var behind *store.ClockError
	var changed *configurationChanged
	switch {
	case errors.As(err, &busy) || errors.As(err, &mode) || errors.As(err, &exposed):
		return verifier.ExitUsage
	case errors.As(err, &behind) || errors.As(err, &changed):
		return verifier.ExitIncomplete
	}
	return verifier.ExitFatal
}

func argvShape(fs *flag.FlagSet, argument string, arguments int) string {
	parts := []string{fs.Name()}
	var names []string
	fs.Visit(func(f *flag.Flag) { names = append(names, f.Name) })
	sort.Strings(names)
	for _, n := range names {
		switch fs.Lookup(n).Value.(type) {
		case interface{ IsBoolFlag() bool }:
			parts = append(parts, "--"+n)
		default:
			parts = append(parts, "--"+n+" <value>")
		}
	}
	for range arguments {
		parts = append(parts, argument)
	}
	return strings.Join(parts, " ")
}

func resumeToken(e store.ExperimentRef) string {
	id := e.ID
	if r, ok := references[e.Source]; ok {
		id = r.accession(id)
	}
	return e.Source + ":" + id
}

func interruption(in *store.Interruption, s *fetchSettings) []string {
	if in.Running {
		return []string{fmt.Sprintf("colligo: the %s started at %s is still running; this is what it has recorded so far", in.Step, in.StartedAt)}
	}
	how := "was killed before it ended"
	if in.Cancelled {
		how = "was interrupted"
	}
	var tokens []string
	for _, e := range in.Experiments {
		tokens = append(tokens, resumeToken(e))
	}
	command := "colligo " + in.Step
	if s.configFile != "" {
		command += " --config " + shellQuote(s.configFile)
	}
	if s.db != "" {
		command += " --db " + shellQuote(s.db)
	}
	if in.Step == "fetch" {
		for _, t := range tokens {
			command += " " + shellQuote(t)
		}
	}
	var left []string
	if in.NotDone > 0 {
		notDone := fmt.Sprintf("%d %s not done (%s)", in.NotDone, plural(in.NotDone, "file is", "files are"), strings.Join(tokens, ", "))
		if in.Step != "fetch" {
			notDone += ", which colligo fetch downloads"
		}
		left = append(left, notDone)
	}
	if in.NotAdopted > 0 {
		left = append(left, fmt.Sprintf("%d %s not adopted yet", in.NotAdopted, plural(in.NotAdopted, "file is", "files are")))
	}
	if in.NotVerified > 0 {
		left = append(left, fmt.Sprintf("%d %s under custody %s not verified by it", in.NotVerified, plural(in.NotVerified, "file", "files"), plural(in.NotVerified, "was", "were")))
	}
	if in.Stale > 0 {
		left = append(left, fmt.Sprintf("%d %s stale: verify found %s no longer matching what was verified, and no command repairs %s; each stays where it is, and removing it lets colligo fetch download it again, unless it was adopted",
			in.Stale, plural(in.Stale, "file is", "files are"), plural(in.Stale, "it", "them"), plural(in.Stale, "it", "them")))
	}
	lines := []string{strings.Join(append([]string{fmt.Sprintf("colligo: the %s started at %s %s", in.Step, in.StartedAt, how)}, left...), "; ")}
	resumable := in.Step == "fetch" && in.NotDone > 0 || in.Step == "verify" && in.NotVerified > 0
	switch {
	case in.Step == "adopt":
		lines = append(lines, "  to resume, run the same colligo adopt again: the files already read are not read again")
	case resumable && s.restricted:
		lines = append(lines, "  to resume, run the same colligo "+in.Step+" again")
	case resumable:
		lines = append(lines, "  to resume: "+command)
	}
	return lines
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func shellQuote(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@", r))
	}) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

type outcome struct {
	target target
	result fetch.Result
	err    error
}

func (o outcome) code(permissive bool) int {
	var failed *fetch.SourceFailedError
	var bad *model.SourceError
	var busy *acquire.BusyError
	var held *store.AdoptedPathError
	var declared *fetch.LeftOutError
	switch {
	case errors.Is(o.err, context.Canceled):
		return verifier.ExitInterrupted
	case errors.As(o.err, &busy) || errors.As(o.err, &held) || errors.As(o.err, &declared):
		return verifier.ExitUsage
	case errors.As(o.err, &failed) && errors.As(o.err, &bad) && bad.Kind == model.SourceInvalidAccession:
		return verifier.ExitUsage
	case o.err != nil:
		return verifier.ExitFatal
	}
	return o.result.ExitCode(permissive)
}

func rank(code int) int {
	switch code {
	case verifier.ExitInterrupted:
		return 5
	case verifier.ExitFatal:
		return 4
	case verifier.ExitUsage:
		return 3
	case verifier.ExitIncomplete:
		return 2
	case verifier.ExitOK:
		return 0
	}
	return 1
}

func worse(a, b int) int {
	if rank(b) > rank(a) {
		return b
	}
	return a
}

type fileDoc struct {
	Name           secret.Name  `json:"name"`
	Status         model.Status `json:"status"`
	Error          string       `json:"error,omitempty"`
	Failed         []failedDoc  `json:"failed,omitempty"`
	SourceChecksum string       `json:"source_checksum,omitempty"`
	ContentChecked bool         `json:"content_checked"`
	format         string
	unconfirmed    bool
}

type assetDoc struct {
	Name       secret.Name `json:"name"`
	Kind       string      `json:"kind"`
	Assembly   string      `json:"assembly"`
	Release    string      `json:"release"`
	Confidence string      `json:"confidence"`
}

type experimentDoc struct {
	Source     string             `json:"source"`
	Accession  string             `json:"accession"`
	Experiment string             `json:"experiment,omitempty"`
	Complete   bool               `json:"complete"`
	Error      string             `json:"error,omitempty"`
	Files      []fileDoc          `json:"files"`
	Failed     []failedRunDoc     `json:"failed,omitempty"`
	Empty      []string           `json:"runs_without_files,omitempty"`
	Rejected   []rejectedDoc      `json:"records_rejected,omitempty"`
	Unlisted   []unlistedDoc      `json:"runs_not_listed,omitempty"`
	Undeclared []secret.Name      `json:"files_not_declared,omitempty"`
	Untold     []untoldDoc        `json:"chemistry_not_confirmed,omitempty"`
	Archived   []sourceWordDoc    `json:"runs_archived,omitempty"`
	SetAside   []sourceWordDoc    `json:"runs_set_aside,omitempty"`
	LeftOut    []manifest.LeftOut `json:"left_out"`
	Assets     []assetDoc         `json:"assets,omitempty"`
	SourceSet  *setDoc            `json:"source_set_changed,omitempty"`
	heldBack   bool
	notTaken   string
}

type failedRunDoc struct {
	Run string `json:"run"`
	failedDoc
}

type rejectedDoc struct {
	Subject string `json:"subject"`
	Reason  string `json:"reason"`
}

type unlistedDoc struct {
	Run    string `json:"run"`
	Status string `json:"source_status,omitempty"`
	Reason string `json:"reason"`
}

type untoldDoc struct {
	Run       string `json:"run"`
	Chemistry string `json:"chemistry"`
	Reason    string `json:"reason"`
}

type sourceWordDoc struct {
	Run    string `json:"run"`
	Reason string `json:"reason"`
}

type setDoc struct {
	Added   []secret.Name `json:"added"`
	Removed []secret.Name `json:"removed"`
	Message string        `json:"message"`
}

type fetchDoc struct {
	SchemaVersion int             `json:"schema_version"`
	Experiments   []experimentDoc `json:"experiments"`
	ExitCode      int             `json:"exit_code"`
}

func document(results []outcome, code int) fetchDoc {
	doc := fetchDoc{SchemaVersion: 1, ExitCode: code, Experiments: []experimentDoc{}}
	for _, o := range results {
		e := experimentDoc{Source: o.target.source, Accession: o.target.accession, Experiment: o.result.Experiment, Complete: o.err == nil && o.result.Complete, Files: []fileDoc{}, LeftOut: []manifest.LeftOut{}, heldBack: o.result.HeldBack}
		if o.err != nil {
			e.Error = o.err.Error()
		}
		failed := map[fsaccess.Key][]model.Assertion{}
		for _, f := range o.result.Failures() {
			if f.Run != "" {
				e.Failed = append(e.Failed, failedRunDoc{Run: f.Run, failedDoc: failedDocOf(f.Check)})
				continue
			}
			for _, name := range f.Files {
				key := fsaccess.KeyOf(name.Raw)
				failed[key] = append(failed[key], f.Check)
			}
		}
		for _, f := range o.result.Files {
			d := fileDoc{Name: f.Name, Status: f.Status, Failed: failedDocs(failed[fsaccess.KeyOf(f.Name.Raw)])}
			if f.Status == model.StatusDone && f.Err == nil {
				d.SourceChecksum = manifest.SourceChecksum(f.Declared.MD5, f.Declared.SHA256, f.Declared.BSDSum)
				d.ContentChecked = !format.Unread(f.Declared.Format)
				d.format = f.Declared.Format
			}
			if f.Err != nil {
				d.Error = f.Err.Error()
			}
			var release *fetch.UnconfirmedError
			d.unconfirmed = errors.As(f.Err, &release)
			e.Files = append(e.Files, d)
		}
		e.Empty = o.result.Empty
		for _, r := range o.result.Rejected {
			e.Rejected = append(e.Rejected, rejectedDoc{Subject: r.Subject, Reason: r.Message})
		}
		for _, r := range o.result.Unlisted {
			e.Unlisted = append(e.Unlisted, unlistedDoc{Run: r.Accession, Status: r.Status, Reason: r.Reason})
		}
		e.Undeclared, e.Untold, e.Archived = o.result.Undeclared, untold(o.result.Report.Source), archived(o.result.Report.Source)
		for _, r := range o.result.SetAside {
			e.SetAside = append(e.SetAside, sourceWordDoc{Run: r.Accession, Reason: upstream.Reason(r)})
		}
		e.notTaken = upstream.Summary(o.result.SetAside)
		for _, l := range o.result.LeftOut {
			e.LeftOut = append(e.LeftOut, manifest.LeftOut{Experiment: o.result.Experiment, Run: l.Run, File: l.File, Reason: l.Reason})
		}
		for _, a := range o.result.Assets {
			e.Assets = append(e.Assets, assetDoc{Name: a.Name, Kind: a.Kind, Assembly: a.Assembly, Release: a.Release, Confidence: a.Confidence})
		}
		if c := o.result.SetChanged; c != nil {
			e.SourceSet = &setDoc{Added: append([]secret.Name{}, c.Added...), Removed: append([]secret.Name{}, c.Removed...), Message: c.Error()}
		}
		doc.Experiments = append(doc.Experiments, e)
	}
	return doc
}

func untold(src *verifier.SourceReport) []untoldDoc {
	if src == nil {
		return nil
	}
	var out []untoldDoc
	for _, run := range src.Runs {
		for _, a := range run.Assertions {
			if a.ID != diagnoses.ChemistryMismatch {
				continue
			}
			switch a.SkippedBy {
			case verifier.UMINotShown:
				out = append(out, untoldDoc{run.Accession, a.Declared, "its read 1 does not show how long the UMI is"})
			case verifier.NoBarcodeFact:
				out = append(out, untoldDoc{run.Accession, a.Declared, "an older version of Colligo read its read 1, and colligo fetch reads it again"})
			}
		}
	}
	return out
}

func archived(src *verifier.SourceReport) []sourceWordDoc {
	if src == nil {
		return nil
	}
	var out []sourceWordDoc
	for _, run := range src.Runs {
		for _, a := range run.Assertions {
			if a.ID == diagnoses.SourceArchived {
				out = append(out, sourceWordDoc{Run: run.Accession, Reason: a.Observed})
			}
		}
	}
	return out
}

func archivedLines(e experimentDoc) []string {
	var lines []string
	for _, r := range e.Archived {
		lines = append(lines, fmt.Sprintf("  · %s  the source marks its files as %s; nothing is wrong with them, and they stay in the study", r.Run, r.Reason))
	}
	if e.notTaken != "" {
		lines = append(lines, "  · the source lists runs that a study does not take: "+e.notTaken)
	}
	return lines
}

func untoldLines(runs []untoldDoc) []string {
	lines := make([]string, len(runs))
	for i, r := range runs {
		lines[i] = fmt.Sprintf("  ? %s  the chemistry %s is not confirmed: %s", r.Run, r.Chemistry, r.Reason)
	}
	return lines
}

func emit(w io.Writer, results []outcome, code int, s *fetchSettings) error {
	doc := s.document(results, code)
	if s.jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	var lines []string
	var left []manifest.LeftOut
	var little uncompared
	decision, gone, empty, unconfirmed, failed, moves := "", false, false, false, false, false
	for _, e := range doc.Experiments {
		if e.Error != "" {
			lines = append(lines, fmt.Sprintf("colligo fetch %s:%s: %s", e.Source, e.Accession, e.Error))
			moves = true
			continue
		}
		var alone uncompared
		unread := map[string]int{}
		done, held, inferred := 0, 0, 0
		var failures, problems []string
		for _, f := range e.Files {
			if f.Status != model.StatusSuperseded {
				held++
			}
			alone.count(f.SourceChecksum)
			if format.Unread(f.format) {
				unread[f.format]++
			}
			little.count(f.SourceChecksum)
			if f.Status == model.StatusDone && f.Error == "" {
				done++
				for _, c := range f.Failed {
					failures = append(failures, fmt.Sprintf("  ✗ %s  %s", f.Name, c.line()))
				}
				continue
			}
			if e.heldBack && f.Error == "" {
				continue
			}
			problem := string(f.Status)
			if f.unconfirmed {
				done++
				inferred++
				problem = "release not confirmed"
			}
			if f.Error != "" {
				problem += ": " + strings.TrimPrefix(f.Error, fmt.Sprintf("%s: ", f.Name))
			}
			for _, c := range f.Failed {
				problem += ": " + c.line()
			}
			problems = append(problems, fmt.Sprintf("  ✗ %s  %s", f.Name, problem))
		}
		switch {
		case len(e.Files)+len(e.Rejected)+len(e.Unlisted)+len(e.Undeclared)+len(e.LeftOut) == 0:
			empty = true
			lines = append(lines, fmt.Sprintf("colligo fetch %s:%s (%s): the source lists no %s to download", e.Source, e.Accession, e.Experiment, nothingListed(e.Source)))
			continue
		case done < held && (s.permissive || e.decision() == ""):
			moves = true
		case e.decision() != "":
			decision = cmp.Or(decision, e.decision())
		case len(e.Unlisted)+len(e.Undeclared) > 0:
			gone = true
		case len(e.Empty) > 0:
			empty = true
		case inferred > 0:
			unconfirmed = true
		case len(e.Failed)+len(failures) > 0:
			failed = true
		case !e.Complete:
			moves = true
		}
		left = append(left, e.LeftOut...)
		line := fmt.Sprintf("colligo fetch %s:%s (%s): %d of %d files done%s", e.Source, e.Accession, e.Experiment, done, held, without(e.LeftOut))
		if e.heldBack {
			line += ", and nothing was downloaded"
		}
		lines = append(lines, line)
		lines = append(append(lines, sourceLines(e)...), failures...)
		if e.SourceSet != nil {
			lines = append(lines, "  ✗ "+e.SourceSet.Message+"; colligo status lists the discrepancies")
		}
		if !s.quiet {
			lines = slices.Concat(lines, problems, alone.lines(), unreadLines(unread), untoldLines(e.Untold), archivedLines(e), leftOutLines(e.LeftOut))
			for _, a := range e.Assets {
				lines = append(lines, a.line())
			}
		}
	}
	if code == verifier.ExitOK && slices.ContainsFunc(doc.Experiments, func(e experimentDoc) bool { return !e.Complete }) {
		code = verifier.ExitIncomplete
	}
	last := verdict(code, stuck(decision, gone, empty, unconfirmed, failed, moves))
	if code == verifier.ExitOK {
		last += little.told() + leavesOut(left)
	}
	return text.Write(w, theme.NoColor(), append(lines, last))
}

func (e experimentDoc) decision() string {
	for _, f := range e.Failed {
		switch {
		case diagnoses.Misdeclared(f.ID):
			return correctDeclaration
		case f.ID == diagnoses.SourceRunReplaced:
			return keepOne
		}
	}
	return ""
}

func sourceLines(e experimentDoc) []string {
	var lines []string
	for _, run := range e.Empty {
		lines = append(lines, fmt.Sprintf("  ✗ %s  %s; colligo status lists it", run, acquire.NoFileListed))
	}
	for _, r := range e.Rejected {
		lines = append(lines, fmt.Sprintf("  ✗ %s  the source returned a record that could not be used: %s; colligo status lists it", r.Subject, r.Reason))
	}
	for _, r := range e.Unlisted {
		lines = append(lines, fmt.Sprintf("  ✗ %s  %s; colligo status lists it", r.Run, r.Reason))
	}
	for _, name := range e.Undeclared {
		lines = append(lines, fmt.Sprintf("  ✗ %s  the source lists its %s and no longer declares this file; colligo status lists it", name, unitOf(e.Source)))
	}
	for _, f := range e.Failed {
		lines = append(lines, fmt.Sprintf("  ✗ %s  %s", f.Run, f.line()))
	}
	return lines
}

func without(left []manifest.LeftOut) string {
	if len(left) == 0 {
		return ""
	}
	subjects := make([]string, len(left))
	for i, l := range left {
		subjects[i] = l.Subject()
	}
	return ", without " + strings.Join(subjects, ", ")
}

func leftOutLines(left []manifest.LeftOut) []string {
	lines := make([]string, len(left))
	for i, l := range left {
		lines[i] = fmt.Sprintf("  – %s  left out by the configuration: %s", l.Subject(), l.Reason)
	}
	return lines
}

func leavesOut(left []manifest.LeftOut) string {
	runs := 0
	for _, l := range left {
		if l.Run != "" {
			runs++
		}
	}
	var parts []string
	if runs > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", runs, plural(runs, "run", "runs")))
	}
	if files := len(left) - runs; files > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", files, plural(files, "file", "files")))
	}
	if len(parts) == 0 {
		return ""
	}
	return "; the configuration leaves out " + strings.Join(parts, " and ")
}

func nothingListed(source string) string {
	if _, ok := references[source]; ok {
		return "file"
	}
	return "FASTQ file"
}

const (
	correctDeclaration = "a run above does not fit what the study declares; correct type or chemistry in [experiments.<accession>], or name the run in left_out, as colligo fetch -h shows"
	keepOne            = "a run above and the one that the source put in its place hold the same reads; name one of the two in left_out, as colligo fetch -h shows"
)

func stuck(decision string, gone, empty, unconfirmed, failed, moves bool) string {
	const again, wayOut = ", and running colligo fetch again will not change that", "; to go on without it, name it in left_out, as colligo fetch -h shows"
	switch {
	case moves:
		return ""
	case decision != "":
		return decision
	case gone:
		return "the source no longer lists part of the study" + again + wayOut
	case empty:
		return "the source lists nothing to download for a run above" + again + wayOut
	case unconfirmed:
		return "every file is downloaded and intact, but a file above is not the one that its release was published with" + again
	case failed:
		return "every file is downloaded and intact, but a check above failed" + again
	}
	return ""
}

const notRecorded = "✗ FAILED  the run could not finish or be recorded in the study: see the error above  "

func verdict(code int, stuck string) string {
	if code == verifier.ExitIncomplete && stuck != "" {
		return "the study is incomplete: " + stuck
	}
	switch code {
	case verifier.ExitOK:
		return "every file is done and verified"
	case verifier.ExitIncomplete:
		return "the study is incomplete: see above; run colligo fetch again to resume what can move"
	case verifier.ExitInterrupted:
		return "interrupted: every file keeps the bytes already verified, and colligo fetch resumes from them"
	case verifier.ExitUsage:
		return "nothing was downloaded for an accession above: see why there"
	}
	return "a fatal failure: see above"
}
