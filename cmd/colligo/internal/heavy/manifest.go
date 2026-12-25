package heavy

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

const manifestHelp = `usage: colligo manifest export --out <manifest.json> [flags]

Writes what the study holds, for who receives a copy of its files: colligo
attest checks that copy against it, without the study. Each file has its size,
its BLAKE3 root, its digests, its counts and its custody, as its last read left
them; no file is read again. One the study never read has only its custody, and
one that its source replaced stays out. The manifest names what the configuration
leaves out of the study, with the reason.

A study that is not complete is not exported: who receives 47 files of 50 and a
manifest of 47 has no way to see that three are missing. --permissive writes the
manifest, which says of each experiment why it was not complete. One that only
adopt made is exported, and the manifest says that nobody counted its files.

A file of more than 8 MiB has an outboard, in the folder <manifest.json>.outboard,
that tells the 8 MiB group where a copy differs. Send the folder with the
manifest: without it attest says that a file differs, but not where.

exit codes:
  0  the manifest was written
  1  usage or configuration error, no study database, or another colligo
     process is working on the study
  2  fatal: a file is gone or no longer matches what was verified, even when
     --permissive wrote the manifest; the disk or the database failed
  3  blocking: the study is not complete or holds no file, or the clock is
     behind the last event of the study
  4  interrupted

flags:
`

// Manifest runs colligo manifest export.
func Manifest(args []string, stdout, stderr io.Writer) int {
	s := &fetchSettings{command: "manifest"}
	if len(args) == 0 || args[0] != "export" && !strings.HasPrefix(args[0], "-h") && args[0] != "--help" {
		return refuse(s, stderr, errors.New("it takes export: colligo manifest export --out <manifest.json>"), "nothing was written")
	}
	fs := flag.NewFlagSet("manifest export", flag.ContinueOnError)
	var out, root string
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	fs.StringVar(&out, "out", "", "the manifest to write, in place of the one there")
	fs.StringVar(&root, "root", "", "folder the names in the manifest are relative to, when it is not the folder of the study")
	fs.BoolVar(&s.permissive, "permissive", false, "write the manifest of a study that is not complete, which says so, and exit 0 on blocking failures")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) || args[0] != "export" {
		io.WriteString(stderr, manifestHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo manifest: %s\nrun colligo manifest export -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	switch {
	case fs.NArg() > 0:
		err = fmt.Errorf("export writes the whole study and takes no path (%s)", secret.NewName(fs.Arg(0)))
	case out == "":
		err = errors.New("give --out, the manifest to write")
	}
	if err != nil {
		return refuse(s, stderr, err, "nothing was written")
	}
	return onHoldings(s, fs, stderr, "no manifest was written", func(h holdings) (answer, error) {
		folder := secret.NewName(root)
		if root == "" {
			folder = h.cfg.Study.DB.Dir()
		}
		if len(h.held) == 0 {
			return answer{verifier.ExitIncomplete, func(code int) error {
				return text.Write(stdout, theme.NoColor(), []string{fmt.Sprintf("✗ NOT WRITTEN  the study holds no file; colligo status shows where it stands  exit %d", code)})
			}}, nil
		}
		code := verifier.ExitOK
		if h.report.Fatal() {
			code = verifier.ExitFatal
		}
		if h.report.Lacking() && !s.permissive {
			return answer{worse(code, verifier.ExitIncomplete), func(code int) error {
				return emitManifest(stdout, h, "✗ NOT WRITTEN  the study is not complete; --permissive writes its manifest, which says so", code, s.quiet)
			}}, nil
		}
		m, err := custody.Export(h.ctx, h.store, h.held, h.report, studyID(h.cfg), secret.NewName(out), folder)
		return answer{code, func(code int) error {
			return emitManifest(stdout, h, manifestVerdict(h.report, m, secret.NewName(out)), code, s.quiet)
		}}, err
	})
}

func emitManifest(w io.Writer, h holdings, verdict string, code int, quiet bool) error {
	var lines []string
	if !quiet {
		counts := h.report.Counts()
		var parts []string
		for _, c := range custody.Custodies {
			if counts[c] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[c], c))
			}
		}
		lines = append(lines, fmt.Sprintf("colligo manifest export: %d %s of the study %s: %s", len(h.held), plural(len(h.held), "file", "files"), studyID(h.cfg), strings.Join(parts, ", ")))
		lines = append(append(lines, doubtedLines(h.report.Files)...), leftOutLines(h.report.LeftOut())...)
		for _, e := range h.report.Experiments {
			if !e.Complete {
				lines = append(lines, fmt.Sprintf("  ! %s  not complete: %s", experimentToken(e.Source, e.ID), e.Reason))
			}
		}
	}
	verdict += fmt.Sprintf("  exit %d", code)
	if h.report.Lacking() && code == verifier.ExitOK {
		verdict += " (--permissive)"
	}
	return text.Write(w, theme.NoColor(), append(lines, verdict))
}

func manifestVerdict(r custody.Report, m manifest.Manifest, out secret.Name) string {
	verdict := fmt.Sprintf("✓ WRITTEN  %s", out)
	if r.Lacking() {
		verdict = fmt.Sprintf("! WRITTEN  %s, of a study that is not complete", out)
	}
	outboards := 0
	for _, f := range m.Files {
		if f.Outboard != "" {
			outboards++
		}
	}
	if outboards > 0 {
		verdict += fmt.Sprintf(", with the outboard of %d %s in %s", outboards, plural(outboards, "file", "files"), out.WithSuffix(manifest.OutboardSuffix))
	}
	return verdict + leavesOut(m.LeftOut)
}
