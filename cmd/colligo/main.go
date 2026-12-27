// Command colligo answers one question about genomic data: do I have the data that I
// think I have? "colligo check" reads the files of a folder, and "colligo fetch"
// begins a study that is watched over time. "colligo --help" lists the commands.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/manifest"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const usage = `usage: colligo <command> [flags] <path or accession>...

commands:
  check      facts and assertions of loose files or a directory;
             --files-from reads the paths from a list;
             --samplesheet checks an nf-core samplesheet against the content;
             --source compares them with what ENA or ENCODE declares;
             --lock checks the files a colligo.lock pins;
             --md5sum compares them with the MD5 list of a download
  validate   structural validation of the format only
  get        download the FASTQ files of an accession of ENA or ENCODE,
             verified, with an nf-core samplesheet.csv and a colligo.lock
  lock       pin the files of an analysis, or of a study, in a colligo.lock
             to keep in version control beside it
  attest     compare the files of a folder with the manifest that came with
             them; a damaged one is told by the 8 MiB groups that differ
  explain    the long explanation of a diagnosis id from a report, offline
  identify   name a FASTA, GTF, CIF or PDB by its content: seqcol digest,
             GENCODE header, entry of an archive, official checksum
  compat     say whether files share their coordinates: the names and lengths
             of the sequences of a FASTA, .fai, BAM, VCF, GTF, GFF3 or BED
  fetch      download runs of ENA and ENCODE and releases of GENCODE into a
             study database, which keeps the progress of every file and its
             facts
  adopt      take files that are already on disk under the custody of a
             study; each one is read once, where it is
  verify     read the files of a study again and check them against what
             was verified; a stat is never taken for a read
  recheck    ask the sources of a study again what they declare: a run that
             was withdrawn, a set of files that changed, a file swapped
  status     show where a study stands: declared, downloaded, verified,
             the custody of every file, and what stopped halfway
  manifest   export what a study holds, for who receives a copy of its files
  export     write a table with a row for each file of a study and how far it
             is trusted, in TSV, CSV or JSON
  doctor     examine where a study runs: the disk, the database, the clock,
             the keys and whether each source answers
  redact-report
             a report of a problem that names nothing of the study, to publish
  version    print the version

run "colligo <command> -h" for the flags of a command.
`

type multiFlag []string

func (m *multiFlag) String() string     { return fmt.Sprint([]string(*m)) }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 && args[0] == "--debug" {
		args = append([]string{args[1], "--debug"}, args[2:]...)
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return verifier.ExitUsage
	}
	switch args[0] {
	case "check":
		return runCheck(args[1:], stdout, stderr, false, nil)
	case "validate":
		return runCheck(args[1:], stdout, stderr, true, nil)
	case "get":
		return runGet(args[1:], stdout, stderr, nil)
	case "identify":
		table, err := identity.Embedded()
		if err != nil {
			fmt.Fprintf(stderr, "colligo: %v\nthe embedded table is unusable; nothing was identified\n", err)
			return verifier.ExitFatal
		}
		return runIdentify(args[1:], stdout, stderr, table)
	case "compat":
		return runCompat(args[1:], stdout, stderr)
	case "lock":
		if givesStudy(args[1:]) {
			break
		}
		table, err := identity.Embedded()
		if err != nil {
			fmt.Fprintf(stderr, "colligo: %v\nthe embedded table is unusable; nothing was pinned\n", err)
			return verifier.ExitFatal
		}
		return runLock(args[1:], stdout, stderr, table)
	case "attest":
		return runAttest(args[1:], stdout, stderr)
	case "explain":
		return runExplain(args[1:], stdout, stderr)
	case "version", "--version":
		fmt.Fprintf(stdout, "colligo %s (%s)\n", buildinfo.Version(), buildinfo.GitSHA())
		return verifier.ExitOK
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return verifier.ExitOK
	}
	if code, ok := runHeavy(args[0], args[1:], stdout, stderr); ok {
		return code
	}
	fmt.Fprintf(stderr, "colligo: unknown command %q\n\n%s", args[0], usage)
	return verifier.ExitUsage
}

type settings struct {
	presentation
	jsonOut          bool
	permissive       bool
	recursive        bool
	quick            bool
	crossCheck       bool
	writeCertificate bool
	format           string
	jobs             int
	expected         multiFlag
	samplesheet      string
	source           string
	filesFrom        string
	lock             string
	md5List          string
	root             string
}

func newFlagSet(command string, stderr io.Writer, structureOnly bool) (*flag.FlagSet, *settings) {
	s := &settings{}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&s.jsonOut, "json", false, "write the report as JSON")
	s.presentation.bind(fs)
	fs.BoolVar(&s.permissive, "permissive", false, "exit 0 on blocking failures; nothing is hidden")
	fs.BoolVar(&s.recursive, "recursive", false, "descend into subdirectories")
	fs.StringVar(&s.format, "format", "", "declare the format: fastq, fasta, gtf, cif, pdb, gzip or bgzf")
	fs.IntVar(&s.jobs, "jobs", 2, "files read at the same time")
	fs.StringVar(&s.filesFrom, "files-from", "", "read the paths to check from this file, one per line; - reads them from standard input")
	if !structureOnly {
		fs.BoolVar(&s.quick, "quick", false, "read only magic bytes, the tail and a sample of the start; never verified")
		fs.BoolVar(&s.crossCheck, "cross-check", false, "write colligo.sha256 and colligo.b3 for sha256sum -c and b3sum -c")
		fs.BoolVar(&s.writeCertificate, "certificate", false, "write <file>.colligo-cert.json next to each file")
		fs.Var(&s.expected, "expected", "key=value declaration: md5, sha256, blake3, size, reads, bases (one file only)")
		fs.StringVar(&s.samplesheet, "samplesheet", "", "check an nf-core samplesheet (CSV) against the content of the files it lists")
		fs.StringVar(&s.lock, "lock", "", "check the files a colligo.lock pins: the same bytes, and all the lock says of them; it fails closed")
		fs.StringVar(&s.md5List, "md5sum", "", "compare the files with this list of MD5, such as the md5sum.txt of a download; without a path, every file it names is checked")
		fs.StringVar(&s.root, "root", "", "folder where the files of --lock or --md5sum are, when it is not the folder of the lock or of the list")
		fs.StringVar(&s.source, "source", "", "compare the files with what a source declares: ena:<accession> (a run, experiment, sample or study, or a GEO series or sample), encode:<experiment>, the address of the page of either, or ena alone to deduce the accession of one run from the file names")
	}
	return fs, s
}

func runCheck(args []string, stdout, stderr io.Writer, structureOnly bool, net transport.Transport) int {
	return runCheckWith(args, stdout, stderr, structureOnly, net, os.Stdin)
}

func runCheckWith(args []string, stdout, stderr io.Writer, structureOnly bool, net transport.Transport, stdin io.Reader) int {
	command := "check"
	if structureOnly {
		command = "validate"
	}
	fs, s := newFlagSet(command, stderr, structureOnly)
	paths, code, finished := parseCommand(fs, command, args, stderr)
	if finished {
		return code
	}
	if err := s.presentation.validate(); err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
		return verifier.ExitUsage
	}
	if err := s.incompatible(len(paths)); err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
		return verifier.ExitUsage
	}
	expected, err := verifier.ParseExpected(s.expected)
	if err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
		return verifier.ExitUsage
	}

	ctx, stop := doors.Interruptible()
	defer stop()

	in, err := s.inputs(paths, stdin)
	if err == nil {
		var req request.Request
		if req, err = request.Resolve(ctx, in); err == nil {
			return checkRequest(ctx, req, expected, s, command, stdout, stderr, net)
		}
	}
	var usage *request.UsageError
	if errors.As(err, &usage) {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, usage)
		return verifier.ExitUsage
	}
	return failed(err, stderr)
}

func (s *settings) inputs(paths []string, stdin io.Reader) (request.Inputs, error) {
	names, err := request.NamesFromArguments(paths)
	if err != nil {
		return request.Inputs{}, err
	}
	in := request.Inputs{Paths: names, Recursive: s.recursive, Source: s.source}
	if s.samplesheet != "" {
		sheet := secret.NewName(s.samplesheet)
		in.Samplesheet = &sheet
	}
	if s.lock != "" {
		lock := secret.NewName(s.lock)
		in.Lock = &lock
	}
	if s.md5List != "" {
		list := secret.NewName(s.md5List)
		in.MD5List = &list
	}
	if s.root != "" {
		root := secret.NewName(s.root)
		in.Root = &root
	}
	if err := addList(&in, s.filesFrom, stdin); err != nil {
		return request.Inputs{}, err
	}
	return in, nil
}

func addList(in *request.Inputs, filesFrom string, stdin io.Reader) error {
	switch filesFrom {
	case "":
	case "-":
		in.ListStdin = stdin
	default:
		list, err := request.NameFromArgument(filesFrom)
		if err != nil {
			return err
		}
		in.ListFile = &list
	}
	return nil
}

func (s *settings) incompatible(pathCount int) error {
	switch {
	case s.lock != "" && s.permissive:
		return fmt.Errorf("--permissive does not apply to --lock: a file that is not the pinned one always fails")
	case s.lock != "" && s.quick:
		return fmt.Errorf("--quick does not apply to --lock: only a full read tells whether a file is the pinned one")
	case s.lock != "" && len(s.expected) > 0:
		return fmt.Errorf("--expected does not apply to --lock: the lock says what each file must be")
	case s.lock != "" && s.format != "":
		return fmt.Errorf("--format does not apply to --lock: the lock says what each file must be")
	case s.md5List != "" && s.quick:
		return fmt.Errorf("--quick does not apply to --md5sum: only a full read gives the MD5 of a file")
	case s.md5List != "" && len(s.expected) > 0:
		return fmt.Errorf("--expected does not apply to --md5sum: the list gives the MD5 of each file")
	case s.samplesheet != "" && s.quick:
		return fmt.Errorf("--quick does not apply to --samplesheet: every listed file is read in full")
	case s.samplesheet != "" && len(s.expected) > 0:
		return fmt.Errorf("--expected applies to one file, not to a samplesheet")
	case s.samplesheet != "" && s.format != "":
		return fmt.Errorf("--format does not apply to --samplesheet: a samplesheet lists FASTQ files")
	case s.source != "" && s.quick:
		return fmt.Errorf("--quick does not apply to --source: the counts need every file read in full")
	case s.source != "" && len(s.expected) > 0:
		return fmt.Errorf("--expected does not apply to --source: the source declares the values")
	case s.format != "" && !format.Known(s.format):
		return fmt.Errorf("unknown format %q", s.format)
	case len(s.expected) > 0 && s.filesFrom != "":
		return fmt.Errorf("--expected applies to exactly one file, given as an argument; it cannot be combined with --files-from")
	case len(s.expected) > 0 && pathCount != 1:
		return fmt.Errorf("--expected applies to exactly one file")
	}
	return nil
}

func checkRequest(ctx context.Context, req request.Request, expected verifier.Expected, s *settings, command string, stdout, stderr io.Writer, net transport.Transport) int {
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was checked\n", err)
		return verifier.ExitFatal
	}
	opts := verifier.Options{Format: s.format, Expected: expected, StructureOnly: command == "validate", Quick: s.quick, Jobs: s.jobs}
	if s.lock != "" {
		table, err := identity.Embedded()
		if err != nil {
			return failed(err, stderr)
		}
		opts.Identity = &table
	}
	counter, finish := s.presentation.startProgress(stderr)
	defer finish()
	opts.Progress = counter
	report, err := verifier.Check(ctx, req, fetcher(net, s.presentation.logger(stderr), req.Runs()), opts)
	finish()
	if err != nil {
		var fetchFailed *verifier.FetchError
		if errors.As(err, &fetchFailed) {
			return sourceFailed(fetchFailed, stderr)
		}
		return failed(err, stderr)
	}
	return emit(report, report.ExitCode(s.permissive), s, stdout, stderr)
}

func emit(report verifier.Report, code int, s *settings, stdout, stderr io.Writer) int {
	var err error
	if s.jsonOut {
		err = jsonout.Check(stdout, report, code)
	} else {
		err = text.Check(stdout, report, s.presentation.options(stdout, code, s.permissive))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	if s.crossCheck {
		if err := writeCrossCheck(report); err != nil {
			fmt.Fprintf(stderr, "colligo: %v\n", err)
			return verifier.ExitFatal
		}
	}
	if s.writeCertificate {
		for _, f := range report.Files {
			if !manifest.Certifiable(f) {
				continue
			}
			if err := manifest.Write(f); err != nil {
				fmt.Fprintf(stderr, "colligo: certificate for %s: %v\n", f.Name, err)
				return verifier.ExitFatal
			}
		}
	}
	return code
}

func failed(err error, stderr io.Writer) int {
	var usage *request.UsageError
	if errors.As(err, &usage) {
		fmt.Fprintf(stderr, "colligo: %v\n", usage)
		return verifier.ExitUsage
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "colligo: interrupted; nothing was saved and nothing is half-done")
		return verifier.ExitInterrupted
	}
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitUsage
	}
	fmt.Fprintf(stderr, "colligo: %v\n", err)
	return verifier.ExitFatal
}

func writeCrossCheck(report verifier.Report) error {
	var sha, b3 bytes.Buffer
	if err := report.WriteChecksums(&sha, &b3); err != nil {
		return err
	}
	if err := writeSums("colligo.sha256", sha.Bytes()); err != nil {
		return err
	}
	return writeSums("colligo.b3", b3.Bytes())
}

func writeSums(file string, sums []byte) error {
	name := secret.NewName(file)
	if err := fsaccess.WriteAtomically(fsaccess.OS{}, name, sums); err != nil {
		return fmt.Errorf("%s was not written: %w", name, err)
	}
	return nil
}
