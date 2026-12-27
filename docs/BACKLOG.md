# Colligo — Backlog

Features that were consciously postponed, for version 0.8 and later: slices 0 to 7 (`ROADMAP.md`) took nothing more from here. **Do not implement anything from here without an explicit request.**

These left the backlog and went to `ROADMAP.md`: `compat` (Slice 6, on top of Sequence Collections — refcompat already exists, in Python and experimental, and so does GATK's CompareReferences, also experimental; the gap now is a fast binary integrated with file identity, not the idea), the validator as a separate door (it became the light door, Slice 1), the nf-core module and bioconda recipe (sketched in Slice 2), and the positioning against prior art (it became `RELATED.md`, written now and not at publication time).

Rule: every item carries a sentence on "what would unlock it". Without it, the item is a whim; with it, it is a postponed decision with a trigger.

---

## First for 0.8

What the benchmark and the trial of slice 7 showed that Colligo does less well, or that they did not prove. In this order, each with its own item below:

1. "The declared organism against the reference": a study of the wrong species ends complete.
2. "A trial on a study of ordinary size": the largest file of a real run tried has 1.1 million reads.
3. "A benchmark whose damages are not ours": the 16 kinds were chosen by who made Colligo.
4. "A read name that repeats in a file": another tool finds it, and `check` calls it verified.
5. "Short reads at three times the speed": reads of 50 bases stay at 2.4.

---

## Usability for people who do not use a terminal

Most biologists will not run a command line tool, however polished. Colligo should reach them where they already work, on top of the modular text output of Slice 2 (SPEC §16, "Text output"):

- A self-contained HTML report: one more renderer of `internal/render/`, opened in a browser, with the same blocks as the text report.
- A Galaxy tool wrapper, so that `check` and `identify` are a form and a button.
- A quickstart for biologists: three commands with screenshots, a glossary (what *blocking* and *advisory* mean) and common situations ("I downloaded with fastq-dump", "I renamed my files").
- Usability tests: three tasks for three to five lab users, watched; they decide the order of the rest.
- A guided mode: `colligo` alone, on a terminal, asks two or three questions (which folder, which source) and prints the exact command it ran, so the person learns it; never in a script.
- Shell completion (bash, zsh, fish) for commands, flags and paths.
- `colligo samplesheet`: write an nf-core samplesheet from a folder, with the pairs found and checked.
- Checksum files that come with a download (`md5sum.txt`, `*.md5`) found by Colligo in the folder and used as declared values, each shown with the file it came from. Since session 5.12 `check --md5sum` takes a list that is named.
- Small touches of the text report: a link from each diagnosis id to its documentation on terminals that support it, a ready rerun command after a failure, and an ASCII theme chosen automatically when the terminal has no Unicode.

Bioconda and static binaries in the GitHub releases are already planned (`packaging/`).

Unlocks when: `v0.2.0` is released with the polished text output and the first users outside the project try it.

---

## Metadata kept between commands

`[cache]` was in the first design of the configuration, with a time to live for the metadata of an experiment, the status of a file and the raw responses. No command reads it. Each command asks a source once, the answers are small, and `fetch` and `recheck` exist to hear what the source says now: an answer from a cache would hide the run that was withdrawn since (`RELIABILITY.md` M16).

Unlocks when: a source limits its requests so much that a study cannot be asked about in one run, or asks for it in its terms of use.

---

## Take an adopted file out of a study

No command does it. A file adopted by mistake, or under the wrong sample, stays in the study: `status` counts it, `verify` reads it, and a deleted one is reported as gone every time. One that was damaged and has no other copy keeps `verify` and `status` at exit 2.

Unlocks when: someone adopts the wrong file in a real study, or loses the only copy of one. It needs a decision first: forgetting a file must leave a trace, or custody would lose files without a word.

---

## Translated diagnostics

Sentences of the `internal/diagnoses/` catalogue in Portuguese and other languages, chosen by locale.

Unlocks when: a user needs the sentence in their own language; the identifiers in `--json` are already stable and do not depend on the text.

---

## `colligo gc` — a garbage collector that understands provenance

Answer "these 8TB can die because the recipe is recorded and redoing it costs X hours".

Every lab has a scratch area with tens of terabytes that nobody dares to delete, because nobody knows what is regenerable.

Status: nothing good exists. Snakemake has `temporary()`, but only inside a workflow you control and whose rule you have not edited since. HPC centres purge by age — an administrator's tool, which does not understand what the file is. The question about "a CCleaner for bioinformatics" circulates in the community without an answer.

Unlocks when: there are a few months of real Scribo `result_inputs`, which is the usage history that was missing — a file that no result uses is a candidate; a file whose result can be redone from inputs under custody is regenerable; the rest is irreplaceable. `derived_files` complements this for derivatives built outside a pipeline.

Note: this is the biggest genuine gap on the list — the item where "nobody has this" is most literally true.

---

## `colligo scan` — de-identification before sharing

Before uploading a VCF to a public repository: does it contain identifying variants? Does the BAM header have a patient name? Does the file name have a medical record number?

Status: thin tooling, high risk. It connects directly with the regime of `CONFIDENTIALITY.md`, and is its outbound counterpart — today the document protects the data that comes in, not the data that goes out.

Unlocks when: derived data from a restricted source is actually shared. Not before: a badly calibrated scanner gives false confidence, which is worse than no scanner.

---

## Propagated sample identity

A token that travels with the sample through all the stages and is checked at each one, to catch the glob that shuffled files and made sample A's FASTQ become sample B's BAM.

Status: genetic tools (somalier, NGSCheckMate) catch a swap after the fact, by comparing the data, and only for genomic data. Nobody catches it at the plumbing level, which is where the error happens.

Chosen path: not a token in the plumbing, but Scribo importing the output of somalier or NGSCheckMate and returning `identity_confirmed` or `identity_mismatch` to custody (`CONTRACT.md` §4). It catches the swap after the fact, but with tools that already exist and without changing the pipeline.

Unlocks when: Scribo's Slice 4 is ready. Colligo already consumes the signal (SPEC §14.1, session 5.11), and has nothing else to implement.

---

## Semantic diff of pipeline outputs

Recorded without a trigger, on purpose.

You upgrade STAR from 2.7.10 to 2.7.11 and rerun. Did the results change? Did they change in a way that matters? Today that is `md5sum` (which always differs, because of a timestamp in a header) or looking at a plot and hoping.

It is not an extension of Colligo — it is a separate, large project, with format-specific logic (BAM, VCF, count matrix, peak set), separating version noise from a genuinely different result.

It is the one of highest scientific value among everything considered, and the only real candidate for a paper besides Colligo itself. It stays here as a recorded idea, not as a postponed item: it has no trigger because it is not a postponed decision, it is another project.

---


## cBioPortal

An adapter for the tables of cBioPortal: mutations, copy number, expression and clinical data of a cancer study. It was in the scope of Slice 7.

Status: looked at on 2026-12-26. The API answers and publishes no checksum of what it gives. The address of the packaged studies, which are the files that people download, answered 403, and no list of their checksums was found. `adopt` keeps such a table by its hashes.

Unlocks when: cBioPortal publishes a checksum or a versioned address for its files, or a study needs one often enough to accept a source that nothing can be compared with.

---

## FTP

A transport of its own for a source that has only FTP, with its own resume. It was in the scope of Slice 7.

Status: every source of v1 answers over HTTPS with `Range`, the ones whose host is called `ftp.` included.

Unlocks when: a source that a real study needs has no HTTPS.

---

## `drs://`

The address of a file in the vocabulary of the GA4GH Data Repository Service, turned into a normal one by a resolver that the study configures. It was in the scope of Slice 7.

Status: the checksums that DRS declares are what Colligo compares, so the rest of the path is ready. Most of the data behind it is controlled, and needs the credential of its repository.

Unlocks when: someone has access to a repository that answers by DRS and a study to take from it. Until then `adopt` covers the case.

---

## The new platform of Ensembl

Release 116 is the last one of `ftp.ensembl.org`, whose files stay where they are. New genomes and annotations go to `ftp.ebi.ac.uk/pub/ensemblorganisms/`, by assembly and date of the annotation instead of by release. Its folders changed again on 2026-06-26.

Unlocks when: the new structure has stayed the same for some months, and a study needs an annotation that release 116 does not have.

---

## Types `atacseq`, `methylation`, `wgs`

Profiles and schemas of the three types that left v1.

Status: the pattern has been validated by the previous slices. Each one is a repetition — define the columns of `*_samples` when implementing, not before.

Unlocks when: an active project needs one of them. A type built speculatively is a type not tested against reality.

---

## Count matrices of a GEO series

The columns of a supplementary matrix of GEO against the samples of its series, and its gene IDs against the declared genome (`RELIABILITY.md` M18). It was in Slice 5, and the rule that was planned does not hold on real data, nor does it find what it was made for:

- It said that the columns are the samples of the study and cover them all. Of 48 human series drawn at random on 2026-12-24, 20 have a text matrix with a column for each sample. In 3 of them the columns are the titles of all the samples, or in 5 when the columns of annotation are left aside: the rule would block at least 15 good matrices of 20. In GSE284059 the column is `HIR-1` and the title `HuH7 cells,HIR-1`; GSE268256 has the exact titles, and 16 columns for 17 samples.
- Two columns whose names were swapped still have two valid names. Only the reads, or the file as its author made it, tell that they were.
- GEO publishes no checksum of these files.

`adopt` keeps such a file by its hashes, and `--md5sum` compares it when a list comes with it.

Unlocks when: a real study begins from the matrix of a series, and not from its reads. Which column is which sample has then to be declared by a person, because the names do not say it.

---

## A read name that repeats in a file

`fastq_info` finds a FASTQ in which two reads have the same name. `check` calls it verified when nothing else is wrong with it. The MD5 and the count of the source tell when the file is not the one that was published, and `pair_order` when only one of the mates has it; a file of one mate that came from nowhere public has none of the three. Seen on 2026-12-26, while `BENCHMARK.md` was made.

Status: it takes the names of every read in memory, which grows with the file, and no fact of a FASTQ does today. A filter that says "perhaps" in a fixed size needs a second look at the reads that it points to.

Unlocks when: version 0.8 opens, after a filter of fixed size was measured on a file of tens of millions of reads: its memory, its time, and how often it says "perhaps" of a good file.

---

## A trial on a study of ordinary size

The trial of slice 7 had one library of 458,366 pairs of reads (`VALIDATION.md`), and an ordinary RNA-seq study has tens of millions of reads in each of many samples. The large files of the measurements of speed are small ones repeated, or drawn at random. The memory is held by tests on files of that size, but nobody has yet seen the download, the custody and `verify --deep` of a whole study like it.

Status: it takes a study that someone uses, of at least 6 samples with 20 million reads each, and what `VALIDATION.md` records of every trial: the time, the memory, the cuts of the connection, and the count of an independent tool. Write down the time of `verify` on it too, since it decides whether people run it.

Unlocks when: version 0.8 opens. Do it before the numbers of `BENCHMARK.md` are announced anywhere.

---

## A benchmark whose damages are not ours

The 16 kinds of damage of `BENCHMARK.md` come from the failure modes that Colligo was made against, so its 15 of 16 says that it does what it promises, and not that it is better than the others. The page says so, and says it of numbers that favour us all the same.

Status: three sources of damage that nobody here chose. The files that the tests of `fastq_info`, `fqtools` and FastQC use, the set of Cock et al. (2010) among them (`RELATED.md` §4). Damages reported in the issue trackers of nf-core and of the archives. And changes drawn at random, a byte, a cut, a line, with a fixed seed, counted by how many each tool finds. The result goes in a table of its own, with the misses of Colligo in the text.

Unlocks when: version 0.8 opens. Do it before the numbers are announced anywhere.

---

## Short reads at three times the speed

The goal of slice 7 was a `check` of a BGZF three times faster on 8 processors. On real reads it is 3.0 times with 125 bases, 3.5 with 664, and 2.4 with 50 (`TESTING.md` §7.1), and 50 bases is a common length in RNA-seq and ChIP-seq.

Status: the parser is one goroutine and works by the read, so it is what takes longest there. Two ways: less work for each read, or the parsing of each block by itself, with the read that is cut between two blocks joined after. The second changes how the extractors receive the content, and every fact has to come out the same.

Unlocks when: version 0.8 opens, with a profile of a file of 50 bases that shows the parser still ahead of the rest.

---

## A FASTQ with a read on more than one line

The format allows the sequence and the quality of a read to be broken into lines, as in a FASTA, and `check` calls such a file `structure_invalid`, exit 3, though nothing is wrong with it. Seen on 2026-12-26, with a file made by hand: `fastq_info` 0.25.3 and FastQC 0.13.0 refuse it too, and `seqkit` 2.14.0 and `fqtools` 2.1 read it. None of the real files of `VALIDATION.md` is like that.

Status: a quality line may begin with `@`, so only the length of the sequence says where a read ends, and the parser that is fast because it looks for four lines would need a second path. The set of files of Cock et al. (2010), which the paper of fqtools used (`RELATED.md` §4), is the test for it.

Unlocks when: a real file arrives with its reads broken into lines.

---

## A path for small files

One hash and no tree for the files of KB to MB of `tabular` (`DESIGN.md` §4). Most of it is there already: a file of up to 8 MiB has no outboard, and the read takes no 8 MiB buffer for it (SPEC §7). On 2026-12-25, with the files in memory, 10,000 FASTA of 2 kB took 2 s in `check --md5sum`, 12 s in `adopt` and 6 s in `verify --deep`.

Unlocks when: a real study has so many small files that a command over them takes minutes.

---

## The `Profile` interface, and rules for `tabular`

`Profile` (SPEC §9) would say of a type its roles, how a control links to its signal and what a sample must have, and let another module bring a type of its own. The first rule of a type, that the runs are of its libraries (session 5.12), needed a table and a function (`internal/library`). `tabular` has no source that declares anything to compare, so its files come through `adopt`, held by their hashes.

Unlocks when: a second kind of rule is needed, such as the control of a ChIP-seq, or a source of tables enters. An interface with one implementation is a guess.

---

## Granular repair

A command that takes an already complete file, revalidates it block by block and downloads again only the corrupted ones via `Range`.

Status: the foundation already exists. The `file_groups` table, the Bao outboard and ranged download are built for resume in Slice 3, and `attest` in Slice 4 already identifies the diverging groups. Only the trigger for the command is not wired.

Unlocks when: the first real case of a corrupted file appears in production and the full re-download becomes expensive enough to justify surgical repair.

---

## Content resync (rolling hash)

For the case of corruption that shifts bytes, resynchronise the groups by content, rsync-style, instead of re-downloading from the point of the error to the end.

Unlocks when: the shift case proves common enough to justify the complexity. Today it is rare and the current behaviour is correct, just not optimal.

---

## Aspera (ascp)

Transfer via the Aspera protocol, an order-of-magnitude gain on large transcontinental FASTQ.

Unlocks when: there is real, recurring demand, and the user has `ascp` configured. It is an external binary with a licence and network configuration outside our control — a high support cost. Note: for dbGaP data, `adopt` covers the case without needing the protocol.

---

## Content validation of BAM and CRAM

Today a BAM or CRAM file is recognised and named (`input_alignment`), never verified, and `compat` reads only its header, for the contig names. Checking the content — the records, their order, the reference a CRAM depends on — needs a full binary parser.

Unlocks when: `compat` or a real user shows that a whole aligned file has to be checked, not only its header.

---

## Tested macOS support

Colligo is built and tested on Linux only. macOS would need a CI job and a look at what the heavy door does with its filesystem (rename, `.part`, resume).

Unlocks when: someone plans to run Colligo on macOS.

---

## Tested native Windows support

Current decision: development and testing on Linux or WSL; native Windows compiles and supports only the light door; a restricted study on native Windows is refused (`CONFIDENTIALITY.md` §5.2). This item is full support for the heavy door on native Windows.

Unlocks when: there is a real user on native Windows and a stable Windows CI.

---

## PostgreSQL Store

An alternative implementation of the `Store` interface for consortium scale.

Status: the `Store` interface has been an abstraction from the start, and `storetest`, written together with the second implementation, is the gate it must pass. Keep the interface narrow, but do not invest speculatively.

Unlocks when: a real case exceeds what SQLite comfortably handles AND there is a need for concurrent multi-process writes.

---



## Data types — v2 and beyond

Candidates: TCGA/GDC, GSA (CNCB), CUT&RUN, Hi-C, structure validation of single-cell output, and those that v1 reveals.

GDC requires a token and controlled files: it deserves dedicated planning, and is a natural candidate for `adopt` instead of an adapter.

Of the GSA, `check --md5sum` and `adopt --md5sum` take the MD5 list that it publishes for each study, and its mates are compared (session 5.12). An adapter would add the download and the comparison with the declared run. No documentation was found of its table of the runs of a study, `getRunInfoByCra`. On 2026-12-25 the table answered 26 requests of 26, 7 of them with an empty table, and gave no address of the files for 4 of 15 paired studies: the folder of the server that holds each one, `gsa` to `gsa5`, would have to be guessed. The table gives sizes, and neither an MD5 nor a count of reads, so the list would still be needed.

Unlocks when: v1 is stable and real use shows which are missing. Do not decide the 5 of v2 on paper now.

---

## Speculative metadata prefetch

Optimisation: fetch metadata of likely experiments before the user asks.

Unlocks when: profiling shows that metadata fetch latency is a real bottleneck. Unlikely given the parallel fan-out already planned.

---

## Reading Nextflow data lineage

Import Nextflow `lid://` records as `derived_files`, and later verify the outputs it recorded. Nextflow's lineage, experimental since 25.04, records path, size and checksum, but has no command for later verification.

Unlocks when: lineage leaves experimental status and there is real use of Colligo together with Nextflow. Reproducing Nextflow's checksum algorithm is a prerequisite to investigate.

---

## Declared × observed organism

A MinHash sketch of a few thousand reads compared with small reference sketches answers "is this really human?". It catches a sample labelled with the wrong organism and gross contamination, before any alignment. sourmash and Mash already do the sketch; what is new is using it as an assertion against the metadata.

Alternative already covered: Scribo's `suspect` signal, from deviation in alignment rate between samples, catches the same error after the pipeline, without sketches and without Colligo crossing the boundary of the analysis. MinHash remains useful for catching the error **before** alignment.

Unlocks when: there is a real case of a swapped organism that the post-pipeline signal caught too late, and a way to distribute the reference sketches without bloating the light-door binary.

---

## The declared organism against the reference

The ENA and GEO declare the species of a sample, and a release of GENCODE or of Ensembl is of one species. Nothing compares the two. With reads of *Salmonella* next to the human genome every file is verified and the study is complete, exit 0. Seen on 2026-12-27, in the trial of slice 7: `ena:GSM4134046` had been picked by mistake for a study with `gencode:45`, and it was the record of the ENA that told, read by hand.

Status: it takes no reads and no sketch, only the answers of the sources, so it is the cheap half of the item above. `experiments.organism` is in the schema and nothing writes it. It can be no more than an advisory, because an infection, a xenograft and a spike-in have reads of another species on purpose.

Unlocks when: version 0.8 opens, since the case is a real one.

---

## Status of a study that cannot be written

`status` and `verify` on a study the person may only read: a finished study on a read-only share, a colleague's folder. Today both record their run in `tool_runs` and SQLite creates its `-shm` beside the database, so they need the database and its folder to be writable, and the error says so, as does `colligo doctor`.

It takes an opening with `mode=ro` and `immutable=1`, a `status` that runs without a row in `tool_runs`, and a rule for a `-wal` left beside a database nobody may recover.

Unlocks when: someone keeps a study where they cannot write.

---

## Rust accelerator for the extractor

A Rust implementation of the fact extractor, as a separate process, through the contract of SPEC §9 "Substitution boundary". Libdeflate or zlib-ng for decompression, a FASTQ parser over the buffer, the same facts byte for byte as the Go extractor.

Rules, fixed now so that the architecture is born with the door open:

- A separate process. Neither cgo nor WASM.
- Optional. Nothing breaks without it.
- One boundary: the extractor. Network, database, adapters and CLI stay in Go only.
- One direction: Go calls Rust.
- One contract: the fact schema with a shared `extractor_version`.
- It enters only with a differential test and fuzzing against the Go extractor.

Unlocks when: the benchmark of `TESTING.md` §7.1 shows, after the switch to `klauspost/compress` and the parallel distribution of the consumers, that a full `check` is still above the 110% target of the floor because of decompression.

Note: it also pays off as a second, independent implementation, the defence of `RELIABILITY.md` M9.

---

## Parallel decompression of plain gzip

Plain gzip has no entry point in the middle of the stream, so it is not trivially parallelisable. rapidgzip shows that speculative parallel decompression works and reaches several times the speed of one core.

Unlocks when: the benchmark of `TESTING.md` §7.1 shows that plain gzip decompression is the dominant bottleneck in real use, after the library switch and the parallel distribution of the consumers have been exhausted.

---

## Encryption at rest

Wrap the database and the files with a managed key.

Status: out of scope by decision, documented in `CONFIDENTIALITY.md` §7. Operating-system disk encryption solves the same problem better and is not our responsibility.

Unlocks when: there is an explicit regulatory requirement that disk encryption does not satisfy.
