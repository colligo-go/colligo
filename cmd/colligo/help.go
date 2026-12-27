package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/suggest"
	"github.com/colligo-go/colligo/internal/verifier"
)

const exitCodes = `exit codes:
  0  nothing wrong was found
  1  usage error, or for get another colligo writing in the folder: nothing was read
  2  fatal: a file could not be read, or does not match what was declared
  3  blocking: a problem that stops the data from being called checked
  4  interrupted
  5  --quick: part of the content was not read, so nothing is verified`

type helpText struct {
	does     string
	examples []string
	exits    string
}

var helpTexts = map[string]helpText{
	"check": {
		does: "Reads each file once and says whether the data is what it should be: complete, well formed, and the mates of a pair agree.\nWith --source it also compares the files with what ENA or ENCODE declares for them.",
		examples: []string{
			"colligo check .                          check every data file of this folder",
			"colligo check --source ena .             compare them with ENA; the accession is deduced from the file names",
			"colligo check --source https://www.ebi.ac.uk/ena/browser/view/DRR021374 .",
			"colligo check --source encode:ENCSR000AEM .",
			"colligo check --files-from files.txt     check the files listed one per line",
			"find . -name '*.fastq.gz' | colligo check --files-from -",
			"colligo check --samplesheet samples.csv  check an nf-core samplesheet against the files it lists",
			"colligo check --lock colligo.lock        check that the files are the ones an analysis pinned",
			"colligo check --md5sum md5sum.txt        check every file that the MD5 list of a download names",
			"colligo check --md5sum md5sum.txt *.gz   compare with it only the files you have",
		},
	},
	"validate": {
		does: "Checks only that each file is well formed (its format and structure), with no checksums and no comparison with a source.",
		examples: []string{
			"colligo validate reads.fastq.gz",
			"colligo validate --files-from files.txt",
		},
	},
	"identify": {
		does: "Names a FASTA, GTF, CIF or PDB file by its content: the sequence collection digest, the GENCODE header, the entry and revision that a structure says it is, an official checksum.",
		examples: []string{
			"colligo identify genome.fa.gz",
			"colligo identify --json annotation.gtf.gz",
			"colligo identify 4hhb.cif.gz",
			"colligo identify --files-from references.txt  identify the files listed one per line",
		},
	},
	"compat": {
		does: "Compares the sequences of each file, by name and by length, with the ones of the first FASTA or .fai given, or else of the first file.\nA file may name fewer sequences than the FASTA, never one that the FASTA lacks or that has another length there: chr1 against 1, or\nGRCh37 against GRCh38. It never renames a sequence. Of a BAM, and of a VCF that lists its contigs, only the header is read.",
		examples: []string{
			"colligo compat genome.fa.gz annotation.gtf.gz   before an index is built",
			"colligo compat genome.fa.fai *.bam              many files against one genome",
			"colligo compat aligned.bam calls.vcf.gz         without a genome, against the first file",
		},
		exits: `exit codes:
  0  every file fits the coordinates of the reference
  1  usage error: nothing was read
  2  fatal: a file could not be read
  3  blocking: a file is not compatible, or has no coordinates to compare
  4  interrupted`,
	},
	"get": {
		does: "Downloads the FASTQ files an accession lists (a run, an experiment, a sample or a study of the ENA, a series or sample of GEO, or an\nexperiment of ENCODE), checks each one as it arrives against the size, MD5 and counts its source declares, and writes samplesheet.csv\nfor nf-core/rnaseq and colligo.lock. The samplesheet of a series or sample of GEO names each run by its GSM, so the pipeline joins the\nruns of one sample. A new run resumes where the last one stopped and reads every finished file again. Without every file done, it\nwrites neither, unless --permissive.",
		examples: []string{
			"colligo get PRJEB12345                    download a study into this folder",
			"colligo get GSE12345                      download the runs of a GEO series",
			"colligo get ENCSR000AEM                   download the runs of an experiment of ENCODE",
			"colligo get --dir reads ena:SRR1234567    one run into reads/",
			"colligo get --permissive PRJEB12345       keep the samplesheet of the runs that are done",
			"colligo check --samplesheet samplesheet.csv --source ena:PRJEB12345   check what get wrote, later",
		},
	},
	"lock": {
		does: "Reads each file once, checks it as colligo check does, and pins it in colligo.lock: its size and BLAKE3, and the format, the counts and\nthe confirmed release of its content. Kept in version control beside the analysis, the lock says exactly which file changed and when.\nWithout every file valid it writes nothing, unless --permissive. With --config or --db it takes the files of a study.",
		examples: []string{
			"colligo lock data/*.fastq.gz refs/*.gtf.gz   pin these files in colligo.lock",
			"colligo lock --recursive data                every data file of a folder",
			"colligo lock --root /scratch/run7 --out colligo.lock /scratch/run7/*.bam",
			"colligo lock --config colligo.toml           the files of a study, without reading them again",
			"colligo check --lock colligo.lock            later, or at the start of a pipeline",
		},
	},
	"attest": {
		does: "Compares the files of a folder with a manifest that colligo manifest export wrote: every file it lists is read once, and its bytes must be\nthe ones the study held. A file that differs is told by the 8 MiB groups that do, when the folder <manifest>.outboard came along.\nIt needs no study and trusts nothing of the manifest but the BLAKE3 roots: take it from who holds the data.",
		examples: []string{
			"colligo attest --manifest study.json              the files are in the folder of the manifest",
			"colligo attest --manifest study.json --root data  the files are in data/",
			"colligo attest --manifest study.json --names names.csv  the study is restricted, and its manifest has no name",
			"colligo attest --manifest study.json --json",
		},
		exits: `exit codes:
  0  every file the manifest lists is there, with the bytes it gives
  1  usage error, or a manifest that cannot be used: nothing was read
  2  fatal: colligo itself failed
  3  blocking: a file is missing, cannot be read or has other bytes
  4  interrupted`,
	},
	"explain": {
		does: "Prints the long explanation of a diagnosis id from a report: what it means, why it happens and what to do. It works offline.",
		examples: []string{
			"colligo explain count_mismatch",
			"colligo explain input_sra",
		},
	},
}

func printHelp(w io.Writer, command string, fs *flag.FlagSet) {
	text := helpTexts[command]
	var b strings.Builder
	fmt.Fprintf(&b, "usage: colligo %s [flags] %s\n\n%s\n", command, argumentsOf(command), text.does)
	if len(text.examples) > 0 {
		b.WriteString("\nexamples:\n")
		for _, e := range text.examples {
			fmt.Fprintf(&b, "  %s\n", e)
		}
	}
	exits := exitCodes
	if text.exits != "" {
		exits = text.exits
	}
	b.WriteString("\n" + exits + "\n\nflags:\n")
	io.WriteString(w, b.String())
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(io.Discard)
}

func argumentsOf(command string) string {
	if command == "explain" {
		return "<id>"
	}
	if command == "get" {
		return "<accession>"
	}
	if command == "attest" {
		return "--manifest <manifest.json>"
	}
	if command == "compat" {
		return "<path> <path>..."
	}
	return "<path>..."
}

const unknownFlagPrefix = "flag provided but not defined: -"

func parseCommand(fs *flag.FlagSet, command string, args []string, stderr io.Writer) (rest []string, code int, finished bool) {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	rest, err := doors.Parse(fs, args)
	if err == nil {
		return rest, verifier.ExitOK, false
	}
	if errors.Is(err, flag.ErrHelp) {
		printHelp(stderr, command, fs)
		return nil, verifier.ExitOK, true
	}
	fmt.Fprintf(stderr, "colligo %s: %s\n", command, flagProblem(fs, command, err))
	return nil, verifier.ExitUsage, true
}

func flagProblem(fs *flag.FlagSet, command string, err error) string {
	problem := printable.Text(err.Error())
	typed, unknown := strings.CutPrefix(problem, unknownFlagPrefix)
	if !unknown {
		return problem + fmt.Sprintf("\nrun colligo %s -h for the flags", command)
	}
	typed = strings.TrimLeft(typed, "-")
	var known []string
	fs.VisitAll(func(f *flag.Flag) { known = append(known, f.Name) })
	slices.Sort(known)
	if near, ok := suggest.Closest(typed, known); ok {
		return fmt.Sprintf("unknown flag --%s; did you mean --%s?", typed, near)
	}
	return fmt.Sprintf("unknown flag --%s; run colligo %s -h for the flags", typed, command)
}
