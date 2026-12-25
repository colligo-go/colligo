package heavy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const verifyHelp = `usage: colligo verify [flags]

Reads the files under custody again, the downloaded and the adopted ones,
and checks each one against what was verified when the study took it: the
chaining value of every 8 MiB group, the BLAKE3 root, and the checks of its
declaration (SPEC §7).

The stat gate decides what to read: a file whose size, modification time
and inode equal the baseline of its last read is UNCHANGED and not read,
and a stat is never a verification, so it keeps the custody its last read
gave it. --deep reads every file. --trust-mtime compares the stat alone
and reads nothing, so it never verifies.

--scrub is for a job that runs every night: it reads the files whose stat
changed and then the ones left unread the longest, until the next one does
not fit in [verify] scrub_io_cap (20GB by default). The next scrub goes on
from there, so in time every file is read, those that failed a check after
the others. One file is always read, even one larger than the ceiling. When
Scribo recorded the results of the study in its database, the files that more
of them were made from come first, among the ones that waited long enough.

A file whose groups no longer match goes to stale, and every result that
used it is stale with it (CONTRACT.md §6). What a verify found is an error
in every later one, without another read, until it is repaired: fetch
downloads again a file you removed, adopt takes a file whose content is
back, and --deep reads again a file that failed a check. For loose files
without a study, use colligo check --expected <md5> <file>.

exit codes:
  0  nothing failed in what was read, and nothing an earlier run found is
     left to repair (files with an unchanged stat were not read)
  1  usage or configuration error, no study database, or another colligo
     process is working on the study
  2  fatal: a file changed, is gone, or no longer matches its groups or
     root, now or in an earlier run; or the database failed
  3  blocking: a check failed, a file changed during the read, a stat changed
     and the file was not read (--trust-mtime, or --scrub without room), no
     file is under custody, or the clock is behind the last event of the study
  4  interrupted
  5  --trust-mtime: no content was read and no stat changed

flags:
`

func Verify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	s := &fetchSettings{command: "verify"}
	var deep, trust, scrub bool
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.IntVar(&s.jobs, "jobs", 0, "files read at the same time; overrides [verify] workers")
	fs.BoolVar(&deep, "deep", false, "read every file, whatever its stat")
	fs.BoolVar(&trust, "trust-mtime", false, "compare the stat alone and read nothing; never verifies")
	fs.BoolVar(&scrub, "scrub", false, "read the files left unread the longest, up to [verify] scrub_io_cap")
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome as JSON")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.BoolVar(&s.permissive, "permissive", false, "exit 0 on blocking failures (5 under --trust-mtime); never on fatal ones")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, verifyHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo verify: %s\nrun colligo verify -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	switch {
	case fs.NArg() > 0:
		fmt.Fprintln(stderr, "colligo verify: it reads the study and takes no path; for loose files use colligo check --expected <md5> <file>")
		return verifier.ExitUsage
	case deep && trust || deep && scrub || trust && scrub:
		fmt.Fprintln(stderr, "colligo verify: --deep reads every file, --scrub reads some and --trust-mtime reads none: give one")
		return verifier.ExitUsage
	}
	cfg, err := settle(s, fs)
	if err != nil {
		fmt.Fprintf(stderr, "colligo verify: %v\nnothing was read\n", err)
		return verifier.ExitUsage
	}
	opts := custody.Options{Workers: cfg.Verify.Workers}
	switch {
	case deep:
		opts.Mode = custody.Deep
	case trust:
		opts.Mode = custody.TrustMtime
	case scrub:
		opts.Mode = custody.Scrub
		if opts.Ceiling, err = config.Size(cfg.Verify.ScrubIOCap); err != nil {
			fmt.Fprintf(stderr, "colligo verify: [verify] scrub_io_cap: %v\nnothing was read\n", err)
			return verifier.ExitUsage
		}
	}
	if code, ok := studyMissing("verify", cfg, stderr); ok {
		return code
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was read\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	st, run, code := begin(ctx, cfg, s, argvShape(fs, "", 0), "nothing was read", stderr)
	if code != verifier.ExitOK {
		return code
	}
	defer st.Close()
	res, err := custody.Verify(ctx, st, run, opts)
	code = res.ExitCode(s.permissive)
	switch {
	case errors.Is(err, context.Canceled):
		code = verifier.ExitInterrupted
	case err != nil:
		fmt.Fprintf(stderr, "colligo verify: %v\n", err)
		code = verifier.ExitFatal
	}
	if err := run.End(code); err != nil {
		fmt.Fprintf(stderr, "colligo verify: %v\n", err)
		code = verifier.ExitFatal
	}
	if err := emitVerify(stdout, res, opts.Ceiling, code, s); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func studyMissing(command string, cfg config.Config, stderr io.Writer) (int, bool) {
	_, err := fsaccess.Stat(cfg.Study.DB.Raw)
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintf(stderr, "colligo %s: no study database at %s: %s needs a study that colligo fetch or colligo adopt made (give it with --config or --db); for loose files, colligo check --expected <md5> <file> checks them without a database\n", command, cfg.Study.DB, command)
		return verifier.ExitUsage, true
	}
	fmt.Fprintf(stderr, "colligo %s: the study database at %s cannot be read: %v\n", command, cfg.Study.DB, err)
	return verifier.ExitFatal, true
}

type failedDoc struct {
	ID          string         `json:"id"`
	Severity    model.Severity `json:"severity"`
	Declared    string         `json:"declared"`
	Observed    string         `json:"observed"`
	observation string
}

func (d failedDoc) line() string { return d.ID + ": " + d.observation }

type verifiedFileDoc struct {
	Path      secret.Name     `json:"path"`
	Outcome   custody.Outcome `json:"outcome"`
	Severity  model.Severity  `json:"severity,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Groups    []int           `json:"diverging_groups,omitempty"`
	Failed    []failedDoc     `json:"failed,omitempty"`
	BytesRead int64           `json:"bytes_read"`
	Extracted bool            `json:"facts_extracted,omitempty"`
}

type verifyDoc struct {
	SchemaVersion int                     `json:"schema_version"`
	Mode          string                  `json:"mode"`
	Ceiling       int64                   `json:"scrub_io_cap,omitempty"`
	Counts        map[custody.Outcome]int `json:"counts"`
	NotDone       int                     `json:"not_done"`
	Oldest        string                  `json:"oldest_read,omitempty"`
	Files         []verifiedFileDoc       `json:"files"`
	ExitCode      int                     `json:"exit_code"`
}

func failedDocOf(a model.Assertion) failedDoc {
	return failedDoc{ID: a.ID, Severity: a.Severity, Declared: a.Declared, Observed: a.Observed, observation: a.Observation}
}

func failedDocs(as []model.Assertion) []failedDoc {
	var out []failedDoc
	for _, a := range as {
		out = append(out, failedDocOf(a))
	}
	return out
}

func emitVerify(w io.Writer, res custody.Result, ceiling int64, code int, s *fetchSettings) error {
	doc := verifyDoc{SchemaVersion: 1, Mode: res.Mode.String(), Ceiling: ceiling, Counts: res.Counts(), NotDone: res.NotDone, Oldest: res.Oldest, Files: []verifiedFileDoc{}, ExitCode: code}
	for _, f := range res.Files {
		doc.Files = append(doc.Files, verifiedFileDoc{Path: f.Path, Outcome: f.Outcome, Severity: f.Severity, Reason: f.Reason, Groups: f.Diverging, Failed: failedDocs(f.Failed), BytesRead: f.BytesRead, Extracted: f.Extracted})
	}
	if s.jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	var lines []string
	if !s.quiet {
		lines = append(lines, verifySummary(res))
		for _, f := range res.Files {
			switch f.Outcome {
			case custody.Verified, custody.Unchanged:
				continue
			case custody.Changed:
				lines = append(lines, fmt.Sprintf("  ! %s  changed: %s", f.Path, f.Reason))
			default:
				lines = append(lines, fmt.Sprintf("  ✗ %s  %s: %s", f.Path, f.Outcome, f.Reason))
			}
		}
		counts := res.Counts()
		switch n := counts[custody.Unchanged]; {
		case n == 0 || res.Mode == custody.TrustMtime:
		case res.Mode == custody.Scrub:
			lines = append(lines, fmt.Sprintf("  ! %d %s for the next scrub: [verify] scrub_io_cap lets one read %d bytes, and the oldest read left is of %s", n, plural(n, "file waits", "files wait"), ceiling, res.Oldest))
		default:
			lines = append(lines, fmt.Sprintf("  ! %d %s not read: the stat equals the baseline of the last read, and a stat is not a verification; colligo verify --deep reads them", n, plural(n, "file was", "files were")))
		}
		if res.NotDone > 0 {
			lines = append(lines, fmt.Sprintf("  %d %s not under custody and not verified; colligo status lists them", res.NotDone, plural(res.NotDone, "file is", "files are")))
		}
	}
	lines = append(lines, verifyVerdict(res, code, s.permissive))
	return text.Write(w, theme.NoColor(), lines)
}

func verifySummary(res custody.Result) string {
	counts := res.Counts()
	var parts []string
	for _, o := range custody.Outcomes {
		if counts[o] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[o], o))
		}
	}
	if len(parts) == 0 {
		parts = []string{"nothing to read"}
	}
	var bytesRead int64
	for _, f := range res.Files {
		bytesRead += f.BytesRead
	}
	return fmt.Sprintf("colligo verify (%s): %d %s under custody, %d bytes read: %s", res.Mode, len(res.Files), plural(len(res.Files), "file", "files"), bytesRead, strings.Join(parts, ", "))
}

func verifyVerdict(res custody.Result, code int, permissive bool) string {
	counts := res.Counts()
	exit := fmt.Sprintf("exit %d", code)
	if permissive && (res.Worst() == model.Blocking || len(res.Files) == 0) {
		exit += " (--permissive)"
	}
	switch {
	case code == verifier.ExitInterrupted:
		return "! INTERRUPTED  files not reached keep the custody of their last read; run colligo verify again  " + exit
	case res.Worst() == model.Fatal:
		return "✗ FAILED  a file changed, is gone or no longer matches what was verified  " + exit
	case code == verifier.ExitFatal:
		return notRecorded + exit
	case res.Worst() == model.Blocking:
		return "✗ FAILED  a check failed or a file was not read as it is  " + exit
	case res.Mode == custody.TrustMtime:
		return "QUICK  only the stat was compared: no content was read and nothing is verified  " + exit
	case len(res.Files) == 0:
		return "✗ NOTHING VERIFIED  the study has no file under custody; colligo status shows where it stands  " + exit
	case counts[custody.Unchanged] > 0:
		return fmt.Sprintf("✓ NOTHING FOUND  %d read and verified, %d not read (stat unchanged)  %s", counts[custody.Verified], counts[custody.Unchanged], exit)
	}
	return "✓ VERIFIED  every file under custody was read and matches what was verified  " + exit
}
