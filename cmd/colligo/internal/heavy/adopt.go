package heavy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/adopt"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

const adoptHelp = `usage: colligo adopt --source <id> --experiment <id> --sample <name> [flags] <file>...
       colligo adopt --source <id> --experiment <id> --manifest <list.csv> [flags]
       colligo adopt --source <id> --experiment <id> --sample <name>
                     --derived-from <file>... --builder <program>
                     --builder-version <version> --params <text> [flags] <file>...

Takes files that are already on disk under the custody of the study: from
prefetch, Globus, a disk that came by mail, a shared folder. Each file is read
once, where it is, and recorded with its hashes, the facts of its content and
the hash of each 8 MiB group, so that colligo verify can point at the piece
that changes later. Nothing is copied, moved or written to the files, which
must be inside the folder of the study database.

The list is a CSV with the columns path and sample and, when they are known,
format and md5. A relative path is relative to the folder of the list.
--md5sum takes the MD5 of the files from the list that came with them, such as
the md5sum.txt of an archive or of a sequencing center, and refuses a file that
it does not name.

With its MD5 a file ends done, as a downloaded one. Without it, it ends
adopted: colligo can say that it does not change from now on, and not that it
arrived whole. A format colligo does not read, such as sra, bam or vcf, is
kept by its hashes, and its content is not checked.

A file that you made from others of the study, such as an annotation merged
from two or the index of an aligner, says what it was made from: --derived-from,
once for each file, and the program, its version and how it was run, of which
only the hash is kept. The study has to hold each of those files, as it last
read it. Two that name the chromosomes in different ways, chr1 and 1, are
refused: what joins them loses the sequences of one without an error. The file
is as restricted as the strictest of them, and colligo status says when one was
replaced since. A file that was made again goes under another name.

The source needs its classification in the configuration, as for fetch:

  [sources.ega]
  classification = "restricted"

A restricted study shows an opaque id in place of each name, sample and
experiment, and has to be in a folder that no one else may use (chmod 700) and
that no program copies to a cloud.

Running the same command again reads only the files that changed or were not
read yet.

exit codes:
  0  every file is under custody
  1  usage or configuration error, or a file that cannot be adopted as it was
     given: nothing was adopted
  2  fatal: a file does not have its MD5, cannot be read, or is not the one
     the study took before; the files it was made from name the chromosomes in
     different ways; or the database failed
  3  blocking: a check of a file or of a pair failed, the study does not
     answer for a file that it was made from, the clock is behind the last
     event of the study, or [reference] changed since the files of the study
     came
  4  interrupted: run the same command again

flags:
`

// Adopt runs colligo adopt.
func Adopt(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	s := &fetchSettings{command: "adopt"}
	var req adopt.Request
	var list, md5List string
	var one adopt.File
	var made adopt.Derivation
	var parents []string
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	fs.StringVar(&req.Source, "source", "", "where the files came from, as named in [sources.<id>]")
	fs.StringVar(&req.Experiment, "experiment", "", "the experiment the files belong to, such as EGAD00001000001")
	fs.StringVar(&one.Sample, "sample", "", "the sample every file given holds")
	fs.StringVar(&one.Format, "format", "", "the format of every file given; without it, the name or the content tells")
	fs.StringVar(&one.MD5, "md5", "", "the MD5 published for the one file given")
	fs.StringVar(&md5List, "md5sum", "", "the list of MD5 that came with the files, such as md5sum.txt")
	fs.StringVar(&list, "manifest", "", "a CSV that lists the files: path,sample,format,md5")
	fs.Func("derived-from", "a file of the study that the files given were made from; repeat it for each one", func(v string) error { parents = append(parents, v); return nil })
	fs.StringVar(&made.Builder, "builder", "", "the program that made them, such as gffread")
	fs.StringVar(&made.Version, "builder-version", "", "the version of that program")
	fs.StringVar(&made.Params, "params", "", "how the program was run, and \"\" when it takes no parameter; only the hash is kept")
	fs.IntVar(&s.jobs, "jobs", 0, "files read at the same time; overrides [verify] workers")
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome as JSON")
	fs.BoolVar(&s.quiet, "quiet", false, "print only the verdict line")
	fs.BoolVar(&s.permissive, "permissive", false, "exit 0 on blocking failures; never on fatal ones")
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	paths, err := doors.Parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		io.WriteString(stderr, adoptHelp)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return verifier.ExitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo adopt: %s\nrun colligo adopt -h for the flags\n", printable.Text(err.Error()))
		return verifier.ExitUsage
	}
	refuse := func(err error) int {
		fmt.Fprintf(stderr, "colligo adopt: %v\nnothing was adopted\n", err)
		return verifier.ExitUsage
	}
	if err := errors.Join(adoptUsage(req, one, list, md5List, paths), derivationUsage(fs)); err != nil {
		return refuse(err)
	}
	cfg, err := settle(s, fs)
	if err != nil {
		return refuse(err)
	}
	if err := classified(req.Source, cfg); err != nil {
		return refuse(err)
	}
	req.Classification, req.Type = cfg.Sources[req.Source].Classification, cfg.Experiment(req.Experiment).Type
	if req.Type == "" {
		req.Type = "unknown"
	}
	if req.Files, err = filesToAdopt(one, list, paths, cfg.Restricted()); err != nil {
		return refuse(err)
	}
	if len(parents) > 0 {
		req.Derivation = &made
		for i, p := range parents {
			name, err := givenName(p, fmt.Sprintf("parent %d", i+1), cfg.Restricted())
			if err != nil {
				return refuse(err)
			}
			made.Parents = append(made.Parents, name)
		}
	}
	if err := adopt.Check(cfg.Study.DB, req); err != nil {
		return refuse(err)
	}
	if md5List != "" {
		if err := takeMD5(req.Files, md5List, cfg.Restricted()); err != nil {
			return refuse(err)
		}
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was adopted\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	st, run, code := begin(ctx, cfg, s, argvShape(fs, "<file>", len(paths)), "nothing was adopted", stderr)
	if code != verifier.ExitOK {
		return code
	}
	defer st.Close()
	res, err := adopt.Adopt(ctx, st, run, req, adopt.Options{DB: cfg.Study.DB, Workers: cfg.Verify.Workers})
	code = res.ExitCode(s.permissive)
	refusal, refused := refusalCode(err)
	switch {
	case errors.Is(err, context.Canceled):
		code = verifier.ExitInterrupted
	case refused:
		refuse(err)
		code = refusal
	case err != nil:
		fmt.Fprintf(stderr, "colligo adopt: %v\n", err)
		code = verifier.ExitFatal
	}
	if err := run.End(code); err != nil {
		fmt.Fprintf(stderr, "colligo adopt: %v\n", err)
		code = verifier.ExitFatal
	}
	if refused {
		return code
	}
	req.Experiment = st.Shown(req.Experiment)
	if err := emitAdopt(stdout, req, res, code, s); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func refusalCode(err error) (code int, refused bool) {
	var asGiven *adopt.RefusedError
	var unanswered *adopt.ParentError
	var mixed *adopt.NamingError
	switch {
	case errors.As(err, &asGiven):
		return verifier.ExitUsage, true
	case errors.As(err, &unanswered):
		return verifier.ExitIncomplete, true
	case errors.As(err, &mixed):
		return verifier.ExitFatal, true
	}
	return verifier.ExitOK, false
}

func adoptUsage(req adopt.Request, one adopt.File, list, md5List string, paths []string) error {
	alone := one.Sample != "" || one.Format != "" || one.MD5 != "" || len(paths) > 0
	switch {
	case req.Source == "":
		return errors.New("--source says where the files came from, such as --source ega, with its [sources.ega] in the configuration")
	case req.Experiment == "":
		return errors.New("--experiment names the experiment the files belong to")
	case list != "" && alone:
		return errors.New("--manifest lists every file with its sample, format and md5: give no file, --sample, --format or --md5 with it")
	case list != "":
		return nil
	case len(paths) == 0:
		return errors.New("give the files to adopt, or a list of them with --manifest")
	case one.Sample == "":
		return errors.New("--sample names the sample the files hold; for files of several samples, --manifest takes a list")
	case one.MD5 != "" && md5List != "":
		return errors.New("--md5 is the MD5 of the file, and --md5sum the list that has it: give one of them")
	case one.MD5 != "" && len(paths) > 1:
		return errors.New("--md5 is of one file; for several, --md5sum takes the list that came with them, and --manifest one with a column md5")
	}
	return nil
}

func derivationUsage(fs *flag.FlagSet) error {
	parts := []string{"derived-from", "builder", "builder-version", "params"}
	missing := slices.DeleteFunc(slices.Clone(parts), func(name string) bool { return given(fs, name) })
	if len(missing) == 0 || len(missing) == len(parts) {
		return nil
	}
	return fmt.Errorf("--derived-from, --builder, --builder-version and --params say together how a file was made, and --%s was not given", strings.Join(missing, " and --"))
}

func takeMD5(files []adopt.File, list string, restricted bool) error {
	name, err := givenName(list, store.Hidden, restricted)
	if err != nil {
		return err
	}
	return adopt.TakeMD5(files, name)
}

func givenName(path, shown string, restricted bool) (secret.Name, error) {
	name, err := secret.NewName(path).Absolute()
	if restricted {
		name = name.Restrict(shown)
	}
	return name, err
}

func filesToAdopt(one adopt.File, list string, paths []string, restricted bool) ([]adopt.File, error) {
	if list != "" {
		name, err := givenName(list, store.Hidden, restricted)
		if err != nil {
			return nil, err
		}
		return adopt.ReadList(name)
	}
	files := make([]adopt.File, len(paths))
	for i, p := range paths {
		name, err := givenName(p, fmt.Sprintf("file %d", i+1), restricted)
		if err != nil {
			return nil, err
		}
		files[i] = one
		files[i].Name = name
	}
	return files, nil
}

type adoptedFileDoc struct {
	Path           secret.Name    `json:"path"`
	Sample         string         `json:"sample"`
	Outcome        adopt.Outcome  `json:"outcome"`
	Severity       model.Severity `json:"severity,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Format         string         `json:"format"`
	ContentChecked bool           `json:"content_checked"`
	NotCompared    string         `json:"pair_not_compared,omitempty"`
	Root           string         `json:"blake3_root,omitempty"`
	Groups         []int          `json:"diverging_groups,omitempty"`
	Failed         []failedDoc    `json:"failed,omitempty"`
	Notes          []failedDoc    `json:"notes,omitempty"`
	BytesRead      int64          `json:"bytes_read"`
}

type adoptDoc struct {
	SchemaVersion int                   `json:"schema_version"`
	Source        string                `json:"source"`
	Experiment    string                `json:"experiment"`
	Counts        map[adopt.Outcome]int `json:"counts"`
	Derivation    *derivationDoc        `json:"derivation,omitempty"`
	Files         []adoptedFileDoc      `json:"files"`
	Duplicates    []duplicateDoc        `json:"duplicates"`
	ExitCode      int                   `json:"exit_code"`
}

func unreadLines(formats map[string]int) []string {
	n := 0
	for _, files := range formats {
		n += files
	}
	if n == 0 {
		return nil
	}
	return []string{fmt.Sprintf("  ! %d %s in a format colligo does not read (%s): only the hashes are kept, and the content was not checked", n, plural(n, "file is", "files are"), strings.Join(slices.Sorted(maps.Keys(formats)), ", "))}
}

func emitAdopt(w io.Writer, req adopt.Request, res adopt.Result, code int, s *fetchSettings) error {
	if s.jsonOut {
		doc := adoptDoc{SchemaVersion: 1, Source: req.Source, Experiment: req.Experiment, Counts: res.Counts(), Derivation: derivationOf(res.Derivation, res.Parents), Files: []adoptedFileDoc{}, Duplicates: duplicateDocs(res.Duplicates), ExitCode: code}
		for _, f := range res.Files {
			doc.Files = append(doc.Files, adoptedFileDoc{Path: f.Path, Sample: f.Sample, Outcome: f.Outcome, Severity: f.Severity, Reason: f.Reason, Format: f.Format,
				ContentChecked: !f.Unchecked && f.Outcome != adopt.Unreadable, NotCompared: f.NotCompared, Root: f.Root, Groups: f.Diverging, Failed: failedDocs(f.Failed), Notes: failedDocs(f.Notes), BytesRead: f.BytesRead})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	var lines []string
	if !s.quiet {
		lines = append(lines, adoptSummary(req, res))
		if d := res.Derivation; d != nil {
			names := make([]string, len(res.Parents))
			for i, p := range res.Parents {
				names[i] = p.Path.String()
			}
			lines = append(lines, fmt.Sprintf("  · made by %s %s from %s", d.Builder, d.Version, strings.Join(names, ", ")))
		}
		unread := map[string]int{}
		for _, f := range res.Files {
			if f.Severity != "" {
				lines = append(lines, fmt.Sprintf("  ✗ %s  %s: %s", f.Path, f.Outcome, f.Reason))
			}
			for _, n := range f.Notes {
				lines = append(lines, fmt.Sprintf("  ! %s  %s: %s", f.Path, n.ID, n.Observation))
			}
			if f.NotCompared != "" {
				lines = append(lines, fmt.Sprintf("  ! %s  not compared with its mate: %s", f.Path, f.NotCompared))
			}
			if f.Unchecked && f.Severity == "" {
				unread[f.Format]++
			}
		}
		lines = append(lines, unreadLines(unread)...)
		if n := res.Counts()[adopt.Adopted]; n > 0 && res.Derivation == nil {
			lines = append(lines, fmt.Sprintf("  ! %d %s no MD5 to compare with: colligo can tell from now on whether %s, and not that %s whole", n, plural(n, "file has", "files have"), plural(n, "it changes", "they change"), plural(n, "it arrived", "they arrived")))
		}
		lines = append(lines, duplicateLines(res.Duplicates)...)
	}
	lines = append(lines, adoptVerdict(res, code, s.permissive))
	return text.Write(w, theme.NoColor(), lines)
}

func adoptSummary(req adopt.Request, res adopt.Result) string {
	counts := res.Counts()
	var parts []string
	for _, o := range adopt.Outcomes {
		if counts[o] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[o], o))
		}
	}
	if len(parts) == 0 {
		parts = []string{"nothing was read"}
	}
	var bytesRead int64
	for _, f := range res.Files {
		bytesRead += f.BytesRead
	}
	return fmt.Sprintf("colligo adopt %s:%s: %d %s, %d bytes read: %s", req.Source, req.Experiment, len(res.Files), plural(len(res.Files), "file", "files"), bytesRead, strings.Join(parts, ", "))
}

func adoptVerdict(res adopt.Result, code int, permissive bool) string {
	exit := fmt.Sprintf("exit %d", code)
	blocking := res.ExitCode(false) == verifier.ExitIncomplete
	if permissive && blocking {
		exit += " (--permissive)"
	}
	switch {
	case code == verifier.ExitInterrupted:
		return "! INTERRUPTED  run the same colligo adopt again: the files already read are not read again  " + exit
	case res.ExitCode(permissive) == verifier.ExitFatal:
		return "✗ FAILED  a file above is not the one it was said to be, or was not read  " + exit
	case code == verifier.ExitFatal:
		return notRecorded + exit
	case blocking:
		return "✗ FAILED  a check above failed; the files are recorded, and colligo status lists them  " + exit
	}
	return "✓ UNDER CUSTODY  every file is recorded, and colligo verify reads it again  " + exit
}

type duplicateFileDoc struct {
	Path       secret.Name `json:"path"`
	Experiment string      `json:"experiment"`
	Sample     string      `json:"sample"`
}

type duplicateDoc struct {
	Root  string             `json:"blake3_root"`
	Files []duplicateFileDoc `json:"files"`
}

func duplicateDocs(all []custody.Duplicate) []duplicateDoc {
	out := []duplicateDoc{}
	for _, d := range all {
		doc := duplicateDoc{Root: d.Root}
		for _, f := range d.Files {
			doc.Files = append(doc.Files, duplicateFileDoc{Path: f.Path, Experiment: experimentToken(f.Source, f.Experiment), Sample: f.Sample})
		}
		out = append(out, doc)
	}
	return out
}

func duplicateLines(all []custody.Duplicate) []string {
	var lines []string
	for _, d := range all {
		parts := make([]string, len(d.Files))
		for i, f := range d.Files {
			parts[i] = fmt.Sprintf("%s (%s of %s)", f.Path, f.Sample, experimentToken(f.Source, f.Experiment))
		}
		lines = append(lines, "  ! the same content under different samples: "+strings.Join(parts, ", ")+"; as replicates they would count twice")
	}
	return lines
}
