# Colligo

Do I have the data I think I have?

Colligo identifies, verifies and watches genomic data from public and private sources.
Downloading with an MD5 is a solved problem; knowing what the file *means* is not.

- **identify** — which release, assembly and sequence collection this file actually is, from its content
- **verify** — it is whole, and it is what the source and you declared
- **watch** — it still holds, on disk and at the source

## Install

With [Go](https://go.dev/dl/) 1.26 or newer:

```
go install github.com/colligo-go/colligo/cmd/colligo@latest
colligo version
```

The command goes to `$(go env GOPATH)/bin`, which must be in your `PATH`. It is one program with nothing else to install. It is tested on Linux and WSL; on macOS and Windows it compiles and is not tested, and on Windows only the commands without a study database are meant to work.

## Quick start

```
colligo check SRR2133898_1.fastq.gz SRR2133898_2.fastq.gz
colligo check . --certificate
colligo check --source ena:SRR10663037 downloads/
colligo check --source ena downloads/                  # the accession is deduced from the file names
colligo check --source https://www.ebi.ac.uk/ena/browser/view/DRR021374 .
find . -name '*.fastq.gz' | colligo check --files-from -
colligo check --md5sum md5sum.txt                      # every file of the list that came with a download
colligo identify genome.fa.gz
colligo compat genome.fa.gz annotation.gtf.gz *.bam    # the same sequences, by name and length? chr1 against 1, GRCh37 against GRCh38
```

Colligo helps to read what you type, and says so: an accession taken from a link or deduced from the file names is shown in the report (`Input: accession DRR021374, deduced from the file names`), two runs in one folder are a usage error that lists both instead of a guess, and `colligo check` with no path suggests `colligo check .` instead of checking another folder in silence. A file that is a common mistake (an SRA archive, a BAM, a ZIP, a spreadsheet given as a samplesheet) is named, with what to do. An unknown flag gets "did you mean", and `-h` of each command shows examples and the exit codes.

## Download, and keep a study in time

To download, `colligo get` writes the files of an ENA accession, of a GEO series or sample, or of an ENCODE experiment, checks each one as it arrives against what its source declares, resumes after a cut from what was already verified, and writes `samplesheet.csv` and `colligo.lock` only when every file is done. The samplesheet of a GEO series or sample names each run by its `GSM`, so the pipeline joins the runs of one sample. ENCODE goes on listing the files that it revoked or archived: Colligo takes none and says which there are, and `check` and `recheck` fail when one that you have was revoked. With `--connections 4` a large file arrives over up to 4 connections, as many as its server accepts. To keep a study in time, `fetch`, `adopt`, `verify`, `recheck` and `status` keep every file in a study database. `adopt` takes the files that did not come through Colligo (from `prefetch`, Globus, a disk) and reads them where they are. A damage that `verify` finds is an error in every later run until the file is repaired:

```
colligo doctor --config colligo.toml                   # before a long download: the disk, the folder, the clock, each source
colligo get --dir reads PRJEB12345                     # or a GEO series (GSE12345), or an ENCODE experiment (ENCSR000AEM)
colligo fetch --config colligo.toml ena:PRJEB12345 gencode:44   # or ensembl:homo_sapiens-116, dfam:4.0, pdb:4HHB
colligo adopt --config colligo.toml --source ega --experiment EGAD00001000001 --manifest files.csv
colligo verify --config colligo.toml                   # reads what changed since its last read; --deep reads everything
colligo verify --config colligo.toml --scrub           # for every night: the files left unread the longest, up to a ceiling
colligo recheck --config colligo.toml --upstream       # asks the sources again: a run withdrawn, a file swapped; downloads nothing
colligo status --config colligo.toml                   # declared, downloaded and verified, per sample
colligo status --config colligo.toml --require-complete || exit   # the first line of an analysis: stops it on part of the data
```

## Pin an analysis, hand over a copy

`colligo lock` pins the files of an analysis in `colligo.lock`, a text file to keep in version control beside it: the bytes of each file, its counts and the release an official checksum confirms. `colligo check --lock`, at the start of a pipeline, stops it when a file is not the pinned one. For who receives a copy of your data, `manifest export` writes what the study holds and `attest` compares the copy with it, without the study: a damaged file is named with the 8 MiB groups that differ. `export` writes a table with a row for each file, to join with your sheet of samples in R or Python, and each row says how far the study trusts its file.

```
colligo lock data/*.fastq.gz refs/*.gtf.gz             # or --config colligo.toml, for the files of a study
colligo check --lock colligo.lock
colligo manifest export --config colligo.toml --out study.json
colligo attest --manifest study.json --root copy/
colligo export --config colligo.toml --out files.tsv   # or .csv, or .json
```

## Read a report

A failure is stated as a failure, in the first line, with its exit code. This is what `colligo check --source ena:DRR021374 .` prints when read 2 was shortened, a file that is still valid FASTQ:

```
✗ FAILED  DRR021374 does not match ENA: do not use these files  exit 3

Run DRR021374  PAIRED · ENA status public
  Bases    3,454,158 declared by ENA, 1,747,050 observed (-49.4%)
  ✗ count_mismatch · blocking · M15
    Problem  The content has 1747050 bases over the 2 file(s) of run DRR021374, but 3454158 were expected.
    Likely   (hypothesis) The content is valid but shorter or longer than the source declared, as with an extraction that shortened the reads.
    Do       Extract or download the file again and compare the counts with the source record.
  File                Reads      Bases  Bases/read  Result
  DRR021374_1.fastq  13,767  1,733,283       125.9  ✗ invalid (its run failed)
  DRR021374_2.fastq  13,767     13,767         1.0  ✗ invalid (its run failed)

Checked
  ✓ format and structure of 2 files
  ✓ the mates among 2 files agree in read count and read names
  ✓ ENA lists 1 run as public
  ✗ bases against what ENA declares: 0 of 1 run pass

Not checked
  – MD5 and size of 2 extracted files: not the published .gz, so they cannot match its MD5
  – read count of run DRR021374: skipped, because count_mismatch failed

What to do
  1. Extract or download the file again and compare the counts with the source record.

2 files: 2 invalid · 1 run: 1 fail · 4.1 MB · 0.4 s

Explain
  colligo explain count_mismatch
```

`--quiet` prints only the first line, `--verbose` adds the skipped files and every assertion that passed, `--color=auto|always|never` and `NO_COLOR` control the colour, and `colligo explain count_mismatch` says in plain words what a diagnosis means and how to confirm it. `--json` is the same document whatever the styling.

Exit codes: 0 verified, 1 usage error, 2 fatal, 3 blocking problem pending, 4 interrupted, 5 quick check found nothing in what it read (content not read in full). `verify` does not read a file whose size, time and inode are the ones of its last read: it counts it as unchanged, exits 0 and says so; `--deep` reads every file.

## Tests

`make check` runs what a change must pass, and `docs/CONTRIBUTING.md` says what it needs. `docs/VALIDATION.md` has the results on real data.

## Status

Early development. The last release is `v0.4.0`. `main` has more, and `go install github.com/colligo-go/colligo/cmd/colligo@main` takes it: `recheck --upstream` asks the sources again what they declare, GEO and ENCODE open by their own numbers, `compat` says whether files share their coordinates, and a study may hold restricted data without showing a name. It goes out as `v0.7.0`, with slice 7. Slice 4 (`v0.4.0`) took custody further: `adopt` takes files that came from elsewhere under custody, `verify --scrub` reads a large study a night at a time, and `lock` and `attest` say whether the files of an analysis or of a copy are the ones they should be. Slice 3 (`v0.3.0`) was the heavy door: `get` downloads and verifies without a database, and `fetch`, `verify` and `status` keep the custody of a study in one. Slice 2 (`v0.2.0`) compared the files with what ENA declares and named references by their content; slice 1 (`v0.1.0`) was the light door, `check` and `validate`. While the major version is 0, any minor release may change the interface. See `CHANGELOG.md` and `docs/ROADMAP.md`.

License: MIT.
