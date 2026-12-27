package heavy

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

const exportHelp = `usage: colligo export --out <files.tsv|files.csv|files.json> [flags]

Writes a table with a row for each file of the study, to join with a sheet of
samples or with the results of a pipeline: its experiment, its sample, its name
in the folder of the study, its counts and digests, and how far the study trusts
it, in custody_state, last_verified_at and verified_fraction. The end of --out
says the format. No file is read again, and one that its source replaced stays
out.

Beside the table goes <out>.custody.json, which says what the rows cannot: which
study they are of, which experiments were not complete and why, and what the
configuration leaves out. Keep the two together.

A study that is not complete is not exported: a table of the 47 files of 50 that
came does not show that three are missing. --permissive writes it, and the column
incomplete says beside each file why its experiment was not complete. One that
only adopt made is exported, and the column says that nobody counted its files.

A file already at --out is replaced only when it is as an earlier export wrote it.

The table of a restricted study has an opaque id in place of each name, sample
and accession, the same ones as its manifest, and no address: colligo manifest
export --names writes the list of the files that the ids stand for.

exit codes:
  0  the table was written
  1  usage or configuration error, no study database, a file at --out that no
     export wrote, or another colligo process is working on the study
  2  fatal: a file is gone or no longer matches what was verified, even when
     --permissive wrote the table; the disk or the database failed
  3  blocking: the study is not complete or holds no file, or the clock is
     behind the last event of the study
  4  interrupted

flags:
`

// Export runs colligo export.
func Export(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	s := &fetchSettings{command: "export"}
	var out string
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.StringVar(&out, "out", "", "the table to write; its name ends in .tsv, .csv or .json")
	fs.BoolVar(&s.permissive, "permissive", false, "write the table of a study that is not complete, which says so, and exit 0 on blocking failures")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, exportHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo export: %s\nrun colligo export -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	kind := strings.ToLower(strings.TrimPrefix(filepath.Ext(out), "."))
	switch {
	case fs.NArg() > 0:
		err = errors.New("it writes the whole study and takes no path")
	case kind != manifest.TSV && kind != manifest.CSV && kind != manifest.JSON:
		err = errors.New("give --out, the table to write, with a name that ends in .tsv, .csv or .json")
	}
	if err != nil {
		return refuse(s, stderr, err, "nothing was written")
	}
	return onHoldings(s, fs, stderr, "no table was written", func(h holdings) (answer, error) {
		table := secret.NewName(out)
		if s.restricted {
			table = table.Restrict("the table")
		}
		if err := s.mayWrite(h, stderr, table, secret.Name{}, false); err != nil {
			return answer{}, err
		}
		return s.written(stdout, h, "export", "table", func() (string, error) {
			m, err := custody.Describe(h.ctx, h.store, h.held, h.report, studyID(h.cfg), h.cfg.Study.DB.Dir())
			if err == nil {
				err = m.WriteTable(table, kind)
			}
			return writtenVerdict(h.report, table, fmt.Sprintf(", and beside it %s", table.WithSuffix(manifest.SidecarSuffix))), err
		})
	})
}
