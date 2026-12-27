package heavy

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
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

The manifest of a restricted study has an opaque id in place of each name,
sample and accession, and no address. --names writes the list of the files that
the ids stand for: it goes where the files go, and never with the manifest.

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
	var out, root, names string
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.StringVar(&out, "out", "", "the manifest to write, in place of the one there")
	fs.StringVar(&root, "root", "", "folder the names in the manifest are relative to, when it is not the folder of the study")
	fs.StringVar(&names, "names", "", "for a restricted study, also write the list of the file that each opaque id stands for, which colligo attest needs; it holds the real names")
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
		err = errors.New("export writes the whole study and takes no path")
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
		written, list := secret.NewName(out), secret.NewName(names)
		if s.restricted {
			written, list = written.Restrict("the manifest"), list.Restrict("the list of names")
		}
		if err := s.mayWrite(h, stderr, written, list, names != ""); err != nil {
			return answer{}, err
		}
		return s.written(stdout, h, "manifest export", "manifest", func() (string, error) {
			m, err := custody.Export(h.ctx, h.store, h.held, h.report, studyID(h.cfg), written, folder)
			if err == nil && names != "" {
				err = writeNames(m, list)
			}
			return writtenVerdict(h.report, written, outboardsOf(m, written)), err
		})
	})
}

func (s *fetchSettings) written(stdout io.Writer, h holdings, command, what string, write func() (verdict string, err error)) (answer, error) {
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
			return emitWritten(stdout, h, command, "✗ NOT WRITTEN  the study is not complete; --permissive writes its "+what+", which says so", code, s.quiet)
		}}, nil
	}
	verdict, err := write()
	return answer{code, func(code int) error { return emitWritten(stdout, h, command, verdict, code, s.quiet) }}, err
}

func (s *fetchSettings) mayWrite(h holdings, stderr io.Writer, out, list secret.Name, listed bool) error {
	if !s.restricted {
		if listed {
			return &lockfile.PlaceError{Name: list, Reason: "is not written: the manifest of a public study has the real names"}
		}
		return nil
	}
	places := []secret.Name{out}
	if listed {
		places = append(places, list)
	}
	for _, place := range places {
		name, err := place.Absolute()
		if err != nil {
			return err
		}
		if store.Synced(name, syncedFolders()) && !s.synced {
			return &lockfile.PlaceError{Name: name, Reason: "is in a folder that is copied to a cloud, and what comes out of a restricted study is not written there"}
		}
		if _, _, err := h.store.Locate(name); err != nil {
			fmt.Fprintf(stderr, "colligo: %s is outside the folder of a restricted study\n", name)
		}
	}
	return nil
}

func writeNames(m manifest.Manifest, list secret.Name) error {
	files := make([]secret.Name, len(m.Files))
	for i, f := range m.Files {
		files[i] = f.Name
	}
	text, err := store.NameList(files)
	if err == nil {
		err = fsaccess.WriteAtomically(fsaccess.OS{}, list, text)
	}
	if err != nil {
		return fmt.Errorf("the list of names was not written: %w", err)
	}
	return nil
}

func emitWritten(w io.Writer, h holdings, command, verdict string, code int, quiet bool) error {
	var lines []string
	if !quiet {
		counts := h.report.Counts()
		var parts []string
		for _, c := range custody.Custodies {
			if counts[c] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[c], c))
			}
		}
		lines = append(lines, fmt.Sprintf("colligo %s: %d %s of the study %s: %s", command, len(h.held), plural(len(h.held), "file", "files"), studyID(h.cfg), strings.Join(parts, ", ")))
		lines = slices.Concat(lines, doubtedLines(h.report.Files), uncomparedOf(h.report.Files).lines(), leftOutLines(h.report.LeftOut()))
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

func writtenVerdict(r custody.Report, out secret.Name, beside string) string {
	verdict := fmt.Sprintf("✓ WRITTEN  %s", out)
	if r.Lacking() {
		verdict = fmt.Sprintf("! WRITTEN  %s, of a study that is not complete", out)
	}
	return verdict + beside + uncomparedOf(r.Files).told() + leavesOut(r.LeftOut())
}

func outboardsOf(m manifest.Manifest, out secret.Name) string {
	outboards := 0
	for _, f := range m.Files {
		if f.Outboard != "" {
			outboards++
		}
	}
	if outboards == 0 {
		return ""
	}
	return fmt.Sprintf(", with the outboard of %d %s in %s", outboards, plural(outboards, "file", "files"), out.WithSuffix(manifest.OutboardSuffix))
}
