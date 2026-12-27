# Validated on real data

Colligo (branch of slice 2.10) was run with `check --source ena:<run>` on 28 small Illumina runs from the public ENA, downloaded on 2026-11-01. Reads, bases and MD5 of every file were counted again with a Python script using only the standard library `gzip` and `hashlib`; MD5 was compared with the one the ENA publishes. Nothing disagreed.

| Run | ENA label | Files | Exit | Colligo reads/bases = independent | MD5 = ENA | Note |
|---|---|---|---|---|---|---|
| DRR015103 | PAIRED | 2 | 0 | yes | yes | verified |
| DRR021374 | PAIRED | 2 | 0 | yes | yes | verified |
| DRR027355 | SINGLE | 1 | 0 | yes | yes | verified |
| DRR037523 | PAIRED | 1 | 0 | yes | yes | verified |
| DRR037776 | SINGLE | 1 | 0 | yes | yes | verified |
| DRR037777 | SINGLE | 1 | 0 | yes | yes | verified |
| DRR049115 | PAIRED | 2 | 0 | yes | yes | verified |
| DRR052118 | PAIRED | 2 | 0 | yes | yes | verified |
| ERR12459081 | PAIRED | 2 | 0 | yes | yes | verified |
| ERR12476880 | PAIRED | 2 | 0 | yes | yes | verified |
| ERR12477684 | PAIRED | 2 | 0 | yes | yes | verified |
| ERR5060520 | SINGLE | 2 | 0 | yes | yes | layout_mismatch |
| ERR5514981 | SINGLE | 3 | 0 | yes | yes | layout_mismatch |
| SRR10603344 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR10663037 | PAIRED | 3 | 0 | yes | yes | verified |
| SRR11039629 | SINGLE | 1 | 0 | yes | yes | verified |
| SRR11621881 | SINGLE | 1 | 0 | yes | yes | verified |
| SRR11772037 | SINGLE | 1 | 0 | yes | yes | verified |
| SRR11822016 | PAIRED | 3 | 0 | yes | yes | verified |
| SRR12334939 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR12348193 | PAIRED | 3 | 0 | yes | yes | verified |
| SRR12404235 | PAIRED | 1 | 0 | yes | yes | verified |
| SRR19804457 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR21389762 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR27469745 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR27469746 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR31016516 | PAIRED | 2 | 0 | yes | yes | verified |
| SRR8478468 | PAIRED | 2 | 0 | yes | yes | verified |

`ERR5060520` and `ERR5514981` are labelled SINGLE by the ENA but hold a pair; both get the advisory `layout_mismatch` and exit 0. Every `read_count` was explained by one of the three readings, so no new fixture was needed.

## Mate IDs

Measured on 2026-12-03, before `pair_order` was written, to decide its severity. The paired runs of the table above were downloaded again from the ENA (`fastq_ftp`), and so were the submitted files (`submitted_ftp`) when the run has a paired FASTQ submission: ERR12459081 of the table, and eight more recent runs found for the purpose. Each file was checked against the published MD5. A separate program read both mates of each pair record by record, applied the normalisation of `read_ends` (the function `stripMateSuffix` of `format/fastq.go`) to every ID and compared them in order. Two runs of the table are missing: the ENA lists an R2 for ERR12476880 that its FTP server does not have (550), and the R2 of SRR8478468 stopped at 4,096 bytes on every attempt.

Header forms seen:

- **a** `@<run>.<spot> <spot>/<mate>`: SRA and DRA runs served by the ENA.
- **b** `@<run>.<spot> <Illumina name>/<mate>`: the archive name followed by the original one.
- **c** Casava 1.8, `@<instrument>:<run>:<flowcell>:<lane>:<tile>:<x>:<y> <mate>:<N|Y>:0:<index>`: submitted files.
- **d** old Illumina, `@…:<x>:<y>/<mate>` with no comment: ERR15895420 submitted.

| Run | Files | Reads per mate | Header form | Mismatches |
|---|---|---|---|---|
| DRR015103 | ENA FASTQ | 3,845 | a | 0 |
| DRR021374 | ENA FASTQ | 13,767 | b | 0 |
| DRR049115 | ENA FASTQ | 4,862 | a | 0 |
| DRR052118 | ENA FASTQ | 446 | b | 0 |
| ERR12459081 | ENA FASTQ | 68 | b | 0 |
| ERR12459081 | submitted | 68 | c | 0 |
| ERR12477684 | ENA FASTQ | 1,762 | b | 0 |
| ERR13890016 | ENA FASTQ | 26,055 | b | 0 |
| ERR13890016 | submitted | 26,055 | c | 0 |
| ERR15680494 | ENA FASTQ | 1,959 | b | 0 |
| ERR15680494 | submitted | 1,959 | c | 0 |
| ERR15895420 | ENA FASTQ | 8,384 | b | 0 |
| ERR15895420 | submitted | 8,384 | d | 0 |
| ERR16088584 | ENA FASTQ | 2,055 | b | 0 |
| ERR16088584 | submitted | 2,055 | c | 0 |
| ERR16931310 | ENA FASTQ | 717 | b | 0 |
| ERR16931310 | submitted | 717 | c | 0 |
| ERR16987214 | ENA FASTQ | 373 | b | 0 |
| ERR16987214 | submitted | 373 | c | 0 |
| ERR17072618 | ENA FASTQ | 543 | b | 0 |
| ERR17072618 | submitted | 543 | c | 0 |
| ERR17365802 | ENA FASTQ | 281 | b | 0 |
| ERR17365802 | submitted | 322 | c | 0 |
| ERR5060520 | ENA FASTQ | 4,007 | b | 0 |
| ERR5514981 | ENA FASTQ | 2,458 | b | 0 |
| SRR10603344 | ENA FASTQ | 5,711 | a | 0 |
| SRR10663037 | ENA FASTQ | 12,858 | a | 0 |
| SRR11822016 | ENA FASTQ | 699 | a | 0 |
| SRR12334939 | ENA FASTQ | 6,035 | a | 0 |
| SRR12348193 | ENA FASTQ | 40 | a | 0 |
| SRR19804457 | ENA FASTQ | 93,560 | a | 0 |
| SRR21389762 | ENA FASTQ | 24,768 | b | 0 |
| SRR27469745 | ENA FASTQ | 588 | b | 0 |
| SRR27469746 | ENA FASTQ | 1,143 | b | 0 |
| SRR31016516 | ENA FASTQ | 127,481 | b | 0 |

35 pairs from 26 runs, 384,941 reads per mate, **zero mismatches** after normalisation. No new header form appeared: the `fastq-dump --readids` form (`SRR1.1.1`) was not seen and stays covered by its fixture. So `pair_order` is `blocking`. The submitted R1 of ERR17365802 has 322 reads where the ENA's FASTQ has 281: the ENA left out the reads the instrument flagged `Y` (filtered), in both mates, and each set of mates still agrees.

**The GSA** (measured on 2026-12-25). Of 15 paired studies of the GSA, spread over its study numbers and released from 2016 to 2026, 12 name the reads of a run `CRR…_f1` and `CRR…_r2`, 2 name them `_r1` and `_r2`, and one, of 2016, gives each file a number of its own. No rule paired any of these names, so `check` compared no mate of the GSA and did not say so. For one run of each of 10 studies, the first 256 KiB of the two files were read from `download.cncb.ac.cn` and cut at the same number of reads, 25,941 per mate in all: `pair_count`, `pair_ids`, `pair_order` and `pair_same_reads` pass on the 10. The GSA keeps the header of the instrument, mostly form c, and `/1` and `/2` of BGI in two studies. In one the header says nothing of the mate (`@WH21070076861` in both files).

Then `colligo check` itself was run on each pair of the ENA. `pair_order` passed on 32 of them, and on a 33rd when it was paired by a samplesheet: ERR13890016 submitted is named `….R1_001.fq.gz`, and a dot before `R1` is not a mate suffix, so the names do not pair. The two remaining pairs, the submitted files of ERR16088584 and ERR17365802, never reached the pair checks: they carry BGZF block headers and no BGZF end-of-file block, so they are `structure_invalid` although their MD5 equals the published one and `gzip -t` accepts them. Both findings belong to earlier rules (pair names, M4) and were left as they are; see `ROADMAP.md`.

Fixed afterwards: a dot before `R1`/`R2` is now a mate suffix. Beside ERR13890016, the submitted files of ERR17365802 use it (`….R1.fastq.gz`), which the count above missed because those files stopped at the BGZF check first: 2 of the 9 paired submissions. And a BGZF without its end-of-file block is now the `advisory` `bgzf_eof_missing`: each of the four submitted BGZF files has whole blocks up to the last byte and every block closed at the end of a read. Run again, the submitted pairs of ERR16088584, ERR17365802 and ERR13890016 are `verified`, the first two with that advisory, and all three pair by name and pass `pair_count`, `pair_ids` and `pair_order`.

## Real uses

| Use | Result |
|---|---|
| ENA link copied from the browser (`--source https://www.ebi.ac.uk/ena/browser/view/DRR021374`) | verified, `accession_from: link`, exit 0 |
| `--source ena` with no accession, on `ERR12477684` files | verified, `accession_from: deduced`, exit 0 |
| `--files-from` (a file and standard input) | verified, exit 0 |
| R1 of `DRR021374` renamed | linked by MD5 (`linked_by: md5`), verified, exit 0 |
| `DRR021374` decompressed, R2 cut to 1 base per read, with `--source` | `count_mismatch`, blocking, exit 3 |
| the same copy without `--source` | passes the pair checks; the advisory `mate_collapsed` flags R2, exit 0 |
| a folder with one `.sra` (a stub with the `NCBI.sra` signature, not a real archive) | `input_sra`, blocking, exit 3 |
| Ctrl-C during `check --source --cross-check --certificate` on a 700 MB file | exit 4, no output file written |
| `--samplesheet` with 3 correct pairs / with two R2 swapped | exit 0 / `pair_count` and `sheet_mates_swapped`, exit 3 |
| `--debug check --json --source ena:DRR021374` against the real ENA | one request logged (endpoint without query, status 200, 820 ms, `text/plain`, 342 bytes, BLAKE3 of the body, 1 run parsed); stdout is the JSON document alone |
| `--md5sum` with the list that the GSA publishes of `CRA002849` (81 files) and the two files of its run `CRR147692`, on 2026-12-25 | both MD5 are the ones of the list, the mates are compared, the 79 other files are mentioned, exit 0; 84,199 reads per mate, 20,291,959 and 21,133,949 bases, the numbers of `zcat` and `awk` |
| the same list alone | 2 files verified and 79 not found, exit 2 |
| `--md5sum` with the list of `CRA002013` and its `CRR075604.fasta.gz`, a plain-text FASTA that the GSA publishes under this name, on 2026-12-25 | at first `magic_mismatch`, exit 2, with the advice to download it again; now its MD5 is the one of the list, its content is checked, and the name is the advisory `extension_mismatch`, exit 0 |

## `colligo get`

On 2026-12-06, `colligo get PRJDB2953` against the real ENA: a study of 11 paired Illumina runs, 22 files, 26,045,733 bytes. All 22 files `done`, the 11 runs match the ENA (bases equal to `base_count`, reads explained by `read_count`), `samplesheet.csv` with 11 lines and `colligo.lock` with 22 entries, exit 0, in 2 min 46 s at the speed of the connection (about 150 KB/s; the AIMD climbed to 4 connections and halved once on a drop of throughput, each decision in the `--debug` log). The criterion of the session holds on real data: `colligo check --samplesheet samplesheet.csv --source ena:PRJDB2953` on what `get` wrote is `VERIFIED`, exit 0.

Independent count: `zcat | awk` over each file, sharing no code with Colligo. On all 22 files its reads and bases equal the `reads=` and `bases=` of the lock, 0 differences. Its total, 417,686 reads and 52,355,966 bases, is twice the sum of `read_count` (208,843, which ENA counts per spot) and exactly the sum of `base_count`.

| Use | Result |
|---|---|
| second `get` of the same study | 2.4 s: one metadata request, no file request, every file read again (rule 4 of the session), exit 0 |
| Ctrl-C 25 s into a `get` in a new directory | exit 4, 1 file done and 4 `.part` with their state files |
| `get` again in that directory | the 21 missing files completed, exit 0. Every file of this study is smaller than one 8 MiB group, so no `.part` held a verified group and each resumed from byte 0, as SPEC §5 says |

A file larger than a group, `colligo get DRR035769` (one single-end Illumina run, 34,363,073 bytes), from the same machine on 2026-12-06: exit 0 in 20 min 33 s, after one connection cut at 3 min 23 s that resumed from the verified groups (8 events in the state file, 1 failed attempt). MD5 equal to the `fastq_md5` of the ENA; `zcat | awk` counts 1,093,545 reads and 44,835,345 bases, equal to `read_count`, `base_count` and the lock. A plain `curl` of the same URL just before died with exit 56 (connection reset) after 29,775,748 bytes in about 8 minutes, and an earlier `curl` of another file did the same after 12 MB.

What `ftp.sra.ebi.ac.uk` does over HTTPS, measured in the review of session 3.4 and confirmed here on `DRR021370_1.fastq.gz` with three requests spaced 2 s apart: the `ETag` is the one Apache builds from size and modification time, `"84802-507f9af3fd300"`, whose first part is the size (0x84802 = 542,722 bytes); it was the same across 5 `HEAD`s. A `Range` with a matching `If-Range` is answered `206`; with any other value, `200` and the whole file, which the transport treats as `superseded` (SPEC §11), so a file replaced at the source is never resumed onto old bytes. In the review, a connection was refused after 5 `HEAD`s in about 5 s: the server limits the rate of connections, which is one more reason the per-domain ceiling of SPEC §12 starts at 1 connection and grows only with measured throughput.

## `colligo fetch`

On 2026-12-06, from the same machine and connection as `get` (41.7 KB/s measured with `curl` on an 8 MiB range of the GENCODE genome just before), `colligo fetch --config colligo.toml --debug --json ena:PRJDB2953 gencode:44` into a new study, with `[reference] assets = ["gtf", "transcripts"]`. The primary assembly FASTA of release 44 has 844,691,642 bytes, about 5 h 40 min at that speed, so the transcripts FASTA (82,601,810 bytes) stands for the FASTA in the run, as the session allowed; the end-to-end download of a genome FASTA from GENCODE is not measured here.

- **ENA.** The filereport answered on the fourth attempt, after three 30 s timeouts, each logged with its delay. The 22 files (26,045,733 bytes) were `done` 4 min later, every run matching the ENA. Independent check, sharing no code with Colligo: `md5sum -c` against the `fastq_md5` of a fresh filereport passes for the 22 files, and `zcat | awk` counts 208,843 reads in the R1 files (the sum of `read_count`) and 52,355,966 bases in all files (the sum of `base_count`).
- **GENCODE.** The annotation GTF (49,721,965 bytes) and the transcripts FASTA arrived in 27 min, the AIMD moving between 2 and 4 connections at 72–99 KB/s (230 decisions in the log). The connection carrying the transcripts was cut at byte 65,391,693; the next attempt asked for `bytes=58720256-`, the end of the 7 groups already verified in `file_groups`, and the file finished with that one resume. `md5sum -c` against the official `MD5SUMS` passes for both (`ee330cfe…` and `a3036953…`). `zcat | awk` counts 3,424,189 GTF records (62,700 genes, 25 sequences) and 252,835 transcripts.
- **Finding, fixed in the same session.** The first run ended with exit 2: `gencode.v44.annotation.gtf.gz is not a file this release declares`. The assembly of an annotation was taken from the genome among the declared files, and with `assets` without `fasta` there is none. `gencode.AssemblyOf` now reads the assembly from the `MD5SUMS` the adapter kept in `Raw`, which lists the genome whether it was asked for or not (`TestTheAssemblyComesFromMD5SUMSWhenTheGenomeIsNotAsked`, `TestAReferenceAskedWithoutItsGenomeTakesTheAssemblyFromMD5SUMS`); every synthetic case had asked for the genome. The files had been downloaded and verified before the error, so nothing was lost.
- **Second run**, with the fix: exit 0 in 6 s, one metadata request per source and no file request; every file was read again from its journal (`done` is never taken on trust) and both GENCODE files were recorded `confirmed`, their MD5 being the official one of release 44 in the identity table.

The study database after the two runs: 2 rows of `tool_runs` with the same `config_hash` (exit 2, then 0), 24 files `done` with their BLAKE3 root, 38 groups `verified`, 147 rows of `file_events`, 4 responses in `raw_responses` (11,838 bytes kept as 4,395 with zstd), 24 `digests` facts plus the format facts of each extractor (`fastq-5`, `gtf-2`, `fasta-3`, `gzip-1`) recorded once each, 2 `reference_assets` (`gtf` and `transcripts`, GRCh38, `confirmed`) and no discrepancy.

## `colligo verify` and `colligo status`

On 2026-12-06, `colligo fetch --config colligo.toml ena:PRJDB2953` into a new study (22 files, 26,045,733 bytes, exit 0 in about 2 minutes), then, on the same machine with the files in the page cache:

| Command                     | Outcome                                                                                       | Time    |
| --------------------------- | --------------------------------------------------------------------------------------------- | ------- |
| `status`                    | complete, `22 → 22 → 22`, 22 `verified` (the read of the download is the funnel), exit 0      | 0.06 s  |
| `verify`                    | 0 bytes read, 22 `unchanged`, and the line that says a `stat` is not a verification, exit 0   | 0.06 s  |
| `verify --deep`             | 26,045,733 bytes read, 22 `verified`, facts reused by the root (no extractor ran), exit 0     | 0.34 s  |
| `verify --deep`, again      | the same                                                                                      | 0.37 s  |

On a copy of the study (`cp -a`; the original was never touched):

- The first gated `verify` read all 22 files (0.44 s) and verified them: a copy has new inodes, so no `stat` equals its baseline. Copying or restoring a study costs one full read, and then the gate holds again.
- One byte at offset 1,109,091 of `DRR021373_2.fastq.gz` (2,218,183 bytes) was inverted in place, and `touch -r` put back its modification time: size, mtime to the nanosecond and inode unchanged.
- The gated `verify` read nothing and said `NOTHING FOUND … 22 not read (stat unchanged)`, exit 0 (0.05 s), and `status` still showed 22 `verified`: the gate cannot see it, and the output says it did not look.
- `verify --deep` (0.60 s): `21 verified, 1 stale`, `group 0 of 1 no longer matches the chaining value verified when the file was downloaded`, exit 2. The files of PRJDB2953 are all below 8 MiB, so each has one group; the tests cover a byte in group 1 of 3 (`TESTING.md` §6.8).
- `status`: `incomplete: 22 files … → 21 downloaded → 21 verified`, the file `invalid` with its reason, `1 fatal` open `groups_diverged` naming it, exit 2 (0.04 s).
- `fetch` over it: the first attempt never reached the ENA (the filereport timed out four times, exit 2, nothing written); the second ended `21 of 22 files done` and the file `stale: … the file stays where it is and nothing was written or deleted; to download it again, remove it and run fetch`, exit 2. Its MD5 was unchanged, no `.part` appeared and its status stayed `stale`.
- With the file removed, `fetch` downloaded it again under a new journal (`file_events`: `done → stale`, then `NULL → pending` with "a new journal: the file was stale and its bytes are gone", then up to `done`), exit 0 in 25 s, and `status` was complete and verified again, with the `fatal` discrepancy closed by the read that passed.

## Long reads

On 2026-12-07, before any download, the path of a FASTQ line was searched for a buffer with a fixed limit and none was found: the extractor keeps at most 64 KiB of a line, for the read ID, and counts the length of every line whole (`facts/longread_test.go`, reads up to 3.1 Mb). Then four public runs of the ENA, chosen by `fastq_bytes` for a link of 30–150 KB/s per connection, two Oxford Nanopore and two PacBio, were downloaded with `colligo get` into one directory each and with `colligo fetch` into one study. Independent count: `zcat | awk` over each file and `md5sum` against the `fastq_md5` of a fresh filereport, sharing no code with Colligo.

| Run | Platform, model | Bytes | Reads | Bases | Longest read | `get` | `fetch` |
|---|---|---|---|---|---|---|---|
| DRR287333 | Nanopore, MinION | 2,039,159 | 486 | 2,067,369 | 42,874 | exit 0, 39 s | exit 0, 26 s |
| DRR1081657 | Nanopore, MinION | 2,119,728 | 4,748 | 3,152,385 | 315,250 | exit 0, 34 s | exit 0, 88 s |
| SRR20314339 | PacBio, Sequel (subreads) | 816,063 | 2 | 2,833,760 | 2,786,781 | exit 0, 6 s | exit 0, 18 s |
| SRR23435627 | PacBio, RS II (subreads) | 645,860 | 3 | 2,251,884 | 1,929,825 | exit 0, 11 s | exit 0, 175 s |

On all four, the reads and bases of Colligo, of `zcat | awk` and of `read_count`/`base_count` are the same numbers, and the MD5 equals `fastq_md5`; each run matches the ENA (`count_mismatch` and `read_count_unexplained` pass, `layout_mismatch` passes for a SINGLE run with no pair). A single-end long-read run is one read per spot, so `read_count` counts reads directly. The longest read, 2,786,781 bases in a sequence line of 2.8 MB and a quality line of the same length, went through the download, the extractor and the `.colligo.json` without a difference. `verify --deep` over the study read 5,620,810 bytes (the four files) and verified all four, exit 0; `status` showed each run `complete`, `1 → 1 → 1`, 4 `verified`, 0 discrepancies. The times are those of the connection: none of these files is larger than one 8 MiB group, and no attempt failed.

A run without `fastq_ftp`: `ERR1713485` (Nanopore, MinION) lists only its submitted files in the native format (`OXFORDNANOPORE_NATIVE`, 1,891,344,841 bytes) and `read_count` 0. Alone, `colligo get` says `the source lists no FASTQ file to download`, writes no samplesheet, skips the three count checks with `ENA lists no file for the run`, and exits 3. `colligo fetch` exited 3 too, but said `0 of 0 files done` and `run colligo fetch again to resume what can move`, which no run changes; fixed in the same session, it now says what `get` says and that running it again will not change that, still exit 3.

Its study, `PRJEB8672`, is the case that matters: 8 Nanopore runs, 3 with two FASTQ files each (29,352,156 bytes) and 5, ERR1713485 among them, without `fastq_ftp`. Before session 3.7 such a study came out complete with exit 0 and `status` said `COMPLETE AND VERIFIED` without naming the 5 runs (reproduced with `enafake`). With the fixes of the session, on 2026-12-07:

- `colligo get PRJEB8672`: `6 of 6 files done`, a line `✗ ERR17134xx  the source lists no FASTQ file to download` for each of the 5, no samplesheet or lock, `running colligo get again will not change that`, exit 3, in 12 min 46 s. With `--permissive`: exit 0, a samplesheet of the 3 runs with files and a lock of their 6 files, the 5 in `excluded[]` with that reason. The report of the comparison, which `get` shares with `check --source`, still shows the 5 runs as `0/0 … ✓ matches` under an `ADVISORY … match ENA` verdict; the exit code and the outputs fail closed, the table does not say why.
- `colligo fetch ena:PRJEB8672` into a new study: the same 6 files and 5 lines, exit 3, in 16 min 28 s; 5 open `blocking` rows `run_without_files`, one per run. `verify --deep` read 29,352,156 bytes and verified the 6 files. `status`: `incomplete: 6 files (6 declared by the source) → 6 downloaded → 6 verified; 5 samples without any file the source lists to download`, a line `0 → 0 → 0` for each of the 5, the 5 rows listed, `INCOMPLETE  a sample has no file the source lists to download`, exit 0. A second `fetch`: exit 3, still 5 open rows.
- Independent count: `zcat | awk` and `md5sum` on the 6 files give the reads (1,112, 569, 778 per mate) and bases (11,538,202, 6,542,266, 11,655,734 per run) of `read_count` and `base_count`, and the MD5 of `fastq_md5`. ENA labels these runs SINGLE while each holds a pair, so each is `layout_mismatch`, advisory, as `ERR5060520` was.

Downloading submitted files is not in this slice.

## GENCODE genome FASTA

The download of a genome FASTA from GENCODE end to end, which session 3.6 left unmeasured: `colligo fetch --config colligo.toml --debug --json gencode:44` into a new study with `[reference] assets = ["fasta"]`, run by a loop that starts it again 30 s after any exit other than 0 or 1, from 00:09 to 14:03 on 2026-12-07, on one connection per file.

- **The file.** `GRCh38.primary_assembly.genome.fa.gz`, 844,691,642 bytes, 101 groups of 8 MiB. It ended `done` with the asset `fasta`, GRCh38, release GENCODE 44, `confirmed`: its MD5 `9c3fc2ca260a767530dddb0f26721a6b` is the one of release 44 in the identity table and in the official `MD5SUMS`, which `md5sum` agrees with. `zcat | awk` counts 194 sequences and 3,099,750,718 bases.
- **Time.** 13 h 54 min of wall clock, of which the machine slept 8 h (a suspend at 02:07:44 that `gsd-power` requested for idleness, until about 10:07): about 5 h 54 min awake, an average of about 40 KB/s. The link gave 70–100 KB/s at night and 8–22 KB/s in the late morning.
- **Cuts and resumes.** 14 attempts ended early: `the body ended at byte 21375689`, `unexpected EOF` (10 times), `no data for 30s` (the connection the suspend killed, ended by the stall detector on wake), and twice a request that gave up after 4 tries (`TLS handshake timeout`, `connection refused`). Each attempt asked for the end of the contiguous verified groups and nothing before it: `bytes=16777216-` (2 groups), `41943040-` (5), `687865856-` (82, after the suspend), `754974720-` (90) and `796917760-` (95). No byte past a verified group was trusted, and none before one was asked again.
- **Abandoned, then revived.** From 12:50 the server cut every connection within 20 s to 3 min, and at 15 KB/s a group needs about 9 min: three attempts in a row verified no new group, so the first `fetch` ended `abandoned` with exit 3 at 12:54, and the second did the same at 12:59. Each new `fetch` revived the file with a fresh budget, as SPEC §5 says, and the third one's last connection, opened at 13:04:25, held for 58 min and brought the last 6 groups. On a link whose connections die faster than a group arrives, the resume cannot advance; several connections per file, each on its own slice of groups, is what would finish groups sooner, and it moved to Slice 4.
- **After.** `verify --deep` read the 844,691,642 bytes and verified the file, exit 0, in 5.1 s from the page cache; `status`: `complete: 1 file (1 declared by the source) → 1 downloaded → 1 verified`, `✓ COMPLETE AND VERIFIED`, exit 0.

## Several connections for one file

On 2026-12-24, from the same machine and over a faster link than the one of December 6 and 7, with the server closing connections early again.

- **The same genome, four connections.** `colligo fetch` of `gencode:44` as above, with `[download] connections = 4`, into a new study. The first run was killed with SIGKILL once 40 of the 101 groups were `verified`, after 4 min 31 s. The second asked for `bytes=335544320-`, the end of group 40, and nothing before it, and ended `done`, exit 0, after 9 min 9 s. In both together 22 connections were lost with a body on its way (18 cut, 4 silent for 30 s) and went on from their byte, 30 requests got no answer (23 of them refused), and no attempt failed. The MD5 is the official `9c3fc2ca260a767530dddb0f26721a6b`, and `status` says `COMPLETE AND VERIFIED`. The final read that several connections need took 52 s of it, on a machine busy with other work.
- **The same genome, one connection, right after.** Stopped with Ctrl-C at 15 min, with 75 of the 101 groups `verified` and 7 failed attempts, each of which lost the group on its way. Four connections were about 1.5 times faster that morning. What they change more is a link where no connection lasts for a whole group, as on December 7 from 12:50: there one connection does not advance. No such link was found on this day, so that case rests on `TestAFileArrivesThoughNoConnectionLastsAWholeGroup`.
- **A file of the ENA.** `colligo get --connections 4 DRR035769` (34,363,073 bytes, 5 groups), killed after 22 s with 2 groups `verified`. The second `get` asked from `bytes=16777216-` and ended with exit 0 in 56 s. The MD5 equals the `fastq_md5` of a fresh filereport, and `zcat | awk` counts 1,093,545 reads and 44,835,345 bases, equal to `read_count` and `base_count`. `ftp.sra.ebi.ac.uk` refused new connections for a few seconds in both runs, as in the review of session 3.4.

## `colligo adopt`, the scrub and the attestation

On 2026-12-24, on archives of the SRA and FASTQ files of the ENA downloaded with `curl` and laid out as `prefetch` leaves them (`SRR390728/SRR390728.sra`); `prefetch` itself was not run. No command below used the network. Colligo is the branch of session 4.5.

| File | Bytes | Groups | MD5 = published |
| --- | --- | --- | --- |
| `SRR390728.sra` | 195,174,182 | 24 | yes, NCBI |
| `DRR021374.sra` | 1,814,552 | 1 | yes, NCBI |
| `DRR021374_1.fastq.gz` | 730,247 | 1 | yes, ENA |
| `DRR021374_2.fastq.gz` | 935,734 | 1 | yes, ENA |

- **Independent counts.** `zcat | awk` counts 13,767 reads in each FASTQ and 3,454,158 bases in both, equal to `read_count` and `base_count`. The four BLAKE3 roots equal the ones of the Python package `blake3`.
- **Adopt.** `adopt --manifest` took the four files with the MD5 of each, exit 0, and said that nothing about the content of an `.sra` was checked. The same command again read 0 bytes.
- **A damage that a `stat` does not show.** One bit of `SRR390728.sra` was inverted at byte 100,000,000, with size and modification time kept.

| Run | Outcome |
| --- | --- |
| `verify` before any scrub | 0 bytes read, 4 not read, exit 0: the gate cannot see it, and the output says it did not look |
| `verify --scrub`, first night | 198,654,715 bytes read, `group 11 of 24 no longer matches`, exit 2 |
| `verify --scrub`, second and third nights | the damaged file is named again and not read, the other three are verified, exit 2 |
| `verify`, without `--scrub` | the damaged file is named, exit 2 |
| `lock --config` | not written, exit 2 |
| `adopt` of the damaged file | refused, `group 11 of 24`, exit 2 |
| `adopt` with the byte put back | 195,174,182 bytes read, under custody again, exit 0 |
| `verify --scrub` after it | 4 verified, exit 0 |

Before session 4.5 the second night ended with exit 0 and "every file under custody was read and matches". This run is what found it.

- **Attestation.** `manifest export` wrote the manifest and one outboard. On a copy of the four files with no database, `attest` answered `CONFORMS`, exit 0. With one bit inverted at byte 150,000,000 it answered `group 17 of 24 differs`, exit 3.
- **`check` on the same archives.** `input_sra`, blocking, exit 3, for both: they are not FASTQ, and nothing about their reads was checked.
- **One release for another.** `gencode.v43.primary_assembly.annotation.gtf.gz` and the one of release 44, both with the MD5 of the official `MD5SUMS`, were pinned in turn under one name, beside the two FASTQ files. `check --lock` refused the exchange with `lock_mismatch`, exit 2, and the two locks differ in that line alone. Only the line of release 44 says `release=`: release 43 is not in the table of official checksums, and a lock does not repeat what a header merely declares.
- **Ten thousand unchanged files.** `TestPerformanceSecondRunOfTenThousandFiles` took 0.6 s, for a target of 5 s, on a machine busy with other work.

## GENCODE

`gencode.v50.primary_assembly.annotation.gtf.gz` and `GRCh38.primary_assembly.genome.fa.gz` of human release 50 were downloaded on 2026-11-01. Both MD5 values equal the ones in the official `MD5SUMS`, and `colligo identify` reports both as `identified` by checksum. The seqcol digest of the FASTA, `tmnbiAyj2fke68d_TYjq2g487US8C15r` (194 sequences), is served by the reference server `seqcolapi.databio.org`, whose names, lengths and sequences attributes equal the ones Colligo computed. It is the first entry of `identity.Known`.

### Every release

On 2026-12-26 the adapter read the `MD5SUMS` of the 85 releases, 5 to 50 and M1 to M39, and the header of the annotation of each one was read from the first bytes of its GTF. Nothing else was downloaded.

| Releases | Genome in the list | Outcome |
| --- | --- | --- |
| 22 to 50, M5 to M39 | the primary assembly | `gtf` and `fasta` |
| 17 to 21, M1 to M4 | only the one with patches | `gtf`; `fasta` is refused |
| 5 to 16 | none | refused before any download, since nothing says of which assembly the files are |

- **The headers.** All 85 name the release that was asked for, and 84 the assembly that the list gives. M1 to M9 leave out the `M`, and M8 has `(38)` for the assembly.
- **What it found.** Until this survey `identify` took M1 to M9 for human releases, and a release without a genome of the primary assembly was downloaded and then failed.

## Ensembl

On 2026-12-26 the three lists of each of the 359 species of release 116 were read, those of the annotation, the genome and the transcripts, 1,077 in all, and nothing else was downloaded.

| What | Outcome |
| --- | --- |
| Lines | every one is a sum, a count of blocks and a name |
| Files of each species | one annotation, one genome from its `toplevel`, and one file of transcripts, all with the same assembly in the name |
| `primary_assembly` | only the human, the mouse and the zebrafish have one |
| Number in the name of the annotation | 116 for 356 species, and 63 for the fly, the worm and the yeast |

- **The headers.** The first 2 KiB of 92 annotations were read: 60 species of release 116, and the human, the mouse, the fly and the yeast in eight releases from 75 to 115. In each one `#!genome-version` is the assembly in the name of the file.
- **The older releases.** The lists of the human were read in 26 releases, from 43 to 117. An annotation is in a list since release 72, a genome since 67, and 117 does not exist. The list of the human genome has up to 73 KB until release 82, one line per chromosome and patch, and 5 KB since 83.
- **What it found.** The limit of 64 KiB that GENCODE has would refuse the human genome of release 80, so the one of Ensembl is 1 MiB.

## Dfam

On 2026-12-26 the folders of the families of twelve releases, 2.0 to 4.0, were read, and the MD5 beside each file of the curated families since 3.6. The two libraries of release 4.0 were downloaded with `curl`, 25,366,310 bytes.

| File of release 4.0 | Size | Sequences | `colligo check` |
| --- | --- | --- | --- |
| `Dfam-RepeatMasker.lib.gz` | 15,809,808 | 26,292 | the MD5 that Dfam publishes, a FASTA, no name twice, exit 0 |
| `RepeatPeps.lib.gz` | 9,556,502 | 18,011 | the MD5 that Dfam publishes, a FASTA, no name twice, exit 0 |

- **The parts.** Since 3.9 the curated families are in `Dfam-curated_only-1`, and there is no `-2`. The complete ones have more than one part.
- **What it found.** The library and the peptides of 3.9 and of 4.0 have the same MD5: the new release changed the families, and not these two files. Some files are uploaded again long after their release, such as the library of 3.8, ten months later, so a study may hold a file that the source has swapped since; `recheck` finds it by its MD5.
- **What was not downloaded.** The profiles and the records of 4.0, 1,710,522,577 and 30,902,108 bytes: only the first 8 KiB of each were read, to know their format.

## PDB

On 2026-12-26, to write the validators of CIF and PDB, 378 files were read. The 168 entries of the archive are eight well-known ones and 160 drawn at random from the 265,176 that were current: 333 MiB decompressed.

| Files | Outcome |
| --- | --- |
| the versioned mmCIF of the 168 entries, and the PDB file of the 159 that have one | valid, each with its end |
| 7 others of the archive: an assembly, a ligand, structure factors, a validation report, an ensemble of NMR | valid |
| 18 of AlphaFold, PDBe, PDB-REDO, SWISS-MODEL, ModelArchive, PDB-IHM, the COD and the monomer library of CCP4 | valid |
| 24 that gemmi 0.7.5 and Biopython 1.89 wrote of three entries | valid |
| the dictionary of PDB-IHM, and the core one of the IUCr | the first is valid; the second is CIF 2.0, and is `format_unknown` |

- **Independent counts.** gemmi counts in 376 of these files the 3,286,486 atoms that Colligo counts, file by file, and reads the same entry in each one, with the same revision and date in each CIF. It refuses the dictionary of PDB-IHM, for a frame that is there twice: Colligo does not look at that.
- **The revision.** The one that each mmCIF says of itself is the one of its name and of the metadata of the archive, in the 168.
- **Cuts.** The files of the archive of at most 6 MiB were cut 6,480 times, half of them at a random byte and half at a random line break. Two were not seen: a PDB file that lost only spaces after its `END`, and an mmCIF cut at byte 700, before its second loop.
- **What is not seen.** ModelArchive, the COD, the library of CCP4 and gemmi as it comes write no `#` after each category, and a PDB file without `REVDAT` may have no `END`. When one of these is cut exactly between two lines, only a checksum shows it.
- **Speed.** On the laptop of `TESTING.md` §7.1, one core reads 148 MB of CIF or 441 MB of PDB a second, counted decompressed.

What the adapter relies on was asked with `curl` on the same day:

- **What became of an entry.** Of the 6,149 entries that the archive took out, 150 were drawn: 113 are obsolete and name the one that replaced them, 6 are obsolete with none, and 31 are models that went to another archive. Of the 37,405 that are not released, 60 were drawn, and none has metadata.
- **A status that means nothing.** The service that says so answers `CURRENT` also of a number that no entry has (`ZZZZ`). So only `REMOVED` is taken for an answer.
- **What the versioned archive keeps.** Of each major revision, only the last minor one: 4HHB has 1.2, 2.0, 3.0 and 4.3. An old file may have no address any more, one more reason to keep it. An entry released three days before was already there.

## ENCODE

On 2026-12-26, against the real portal, with Colligo from the branch of session 5.13: 23 FASTQ files of seven experiments, 327,324,618 bytes. Nothing disagreed. `md5sum` gives for each file the MD5 that the portal publishes, and `zcat | awk` counts in each of the 15 files that have reads the `read_count` of the portal.

| Experiment | Files | Command | Outcome |
| --- | --- | --- | --- |
| `ENCSR957EIW`, scRNA-seq | 2, not paired | `fetch`, killed and run again; `recheck --upstream`; `get --connections 4` | complete, nothing changed, exit 0 each time |
| the same, as `type = "rnaseq"` | none | `fetch` | `library_mismatch`, since the portal calls it single cell; nothing downloaded, exit 3 |
| `ENCSR196XJS`, RNA-seq | 1 pair | `get`, then `check` with `--source`, `--samplesheet` and `--lock` | the pair is one run with the number of its read 1, exit 0 each time |
| `ENCSR548JRH`, snRNA-seq | 2, each with its index reads | `get` | 2 runs of 2 files, exit 0; no samplesheet, since a line of nf-core/rnaseq takes one file or one pair |
| `ENCSR272VVI`, pooled clones | 1 pair with its index reads, of 10 runs | `check --source` | the three files are one run and match; exit 3 for the runs that are not there |
| `ENCSR196VDE`, DNase-seq | 1 archived pair, of 6 runs | `check --source` | the two files are `verified`, with the advisory `source_archived`; exit 3 for the runs that are not there |
| `ENCSR979ZJS`, DNase-seq | 1 revoked pair, of 3 runs | `check --source` | `source_status`, exit 3: the two files are `invalid`, though their MD5 is the published one |
| `ENCSR472SEY` | 8 revoked files, 20 bytes and no read each | `check --source` | `source_status` too, and `format_unknown`, exit 3 |

- **A download that is cut.** `fetch` was killed with SIGKILL after 10 s, with the first group of both files `verified`. The second run asked for `bytes=8388608-` of each, over an address that the portal signed anew, and ended with exit 0 in 17 s. `status` says `COMPLETE AND VERIFIED`, and `verify --deep` read both again.
- **Several connections.** Each group is one request to the portal, which signs an address for it, and the first byte came after 0.4 to 0.9 s. So a download may take longer than the 36 hours that a signature lasts.
- **A file replaced at the source.** The storage behind the portal answers a `Range` with the `ETag` of the file in `If-Range` with `206`, and with any other value with `200` and the whole file, which the transport treats as `superseded` (SPEC §11).
- **The signature** is in none of the `--debug` logs of these runs.
- **The recorded answers.** The 12 searches that the weekly job repeats were asked once by hand, and none had changed.

## GEO and 10x

On 2026-12-26, against the ENA, for the trial that closes slices 5 and 6.

| Study | Files | Command | Outcome |
| --- | --- | --- | --- |
| `GSE139207`, bulk RNA-seq, 6 pairs | 12 of 12, 106,949,048 bytes | `fetch`, then `recheck --upstream` | every file `verified`; nothing changed at the source, exit 0 each time |
| the same files, taken with `adopt` and the MD5 of the ENA | 12 | `recheck --upstream` | `NOTHING ASKED`, exit 3: only `adopt` recorded them |
| `GSM9497656`, 10x, as `chemistry = "SC3Pv2"` | 2 of 4 | `fetch` | `chemistry_mismatch`: the UMI has 12 bases, exit 3 |
| the same, as `chemistry = "SC3Pv3"` | 4 of 4 | `fetch`, `status --require-complete`, `recheck --upstream` | complete, exit 0 each time |
| `GSE287865`, 10 runs with one file each, as `SC3Pv3` | none | `fetch` | `barcode_read_missing` for the 10 runs, nothing downloaded, exit 3 |

- **Independent counts.** `md5sum -c` passes for the 12 files of `GSE139207`, and `zcat | awk` counts in each of the 6 runs the `read_count` and the `base_count` of the ENA. Read 1 of `SRR37125256` has 28 bases in its 195,759 reads, which is 16 of barcode and 12 of UMI.
- **Only the two small runs of `GSM9497656` were downloaded.** The other two have 31 GB, and are in `left_out` with that reason, which each command repeats.
- **A source that is busy.** The EBI refused connections, cut bodies short and answered 403 for two public files. The downloads went on by themselves, except for the two files, which the next `fetch` brought. The message for a 403 spoke of a credential alone, and now also says to try again later.

Four more trials of slice 5, on the same day:

| What | Outcome |
| --- | --- |
| `get GSM4134046` | 2 of 2 files, matches the ENA, exit 0; the line of `samplesheet.csv` is named `GSM4134046` |
| `fetch GSE136954`, 41 runs, as `type = "rnaseq"` | `library_mismatch` for its 4 ATAC-seq runs, nothing downloaded, exit 3 |
| `check --source` and `get` of `SRR3544617`, which the archive withdrew | `source_status`, suppressed, exit 3 |
| `check --source` of `ERR5693995`, out of the public at the NCBI and public at the ENA | taken as public; exit 3 only because its two files are not there |

The file checked for the two last ones was another one under their names: the trial is of what the archives answer. No run was withdrawn between a real `fetch` and a real `recheck`, so that step is shown by tests alone.

**With Scribo.** `GSM4134046` was fetched into a study with `[results]`, and Scribo (`2c3feaa`) wrote to the same database.

| Step | `status --require-complete` |
| --- | --- |
| before any result | `0 of 1 sample processed`, exit 3 |
| Scribo refuses 99,999,999 mapped reads of a file with 272,386 | the file is suspect, with both numbers, exit 3 |
| Scribo writes 250,000 | `1 of 1 sample processed`, exit 0; the file goes on as suspect |
| one byte of the file changed, then `verify --deep` | the file is `invalid` and the sample not processed, exit 2; `scribo stale` names the record and the file |

## Coordinates and the reference

On 2026-12-26, with `samtools` and `bcftools` 1.25 as the independent count.

`gencode.v44.annotation.gtf.gz` and `GRCh38.primary_assembly.genome.fa.gz` of release 44 were fetched into a study that declares `release = "44"`. Both have the MD5 of the official `MD5SUMS`, and `compat` compared them with four other files.

| Reference | File | Outcome |
| --- | --- | --- |
| GENCODE 44 FASTA | GENCODE 44 GTF | compatible |
| the same | GTF of Ensembl 110, and the clinical variants (VCF) of Ensembl 110 | incompatible: `1` against `chr1`, and 25 names would match with `chr` |
| the same | `ENCFF538PIJ` and `ENCFF972RLL`, BAM of ENCODE | incompatible: the chromosomes match, and the scaffolds are `chr4_GL000008v2_random` and not `GL000008.2` |
| `.fai` of Ensembl 110 | the GTF and the VCF of Ensembl 110, and the VCF of chrMT of the 1000 Genomes | compatible |
| the same | the header of a GRCh37 BAM of the 1000 Genomes | incompatible: 24 sequences with another length, so another assembly |
| `ENCFF972RLL` | `ENCFF075KNX`, BAM of ENCODE | incompatible: 97 sequences more, the ERCC spike-ins among them |

- **Independent counts.** `samtools faidx` finds 194 sequences in the FASTA, and `samtools view -H` 195, 196 and 292 in the three BAM files of ENCODE, as `compat` does. The digests of the coordinates of these four files and of the `.fai` were computed again from those names and lengths by a few lines of Python, and are equal.
- **Another release.** With `release = "43"` written over the study, `fetch` stops with exit 3. `fetch gencode:43` is exit 2. Neither downloaded anything.
- **The lock** has the release, the `seqcol=` and the `coord=` of the genome. Its `seqcol=` is the one of release 50, whose primary assembly is the same.

## A restricted study

On 2026-12-26, with four public files under invented patient names (a BAM, a VCF and a pair of FASTQ), and no network: each command of the study ran in `unshare -rn`.

- **Names.** The outputs of `adopt`, `verify --deep`, `status`, `recheck --upstream` and `manifest export`, and the manifest, have no name, no sample and no accession. The database, the manifest, the list of names and the canary are `0600`.
- **Refusals.** `adopt` in a folder that others can read, `lock`, and `fetch --debug` are exit 1, and nothing is written.
- **On a copy**, `attest --names` answers `CONFORMS`. With one byte changed it names the file by its id and the group that differs, exit 3. Without `--names` it is exit 1. The four BLAKE3 roots of the manifest equal the ones of the Python package `blake3`.
- **The canary.** With one byte of `.colligo-canary` changed, `verify` is exit 2 and reads nothing.
- **What this run found.** `verify --deep` failed the intact BAM with `format_declared`: the study keeps only the fact of its BGZF, and the check compared the declared format with nothing. It is fixed, and the same files pass.

No data of controlled access was used, so nothing here shows how a source of such data behaves.

## The trial of slice 7

On 2026-12-27, with colligo built from the branch of slice 7: the study of the README, and two others.

| Study | Files | Outcome |
| --- | --- | --- |
| `ena:GSM4224915` and `gencode:45`, with `[reference] release = "GENCODE 45"` | 4, 941,869,306 bytes | every file `verified`, the release `confirmed`, exit 0 |
| `ensembl:saccharomyces_cerevisiae-116`, `dfam:4.0` and `pdb:4HHB` | 5, 24,184,660 bytes | every file `verified`, exit 0; the verdict says that the PDB publishes no checksum, and Ensembl only a sum of 16 bits |
| `ensembl:homo_sapiens-116`, the annotation alone | 1, 141,121,632 bytes | `verified`, exit 0 |

- **Independent checks.** `md5sum -c` with the `MD5SUMS` of GENCODE, the MD5 of the ENA and the one of Dfam, and `sum` with the `CHECKSUMS` of Ensembl pass for every file that has one. The mmCIF of 4HHB equals, byte for byte, the one that `curl` brings, and gemmi reads its 4,779 atoms. `zcat | awk` counts in the pair of `SRR10735620` the 458,366 reads and the 68,754,900 bases of the ENA.
- **A release that no table of Colligo has.** `gencode:45` was exit 3 at every `fetch` before session 7.1.
- **A number that misleads.** The annotation of the yeast of release 116 is named `R64-1-1.63.gtf.gz`, and is taken as release 116, which its folder and its list say.
- **A connection that ends.** The server of GENCODE cut a file short six times, once at byte 169,559,689 of the 844,691,642 of the genome, and four more connections timed out before they opened. The download went on by itself each time, and took 19 minutes.
- **A derived file.** The table of transcripts and genes made from the annotation, 252,930 lines, was taken with its parent. A file said to be made from the annotations of GENCODE 45 and of Ensembl 116 together was refused, exit 2: one says `chr1` and the other `1`.
- **`export`** wrote the 5 rows of the first study, with the reads, the release and the parent of each file that has one.
- **A bit that changed.** In a copy of the first study, one bit of a file of reads was changed and its time put back. `verify` read nothing, and said that it had not; `verify --deep` read everything and named the file, exit 2. `status --require-complete` and `fetch` were exit 2 after it.
- **What this trial found.** `fetch` said `stale: stale:` of that file, which is fixed. The blocks read in parallel were worth less on real reads than on the file drawn for the test, which led to a faster parser (below). And nothing compares the species of the reads with the one of the reference: the first library picked for this study was `GSM4134046`, of *Salmonella*, and next to GENCODE 45 it ended complete, exit 0 (`BACKLOG.md`).

### Blocks read in parallel

The four files are real reads, written again as BGZF by `bgzip` 1.24. Each one was repeated until it had 1.4 GB of text, since the originals are small, so the names repeat and the bases and qualities are the real ones. `check --quiet` ran three times with the program before session 7.5 and three with this one, in turns, on the laptop of `TESTING.md` §7.1. Medians:

| Reads | File | One block at a time | In parallel | |
| --- | --- | --- | --- | --- |
| 50 bases | `SRR10320671_2` | 12.7 s | 5.3 s | 2.4 times |
| 125 bases | `DRR021374_1` | 9.3 s | 3.1 s | 3.0 times |
| 664 bases on average | `DRR1081657_1` | 15.6 s | 4.5 s | 3.5 times |
| 5,695 bases on average | `ERR1713486_1` | 22.4 s | 6.5 s | 3.4 times |

Both programs write the same certificate of each file, but for their own version, and `md5sum` and `zcat | awk` agree with it. The gain is smaller for the short reads: these two files compress more, so there is less to inflate, and the parser of FASTQ, which is one goroutine, works by the read.

## MultiQC

The plugin was run on the `--json` of real runs: verified with and without `--source`, a renamed file, the advisory (`ERR5060520`, and the collapsed mate without a source) and the blocking case with `--permissive`. Only verified reports show `verified`; the advisory and the failed ones show their own state, the failed one also when its exit code is 0. The MD5 check column reads `not compared` for the decompressed copies and never `matched`. Reads and Bases appear for each file.

## Not covered

No run with a real index-read file was found in the ENA, so the only index reads measured are the ones of ENCODE. Nothing here ran on macOS, on Windows or on a network filesystem.
