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

A file of more than 8 MiB has an outboard, in the folder <manifest.json>.outboard,
that tells the 8 MiB group where a copy differs. Send the folder with the
manifest: without it attest says that a file differs, but not where.

exit codes:
  0  the manifest was written, whatever the custody of the files
  1  usage or configuration error, no study database, or another colligo
     process is working on the study
  2  fatal: the disk or the database failed
  3  blocking: the study holds no file, or the clock is behind the last event
     of the study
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
		m, err := custody.Export(h.ctx, h.store, h.held, h.left, studyID(h.cfg), secret.NewName(out), folder)
		return answer{verifier.ExitOK, func(code int) error { return emitManifest(stdout, h.held, m, secret.NewName(out), code, s.quiet) }}, err
	})
}

func emitManifest(w io.Writer, held []custody.Holding, m manifest.Manifest, out secret.Name, code int, quiet bool) error {
	counts := map[custody.Custody]int{}
	files := make([]custody.FileCustody, len(held))
	outboards := 0
	for i, h := range held {
		files[i] = h.FileCustody
		counts[h.Custody]++
		if m.Files[i].Outboard != "" {
			outboards++
		}
	}
	var lines []string
	if !quiet {
		var parts []string
		for _, c := range custody.Custodies {
			if counts[c] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[c], c))
			}
		}
		lines = append(lines, fmt.Sprintf("colligo manifest export: %d %s of the study %s: %s", len(held), plural(len(held), "file", "files"), m.StudyID, strings.Join(parts, ", ")))
		lines = append(append(lines, doubtedLines(files)...), leftOutLines(m.LeftOut)...)
	}
	verdict := fmt.Sprintf("✓ WRITTEN  %s", out)
	if outboards > 0 {
		verdict += fmt.Sprintf(", with the outboard of %d %s in %s", outboards, plural(outboards, "file", "files"), out.WithSuffix(manifest.OutboardSuffix))
	}
	return text.Write(w, theme.NoColor(), append(lines, fmt.Sprintf("%s%s  exit %d", verdict, leavesOut(m.LeftOut), code)))
}
