package heavy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

const lockHelp = `usage: colligo lock --config <colligo.toml> [flags]

Pins the files of a study in colligo.lock: what the last read of each one
found, without reading it again. The names are relative to the folder of the
lock, or to --root.

A file cannot be pinned when it is not downloaded, is gone, failed a check or
has another stat than at its last read. The lock is then not written, unless
--permissive, which pins the others. A file that its source replaced stays out,
and so does what the configuration leaves out of the study.

colligo lock <path>... pins files that are in no study.

exit codes:
  0  the lock pins every file of the study
  1  usage or configuration error, no study database, or another colligo
     process is working on the study
  2  fatal: a file is gone or no longer matches what was verified, even when
     --permissive pins the others; or the database failed
  3  blocking: a file cannot be pinned, the study holds none, or the clock is
     behind the last event of the study
  4  interrupted

flags:
`

// Lock runs colligo lock on the files of a study.
func Lock(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lock", flag.ContinueOnError)
	s := &fetchSettings{command: "lock"}
	var out, root string
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.StringVar(&out, "out", lockfile.FileName, "the lock to write, in place of the one there")
	fs.StringVar(&root, "root", "", "folder the names in the lock are relative to, when it is not the folder of the lock")
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome as JSON")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.BoolVar(&s.permissive, "permissive", false, "pin the files that can be and leave the others out, and exit 0 on blocking failures")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, lockHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo lock: %s\nrun colligo lock --config <colligo.toml> -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	place, err := lockfile.PlaceFor(secret.NewName(out), secret.NewName(root))
	switch {
	case fs.NArg() > 0:
		return refuse(s, stderr, errors.New("with --config or --db it pins every file of the study and takes no path"), "nothing was pinned")
	case err != nil:
		return refuse(s, stderr, err, "nothing was pinned")
	}
	return onHoldings(s, fs, stderr, "nothing was pinned", func(h holdings) (answer, error) {
		if s.restricted {
			return answer{}, &lockfile.PlaceError{Name: place.Lock.Restrict("a lock"), Reason: "is kept in version control with the name of each file, and those of a restricted study stay in it; colligo manifest export writes one without them"}
		}
		res, err := custody.Pin(h.held, place, s.permissive)
		return answer{res.ExitCode(s.permissive), func(code int) error { return emitLock(stdout, res, h.report.LeftOut(), place.Lock, code, s) }}, err
	})
}

type holdings struct {
	ctx    context.Context
	cfg    config.Config
	store  *store.Store
	held   []custody.Holding
	report custody.Report
}

type answer struct {
	code int
	emit func(code int) error
}

func refuse(s *fetchSettings, stderr io.Writer, err error, nothing string) int {
	fmt.Fprintf(stderr, "colligo %s: %v\n%s\n", s.command, err, nothing)
	return verifier.ExitUsage
}

func onHoldings(s *fetchSettings, fs *flag.FlagSet, stderr io.Writer, nothing string, act func(holdings) (answer, error)) int {
	cfg, err := settle(s, fs)
	if err != nil {
		return refuse(s, stderr, err, nothing)
	}
	window, err := config.Window(cfg.Verify.ScrubWindow)
	if err != nil {
		return refuse(s, stderr, fmt.Errorf("[verify] scrub_window: %w", err), nothing)
	}
	if code, ok := studyMissing(s.command, cfg, stderr); ok {
		return code
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	st, run, code := begin(ctx, cfg, s, argvShape(fs, "", 0), nothing, stderr)
	if code != verifier.ExitOK {
		return code
	}
	defer st.Close()
	held, report, err := custody.Holdings(ctx, st, custody.StatusOptions{Window: window})
	var did answer
	if err == nil {
		did, err = act(holdings{ctx, cfg, st, held, report})
	}
	code = did.code
	var misplaced *lockfile.PlaceError
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintf(stderr, "colligo %s: interrupted; %s\n", s.command, nothing)
		code = verifier.ExitInterrupted
	case errors.As(err, &misplaced):
		code = refuse(s, stderr, err, nothing)
	case err != nil:
		fmt.Fprintf(stderr, "colligo %s: %v\n%s\n", s.command, err, nothing)
		code = verifier.ExitFatal
	}
	if err := run.End(code); err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", s.command, err)
		code = verifier.ExitFatal
	}
	if err != nil {
		return code
	}
	if err := did.emit(code); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

type leftDoc struct {
	Path    secret.Name     `json:"path"`
	Custody custody.Custody `json:"custody"`
	Reason  string          `json:"reason"`
}

type changesDoc struct {
	New     bool `json:"new"`
	Added   int  `json:"added"`
	Removed int  `json:"removed"`
	Changed int  `json:"changed"`
}

type lockDoc struct {
	SchemaVersion int                `json:"schema_version"`
	Lock          secret.Name        `json:"lock"`
	Files         int                `json:"files"`
	Stale         int                `json:"stale"`
	Changes       *changesDoc        `json:"changes"`
	LeftOut       []leftDoc          `json:"left_out"`
	Without       []manifest.LeftOut `json:"study_left_out"`
	ExitCode      int                `json:"exit_code"`
}

func emitLock(w io.Writer, res custody.Pinned, left []manifest.LeftOut, lock secret.Name, code int, s *fetchSettings) error {
	if s.jsonOut {
		doc := lockDoc{SchemaVersion: 1, Lock: lock, Files: res.Files, Stale: res.Stale, Changes: (*changesDoc)(res.Changes), LeftOut: []leftDoc{}, Without: append([]manifest.LeftOut{}, left...), ExitCode: code}
		for _, h := range res.Left {
			doc.LeftOut = append(doc.LeftOut, leftDoc{Path: h.Path, Custody: h.Custody, Reason: h.Reason})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	var lines []string
	if !s.quiet {
		lines = append(lines, fmt.Sprintf("colligo lock: %d %s pinned by the last read, and none read again", res.Files, plural(res.Files, "file can be", "files can be")))
		for _, h := range res.Left {
			lines = append(lines, fmt.Sprintf("  ✗ %s  %s: %s", h.Path, h.Custody, h.Reason))
		}
		if res.Stale > 0 {
			lines = append(lines, fmt.Sprintf("  ! the last read of %d %s is beyond the window of the study; colligo verify --deep reads %s", res.Stale, plural(res.Stale, "file", "files"), plural(res.Stale, "it", "them")))
		}
		lines = append(lines, leftOutLines(left)...)
	}
	return text.Write(w, theme.NoColor(), append(lines, lockVerdict(res, leavesOut(left), lock, code, s.permissive)))
}

func lockVerdict(res custody.Pinned, out string, lock secret.Name, code int, permissive bool) string {
	exit := fmt.Sprintf("exit %d", code)
	left := fmt.Sprintf("%d %s", len(res.Left), plural(len(res.Left), "file", "files"))
	switch {
	case res.Changes == nil && len(res.Left) == 0:
		return "✗ NOT WRITTEN  the study holds no file to pin; colligo status shows where it stands  " + exit
	case res.Changes == nil:
		return fmt.Sprintf("✗ NOT WRITTEN  %s cannot be pinned, and %s is as it was; --permissive pins only the others  %s", left, lock, exit)
	case len(res.Left) > 0:
		if permissive && code == verifier.ExitOK {
			exit += " (--permissive)"
		}
		return fmt.Sprintf("! PINNED  %s, without the %s that cannot be%s  %s", doors.LockWritten(lock, res.Files, *res.Changes), left, out, exit)
	}
	return fmt.Sprintf("✓ PINNED  %s%s  %s", doors.LockWritten(lock, res.Files, *res.Changes), out, exit)
}
