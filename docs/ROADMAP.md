# Colligo — Roadmap

> **Current slice: 7 — Breadth, minimal derivatives, benchmark and polish.** Slices 0 and 1 are closed and released as `v0.1.0`, Slice 2 as `v0.2.0`, Slice 3 as `v0.3.0`, Slice 4 as `v0.4.0`. Slices 5 and 6 are closed and wait for this one: the three go out together as `v0.7.0`. Nothing outside Slice 7 should be built yet, and `BACKLOG.md` is for 0.8 and later.

The rule of this document: build a thin slice end to end before generalising in breadth.

Three rules learned along the way:

- **What is structural comes before what is functional — but only what cannot be fitted in later.** Types that do not leak and verification of the tool itself come first. Diagnosis, reporting and the full regime for restricted data are added later without pain, and are left for when there is a restricted source.
- **The light door comes before the heavy one.** The first useful delivery has no database. It is what generates users and what exercises the core — extractors, validators, adapters — before persistence exists. See `DESIGN.md` §1, "Two doors".
- **Every slice closes on real data.** Before its release, a slice runs on real public data, with an independent count to compare against, and every surprise becomes a fixture or a fix. In Slice 2 this found two bugs that no test had caught and set the threshold of a new defence from measurement instead of guesswork (`docs/VALIDATION.md`).

---

## Slice 0 — Minimal foundation (closed)

Small in lines, impossible to add later.

Scope:

- `secret/`: `Secret`, `Name`, `Endpoint`, with redaction by construction.
- `logf`: typed fields; no generic `string` field for path, URL or credential.
- `internal/checksum/`: known vectors of BLAKE3, MD5 and SHA-256 run at start-up.
- A `go/analysis` analyzer in CI that forbids a raw `string` where the domain requires `secret.*`.

Definition of done:

- `%v`, `%s`, `%+v`, `%#v` and `json.Marshal` of every `secret/` type do not contain the sentinel.
- Known vectors fail loudly when deliberately sabotaged.
- The analyzer rejects a code fixture that passes a `string` to `logf.Name`.

Moved to later: `doctor`, `redact-report`, canary, sync-folder detection, refusal of loose permissions, instrumented dialer, global sentinel. They enter in Slice 6, together with the first restricted source, or in Slice 7.

---

## Slice 1 — Light door: `colligo check` (closed, `v0.1.0`)

The smallest useful unit. No database, no TOML, no state.

Scope:

- `internal/facts/`: a single streaming read that produces BLAKE3 root (Bao outboard, 8 MiB group), MD5, SHA-256 and the format facts.
- `internal/format/`: validators for gzip, bgzf, fastq, fasta and gtf, which also extract facts — count of records and bases, first and last ID, sequence names.
- Pair invariant over the facts: same count, compatible IDs.
- `cmd/colligo check` and `validate`: loose files, `--expected`, `--json`, exit codes of `RELIABILITY.md` §1.
- `--cross-check` with output compatible with `b3sum` and `sha256sum`.
- Single read distributed in parallel, without `io.MultiWriter`; allocation-free FASTQ parser; `check --quick`.
- Performance benchmark against the pure-Go gunzip floor, with `zcat | wc -l` reported (`TESTING.md` §7.1).
- `check .` with format and pair discovery; `internal/diagnoses/` catalogue with one entry per assertion.
- `check --certificate` and the independent verifier `tools/verify_cert.py`.

Definition of done:

- Truncate a `.fastq.gz` at 10 offsets: all detected.
- HTML page renamed to `.gtf.gz`: rejected by the magic bytes.
- R2 with one read fewer than R1: `blocking`, code 3.
- Each file is read exactly once, verified by a bytes-read counter in the test.
- Hashes match `b3sum` and `sha256sum` when present.
- A full `check` of a `.fastq.gz` at most 10% above pure-Go gunzip on the reference machine.
- FASTQ parser with zero allocations per record.
- `colligo check .` on a folder with R1/R2 pairs and a truncated file runs without configuration and prints the diagnosis in a sentence.
- The Python verifier agrees with the certificate across the whole synthetic corpus.

---

## Slice 2 — Declared against the source (closed, `v0.2.0`)

The light door starts asking the source.

Scope:

- `source/ena/`: only the metadata part — `fastq_md5`, `fastq_bytes`, `read_count`, `base_count`, record status. Pure, with a synthetic fixture.
- Minimal HTTP `transport/` for metadata, with per-domain rate limit.
- `colligo check --source ena`: compares facts against the declared. M15 of `RELIABILITY.md`: `base_count` over every file of the run is the blocking comparison, `read_count` is checked against the readings seen in real runs, and a single label on a pair is reported as `layout_mismatch`.
- `colligo identify`: Sequence Collection digest for FASTA; GENCODE GTF release by the header; hash against official checksums where they exist.
- `colligo check --samplesheet`: nf-core pipeline samplesheet checked against the content.
- MultiQC module that reads the `--json` of `check` and shows the result in the report the user already opens.
- Polished, modular text output (SPEC §16, "Text output"): the verdict first, each problem once with its likely cause and what to do, what was checked and what was not, and `colligo explain`. Rendering lives in `internal/render/`, apart from the checks, so the presentation (tables or lines, colours, symbols, order of the blocks) can change later without touching them.
- A weekly drift job for the ENA fixtures (RELIABILITY M14): it repeats every recorded request, compares the structure and the values Colligo uses, and opens an issue on divergence. First deferred to Slice 3, brought back once `check --source` came to depend on the ENA API.
- Friendly, modular input (SPEC §16, "Input"; implemented): every form of input resolves into one request in `internal/request/`; `--files-from` lists; `--source` takes a copied ENA link or deduces the accession of one run from the file names; common mistakes (an SRA archive, a spreadsheet) are named; an unknown flag gets "did you mean". Nothing is guessed in silence, and there is no implicit path.

Definition of done:

- The QC Fail case reproduced in a fixture — valid FASTQ with a shortened read 2 — exits with code 3 because `base_count` does not match.
- The recorded ENA responses of DRR021374 (`read_count` per file), ERR12477684 (sum of the files), ERR5514981 (sum of three files) and SRR10663037 (pair count plus the unpaired file) are fixtures and all pass; ERR5060520, labelled single but a pair, passes with a `layout_mismatch` advisory.
- `identify` recognises a GENCODE GTF by the header and a FASTA by the seqcol digest.
- A samplesheet with R2 swapped between two samples is rejected.
- The result of `check` appears in a MultiQC report.
- Distribution: bioconda recipe drafted and nf-core module sketched.
- The text report of the QC Fail case starts with the verdict and the exit code, points at the shortened mate by its bases per read, and says what was not checked; it is a golden file, like every case of the text output.
- Without `--source`, a folder whose names look like ENA runs gets "not checked" for the source comparison and the suggestion of `--source`, never a network query.
- The text report and `--json` come from separate renderers over the same report; colour is off when the output is not a terminal and with `NO_COLOR`.
- The drift job finds a fixture whose run changed status, count or MD5, or whose column was renamed, and stays quiet on a moved or extra column and on an outage of the source.
- `--files-from` with a missing file names its line and still checks the others; `--source ena` over a folder of two runs is a usage error that lists both; `colligo check` with no path is a usage error that suggests `colligo check .`.

---

## Slice 3 — Heavy door: fetch, store and resume (closed, `v0.3.0`)

The acquisition core, now with persistence.

Scope:

- Before the code: TLA+ model of resume, rename and the state machine, verified by model checking (`RELIABILITY.md` M20; done, `spec/`, checked in CI per `TESTING.md` §6.2).
- `colligo get`: accession → download → `samplesheet.csv` + `colligo.lock`, without a database, with resume state next to the files (done in 3.5: the `acquire` package, fail closed with `--permissive`, the attempt budget reset by progress, an abandoned file revived by a new run, a `done` file read again, the free-space guard of M10).
- Verification overlapped with the download; adaptive concurrency per domain (SPEC §12).
- Database opening per `CONTRACT.md` §2, identical to Scribo's: journal mode by filesystem, `_txlock=immediate`, `tool_runs` with the contract's DDL (done in 3.6: `store.Open`, with the contract tables checked against a `tool_runs` that Scribo created).
- SQLite `model/` and `internal/store/` per SPEC, with PRAGMAs in the DSN read back and the `facts` table (done in 3.6: the schema of SPEC §3 in one embedded migration, `STRICT` everywhere, facts keyed by root, kind and extractor version and never recomputed).
- Writer goroutine with error and flush; `tool_runs` with `run_id` in every event; detection of an interrupted run (done in 3.6: batches of 100 events or 50 ms, durable and `fatal` commits unbatched, the store journal of the downloader, M7 reported with the command that resumes).
- `source/gencode/` with `Fetch` and `Resolve`, pure (done in 3.6, with `sourcetest`, the conformance suite every adapter runs).
- `transport/` with `Range`, `If-Range`, retry and rate limit.
- `internal/downloader/`: streaming to `.part` feeding the same fact extraction as Slice 1 (done in 3.4, with resume state next to the file, the crash harness and adaptive concurrency per domain); several connections per file aligned to groups, off by default (moved to 3.7, then cut from it and moved to Slice 4).
- Resume with reconciliation against the disk using the Bao outboard (done for the download in 3.6: the store journal keeps the chaining value of each 8 MiB group in `file_groups`, and a resume reads the `.part` against them before asking for the rest, SPEC §5; the outboard file itself, for `verify` and scrub, comes with Slice 4).
- `cmd/colligo` with `fetch`, `verify` and `status` (`fetch` done in 3.6, for ENA and GENCODE; `verify` with the database done in 3.6b: the stat gate, `--deep`, `--trust-mtime`, diverging groups take a file `done → stale`; `status` done in 3.6b: the funnel declared → downloaded → verified per experiment and sample, the custody of every file derived from its status, last read, baseline and window, and the interruption of M7). A file the source swapped under the same URL is found and `blocking` (M2), and since 3.7 a new row supersedes it, with the new file downloaded in the same run to a directory of its own beside the old one, which is never moved; `status` lists the superseded file with the one that replaced it, and the source set of M6 compares identities (sample, URL), so a superseding row is no change of the set.
- The order of the reads of a pair: a digest of the sequence of read IDs of each mate, taken in the same read, so that two mates with the same count and the same first and last ID but reads swapped or reordered in the middle no longer pass (`RELIABILITY.md` M5). The normalisation of the IDs (`/1` and `/2`, the SRA and Illumina forms) is measured on real runs before the check is built, and its severity is decided from that measurement (done: `read_order`, `pair_order` `blocking`, measured on 35 real pairs, `VALIDATION.md` "Mate IDs").
- A `--debug` log through the typed fields of `logf`, so that a network or source failure can be investigated without leaking a path, a URL or a credential (done).
- `check --source` together with `--samplesheet`, and `identify --files-from` (done).
- Found by the measurement of the mate IDs, both fixed: a BGZF without its end-of-file block but with whole blocks is the `advisory` `bgzf_eof_missing`, no longer `structure_invalid` (the submitted files of ERR16088584 and ERR17365802, whose MD5 equals the published one); and a dot before `R1`/`R2` (`sample.R1_001.fq.gz`) is a mate suffix, so such files pair by name.

Definition of done:

- Download GENCODE FASTA and GTF end to end, validate, rename (done: the GTF and the transcripts FASTA in 3.6, the genome FASTA in 3.7, `VALIDATION.md` "GENCODE genome FASTA").
- `colligo get` of a small ENA study delivers a validated samplesheet and lock.
- `get` with full verification at most 5% above plain `curl`.
- A fake server with limited capacity and 429: adaptive concurrency converges without exceeding the ceiling and without a permanent error.
- Crash at any point: all invariants of the model hold after each resumption.
- Kill the process in the middle and resume, with a correct final checksum.
- Resume property test passing.
- `ENOSPC` injected: safe offset written before the error.
- `go test -race -count=2` clean.
- A `tool_runs` created by Scribo is accepted and a `tool_runs` with a divergent schema is refused with `contract_mismatch`, the mirror of Scribo's Slice 1 criterion: the contract of `CONTRACT.md` is tested across the two implementations in both directions, since the two tools live in separate repositories and share no code.
- Two mates with the same count and ends but reads swapped in the middle are caught, with no false alarm on the real runs measured.
- Real-data validation, as for every slice: a small ENA study fetched with `get`, including Oxford Nanopore and PacBio runs, with an independent count; long reads are the first data of this kind Colligo sees (done in 3.7: two Nanopore and two PacBio runs, reads up to 2.8 Mb, `VALIDATION.md` "Long reads").

---

## Slice 4 — `adopt`, scrub, manifest and attestation (closed, `v0.4.0`)

What unlocks the terabytes that arrive from outside.

Scope: several connections per file (SPEC §12 "Multi-connection download", done in 4.3), cut from session 3.7: slices aligned to 8 MiB groups verified out of order are the machinery the outboard of this slice keeps, and the genome FASTA of GENCODE took 6 h awake on one connection, abandoned twice while every connection died before a group arrived (`VALIDATION.md` "GENCODE genome FASTA"); `internal/adopt/` individual and in batch by CSV (done in 4.1); `stat` gate that decides what to read, without declaring anything verified (done in 3.6b); amortised scrub by `last_verified_at` (done in 4.1: `verify --scrub`, up to `[verify] scrub_io_cap`); `internal/manifest/` with root and outboard, `attest`, `colligo lock` and `check --lock` (done in 4.2); duplicate across accessions by root (M19, done in 4.1); the clock check of M13 (done in 4.1: a current time earlier than the last recorded event is `blocking`, with the difference), since the amortised scrub orders files by `last_verified_at`.

Criterion: adopt a file coming from `prefetch` and reverify it later pointing at the corrupted slice (done in 4.1, on an SRA archive made for the test, `TestAnAdoptedFileThatIsDamagedLaterIsNamedByItsGroup`); export a manifest, corrupt one byte, and the attestation points at the exact index (done in 4.2, `TestAStudyAttestsAgainstItsOwnManifestAndACorruptedGroupIsNamed`); change the release of a reference and the diff of `colligo.lock` shows only that line (done in 4.2, `TestTradingOneReleaseForAnotherChangesOneLineOfTheLock`); a second run over 10 thousand unchanged files within the target of `TESTING.md` §7.1 (done: 0.5 s against 5 s, `TestPerformanceSecondRunOfTenThousandFiles`). Before the release the first three were run on real files and the fourth was measured again (`VALIDATION.md` "`colligo adopt`, the scrub and the attestation").

---

## Slice 5 — Watching the source, GEO, two-phase validation (closed, goes out with Slice 7)

Scope:

- First, before any feature: only the packages that an adapter needs stay public (`model`, `secret`, `logf`, `transport`, `source/*` and `sourcetest`), and the others move to `internal/` (done in 5.1). A public package is an interface to keep, and version 0 is the time to take one back.
- `colligo recheck --upstream`: re-runs the metadata part of the adapters and compares with what was stored. M16 of `RELIABILITY.md` (done in 5.11).
- Credentials, before the first source that takes an API key (`CONFIDENTIALITY.md` §5.4, brought forward from Slice 6): the TOML says where the key is and never holds it; only `transport` opens it, for the hosts its source declares and over https; an end-to-end test looks for a canary key in every output; `gitleaks` in pre-commit; what to do when a key leaks, in `SECURITY.md`. Done: each source declares its hosts, and nothing is asked of another (5.4); no message repeats what came from outside (5.5); `transport` sends a key to its host alone (5.6); the TOML says where the key is, and a canary key is looked for in every output (5.7); each commit is searched for keys before it exists, and `SECURITY.md` says what to do when one leaks (5.8).
- Restricted names, before the first restricted source (brought forward from Slice 6, done in 5.10): a name made from a restricted one is restricted too, and no decision reads what a name prints (`CONFIDENTIALITY.md` §3.1); what is created with it is `0600`, a folder `0700` (§5.2); messages and certificates quote no name of its content (§5.7). A restricted study opens since Slice 6.
- GEO series and samples, opened through the ENA in one request and not by an adapter of their own over the E-utilities (done in 5.12, `DESIGN.md` §3).
- The type of an experiment held to the libraries that its source declares, before the download (done in 5.12). A path for small files, the `Profile` interface and the rules of `tabular` went to `BACKLOG.md`: nothing in this slice needs them.
- The MD5 list that comes with a download, in `check` and in `adopt` (done in 5.12): what the GSA, which has no adapter, and a sequencing center say of the files they send.
- `source/encode/`: the ENCODE portal publishes an MD5 per file and marks files `revoked` or `archived`, the condemnation that `recheck --upstream` (M16) exists for (done in 5.13, with `check`, `get`, `fetch` and `recheck`).
- Integration with Scribo (SPEC §14.1): `input_signals` signals in custody, completeness funnel with `[results]`, scrub prioritised by dependents (done in 5.11).
- Single-cell chemistry declared × observed (M17, done in 5.12). The coherence of the supplementary matrix against the GSMs (M18) went to `BACKLOG.md`: measured on real series, the rule would block at least 15 good matrices of 20 and miss two swapped names.
- Local Phase 1 and remote Phase 2 validation; `discrepancies` with severity; `expected_set_hash` (done early, in 3.6b: `fetch` records it, a changed set is `blocking` with the diff in `discrepancies`, and `status` shows a study that holds more or fewer files than the source declares as incomplete); `status --require-complete`, and an export that refuses an incomplete study (done in 5.11).

Criterion: a fixture in which the run goes from public to suppressed, and one in which an ENCODE file becomes `revoked`, each generate a `blocking` `discrepancy`; 10x v2 data declared as v3 is `blocking`; declaring the wrong type for the pipeline in strict mode; removing a file from the fixture and the study ceasing to be complete.

---

## Slice 6 — Reference, `compat` and the first restricted source (closed, goes out with Slice 7)

The trial on real data of slices 5 and 6 (`VALIDATION.md`) closed the two together. They have no release of their own.

Scope:

- `reference_assets` with assembly, release, `chromosome_naming` and seqcol digest (done).
- `compat/`: comparison by `sorted_name_length_pairs` between FASTA, `.fai`, BAM, VCF; name inclusion for GTF and BED (done).
- The option that takes an adapter from another module (`CONTRIBUTING.md` "Adapter for a private source") (done: `cmd/colligo/study` and `examples/clinic`).
- The full regime of `CONFIDENTIALITY.md`: refusal of loose permissions, sync folder, global sentinel, instrumented dialer, canary (done). The first restricted source is `adopt`, for files that came by the channel of their archive, and an example adapter with invented data; one for dbGaP waits for someone with access to it.
- The changed keys of M8, with `[reference] release` and `assembly` as the ones that are `blocking` (done; the configuration is kept in `study_meta`, so `CONTRACT.md` does not change).

Criterion: a GENCODE FASTA against a VCF with Ensembl contigs returns incompatible with the name diff; declaring the wrong release in the TOML and receiving `fatal`; every invariant of `CONFIDENTIALITY.md` §6 with a passing test (the one of derived files went with them to Slice 7).

---

## Slice 7 — Breadth, minimal derivatives, benchmark and polish (current)

Scope:

- What was wrong or missing in slices 3 to 6 (7.1): a GENCODE release is confirmed by the list of its source and not only by an embedded table; `left_out` takes the id of any source; the verdicts say which files came without a checksum of their source; the documents promise nothing that does not exist, and a test holds them to it.
- `doctor`, the diagnosis of the environment, and `redact-report`, a bug report that is safe to publish (`RELIABILITY.md` §4, `CONFIDENTIALITY.md` §5.12) (done in 7.2).
- `source/ensembl/`, `source/dfam/` and `source/pdb/`, with the `structure` type and the validators of CIF and PDB (done in 7.3).
- `export` in TSV, CSV and JSON with the custody of each row, and derived files registered by `adopt` with their parents (`RELIABILITY.md` M11 and M12) (done in 7.4).
- Parallel decompression of BGZF, and the complete benchmark of silent failures (`TESTING.md` §7, results in `BENCHMARK.md`) (done in 7.5).
- GoDoc, executable examples, a README with a real study, and the trial on real data (done in 7.6; `VALIDATION.md`, "The trial of slice 7").

cBioPortal, FTP and `drs://` were in this scope and went to `BACKLOG.md`.

Criterion:

- `fetch gencode:45`, a release that no embedded table has, exits 0, and a wrong MD5 still stops it (done in 7.1, `TestAReleaseThatColligoHasNoTableOfEndsComplete`).
- A FASTA of GENCODE and a GTF of Ensembl as the parents of one derived file are `fatal` (done in 7.4, `TestAGenomeOfGENCODEAndAnAnnotationOfEnsemblMakeNoFile`).
- `doctor` finds each problem planted for it: a full disk, a synced folder, a PRAGMA that was not obeyed, a clock that is behind (done in 7.2, `TestDoctorSaysWhatIsWrongInAStudy` and the tests of `internal/doctor`).
- `redact-report` and `export` of a restricted study let out none of the names planted in it (done in 7.2 and 7.4, `TestWhatIsPastedInPublicNamesNothingOfTheStudy` and `TestNothingThatARestrictedStudyWritesNamesWhatItHolds`).
- Parallel BGZF gives the same facts byte for byte, and `check` is at least three times faster on 8 processors (done in 7.5, `TestBlocksInflatedInParallelSayWhatTheySayOneAtATime` and `TestPerformanceOfBlocksInParallel`; numbers in `TESTING.md` §7.1). On real files it was 3.0 times faster with reads of 125 bases, 3.4 with long reads and 2.4 with reads of 50 bases.
- Each class of the benchmark that Colligo claims to catch is caught, and `matrix-colswap`, which it does not catch, is in the table as a miss (done in 7.5, `TestEachKindOfDamageIsCaughtAndTheIntactFilesAreNot`).

---

## Data types by version

```
v1 — rnaseq, singlecell, tabular, reference, structure, chipseq, generic
v2 — define according to real use of v1, not on paper now
```

`atacseq`, `methylation` and `wgs` live in `BACKLOG.md`. v1 teaches which types appear in real studies — those are better candidates than the ones that seem important today.

---

## Version milestones

```
v0.x.x — interface under development, may change
v1.0.0 — public interface frozen, strict semver
```

It stays at v0 until the interface is stable and tested in real use. The light door can get its own v0 releases from Slice 1.

**The version comes only from the git tag.** There is no version constant in the code. Each closed slice bumps the minor: Slice 1 → `v0.1.0`, Slice 2 → `v0.2.0`, Slice 3 → `v0.3.0`, Slice 4 → `v0.4.0`, Slices 5, 6 and 7 → `v0.7.0`. A fix published over a release bumps the patch: `v0.1.1`. Between tags, the binary identifies itself by Go's pseudo-version, with date and commit (`v0.0.0-20261029173537-1d27b8e84ac6` before the first tag), and with `+dirty` when it was built with an uncommitted change. `colligo version` and every certificate record version and commit, so that any result points to the exact code that produced it. A build from a release tarball, which has no `.git` and so no VCS stamp (the bioconda recipe), receives the tag's version and commit through `-ldflags -X`; the stamp always wins when it exists, and the code holds no default value.

Tag only from `main` with green CI, annotated, with the release notes taken from `CHANGELOG.md`.

The repository is public since Slice 0. Not out of ideology: developing closed makes the project ineligible for the venues that ask for a public development history, and each closed month is a month that does not count.
