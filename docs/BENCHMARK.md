# Benchmark of silent failures

Which damage does each tool notice, and what does a download that failed leave on the disk? The files of a small study are damaged on purpose in sixteen ways (`internal/mutants`), and the same files go to Colligo and to the tools that people already use. The tests write the tables themselves and compare them again every week, so what changes in Colligo, or in a tool when its version is raised, shows up as a difference.

Nothing here reaches the network. A server of the test answers in place of the ENA, the NCBI and the EBI, and every program is the one that people install, with no change: the proxy and the certificate authority of its environment lead it to that server.

---

## 1. The sixteen kinds of damage

<!-- classes -->
| Class | What is wrong | It goes wrong | Mode | What finds it | Exit |
| --- | --- | --- | --- | --- | --- |
| `truncate` | the file is cut at any byte | after it was published | M4 | `colligo check --source ena:SRR0000001 .` | 2 |
| `truncate-record` | the last read of both files is gone, and each file is well formed | before it was published | M6, M15 | `colligo check --source ena:SRR0000001 .` | 3 |
| `html-body` | an error page of the server, under the name of the file | after it was published | M3 | `colligo check .` | 2 |
| `flip-byte` | one byte of the file is another | after it was published | disk | `colligo check --source ena:SRR0000001 .` | 2 |
| `shift` | bytes are inserted in the middle, or missing from it | after it was published | disk | `colligo check --source ena:SRR0000001 .` | 2 |
| `short-mate` | every read of file 2 has one base | before it was published | M15 | `colligo check --source ena:SRR0000001 .` | 3 |
| `pair-desync` | one read is missing from file 2 alone | before it was published | M5 | `colligo check .` | 3 |
| `pair-swap` | file 2 is of another sample | in how it is used | M5 | `colligo check --samplesheet samplesheet.csv` | 3 |
| `pair-reorder` | two reads in the middle of file 2 trade places | before it was published | M5 | `colligo check .` | 3 |
| `chrom-rename` | the annotation says 1 where the genome says chr1 | in how it is used | M11 | `colligo compat genome.fa.gz annotation.gtf.gz` | 3 |
| `release-swap` | the annotation is of another release, under the same name | before it was published | M1 | `colligo fetch --config colligo.toml gencode:45` | 2 |
| `superseded` | the source publishes another file, with another checksum, at the same address | at the source, after the download | M2 | `colligo recheck --config colligo.toml --upstream` | 3 |
| `suppressed` | the source withdraws the run | at the source, after the download | M16 | `colligo check --source ena:SRR0000001 .` | 3 |
| `chemistry-swap` | the reads are of 10x v2, and the metadata says v3 | in how it is used | M17 | `colligo fetch --config colligo.toml PRJEB0001` | 3 |
| `matrix-colswap` | two columns of a count matrix trade names | before it was published | M18 | nothing: `colligo check counts.tsv` says the same of the intact file | 3 |
| `duplicate-run` | two accessions have the same content | before it was published | M19 | `colligo check --samplesheet samplesheet.csv` | 3 |
<!-- end of classes -->

"Mode" is the failure mode of `RELIABILITY.md`; "disk" is damage with no source to blame. The exit code is the one of Colligo (`RELIABILITY.md` §1).

When the file goes wrong decides what a checksum can tell. `md5sum -c` receives the list that came with the files. If the damage came after the list was made, the list is of the intact files and finds it. If the source published the wrong file, or two right files are used together by mistake, the list is of what is there, and every line of it says OK.

---

## 2. Who notices

<!-- detection -->
| Class | Colligo | `md5sum -c` | `gzip -t` | `samtools quickcheck` | `seqkit seq -v` | `fastq_info` | `fqtools validate` | FastQC | iSeq |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `truncate` | caught | caught | caught | missed | caught | caught | caught | caught | caught |
| `truncate-record` | caught | missed | missed | missed | missed | missed | missed | missed | missed |
| `html-body` | caught | caught | caught | caught | caught | caught | caught | caught | caught |
| `flip-byte` | caught | caught | caught | missed | 8 of 10 | caught | caught | caught | caught |
| `shift` | caught | caught | caught | missed | 6 of 10 | caught | caught | caught | caught |
| `short-mate` | caught | missed | missed | missed | missed | missed | missed | missed | missed |
| `pair-desync` | caught | missed | missed | missed | missed | caught | caught | missed | missed |
| `pair-swap` | caught | missed | missed | missed | missed | caught | missed | missed | – |
| `pair-reorder` | caught | missed | missed | missed | missed | caught | missed | missed | missed |
| `chrom-rename` | caught | missed | missed | – | – | – | – | – | – |
| `release-swap` | caught | missed | missed | – | – | – | – | – | – |
| `superseded` | caught | missed | missed | missed | missed | missed | missed | missed | missed |
| `suppressed` | caught | missed | missed | missed | missed | missed | missed | missed | missed |
| `chemistry-swap` | caught | missed | missed | missed | missed | missed | missed | missed | – |
| `matrix-colswap` | missed | missed | – | – | – | – | – | – | – |
| `duplicate-run` | caught | missed | missed | missed | missed | missed | missed | missed | missed |
| **caught, of 16** | **15** | **4** | **4** | **1** | **2**, and 2 in part | **7** | **5** | **4** | **4** |
<!-- end of detection -->

- **caught**: the tool ends with an error over the damaged files, and with none over the intact ones, which it reads first. For Colligo, the error has to be the one that names the damage.
- **missed**: the tool reads the files and ends without an error.
- **–**: the tool does not read files of this kind, or never sees what is wrong with them.
- A number is of ten files, each one damaged at another place.

How each tool is run. Each has the options that find the most:

| Tool | Command |
| --- | --- |
| `md5sum -c` | over the list that came with the files |
| `gzip -t` | over each `.gz` |
| `samtools quickcheck` | with `-u`, over each FASTQ; without it, it refuses every FASTQ, since it is made for BAM and CRAM |
| `seqkit seq -v` | over each FASTQ; `seqkit stats` prints the error of a damaged file and exits 0 |
| `fastq_info` | over each FASTQ, and then with `-r -s` over each pair: with `-s` alone, version 0.25.3 reads only the first file, and says OK |
| `fqtools validate` | over each pair |
| FastQC | over each pair |
| iSeq | `-d ena -g -r https`: it downloads the run from the source and compares the MD5 by itself |

What the table does not say:

- **The classes are ours.** They come from the failure modes that Colligo was made against, so it does well in them. Other tools find what it does not: `fastq_info` finds a read name that repeats in a file, which Colligo calls verified (`BACKLOG.md`), and FastQC says much about the quality of a library, which Colligo never judges.
- **Colligo has more to go on.** It asks the source, and it reads the samplesheet and the configuration of the study. A tool that is given one file cannot know that its mate is of another sample. That is a difference of what they look at, and not of how well they read.
- **Colligo refuses an intact file of one kind**, a FASTQ with a read whose sequence takes more than one line, which the format allows and few programs write. `fastq_info` and FastQC refuse it too, and `seqkit` and `fqtools` read it (`BACKLOG.md`).
- **`matrix-colswap` is a miss.** Colligo does not read count matrices, and says so of the intact one as well (`RELIABILITY.md` M18).
- **`seqkit seq` can end with exit 0 and no reads.** That is what its misses in `flip-byte` and `shift` are: it writes nothing, and says nothing.

---

## 3. How long it takes to notice

From the start of the first command to the one that fails, over two files of 250,000 reads of 100 bases each. One run, so a tenth of a second means nothing.

<!-- time to detection -->
| Class | Colligo | `md5sum -c` | `gzip -t` | `samtools quickcheck` | `seqkit seq -v` | `fastq_info` | `fqtools validate` | FastQC | iSeq |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `truncate` | 1.0 s | 0.1 s | 0.0 s | – | 0.1 s | 0.1 s | 0.1 s | 5.3 s | 1.4 s |
| `truncate-record` | 1.0 s | – | – | – | – | – | – | – | – |
| `html-body` | 0.9 s | 0.1 s | 0.0 s | 0.0 s | 0.0 s | 0.0 s | 0.0 s | 5.3 s | 1.4 s |
| `flip-byte` | 1.1 s | 0.1 s | 0.5 s | – | 0.2 s | 0.2 s | 0.1 s | 5.4 s | 1.7 s |
| `shift` | 1.0 s | 0.1 s | 0.0 s | – | 0.1 s | 0.2 s | 0.1 s | 5.4 s | 1.7 s |
| `short-mate` | 0.9 s | – | – | – | – | – | – | – | – |
| `pair-desync` | 0.9 s | – | – | – | – | 5.8 s | 1.8 s | – | – |
| `pair-swap` | 2.3 s | – | – | – | – | 9.9 s | – | – | – |
| `pair-reorder` | 1.3 s | – | – | – | – | 5.7 s | – | – | – |
| `chrom-rename` | 0.5 s | – | – | – | – | – | – | – | – |
| `release-swap` | 0.9 s | – | – | – | – | – | – | – | – |
| `superseded` | 0.3 s | – | – | – | – | – | – | – | – |
| `suppressed` | 1.6 s | – | – | – | – | – | – | – | – |
| `chemistry-swap` | 1.5 s | – | – | – | – | – | – | – | – |
| `matrix-colswap` | – | – | – | – | – | – | – | – | – |
| `duplicate-run` | 1.8 s | – | – | – | – | – | – | – | – |
<!-- end of time to detection -->

<!-- versions -->
Measured on 2026-12-26, with go1.26.12 on Intel(R) Core(TM) i5-8250U CPU @ 1.60GHz (8 processors), and `md5sum -c` 9.12, `gzip -t` 1.15, `samtools quickcheck` 1.24, `seqkit seq -v` 2.14.0, `fastq_info` 0.25.3, `fqtools validate` 2.1, FastQC 0.13.0, iSeq 2.0.0.
<!-- end of versions -->

A tool that stops at the first byte that is wrong is faster than one that reads the whole folder, as Colligo does: it says all that is wrong with it, and not only the first thing.

---

## 4. A download that fails

A file of 60 MiB is downloaded, and one thing goes wrong on the way, at five places of the file, one in each download. When the command ends with an error, it is typed again as it was, up to five times.

<!-- downloads -->
| What happens | `colligo get` | `wget -c` | `curl -C -` | `prefetch` |
| --- | --- | --- | --- | --- |
| The connection is reset in the middle | intact | intact | intact, typed 2 times | intact |
| The connection is reset, and the server ignores `Range` | 1 of 5 intact; 4 of 5 an error every time | intact | an error every time | still trying after a minute |
| The connection is reset, and the source swaps the file | an error every time | **damaged**, and exit 0 | **damaged**, and exit 0 | **damaged**, and exit 0 |
| The answer is short, and nothing says so | intact, typed 2 times | **damaged**, and exit 0 | **damaged**, and exit 0 | **damaged**, and exit 0 |
| The server is busy (429), twice | intact | intact, typed 3 times | intact, typed 3 times | intact |
| The disk is full in the middle (`ENOSPC`) | intact, typed 2 times | intact, typed 2 times | intact, typed 2 times | intact, typed 2 times |
<!-- end of downloads -->

- **intact**: the command ends with exit 0, and the file is the one that the source has now.
- **damaged, and exit 0**: the file is another one, and nothing said so. Nobody types the command again.
- **an error every time**: five tries, and nothing was called done. A person has to act.
- **still trying after a minute**: the command was stopped there. `prefetch` waits longer after each round, and had not given up after 15 minutes.

Why each one does what it does:

- **`wget`, `curl` and `prefetch` know the address alone**, and not what the source declares of the file, so a short answer and a file made of two halves look complete to them. Who uses them has to run `md5sum -c` afterwards, and then both are found (§2). `prefetch` with the number of a run has a size and an MD5 to compare with; the runs of SRA are not files that a test can make, so it is not in the table.
- **`colligo get` never cuts what it has by itself.** When the source swapped the file, or a server that ignores `Range` answers with the whole of it, it stops, and names the two files to remove to begin again. No source of Colligo ignores `Range`. A download that has not finished its first 8 MiB has nothing to keep, and begins again alone.
- **A full disk** is found by `colligo get` before the first byte, since it knows the size of what it is going to download. The others fill the disk, and go on once there is room.
- `curl` runs with `--fail`: without it, the page that says "Too Many Requests" is written into the file, and the exit is 0.

What was sent again, and how long it took from the first command to the end of the last, where the file arrived intact. It is the median of the five places. The network costs nothing here, so the time is what the tool does with the bytes, and what it waits:

<!-- bytes and time of the downloads -->
| What happens | `colligo get` | `wget -c` | `curl -C -` | `prefetch` |
| --- | --- | --- | --- | --- |
| The connection is reset in the middle | 6.4 MiB, 2.5 s | 3.2 MiB, 1.3 s | 3.0 MiB, 0.2 s | 3.3 MiB, 0.8 s |
| The connection is reset, and the server ignores `Range` | 6.0 MiB, 2.0 s | 30.2 MiB, 1.3 s | – | – |
| The connection is reset, and the source swaps the file | – | – | – | – |
| The answer is short, and nothing says so | 0.1 MiB, 2.3 s | – | – | – |
| The server is busy (429), twice | 0.0 MiB, 4.4 s | 0.0 MiB, 0.3 s | 0.0 MiB, 0.2 s | 0.0 MiB, 0.8 s |
| The disk is full in the middle (`ENOSPC`) | 0.0 MiB, 1.0 s | 3.6 MiB, 0.3 s | 3.5 MiB, 0.2 s | 45.0 MiB, 1.3 s |
<!-- end of bytes and time of the downloads -->

`colligo get` waits 1 s before it asks again, and hashes and parses the file while it arrives, which the others do not do. It goes on from the last group of 8 MiB that it verified, so a cut costs it 4 MiB on average, besides the bytes that were on the way.

---

## 5. Run it

The versions are the ones of `internal/mutants/environment.yml`, from conda-forge and bioconda. The program of the package `fqtools` 2.0 says that it is 2.1. The test needs Linux, for the small disk that fills up (a `tmpfs` in a user namespace).

```
micromamba create -f internal/mutants/environment.yml
micromamba run -n benchmark env COLLIGO_BENCHMARK=1 go test -v -count=1 -timeout 80m -run '^TestBenchmark' ./cmd/colligo
```

It fails when a table of §2 or §4 is no longer what it measures. The times and the bytes are only shown. With `-update` it writes them all.
