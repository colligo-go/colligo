package heavy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/diagnoses"
	"github.com/colligo-go/colligo/internal/fetch"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/transport"
)

const recheckHelp = `usage: colligo recheck --upstream [flags] [<source>:<accession>...]

Asks the source of each experiment again what it declares, and compares that
with what the study holds: whether it still lists every run and calls it public,
whether each one fits the type and the chemistry that the configuration declares,
the set of files, and the size and the checksum of each one. It downloads nothing
and reads no file, so it costs little to run every week; colligo verify is what
reads the files again.

Without an accession, every experiment that colligo fetch recorded is asked.
What a recheck finds stays open in the study, and colligo status lists it,
until a recheck or a fetch finds that it is no longer so. A file that the
source swapped stays as it is, and a file that is new to the study is only
recorded: colligo fetch downloads both.

An experiment that only colligo adopt recorded is not asked: nothing says what
its source declared before.

exit codes:
  0  every source asked still declares what the study holds
  1  usage or configuration error, no study database, an accession that no
     fetch recorded in the study, or another colligo process is working on it
  2  fatal: a source could not be read, or the database failed
  3  blocking: a source withdrew or no longer lists part of the study, or
     declares other files or another content; a run does not fit the type or
     the chemistry declared, or is there beside the one that took its place; a
     file that the source declares is not downloaded; nothing could be asked;
     or the clock is behind the last event of the study
  4  interrupted: what the sources already asked said is recorded

flags:
`

// Recheck runs colligo recheck. net replaces the network in tests; nil uses
// the real one.
func Recheck(args []string, stdout, stderr io.Writer, net transport.Transport) int {
	return recheckFrom(nil, args, stdout, stderr, net)
}

func recheckFrom(outside Adapters, args []string, stdout, stderr io.Writer, net transport.Transport) int {
	fs := flag.NewFlagSet("recheck", flag.ContinueOnError)
	s := &fetchSettings{command: "recheck"}
	var upstream bool
	fs.BoolVar(&upstream, "upstream", false, "ask the sources again; required, since it is the only recheck there is")
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome as JSON")
	fs.BoolVar(&s.debug, "debug", false, "log each request to standard error; never a response body")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the experiments whose source declares anything else, and the verdict")
	fs.BoolVar(&s.permissive, "permissive", false, "exit 0 on blocking failures; what was found stays open in the study")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	accessions, err := doors.Parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, recheckHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo recheck: %s\nrun colligo recheck -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	if !upstream {
		fmt.Fprintln(stderr, "colligo recheck: give --upstream, which asks the sources again what they declare; colligo verify is what reads the files again")
		return verifier.ExitUsage
	}
	cfg, err := settle(s, fs)
	if err == nil {
		err = unsupported(cfg)
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo recheck: %v\nnothing was asked\n", err)
		return verifier.ExitUsage
	}
	if code, ok := studyMissing("recheck", cfg, stderr); ok {
		return code
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was asked\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	st, run, code := begin(ctx, cfg, s, argvShape(fs, "<accession>", len(accessions)), "nothing was asked", stderr)
	if code != verifier.ExitOK {
		return code
	}
	defer st.Close()
	results, notAsked, code, err := recheckAll(ctx, outside, st, run, net, accessions, cfg, s, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "colligo recheck: %v\nnothing was asked\n", err)
	}
	if endErr := run.End(code); endErr != nil {
		fmt.Fprintf(stderr, "colligo recheck: %v\n", endErr)
		code = verifier.ExitFatal
	}
	if err != nil {
		return code
	}
	if err := emitRecheck(stdout, results, notAsked, code, s); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func recheckAll(ctx context.Context, outside Adapters, st *store.Store, run *store.Run, net transport.Transport, accessions []string, cfg config.Config, s *fetchSettings, stderr io.Writer) ([]outcome, []string, int, error) {
	held, err := st.Experiments(context.WithoutCancel(ctx))
	if err != nil {
		return nil, nil, verifier.ExitFatal, err
	}
	targets, notAsked, err := outside.toRecheck(st, held, accessions, cfg)
	if err != nil {
		return nil, nil, verifier.ExitUsage, err
	}
	if len(targets) == 0 {
		if s.permissive {
			return nil, notAsked, verifier.ExitOK, nil
		}
		return nil, notAsked, verifier.ExitIncomplete, nil
	}
	sources := outside.sourcesOf(targets, cfg)
	keys, err := keysOf(sources, cfg)
	if err != nil {
		return nil, nil, verifier.ExitUsage, err
	}
	net, _, err = doors.Network(net, sources, logf.NewLogger(stderr, cfg.LogLevel), append(networkOf(cfg), keys...)...)
	if err != nil {
		return nil, nil, verifier.ExitFatal, err
	}
	code := verifier.ExitOK
	var results []outcome
	for _, t := range targets {
		res, err := fetch.Recheck(ctx, run, t.request(outside.adapter(t.source, net, cfg), cfg), cfg.Study.DB.Dir())
		o := outcome{target: t, result: res, err: err}
		results = append(results, o)
		code = worse(code, o.code(s.permissive))
		if errors.Is(err, context.Canceled) {
			break
		}
	}
	return results, notAsked, code, nil
}

func (a Adapters) toRecheck(st *store.Store, held []store.ExperimentRecord, accessions []string, cfg config.Config) ([]target, []string, error) {
	var fetched, adopted []string
	for _, e := range held {
		token := experimentToken(e.Source, e.ID)
		if e.FetchedAt == "" {
			adopted = append(adopted, experimentToken(e.Source, st.Shown(e.ID)))
			continue
		}
		fetched = append(fetched, token)
	}
	if len(accessions) == 0 {
		targets, err := a.targetsOf(fetched, cfg)
		return targets, adopted, err
	}
	targets, err := a.targetsOf(accessions, cfg)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range targets {
		if token := experimentToken(t.source, t.accession); !slices.Contains(fetched, token) {
			return nil, nil, fmt.Errorf("%s is no experiment that colligo fetch recorded in this study; colligo status lists the ones it has", experimentToken(t.source, st.Shown(t.accession)))
		}
	}
	return targets, nil, nil
}

type recheckDoc struct {
	fetchDoc
	NotAsked []string `json:"not_asked"`
}

func emitRecheck(w io.Writer, results []outcome, notAsked []string, code int, s *fetchSettings) error {
	doc := recheckDoc{fetchDoc: s.document(results, code), NotAsked: append([]string{}, notAsked...)}
	if s.jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	var lines []string
	for _, e := range doc.Experiments {
		if e.Error != "" {
			lines = append(lines, fmt.Sprintf("colligo recheck %s:%s: %s", e.Source, e.Accession, e.Error))
			continue
		}
		if s.quiet && e.Complete {
			continue
		}
		same := 0
		var others []string
		for _, f := range e.Files {
			if f.Status == model.StatusDone && f.Error == "" {
				same++
				continue
			}
			others = append(others, fmt.Sprintf("  ✗ %s  %s", f.Name, notAsDeclared(f)))
		}
		lines = append(lines, fmt.Sprintf("colligo recheck %s:%s (%s): %d of %d files as the source declares them now%s", e.Source, e.Accession, e.Experiment, same, len(e.Files), without(e.LeftOut)))
		lines = append(lines, sourceLines(e)...)
		if e.SourceSet != nil {
			lines = append(lines, "  ✗ "+e.SourceSet.Message)
		}
		lines = slices.Concat(lines, others, untoldLines(e.Untold), archivedLines(e), leftOutLines(e.LeftOut))
	}
	if !s.quiet {
		for _, token := range notAsked {
			lines = append(lines, fmt.Sprintf("  · %s  not asked: only colligo adopt recorded it, and nothing says what its source declared before", token))
		}
	}
	return text.Write(w, theme.NoColor(), append(lines, recheckVerdict(doc, s.permissive)))
}

func notAsDeclared(f fileDoc) string {
	switch {
	case f.Error != "":
		return strings.TrimPrefix(f.Error, fmt.Sprintf("%s: ", f.Name))
	case f.Status == model.StatusStale || f.Status == model.StatusInvalid:
		return string(f.Status) + ": colligo status says why"
	}
	return fmt.Sprintf("not downloaded (%s): colligo fetch downloads it", f.Status)
}

func recheckVerdict(doc recheckDoc, permissive bool) string {
	exit := fmt.Sprintf("exit %d", doc.ExitCode)
	if permissive && (len(doc.Experiments) == 0 || slices.ContainsFunc(doc.Experiments, func(e experimentDoc) bool { return !e.Complete })) {
		exit += " (--permissive)"
	}
	var left []manifest.LeftOut
	decision, failed, gone, changed, incomplete := "", false, false, false, false
	for _, e := range doc.Experiments {
		left = append(left, e.LeftOut...)
		failed = failed || e.Error != ""
		gone = gone || len(e.Unlisted)+len(e.Undeclared) > 0 || slices.ContainsFunc(e.Failed, func(f failedRunDoc) bool { return f.ID == diagnoses.SourceStatus })
		decision = cmp.Or(decision, e.decision())
		changed = changed || e.SourceSet != nil || slices.ContainsFunc(e.Files, func(f fileDoc) bool { return f.Status == model.StatusDone && f.Error != "" })
		incomplete = incomplete || !e.Complete
	}
	switch {
	case doc.ExitCode == verifier.ExitInterrupted:
		return "! INTERRUPTED  a source was not asked, or did not finish its answer; run colligo recheck --upstream again  " + exit
	case failed:
		return "✗ FAILED  an experiment above could not be compared with its source: see why there  " + exit
	case len(doc.Experiments) == 0:
		return "✗ NOTHING ASKED  no experiment of the study came from colligo fetch  " + exit
	case gone:
		return "✗ CHANGED  a source withdrew, or no longer lists, part of what the study holds; to go on without it, name it in left_out, as colligo fetch -h shows  " + exit
	case decision == correctDeclaration:
		return "✗ NOT AS DECLARED  " + decision + "  " + exit
	case decision != "":
		return "✗ CHANGED  " + decision + "  " + exit
	case changed:
		return "✗ CHANGED  a source declares other files, or another content, than it did; colligo fetch downloads what is new  " + exit
	case incomplete:
		return "✗ INCOMPLETE  a source declares what the study does not hold: see above  " + exit
	case doc.ExitCode == verifier.ExitFatal:
		return notRecorded + exit
	}
	return "✓ NOTHING CHANGED  every source asked still declares what the study holds" + leavesOut(left) + "  " + exit
}
