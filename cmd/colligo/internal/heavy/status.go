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
	"time"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const statusHelp = `usage: colligo status [flags]

Shows where the study stands, from its database and the stat of each file
under custody, reading no content: for each experiment and sample, the files
declared, downloaded or adopted, and verified; the custody of every file;
whether each experiment is complete; the open discrepancies; the same content
held under two accessions; and a fetch, an adopt or a verify that stopped
halfway, with the command that resumes it.

Custody (RELIABILITY.md §3) is derived, never stored:
  verified    read by content and passed, within [verify] scrub_window
  adopted     the same, for a file adopted without a checksum: nothing says
              that it arrived whole
  stale       the window expired, the stat changed since the last read, or the file is gone
  unverified  never read by content, or not downloaded
  invalid     its groups diverged, or a check failed

An experiment is complete when it holds every file that its source declares and
no other, each one as it was last read, and nothing blocking is open: a run that
is not listed any more, a file that was swapped or a check that failed. What the
configuration leaves out is named with its reason, and counts for nothing. Nobody
declared how many files an experiment only adopted has, so that one is never said
to be complete; colligo verify is what fails when one of its files changes.

When [results] names the table that Scribo writes in the database of the study,
and the fields of it, every sample must have been processed too: its record is in
the table, with a value in each field, and none is stale (CONTRACT.md §7).

Nothing on the disk tells that a source withdrew a run or swapped a file, so an
experiment whose source was last asked longer ago than [upstream]
recheck_window is said too; colligo recheck --upstream asks it again.

status never creates a database. At the top of a script, this line stops an
analysis that would run on part of the data:
  colligo status --config colligo.toml --require-complete || exit

exit codes:
  0  nothing is fatal; with --require-complete, the study is complete too
  1  usage or configuration error, or no study database
  2  fatal: an open fatal discrepancy, or a file under custody gone from its
     path; or the database failed
  3  blocking: --require-complete, and the study is not complete
  4  interrupted

flags:
`

func Status(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	s := &fetchSettings{command: "status"}
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.BoolVar(&s.jsonOut, "json", false, "write the state as JSON")
	requireComplete := fs.Bool("require-complete", false, "exit 3 when the study is not complete")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, statusHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: %s\nrun colligo status -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "colligo status: it shows the whole study and takes no argument")
		return verifier.ExitUsage
	}
	cfg, err := settle(s, fs)
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: %v\n", err)
		return verifier.ExitUsage
	}
	window, err := config.Window(cfg.Verify.ScrubWindow)
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: [verify] scrub_window: %v\n", err)
		return verifier.ExitUsage
	}
	recheck, err := config.Window(cfg.Upstream.RecheckWindow)
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: [upstream] recheck_window: %v\n", err)
		return verifier.ExitUsage
	}
	if code, ok := studyMissing("status", cfg, stderr); ok {
		return code
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	st, err := openStudy(ctx, cfg, s)
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: %v\n", err)
		return codeOf(err)
	}
	defer st.Close()
	hash, err := cfg.Hash()
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "status", ArgvShape: argvShape(fs, "", 0), ConfigHash: hash})
	for _, w := range st.Warnings() {
		fmt.Fprintf(stderr, "colligo: %s\n", w)
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo status: %v\n", err)
		return verifier.ExitFatal
	}
	report, err := custody.Status(ctx, st, custody.StatusOptions{Window: window, RecheckWindow: recheck, Results: custody.Results(cfg.Results)})
	code := report.ExitCode(*requireComplete)
	switch {
	case errors.Is(err, context.Canceled):
		code = verifier.ExitInterrupted
	case err != nil:
		fmt.Fprintf(stderr, "colligo status: %v\n", err)
		code = verifier.ExitFatal
	}
	if err := run.End(code); err != nil {
		fmt.Fprintf(stderr, "colligo status: %v\n", err)
		code = verifier.ExitFatal
	}
	if code == verifier.ExitInterrupted || (err != nil && code == verifier.ExitFatal) {
		return code
	}
	if err := emitStatus(stdout, report, code, s, cfg.Study.DB); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

type sampleStatusDoc struct {
	Accession  string `json:"accession"`
	Declared   int    `json:"declared"`
	Downloaded int    `json:"downloaded"`
	Verified   int    `json:"verified"`
	Processed  *bool  `json:"processed"`
	Reason     string `json:"reason,omitempty"`
}

type experimentStatusDoc struct {
	Experiment string             `json:"experiment"`
	Source     string             `json:"source"`
	ID         string             `json:"id"`
	Expected   *int               `json:"expected_files"`
	Adopted    int                `json:"adopted"`
	Declared   int                `json:"declared"`
	Downloaded int                `json:"downloaded"`
	Verified   int                `json:"verified"`
	Processed  *int               `json:"processed"`
	Complete   bool               `json:"complete"`
	Reason     string             `json:"reason,omitempty"`
	Samples    []sampleStatusDoc  `json:"samples"`
	Empty      []string           `json:"samples_without_files"`
	Rejected   []string           `json:"records_rejected"`
	Unlisted   []string           `json:"runs_not_listed"`
	Swapped    []secret.Name      `json:"files_swapped"`
	LeftOut    []manifest.LeftOut `json:"left_out"`
	Outside    []secret.Name      `json:"files_left_out"`
	AskedAt    *string            `json:"last_asked_at"`
	RecheckDue string             `json:"recheck_due,omitempty"`
}

type custodyDoc struct {
	Path           secret.Name     `json:"path"`
	Experiment     string          `json:"experiment"`
	Sample         string          `json:"sample"`
	Origin         string          `json:"origin"`
	Status         model.Status    `json:"status"`
	Custody        custody.Custody `json:"custody"`
	SourceChecksum string          `json:"source_checksum,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Signals        []signalDoc     `json:"signals"`
	Derivation     *derivationDoc  `json:"derivation,omitempty"`
	LastVerifiedAt *string         `json:"last_verified_at"`
}

type parentDoc struct {
	Path     secret.Name `json:"path"`
	Outdated string      `json:"outdated,omitempty"`
}

type derivationDoc struct {
	Builder        string      `json:"builder"`
	BuilderVersion string      `json:"builder_version"`
	ParamsHash     string      `json:"params_hash,omitempty"`
	BuiltAt        string      `json:"built_at,omitempty"`
	Classification string      `json:"classification"`
	Parents        []parentDoc `json:"parents"`
}

func derivationOf(d *store.Derivation, parents []custody.Parent) *derivationDoc {
	if d == nil {
		return nil
	}
	doc := &derivationDoc{Builder: d.Builder, BuilderVersion: d.Version, ParamsHash: d.ParamsHash, BuiltAt: d.BuiltAt, Classification: d.Classification}
	for _, p := range parents {
		doc.Parents = append(doc.Parents, parentDoc{Path: p.Path, Outdated: p.Outdated})
	}
	return doc
}

type signalDoc struct {
	Signal string `json:"signal"`
	Source string `json:"source"`
	Detail string `json:"detail"`
	At     string `json:"at"`
}

type supersededDoc struct {
	Path       secret.Name  `json:"path"`
	Experiment string       `json:"experiment"`
	Sample     string       `json:"sample"`
	By         *secret.Name `json:"superseded_by"`
}

type discrepancyDoc struct {
	Severity   model.Severity `json:"severity"`
	Field      string         `json:"field"`
	Step       string         `json:"step"`
	Experiment string         `json:"experiment,omitempty"`
	Path       *secret.Name   `json:"path,omitempty"`
	Declared   string         `json:"declared,omitempty"`
	Observed   string         `json:"observed,omitempty"`
}

type interruptionDoc struct {
	Step        string `json:"step"`
	StartedAt   string `json:"started_at"`
	Cancelled   bool   `json:"cancelled"`
	Running     bool   `json:"running"`
	NotDone     int    `json:"not_done"`
	NotAdopted  int    `json:"not_adopted"`
	NotVerified int    `json:"not_verified"`
	Stale       int    `json:"stale"`
}

type statusDoc struct {
	SchemaVersion int                     `json:"schema_version"`
	At            string                  `json:"at"`
	Window        string                  `json:"window"`
	Complete      bool                    `json:"complete"`
	Experiments   []experimentStatusDoc   `json:"experiments"`
	Custody       map[custody.Custody]int `json:"custody"`
	Files         []custodyDoc            `json:"files"`
	Superseded    []supersededDoc         `json:"superseded"`
	Duplicates    []duplicateDoc          `json:"duplicates"`
	Open          map[model.Severity]int  `json:"open_discrepancies"`
	Discrepancies []discrepancyDoc        `json:"discrepancies"`
	Interrupted   *interruptionDoc        `json:"interrupted"`
	ExitCode      int                     `json:"exit_code"`
}

func experimentToken(source, id string) string {
	return resumeToken(store.ExperimentRef{Source: source, ID: id})
}

func statusDocument(r custody.Report, code int) statusDoc {
	doc := statusDoc{SchemaVersion: 1, At: r.At.UTC().Format(time.RFC3339), Window: custody.Days(r.Window), Complete: r.Complete(),
		Experiments: []experimentStatusDoc{}, Custody: r.Counts(), Files: []custodyDoc{}, Superseded: []supersededDoc{}, Duplicates: duplicateDocs(r.Duplicates), Open: r.OpenBySeverity(), Discrepancies: []discrepancyDoc{}, ExitCode: code}
	paths := map[store.FileID]secret.Name{}
	for _, f := range r.Files {
		paths[f.ID] = f.Path
		d := custodyDoc{Path: f.Path, Experiment: experimentToken(f.Source, f.Experiment), Sample: f.Sample, Origin: f.Origin, Status: f.Status, Custody: f.Custody, SourceChecksum: f.SourceChecksum(), Reason: f.Reason, Signals: []signalDoc{}, Derivation: derivationOf(f.Derivation, f.Parents)}
		for _, s := range f.Signals {
			d.Signals = append(d.Signals, signalDoc{Signal: s.Kind, Source: s.Source, Detail: s.Detail, At: s.At})
		}
		if f.LastVerifiedAt != "" {
			at := f.LastVerifiedAt
			d.LastVerifiedAt = &at
		}
		doc.Files = append(doc.Files, d)
	}
	for _, f := range r.Superseded {
		paths[f.ID] = f.Path
		d := supersededDoc{Path: f.Path, Experiment: experimentToken(f.Source, f.Experiment), Sample: f.Sample}
		if f.By != (secret.Name{}) {
			by := f.By
			d.By = &by
		}
		doc.Superseded = append(doc.Superseded, d)
	}
	for _, e := range r.Experiments {
		d := experimentStatusDoc{Experiment: experimentToken(e.Source, e.ID), Source: e.Source, ID: e.ID, Adopted: e.Adopted, Declared: e.Declared, Downloaded: e.Downloaded, Verified: e.Verified, Complete: e.Complete, Reason: e.Reason, Samples: []sampleStatusDoc{}, Empty: append([]string{}, e.Empty...), Rejected: append([]string{}, e.Rejected...), Unlisted: append([]string{}, e.Unlisted...), Swapped: append([]secret.Name{}, e.Swapped...), LeftOut: append([]manifest.LeftOut{}, e.LeftOut...), Outside: append([]secret.Name{}, e.Outside...), RecheckDue: e.RecheckDue}
		if e.AskedAt != "" {
			at := e.AskedAt
			d.AskedAt = &at
		}
		if e.ExpectedFileCount >= 0 {
			n := e.ExpectedFileCount
			d.Expected = &n
		}
		for _, s := range e.Samples {
			sample := sampleStatusDoc{Accession: s.Accession, Declared: s.Declared, Downloaded: s.Downloaded, Verified: s.Verified, Reason: s.Unprocessed}
			if s.Expected {
				processed := s.Unprocessed == ""
				sample.Processed = &processed
			}
			d.Samples = append(d.Samples, sample)
		}
		if processed, expected := e.Processed(); expected > 0 {
			d.Processed = &processed
		}
		doc.Experiments = append(doc.Experiments, d)
	}
	for _, o := range r.Open {
		d := discrepancyDoc{Severity: o.Severity, Field: o.Field, Step: o.Step, Experiment: o.Experiment, Declared: o.Declared, Observed: o.Observed}
		if p, ok := paths[o.File]; ok {
			d.Path = &p
		}
		doc.Discrepancies = append(doc.Discrepancies, d)
	}
	if in := r.Interrupted; in != nil {
		doc.Interrupted = &interruptionDoc{Step: in.Step, StartedAt: in.StartedAt, Cancelled: in.Cancelled, Running: in.Running, NotDone: in.NotDone, NotAdopted: in.NotAdopted, NotVerified: in.NotVerified, Stale: in.Stale}
	}
	return doc
}

func emitStatus(w io.Writer, r custody.Report, code int, s *fetchSettings, db secret.Name) error {
	if s.jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(statusDocument(r, code))
	}
	lines := []string{fmt.Sprintf("colligo status: %s, window %s", db, custody.Days(r.Window))}
	if len(r.Experiments) == 0 {
		lines = append(lines, "  no experiment: colligo fetch or colligo adopt records one")
	}
	for _, e := range r.Experiments {
		state := "incomplete"
		if e.Complete {
			state = "complete"
		}
		expected := "no count declared"
		if e.ExpectedFileCount >= 0 {
			expected = fmt.Sprintf("%d declared by the source%s", e.ExpectedFileCount, without(e.LeftOut))
		}
		held := "downloaded"
		switch {
		case e.Adopted > 0 && e.Adopted == e.Declared:
			held = "adopted"
		case e.Adopted > 0:
			expected += fmt.Sprintf(", %d adopted", e.Adopted)
			held = "downloaded or adopted"
		}
		line := fmt.Sprintf("%s  %s: %d %s (%s) → %d %s → %d verified", experimentToken(e.Source, e.ID), state, e.Declared, plural(e.Declared, "file", "files"), expected, e.Downloaded, held, e.Verified)
		if processed, of := e.Processed(); of > 0 {
			line += fmt.Sprintf(" → %d of %d %s processed", processed, of, plural(of, "sample", "samples"))
		}
		if len(e.Empty) > 0 {
			line += fmt.Sprintf("; %d %s without any file the source lists to download: %s", len(e.Empty), plural(len(e.Empty), "sample", "samples"), strings.Join(e.Empty, ", "))
		}
		if n := len(e.Rejected); n > 0 {
			line += fmt.Sprintf("; %d %s of the source that could not be used: %s", n, plural(n, "record", "records"), strings.Join(e.Rejected, ", "))
		}
		if n := len(e.Unlisted); n > 0 {
			line += fmt.Sprintf("; %d %s the source no longer lists: %s", n, plural(n, unitOf(e.Source), "runs"), strings.Join(e.Unlisted, ", "))
		}
		if n := len(e.Swapped); n > 0 {
			line += fmt.Sprintf("; %d %s the source has swapped: %s", n, plural(n, "file", "files"), joined(e.Swapped))
		}
		lines = append(lines, line)
		for _, sm := range e.Samples {
			lines = append(lines, fmt.Sprintf("  %s  %d → %d → %d%s", sm.Accession, sm.Declared, sm.Downloaded, sm.Verified, processed(sm)))
		}
		lines = append(lines, leftOutLines(e.LeftOut)...)
		if n := len(e.Outside); n > 0 {
			lines = append(lines, fmt.Sprintf("  · %d %s of what is left out %s, outside custody", n, plural(n, "file", "files"), plural(n, "stays as it is", "stay as they are")))
		}
		if e.RecheckDue != "" {
			lines = append(lines, fmt.Sprintf("  ! %s; colligo recheck --upstream asks it again", e.RecheckDue))
		}
	}
	counts := r.Counts()
	var parts []string
	for _, c := range custody.Custodies {
		parts = append(parts, fmt.Sprintf("%d %s", counts[c], c))
	}
	lines = append(lines, "custody: "+strings.Join(parts, ", "))
	lines = slices.Concat(lines, doubtedLines(r.Files), uncomparedOf(r.Files).lines(), unreadLines(unreadOf(r.Files)), signalLines(r.Files), derivedLines(r.Files))
	if n := counts[custody.CustodyAdopted] - madeHere(r.Files); n > 0 {
		lines = append(lines, fmt.Sprintf("  · %d %s adopted: %s, and no checksum was given to say that %s whole", n, plural(n, "file is", "files are"), plural(n, "its content is the one the study took", "their content is the one the study took"), plural(n, "it arrived", "they arrived")))
	}
	lines = append(lines, duplicateLines(r.Duplicates)...)
	for _, f := range r.Superseded {
		if f.By == (secret.Name{}) {
			lines = append(lines, fmt.Sprintf("  ~ %s  superseded: the source replaced it before its download ended; colligo fetch downloads the new one beside it", f.Path))
			continue
		}
		lines = append(lines, fmt.Sprintf("  ~ %s  superseded by %s: the source swapped it under the same URL; it stays where it is, outside custody, and every result that used it is stale", f.Path, f.By))
	}
	open := r.OpenBySeverity()
	lines = append(lines, fmt.Sprintf("open discrepancies: %d fatal, %d blocking, %d advisory", open[model.Fatal], open[model.Blocking], open[model.Advisory]))
	paths := map[store.FileID]secret.Name{}
	for _, f := range r.Files {
		paths[f.ID] = f.Path
	}
	for _, f := range r.Superseded {
		paths[f.ID] = f.Path
	}
	sources := map[string]string{}
	for _, e := range r.Experiments {
		sources[e.ID] = e.Source
	}
	for _, o := range r.Open {
		if o.Severity == model.Advisory {
			continue
		}
		subject := experimentToken(sources[o.Experiment], o.Experiment)
		if p, ok := paths[o.File]; ok {
			subject = p.String()
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s: %s", o.Severity, o.Field, subject, strings.TrimSpace(cmp.Or(o.Observed, o.Declared))))
	}
	if r.Interrupted != nil {
		lines = append(lines, interruption(r.Interrupted, s)...)
	}
	lines = append(lines, statusVerdict(r, code))
	return text.Write(w, theme.NoColor(), lines)
}

func processed(s custody.SampleSummary) string {
	switch {
	case !s.Expected:
		return ""
	case s.Unprocessed == "":
		return " → processed"
	}
	return " → not processed: " + s.Unprocessed
}

func joined(names []secret.Name) string {
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n.String()
	}
	return strings.Join(parts, ", ")
}

func doubtedLines(files []custody.FileCustody) []string {
	var lines []string
	for _, mark := range []struct {
		c    custody.Custody
		sign string
	}{{custody.CustodyInvalid, "✗"}, {custody.CustodyStale, "!"}, {custody.CustodyUnverified, "·"}} {
		for _, f := range files {
			if f.Custody == mark.c {
				lines = append(lines, fmt.Sprintf("  %s %s  %s: %s", mark.sign, f.Path, f.Custody, f.Reason))
			}
		}
	}
	return lines
}

func madeHere(files []custody.FileCustody) int {
	n := 0
	for _, f := range files {
		if f.Derivation != nil && f.Custody == custody.CustodyAdopted {
			n++
		}
	}
	return n
}

func derivedLines(files []custody.FileCustody) []string {
	var lines []string
	if n := madeHere(files); n > 0 {
		lines = append(lines, fmt.Sprintf("  · %d %s made from others of the study: %s the one the study took", n, plural(n, "file was", "files were"), plural(n, "its content is", "the content of each is")))
	}
	for _, f := range files {
		for _, p := range f.Parents {
			if p.Outdated != "" {
				lines = append(lines, fmt.Sprintf("  ! %s  out of date: it was made from %s, and %s; make it again, under another name", f.Path, p.Path, p.Outdated))
			}
		}
	}
	return lines
}

func signalLines(files []custody.FileCustody) []string {
	var lines, sources []string
	confirmed := 0
	for _, f := range files {
		if by := signalledBy(f, store.SignalIdentityConfirmed); len(by) > 0 && len(signalledBy(f, store.SignalIdentityMismatch)) == 0 {
			confirmed++
			sources = append(sources, by...)
		}
		for _, s := range f.Signals {
			if s.Kind == store.SignalSuspect {
				lines = append(lines, fmt.Sprintf("  ? %s  %s, and suspect after the pipeline (%s): %s", f.Path, f.Custody, s.Source, s.Detail))
			}
		}
	}
	if confirmed > 0 {
		slices.Sort(sources)
		lines = append(lines, fmt.Sprintf("  ✓ the identity of %d %s was confirmed after the pipeline (%s)", confirmed, plural(confirmed, "file", "files"), strings.Join(slices.Compact(sources), ", ")))
	}
	return lines
}

func signalledBy(f custody.FileCustody, kind string) []string {
	var out []string
	for _, s := range f.Signals {
		if s.Kind == kind {
			out = append(out, s.Source)
		}
	}
	return out
}

type uncompared struct {
	none int
	weak int
}

func (u *uncompared) count(checksum string) {
	switch checksum {
	case manifest.NoChecksum:
		u.none++
	case manifest.WeakChecksum:
		u.weak++
	}
}

func uncomparedOf(files []custody.FileCustody) uncompared {
	var u uncompared
	for _, f := range files {
		u.count(f.SourceChecksum())
	}
	return u
}

func unreadOf(files []custody.FileCustody) map[string]int {
	formats := map[string]int{}
	for _, f := range files {
		if (f.Custody == custody.CustodyVerified || f.Custody == custody.CustodyAdopted) && format.Unread(f.Format) {
			formats[f.Format]++
		}
	}
	return formats
}

func (u uncompared) lines() []string {
	var out []string
	if n := u.none; n > 0 {
		out = append(out, fmt.Sprintf("  · the source publishes no checksum for %d %s: %s the one that came, and nothing published says that %s whole", n, plural(n, "file", "files"), plural(n, "its content is", "the content of each is"), plural(n, "it arrived", "they arrived")))
	}
	if n := u.weak; n > 0 {
		out = append(out, fmt.Sprintf("  · the source publishes only a sum of 16 bits for %d %s: %s it, as 1 damaged file in 65,536 would", n, plural(n, "file", "files"), plural(n, "the file matches", "each file matches")))
	}
	return out
}

func (u uncompared) told() string {
	out := ""
	if u.none > 0 {
		out += fmt.Sprintf("; the source publishes no checksum for %d of them", u.none)
	}
	if u.weak > 0 {
		out += fmt.Sprintf("; the source publishes only a sum of 16 bits for %d of them", u.weak)
	}
	return out
}

func suspected(files []custody.FileCustody) string {
	n := 0
	for _, f := range files {
		if len(signalledBy(f, store.SignalSuspect)) > 0 {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("; %d %s suspect", n, plural(n, "file is", "files are"))
}

func statusVerdict(r custody.Report, code int) string {
	exit := fmt.Sprintf("exit %d", code)
	counts, out := r.Counts(), uncomparedOf(r.Files).told()+suspected(r.Files)+leavesOut(r.LeftOut())
	switch {
	case r.Fatal():
		return "✗ FATAL  a file is gone or no longer matches what was verified  " + exit
	case code == verifier.ExitFatal:
		return notRecorded + exit
	case code == verifier.ExitIncomplete:
		return "✗ INCOMPLETE  " + r.Incomplete() + "  " + exit
	case !r.Complete():
		return "INCOMPLETE  " + r.Incomplete() + "  " + exit + " (3 with --require-complete)"
	case counts[custody.CustodyVerified] == len(r.Files):
		return "✓ COMPLETE AND VERIFIED  every file was read and passed within the window" + out + "  " + exit
	}
	verdict := fmt.Sprintf("COMPLETE  %d of %d files verified within the window", counts[custody.CustodyVerified], len(r.Files))
	made := madeHere(r.Files)
	if n := counts[custody.CustodyAdopted] - made; n > 0 {
		verdict += fmt.Sprintf(", %d adopted without a checksum", n)
	}
	if made > 0 {
		verdict += fmt.Sprintf(", %d made from others", made)
	}
	if counts[custody.CustodyStale] > 0 {
		verdict += "; colligo verify --deep reads the others"
	}
	return verdict + out + "  " + exit
}
