# Colligo — Reliability

Normative document. A catalogue of the silent failure modes and the defence against each.

A silent error is one that interrupts nothing, raises no warning, and produces a plausible result. It is the only class of failure that consumes months of work before being discovered — and sometimes it is discovered by a reviewer, not by you.

The document is organised by failure mode, not by component, because that is how the problem shows up in real life.

---

## 1. Posture: fail closed

`DESIGN.md` says "never silent about problems". The naive implementation of that is to warn and carry on, which in practice produces warnings that nobody reads.

Colligo fails closed. Three severities:

| Severity   | Effect                                                              |
| ---------- | ------------------------------------------------------------------- |
| `fatal`    | Aborts immediately. Partial state saved. No export passes.          |
| `blocking` | Recorded. Other files carry on. The study is **not** left complete. |
| `advisory` | Recorded and printed. Does not affect completeness.                 |

**Strict mode is the default.** In it, any `blocking` still pending at the end of the run produces a non-zero exit code. `--permissive` leaves the exit code at zero (at 5 under `--quick`, see below), but **hides nothing**: the export still marks the study as incomplete and each row still carries its custody state. Permissive changes whether the pipeline stops, never whether the information exists.

### Exit codes

| Code | Meaning                                                                   |
| ---- | ------------------------------------------------------------------------- |
| 0    | Complete and verified                                                     |
| 1    | Usage or configuration error, or another colligo process at work on the same directory or study (nothing was attempted) |
| 2    | `fatal`: integrity, identity, authentication, disk                        |
| 3    | Incomplete: `blocking` pending                                            |
| 4    | Interrupted: cancelled, state saved, resumable                            |
| 5    | `check --quick` or `verify --trust-mtime`: nothing found in what was read, content not read in full |

**Reach of `fatal`.** A failure of the tool itself (known hash vectors, canary) aborts the whole run: nothing else is trustworthy. A `fatal` failure of one file (unreadable, HTML page, checksum that does not match) ends the verification of *that* file; on the light door the others carry on being verified, because there is no state to save and stopping would hide their diagnosis. The exit code is that of the worst severity found.

`--expected` with the same key repeated (case-insensitive, even with the same value) is a usage error, code 1, before any file is read: two values for the same key are ambiguous and letting the last one win would hide a copy error.

`--expected` with a malformed hash is also a usage error, code 1, before any file is read: MD5 has 32 hexadecimal characters, SHA-256 and BLAKE3 have 64, case-insensitive. A malformed expected value is the typist's error, not evidence of a corrupted file, so it never becomes a fatal `checksum_mismatch`.

`--cross-check` writes `colligo.sha256` and `colligo.b3` in the GNU format: if the name has `\` or a line break, the line starts with `\` and the name comes out with `\\` and `\n`, which `sha256sum -c` and `b3sum -c` understand. Each of the two takes the place of an older one whole or not at all, through a temporary file that is always a new one: colligo never writes into a file it finds under that name. A symbolic link to a directory is never followed (avoids cycles with `--recursive`); it comes out as "symbolic link to a directory, not followed" and in `skipped_directory_links` in the JSON, and not as an unrecognised file.

The `5` exists because `colligo check --quick x && pipeline` must not proceed as if the file had been verified: a gzip truncated in the middle passes the quick check. The `0` stays reserved for "complete and verified". A problem found by the quick check still exits `2` or `3`; `--permissive` lowers a `blocking` to `5`, never to `0`.

Codes 3 and 4 are distinct on purpose. `3` means "finished and is wrong". `4` means "did not finish". A script that treats the two the same loses the difference that matters.

---

## 2. Catalogue of failure modes

### M1 — Intact file, but the wrong one

The GTFs of Ensembl 110 and 111 are both valid and pass any checksum. They produce different results. No byte verification detects it.

**Defence.** A reference file has identity beyond the hash: `assembly`, `release`, `source`, `asset_kind`. The pipeline declares what it expects; a divergence is `fatal`, not a warning.

```toml
[reference]
assembly = "GRCh38"
release  = "GENCODE 44"
```

A reference file acquired without a determinable `release` gets `confidence = inferred` and is `blocking`. A reference without provenance is useless for reproducibility — this is exactly the problem that the reference-provenance literature documents.

The declaration is confirmed by the content whenever possible (`colligo identify`): Sequence Collection digest for FASTA, `##description` header for GENCODE GTF, hash against the official list of the release. Confirmed by the content → `confidence = confirmed`. Content that contradicts the declaration → `fatal`. A file with another checksum than the one its release was published with is not confirmed, although the list of today has it (`TestAFileOfAnotherChecksumThanItsReleaseWasPublishedWithIsBlocking`).

**The entry and the revision of a structure (session 7.3).** The PDB publishes no checksum, and two revisions of an entry are both valid files. But the mmCIF says which entry it is, and in which revision, and `fetch` holds it to the ones that it asked for: another entry, another revision or none is `reference_mismatch`, `fatal`, and the file is `invalid`. Test: `TestAStructureThatIsNotTheOneAskedForIsFatal` (`cmd/colligo/internal/heavy`).

**An analysis pins its files** (`colligo lock`, `SPEC.md` §13). The annotation that gave a result is often replaced by the next release under the same name, and both pass every check of content. `colligo.lock`, kept in version control with the analysis, has the bytes of each file and the release that an official checksum confirmed, and `colligo check --lock` holds the files to it: other bytes are `lock_mismatch`, `fatal`; the pinned bytes with a line that says what the content does not are `lock_field_mismatch`, `blocking`, since the line was edited or merged by hand. What the lock says and this version cannot tell from the content is listed as not checked, never passed over. A lock with a line that is not understood is refused whole, because that line may pin a file nobody would check. Tests: `TestTradingOneReleaseForAnotherChangesOneLineOfTheLock` (`cmd/colligo`), `internal/verifier/lock_test.go`, `internal/lockfile/`.

### M2 — The source swapped the file

Same URL, different content. GEO re-uploads supplementary files; the Ensembl FTP reorganises releases.

**Defence.** Capture of `ETag` and `Last-Modified` on the first download, stored in `files`. On every revisit:

- `If-Range` on resume, to detect a swap in the middle.
- Different content at the same URL **never overwrites** a `done` file. A new row is created with `supersedes` pointing to the previous one, both preserved, and the divergence is `blocking`.

Silent replacement is impossible by construction: there is no code path that does a destructive UPDATE on a `done` file.

**What `fetch` does (session 3.6).** The store keeps the declaration each file was recorded with, so a new fetch tells a source that changed from a disk that changed. A file not yet `done` takes the new declaration, which its download is judged against, with an `advisory` discrepancy per changed value. A `done` file keeps its row and is read again against the declaration it was downloaded against: bytes that no longer match it are `RecheckError`, `fatal`, and the file becomes `stale` (§3); bytes that match it but not what the source declares now are `fetch.SwappedError`, `blocking`, with a `blocking` discrepancy per value. `recheck --upstream` finds a swap too, and leaves it open for `fetch` (M16). Tests: `TestADoneFileChangedOnDiskIsStillARecheckErrorWhenTheSourceSwappedItToo`, `TestADoneFileWhoseSourceNowDeclaresWhatItHoldsIsNoSwap`, `TestAFileRedeclaredBeforeItIsDoneIsJudgedAndRecordedByTheNewDeclaration` (`internal/fetch/`), `TestARedeclaredFileThatIsNotDoneTakesTheNewDeclaration` and `TestARedeclaredDoneFileIsNeverWritten` (`internal/store/`).

**The row that supersedes it (session 3.7).** When the bytes of a `done` file pass against the declaration they were downloaded against but not against the one the source makes now, the same `fetch`, in one durable transaction (`store.Run.Supersede`), takes the old row `done → superseded` with an event of its run and creates a new row: `supersedes` points at the old one, its id is `FileIDFor(sample, URL, <old id>)`, its declaration is the new one, and its path is `<experiment dir>/<first 8 hex digits of the new id>/<name>`. The new file is then downloaded in the same run by the same `acquire.Download`, with its own journal, so a killed run resumes it from its verified groups like any file. The old file is never moved, renamed or deleted: a samplesheet, a lock or a result that names it still finds the bytes it used, and its row keeps its root, so Scribo marks every result that used it stale (`CONTRACT.md` §6). The run that finds the swap is `blocking` even when the new file ends `done`, and its message names both paths and says that whatever used the old file must run again. The swap rows (`swapped_*`) are resolved when the new file becomes `done` (`store.Run.MarkVerified`), so the next run can be complete: a `superseded` row counts toward nothing. A second swap supersedes the row that superseded the first, each in its own directory: the row that stands for a sample and URL is always the one no row superseded (`store.Run.SaveFile`). The new file pairs with its mates as if it were beside them (`acquire.File.PairAs`): without that, a superseding R1 in its own directory would leave its pair with the `advisory` `pair_missing` and no `pair_count`, `pair_ids` or `pair_order`, a silent loss of M5 that the first test run of this session showed. Tests: `TestASwappedDoneFileIsSupersededAndTheNewOneDownloadedBesideIt`, `TestTheRunAfterASwapIsCompleteAndTheSetUnchanged`, `TestASecondSwapSupersedesTheFileThatReplacedTheFirst`, `TestASwapWhoseNewFileFailsKeepsItsRowForTheNextRun`, `TestAKilledDownloadOfASwappedFileResumesInItsDirectory` (`internal/fetch/`), `TestASupersededRowKeepsItsPlaceAndTheNewOneStandsForTheURL` (`internal/store/`), `TestASwapIsSupersededInFetchAndListedApartByStatus` (`cmd/colligo/internal/heavy`).

**A revision with a name of its own (session 7.3).** The usual address of an entry of the PDB gives the last revision, under a name that never changes and with no checksum beside it. So `fetch` takes the file that has the revision in its name (`pdb_00004hhb_xyz_v4-3.cif.gz`, SPEC §15). A new revision is then no swap but a change of the set of files (M6): the new file comes beside the old one, nothing is replaced, and the study is not complete until `left_out` says that it goes on without the old one. Test: `TestARevisionOfAnEntryIsAnotherFile` (`cmd/colligo/internal/heavy`).

**Replaced before its download ended.** The swap can also be found by a resume (a new validator or another size). The file is `superseded`, its `.part` is kept, and that run is `blocking`. The next `fetch` records the new file in its place, with its own id and directory and what the source declares then, and downloads it: a file replaced once never keeps its accession, nor the others of the same command, from being fetched. A served size that is not the declared one is not a swap: the file is `failed`, and a new run asks again. Tests: `TestAFileReplacedWhileItDownloadedIsDownloadedByTheNextFetch`, `TestAFileServedWithAnotherSizeIsAskedForAgainUnderTheSameRow` (`internal/fetch/`), `TestAFileReplacedDuringItsDownloadLeavesNoAccessionStuck` (`cmd/colligo/internal/heavy`).

**A file that changes during the read.** Same path, different content, but right under the read itself: a download still in progress, a pipeline stage rewriting the file. `CheckFile` does an `fstat` on the open descriptor before and after the read and compares size, mtime and ctime (with nanoseconds) and inode. Any difference produces `changed_during_read`, `blocking`, mode M2: the hash may describe bytes that never existed together, so the file does not come out `verified`, receives no hashes in the report or certificate, and the remaining assertions are `skipped` because of it. After the read `CheckFile` also does a `stat` by path (a function of `internal/fsaccess`) and compares inode and device with those of the open file: a path that points to another file (`mv new.fastq.gz reads.fastq.gz`, which is how safe downloads end) gives `Observed: replaced`, and a path that disappeared gives `removed`. Outside Linux only size and mtime are compared, and the swap by path is not seen. An in-place overwrite that preserves size, mtime and ctime (a stopped clock, `utimensat` after the write) is not seen.

### M3 — Error page saved as data

The server returns `200` with an HTML error. You are left with a 4 KB `.fastq.gz` that is a web page.

**Defence.** Check of the magic bytes in the first group, before writing the second. If the declared format is gzip, the first two bytes are `1f 8b`. `fatal` for the file, and the `.part` is preserved for inspection.

It costs microseconds and catches a disproportionate number of real failures.

**The wrong file, by name.** The same first bytes name the files people hand to a check by mistake: `NCBI.sra` (`input_sra`), a BGZF whose content starts with `BAM\1` or a `CRAM` file (`input_alignment`) and a ZIP archive (`input_archive`). A SAM header names an alignment too, and is not taken for the `@` of a FASTQ. Each is `blocking`, like the generic `format_unknown` it replaces, so none of them is ever `verified`; the report says what the file is and what to do. Detection is by content: a BAM named `reads.fastq.gz` is still a BAM.

**A page that is data (session 5.12).** A sequencing center sends the report of FastQC, an HTML page, with the reads, and its MD5 list or a lock names it. There, a page whose name ends in `.html` is held by its bytes like any format Colligo does not read, and so is one that `adopt --format html` declares. Under any other name it is still `html_body`, although the MD5 is the one of the list: whoever made the list may have saved the page too. Tests: `TestAnMD5HoldsAFileThatColligoDoesNotRead`, `TestALockPinsAFileColligoCannotRead` (`internal/verifier/`), `TestWhatAnAdoptionEndsIn` (`internal/adopt/`).

**A name that the source got wrong (session 5.12).** The GSA publishes the 94 FASTA of `CRA002013` under names like `CRR075604.fasta.gz`, and they are plain text: the 6 that were read are, and each has the MD5 of the list of the archive. `magic_mismatch` said to download the file again, which brings the same bytes, and hid that the MD5 was right, because a failure skips the checks below it. Now a checksum of the whole file that matches, or the lock that pins it, settles the first bytes, as it settles a missing BGZF end block: `magic_mismatch` passes and says why, the content is checked for what it is, and the name is the `advisory` `extension_mismatch`. The right size is not enough, since a file whose space was reserved before the download has it and holds zeros. Without a checksum the file is `fatal` as before, a web page is `fatal` with the MD5 of the list too, and a download of Colligo still stops at the first group (SPEC §5, step 8). Tests: `TestAFileThatItsSourceNamedGzIsJudgedByItsContent`, `TestAFileThatOnlyItsHashShowsToBeWholeStaysThePinnedOne` (`internal/verifier/`), `TestWhatAnAdoptionEndsIn` (`internal/adopt/`).

### M4 — Truncation that slips through

The worst mode. A cut `.gz` decompresses partially. Many downstream tools accept it without complaint and produce plausible numbers.

**Defence.** Structural validation of the format at the end of every download, **after** the checksum and **before** the rename to the final name. The goal is to verify that the file ends where it should end.

Cost, stated precisely: for BGZF, BAM and CRAM there is an end marker, when the writer adds it, and the verification is cheap. For plain gzip and FASTQ there is none — ISIZE only checks by decompressing everything, and counting lines too. In these formats the validation is a full read of the decompressed content. That is why it happens **once per hash root and validator version** (`DESIGN.md`, "Facts and assertions"), and the same read extracts the counts and IDs used by M5 and M15.

| Format      | Prefix          | End-of-file verification                                                                                                                    |
| ----------- | --------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| gzip        | `1f 8b`         | last member closes; ISIZE matches the decompressed size mod 2^32                                                                            |
| bgzf        | `1f 8b` + XLEN  | contiguous BSIZE chain up to the end; a missing EOF block is the `advisory` `bgzf_eof_missing`                                              |
| fastq / .gz | `@`             | line count a multiple of 4; last record complete; only bases (IUPAC, `.`, `0`–`3`) in a sequence and `!`–`~` in a quality; blank line only after the last record, and then `advisory`; UTF-8 BOM at the start rejected |
| fasta       | `>`             | last line ends in a line break, or something else shows the file is whole (below); no name given to two sequences; `;` comment line rejected; UTF-8 BOM at the start rejected |
| gtf / gff3  | text            | every feature line up to `##FASTA` has 9 tab-separated fields; last line as in fasta; UTF-8 BOM at the start rejected                       |
| cif         | `data_`         | every item has its value, every row of a loop all its columns, every quoted value, text field and save frame its end; the last line is a `#` when that is how the file separates its loops (below); last line as in fasta; UTF-8 BOM at the start rejected |
| pdb         | a record name   | every atom has its three coordinates in columns 31 to 54; the last record is `END` in a file of the archive, which has `REVDAT`, and in one whose last `MODEL` was not closed; last line as in fasta; UTF-8 BOM at the start rejected |

No other format has a validator. BAM and CRAM are recognised and named (`input_alignment`), and what is neither one of them nor of the table is `format_unknown`: VCF, HDF5, RDS and tables. `check` calls none of them `verified`. `adopt` takes them under custody by their hashes, and checks the gzip or the BGZF around them; `fetch` does the same when the source says that the file is of a format without a validator (SPEC §16, "A format that Colligo does not read").

The declared format comes from the source, or from `--format`. Inferred from the extension → `confidence = inferred` and `advisory`.

Structural validation failure → status `invalid`, severity `blocking`. The file never reaches `done`, therefore never counts toward completeness, therefore never leaks into the pipeline as if it were good.

**A BGZF without its end-of-file block is not a structural failure.** The SAM specification says the 28-byte EOF block *should* be written, not that it must, and real writers leave it out: the submitted files of two ENA runs measured for M5 (`VALIDATION.md`, "Mate IDs") have whole blocks up to the last byte, no EOF block, an MD5 equal to the published one, and every block closed at the end of a read. Calling them `invalid` with "download again" was wrong twice: nothing was broken, and a new download gives the same bytes. So the BGZF fact records `eof_block`, and its absence is the `advisory` `bgzf_eof_missing` (M4, exit 0). The cost is stated as it is: when blocks close at read boundaries, a copy cut exactly between two blocks leaves a file whose blocks and reads are all whole, and only the EOF block, or a reference from outside the file, can show the cut. That reference settles it: when a checksum of the whole file (`--expected` or the source's MD5) or the size the source declares matches, `bgzf_eof_missing` passes. A cut anywhere else is still `structure_invalid`: a BSIZE that runs past the end, or a last block whose deflate data, CRC or length does not close. `check --quick` reads the last 64 KiB, the largest a BGZF block can be, and tells the same two cases apart: a last block that inflates whole to its CRC and length is the advisory, any other ending without the EOF block is `structure_invalid`.

**A last line without a line break is judged by what else is known.** A FASTQ says how long its last line is: when the quality is as long as the sequence, the record is whole, and the missing line break is the `advisory` `final_newline_missing`. A FASTA or a GTF says nothing, and a file cut in the middle of a line looks the same, so it is `structure_invalid` unless the container is whole (a gzip whose CRC and length match, a BGZF with its end-of-file block) or a checksum or the declared size of the file matches; then it is the same `advisory`. A structure that shows its own end, by the `END` of a PDB file or the last `#` of a CIF, is whole without the line break, and there is nothing to say of it: every `.pdb` of AlphaFold ends like that.

**The end of a structure (session 7.3).** Neither syntax asks for an end: a CIF or a PDB file cut between two atoms is a valid file with fewer atoms, and a program that reads it says nothing. The writers give one. The Protein Data Bank ends every category of a CIF with a line `#`, and so do most of the programs that write one, and it ends a PDB file with `END`. So a CIF with two loops or more, each of them after a line `#`, has to have a comment as its last line, and a PDB file with a `REVDAT` record, which only the archive writes, has to have `END` as its last record. Without it the file is `structure_invalid`, also with a matching checksum: 327 files of the archive were read, and all of them have it (`VALIDATION.md`, "PDB"). A file of a writer that has neither convention is not held to it, so that a cut exactly between two of its lines is not seen, as in a plain FASTA. Tests: `TestCIFEdgeCases`, `TestPDBEdgeCases` (`internal/format/`), `TestAStructureThatIsCutOrDamagedIsNeverVerified`, `TestAStructureThatShowsItsEndNeedsNoLastLineBreak` (`internal/verifier/`).

**A byte that is no base.** One flipped bit turns `A` into `E` and leaves the length, the count and the names as they were, in a plain FASTQ or in one compressed after the damage. The extractor checks every byte of the sequence and quality lines, and the reason names the byte and its offset. A sequence is written with the IUPAC codes, `.` for a base that was not called and the digits 0 to 3 of colour space; a quality goes from `!` to `~`; a carriage return is accepted only as the last byte of its line. What it cannot see is a flip that turns one base into another (`A` and `C` differ in one bit): only a checksum does.

**A name given to two sequences** (`sequence_name_repeated`, `blocking`): an index finds a sequence by name, so one of the two is lost without a word. The extractor compares the first 1,048,576 different names, by a 16-byte hash of each, so that a long name costs no memory; past that the fact says `capped` and a repetition among the rest is not seen.

**If I had to choose a single defence in this document, it would be this one.**

### M5 — Misaligned R1/R2 pair

Different read counts, or files of different samples paired by mistake. Produces garbage alignment with no error at all.

**Defence.** When both members of a `pair_id` reach validated:

- Identical record count.
- ID of the first and last record compatible after discounting the pair suffix (`/1`, `/2`, ` 1:`, ` 2:`, and the `.1`/`.2` of `fastq-dump --readids`, only in the form `<accession>.<spot>.<1|2>`, such as `SRR001666.1.1`). A trailing `.1` or `.2` outside that form is part of the ID: `SRR1.1` and `SRR1.2` are different spots.
- The same order of every ID, after the same normalisation: the `read_order` fact is the BLAKE3 of all the normalised IDs in file order, each followed by `\n`, computed in the same read with no allocation per record.

Divergence → `blocking` on both files, with `pair_count` (different counts), `pair_ids` (different first or last ID) or `pair_order` (same count and ends, different order in between). Each runs only when the one before passed, so one cause gives one diagnosis. In a study both files keep the status their own read gave them, `done` or `adopted`, and are `invalid` in custody while the finding is open (§3). `--quick` never compares the order: it does not read the file whole.

**Measured before it blocks.** `pair_order` is `blocking` because the normalisation was measured on 35 real pairs of 26 runs (DRR, ERR and SRR, ENA's FASTQ and the submitted files) read by read: zero mismatches between the normalised IDs of the mates, across four header forms (`VALIDATION.md`, "Mate IDs"). A header form that broke it would have made it `advisory` with the cause.

**How pairs are formed.** By name, in the same directory: same stem, `_1`/`_2`, `_R1`/`_R2`, `.R1`/`.R2` or `.1`/`.2`, and the same chunk number (`_001`). `_R1_001` with `_R2_002` do not pair. The dot before `R1` came from the measurement of the mate IDs: 2 of the 9 paired submissions measured were named `sample.R1.fastq.gz` or `sample.R1_001.fq.gz` (`VALIDATION.md`, "Mate IDs"). The GSA names the two reads of a run `CRR042720_f1` and `CRR042720_r2`, and in a few studies `_r1` and `_r2`. These endings form a pair only after the number of a run of the GSA (`CRR` and digits): after any other name, `_r1` and `_r2` number replicates as often as mates, and a pair formed by mistake would be `blocking`. If two files compete for the same mate (for example `s_R1.fastq` and `s_R1.fastq.gz`), no pair is certain and none is judged: each of the three carries `pair_count`, `pair_ids` and `pair_order` with `skipped: true` and `skipped_by: "mate_repeated"`, the text report names them under "Not checked", and the verdict says it has gaps. A path given twice is not a copy: it is one file (SPEC §16, "Input"). A mate in gzip and the other in plain text pair normally.

**The same mate twice.** The names agree when one mate is a copy of the other, because the mate number is left out of the comparison. So when count, ends and order agree, the first 1,000 sequences of the mates are compared by one digest (`read_ends.reads`): equal digests are `pair_same_reads`, `blocking` on both files. Reads with no called base are not compared, and facts of an extractor that did not take the digest leave the check `skipped`.

**Samples numbered `_1` and `_2`.** Replicates carry the names of a pair. When every read of both files says it is the same mate (`/1` after its name or at the end of the header, where the ENA leaves the original one, or `1:N:0:`), the names state no mate (`_R1` does, and so does a run accession before `_1`) and the reads differ, the files get `pair_same_mate`, `advisory`, and are not compared as a pair. Reads that say nothing of their mate are held to the name, and a samplesheet says what the names cannot.

**Missing mate.** A file with a mate suffix (`_R1`, `_2`, `.1`...) whose other mate is not among the files verified receives `pair_missing`, `advisory`, mode M5, with the name of the expected mate. It only fires when the run has more than one file. It also applies to mates in different directories and to `_R1_001` with `_R2_002`, which do not pair.

**In a samplesheet.** `check --samplesheet` applies the same invariant to the mates the samplesheet declares, ignoring the names. The failed assertion carries the column and the line, and when two lines exchanged their `fastq_2` files, `sheet_mates_swapped` names both lines. A row without `fastq_2` is single-end and gets no `pair_missing`.

**What the invariant does not catch.** It compares names; of the sequences, only whether the first 1,000 are the same in both mates. Two mates whose IDs were renumbered by a tool (`seqtk rename`, `rename.sh`), so that both files read `1`, `2`, `3`…, pass whatever reads they hold: files of two runs paired by mistake after a rename look like a pair. The same holds for an ID form that carries no spot identity at all. A file whose reads were reordered together with its mate (both sorted by the same key) is still a valid pair and passes, as it should. A header form whose mate suffix the normalisation does not know would fail `pair_ids` or `pair_order` on a correct pair; none was seen in the measurement, and a new one gets a fixture and a fix.

### M6 — Partial success with exit zero

47 of 50 files downloaded. The pipeline carries on with 47. The result comes out. Nobody notices.

**Defence.** Completeness is a first-class operation, not a manual inspection.

- In `fetch`, `expected_file_count` and `expected_set_hash` are stored (hash of the sorted set of file identities returned by the source).
- A later fetch that produces a different set → `blocking` "source set changed", with the diff in `discrepancies`.
- Completeness = every file of the study in `done`, as its last read left it, **and** a count equal to `expected_file_count` **and** every run that `fetch` recorded still listed by the source (M16) **and** nothing `blocking` open.
- With `[results]` declared and Scribo in the same database, completeness goes up to "processed": every expected result present and not stale (`CONTRACT.md` §7).
- `colligo status --require-complete` exits with 3 if not complete. It is the line that goes at the top of your analysis script.
- Export of an incomplete study **refuses** without `--permissive`.

**What `fetch` and `status` do (session 3.6b).** `fetch` records `expected_file_count` and `expected_set_hash` before it saves the files of an experiment, and a later fetch whose set hashes otherwise is `blocking` `fetch.SourceSetError`, with `source_set_added`, `source_set_removed` (or `source_set_changed`) rows in `discrepancies` (SPEC §16, "`fetch`"). `status` computes completeness as written above: every file that is not `superseded` is `done`, and they are as many as `expected_file_count`. So a file the source removed keeps the study incomplete while its row is there: the study holds more than the source declares, and that is said rather than hidden. Tests: `TestASourceThatChangesItsSetOfFilesIsBlockingWithTheDiff`, `TestAFileDeclaredAgainAfterItWasDroppedIsAChangeOfTheSet` (`internal/fetch/`), `TestTheSetHashIsOfTheSetNotOfTheOrder` (`internal/store/`), `TestAChangedSourceSetIsBlockingInFetchAndLeavesTheStudyIncomplete` (`cmd/colligo/internal/heavy`), `TestASupersededFileCountsNowhere`, `TestAStudyWithFewerFilesThanTheSourceDeclaredIsIncomplete` (`internal/custody/`).

**Up to the results (session 5.11).** The 47 of 50 can also be the samples that came out of the pipeline, or 50 results of which three were made from a file that its source swapped since. With `[results]` in the configuration, `status` counts the samples whose record in that table has a value in every field and none stale, says of each other one what it lacks, and the study is not complete while there is one (SPEC §14.1). A field name that the table does not have is said and never read: SQLite takes a quoted name that is no column for a text, which would pass for a value. Tests: `TestAStudyIsCompleteOnlyWithTheResultsOfEverySample`, `TestAResultIsStaleWhenAnInputOfItNoLongerHolds`, `TestAResultIsStaleThroughTheResultsItWasMadeFrom` (`internal/custody/`), `TestTheEdgesThatScriboWroteAreRead`, `TestATableThatCannotHoldTheResultsIsNamed` (`internal/store/`), `TestStatusGoesUpToTheResultsThatTheConfigurationNames` (`cmd/colligo/internal/heavy`).

**Files that no adapter declares (session 5.12).** An archive without an adapter, such as the GSA, and a sequencing center say what they sent in a list of MD5. `check --md5sum` holds the files to it, and a file that the list names and that is not there is `fatal`, with its line. `md5sum -c` does as much for a list of its own form. It finds no file of a list of the GSA, whose names are paths of its server, and it says nothing of what the bytes hold: the lost mate, the reads that were cut before the file was submitted. When the files are given one by one, the list may name more than them, and the report says how many: the exit code is of the files given. Tests: `TestTheLineOfAFileThatIsNotThereIsNamed`, `TestOnlyTheFilesGivenAreComparedAndWhatTheListLeavesOutIsSaid` (`internal/verifier/`), `TestTheFilesOfAnArchiveAreComparedWithItsListWhereverTheyAre`, `TestTheTwoReadsOfARunAreComparedAlthoughTheListIsRightAboutBoth` (`cmd/colligo`).

**The set is of identities (session 3.7).** A member of the set is a file's identity, its sample and URL (`store.IdentityFor`), not its row: a row that supersedes another under the same URL (M2) has another `files.id` and is the same member. The study's side of the comparison is its rows that are not `superseded`, each by its identity. The identity is the id the first row of a URL always had (`FileIDFor(sample, URL, "")`), so the `expected_set_hash` of a study fetched before this session is unchanged and its first `fetch` after the update sees no change. Tests: `TestTheRunAfterASwapIsCompleteAndTheSetUnchanged` (`internal/fetch/`), `TestTheSourceSetIsOfIdentitiesSoASupersedingRowChangesNothing` (`internal/store/`).

**A run without files (session 3.7).** A run the source declares with no file to download, an ENA run without `fastq_ftp`, is one of the 50: the files of the other runs being done is not the study being complete. In `get`, `acquire.Result.Empty` lists such runs, the result is never complete, the exit code is 3 (0 with `--permissive`), and the run is left out of the samplesheet and the lock with `the source lists no FASTQ file to download`. Before, a study of one such run and one with files ended exit 0 and wrote both. `fetch` judges through `acquire`, so its experiment is not complete either (`fetch.Result.Empty`), and it records a `blocking` discrepancy `run_without_files` with the run in `declared`, once while it is open, resolved by the first `fetch` whose source lists a file for the run; that `fetch` sees the file as new to the set and is `blocking` for it, so the run after it can be complete. A run the source stops declaring keeps its row open, as a removed file keeps the study incomplete, until the configuration leaves it out (below). `status` counts samples, not only files: every sample recorded has its line, `0 → 0 → 0` for one without any file (a sample whose rows are all `superseded` had a file), an experiment with such a sample is not complete, its line says which, and the open `run_without_files` rows are listed; before, the same study was `COMPLETE AND VERIFIED` and the run did not appear. Tests: `TestARunWithoutFilesIsBlockingAndLeftOutOfTheSamplesheet` (`internal/acquire/`), `TestGetNamesARunWithoutFilesAndPromisesItNoResume` (`cmd/colligo`), `TestARunWithoutFilesInAStudyKeepsFetchIncompleteUntilTheSourceListsOne`, `TestAStudyWithASampleWithoutFilesIsIncompleteInStatusAndSaysWhy` (`cmd/colligo/internal/heavy`).

**A set that stays smaller (session 5.11).** The comparison with the last fetch alone forgets: the first `fetch` after a run vanished was `blocking`, recorded the smaller set, and the next ones ended exit 0 with `every file is done and verified` over a study that still held the files of the run. So the difference is measured at every `fetch` against what the study holds, each one keeps one row open while it lasts, and `fetch` is `blocking` while the source does not list a run or a file of the study. A `fetch` killed after it recorded a new set and before it recorded its files hid what the source had added; the next one now says it. Tests: `TestAFileTheSourceDroppedStaysOpenOnceUntilItIsDeclaredAgain`, `TestAnAddedFileIsOpenUntilTheStudyHoldsIt`, `TestAFetchKilledBeforeItRecordedItsFilesFindsNoneAddedAfterIt` (`internal/store/`), `TestAFileThatARunNoLongerDeclaresKeepsEveryFetchIncomplete` (`internal/fetch/`), `TestAFileThatARunNoLongerDeclaresIsSaidByEveryFetchAndByStatus` (`cmd/colligo/internal/heavy`).

**A smaller set, accepted (session 5.11).** A study that lost a run for good has to go on without it, and until it could say so its choice was between an exit code that always fails and `--permissive`, which lets everything else pass too. `left_out` in `[experiments.<accession>]` is that decision, written where the analysis is versioned, one run or file at a time and never without a reason (SPEC §16, "What the study goes without"). It does not make the 47 of 50 whole: the experiment is complete, and every place that says so says what is missing and why (`fetch`, `status`, `lock`, the manifest, and `attest` to who receives it). Nothing is removed from the disk. A file that the source still declares cannot be left out, since a pair without a mate or a run without half of its bases would pass for whole, and an entry is of one run, so the next run that is withdrawn blocks as the first did. Tests: `TestWhatTheConfigurationLeavesOutIsNoDifferenceOfTheSource`, `TestAFileTheSourceDroppedCanBeLeftOutByItsName`, `TestARunLeftOutIsNotCondemnedByItsWithdrawal` (`internal/store/`), `TestAStudyIsCompleteWithoutTheRunThatTheConfigurationLeavesOut` (`internal/fetch/`), `TestWhatIsLeftOutIsNamedAndCountsNowhere`, `TestAManifestSaysWhatTheStudyGoesWithoutAndWhy` (`internal/custody/`), `TestEveryCommandSaysWhatTheConfigurationLeavesOutAndWhy` (`cmd/colligo/internal/heavy`).

**A record that cannot be used (session 4.9).** A row of the source with a count that is not a number, or a run listed twice, cannot be judged, so its run is left out of what the source declares. `expected_file_count` is then right for a study that lacks a run: before, `fetch` ended with exit 3 and no reason, and `status` called the study `COMPLETE AND VERIFIED`. `fetch` names the record and keeps a `blocking` row `source_row_rejected` open until a `fetch` whose answer does not have it, and an experiment with one is never complete. Tests: `TestARejectedRecordIsOpenOnceUntilItsExperimentIsFetchedWithoutIt` (`internal/store/`), `TestAnExperimentWithARecordThatCouldNotBeUsedIsIncomplete` (`internal/custody/`), `TestAStudyWithARecordThatCouldNotBeUsedIsNeverComplete` (`cmd/colligo/internal/heavy`).

**One meaning of complete, for the line at the top of a script (session 5.11).** `fetch` and `status` did not mean the same by it. After a check that failed (M5, M15) or a run that was suppressed, `fetch` ended with exit 3 and called the study incomplete, and `status` called it `COMPLETE`, with the number of files that had failed; its JSON said `"complete": true` even with a file gone from its path. A script cannot stop on that. Now a study is complete when it has every file its source declares, each one as its last read left it, and nothing `blocking` is open (SPEC §16, "`status`", has every reason it may not be). `status --require-complete` exits 3 when it is not, `[study] mode = "permissive"` included, and says the reason, with the command that settles it when there is one. It still reads no content: a damage that keeps the `stat` is for `verify` to find, and a read older than the window is said without failing the script, because it is no evidence against the file. Tests: `TestAStudyIsCompleteOnlyWithEveryFileAsItWasReadAndNothingBlocking`, `TestAStudyIsAsCompleteAsEachOfItsExperiments` (`internal/custody/`), `TestAScriptStopsAtAStudyThatIsNotComplete`, `TestASetThatTheSourceChangedIsCompleteOnceItWasAskedAgain` (`cmd/colligo/internal/heavy`).

**An export of part of a study (session 5.11).** The manifest is where 47 of 50 travels: who receives 47 files and a manifest of 47 runs `attest`, reads that 47 of 47 conform, and has no way to see that three are missing. So `manifest export` writes nothing while the study is not complete, exit 3, and says why. With `--permissive` it writes, and the manifest carries the reason of each experiment in `incomplete[]`, which `attest` says to who receives it. A `fatal` finding is exit 2 with or without the flag, as in `lock` and `get`, so a script that exports never goes on over a damaged file; the manifest that `--permissive` wrote names the damage by the custody of the file. A study that only `adopt` made is exported, since what it lacks is a count and not a file, and the manifest says that nobody counted. Tests: `TestAManifestSaysWhyTheStudyWasNotComplete` (`internal/custody/`), `TestAManifestSaysWhichFilesNoLongerHaveTheTrustOfTheStudy`, `TestAManifestOfAStudyWithADamageIsNeverAnExportThatPassed` (`cmd/colligo/internal/heavy`).

### M7 — Interrupted run, forgotten

Ctrl+C, three days pass, you come back and forgot that partial state was left.

**Defence.** `tool_runs` records start, end and exit code. A run without an end record is an interrupted one. On opening the database, **without being asked**, Colligo reports: when it was, how many files were left outside `done`, and the exact command to resume.

**An `adopt` that stopped** is reported with the files it did not read, and always, even when it read them all: the mates may not have been compared. It has no exact command to give, since the arguments of a run are not recorded (`CONFIDENTIALITY.md`), so it says to run the same one again, which reads only what is left. A scrub that was killed is not reported by the files it did not read: it never promised to read them all. Tests: `TestAKilledAdoptIsReportedWithTheFilesItDidNotRead`, `TestAKilledScrubCountsNoFileItHadNoRoomFor` (`internal/store/`), `TestAnInterruptedAdoptIsReportedWithHowToGoOn` (`cmd/colligo/internal/heavy`).

**The light door sees it too.** A file whose name ends in `.part` is `input_partial`, `blocking`, in a `check` of the file or of its folder: what is missing is the rest of the download, and the advice is to run it again.

**A run still going is not a killed one.** A run without an end record may simply not have ended yet. The lock of the study (SPEC §5) tells the two apart: while a process holds it, `status` says that the run started at that time is still running and gives no command to resume it, and a second `fetch` or `verify` stops with exit 1. Tests: `TestAStatusRunsWhileAFetchHoldsTheStudyAndSaysItIsRunning` (`internal/store/`), `TestWhileAFetchRunsNoOtherOneStartsAndStatusSaysSo` (`cmd/colligo/internal/heavy`).

**What the store does (session 3.6).** `store.Open` reads the last row of `tool_runs` that Colligo wrote for a `fetch` or a `verify` (the command is in `step`). When it has no `ended_at`, because the process was killed, or ended with exit 4, because it was interrupted, and some file of the study is outside `done`, `Store.Interrupted` returns when that run started, whether it was killed or interrupted, how many files are outside `done` and the experiments they belong to. A `status` run in between does not hide it, and `status` reports it too, with the command that resumes it (`TestStatusReportsAnInterruptedFetch`); the next `fetch` or `verify` that ends does. Tests: `TestAKilledFetchIsReportedOnTheNextOpening`, `TestAnInterruptedFetchIsReportedUntilAFetchEnds`, `TestNothingIsReportedWhenEveryFileIsDone`.

**A `verify` interrupted (session 3.6b).** Every file can be `done` after a `verify` stops halfway, and what was forgotten is then the files it never read. When the last such run is a `verify` that never ended or ended with exit 4, `Store.Interrupted` also counts the files under custody whose `last_verified_at` is older than its start (`NotVerified`), and reports it when that count is above 0 even if every file is `done`; `verify` and `fetch` print `N files under custody were not verified by it` and `to resume: colligo verify --config …`. Tests: `TestAKilledVerifyIsReportedWithTheDoneFilesItDidNotRead` (`internal/store/`), `TestAnInterruptedVerifyIsReportedWithTheCommandThatResumesIt` (`cmd/colligo/internal/heavy`).

**Stale and superseded files (session 3.7).** A file left outside `done` is counted by what moves it. `NotDone` counts the files a `fetch` would move; a `stale` file is counted apart (`Stale`), because neither `fetch` nor `verify` repairs it, and the message says so: it stays where it is, and removing it lets `fetch` download it again. A `superseded` file counts nowhere. After a `verify`, files not done are named as what `fetch` downloads, and the `to resume` line appears only when the command it names would resume something. Tests: `TestAnInterruptionCountsStaleFilesApartAndSupersededOnesNowhere` (`internal/store/`), `TestAnInterruptedVerifyTellsWhatToDoWithStaleFilesAndFilesNotDone` (`cmd/colligo/internal/heavy`).

**What `colligo fetch` does with it.** Each experiment of the interruption carries its source, so `fetch` prints, on stderr and before it starts, when the run began, whether it was killed or interrupted, how many files are not done and the command that resumes them, with the `--config` and `--db` it was given, each argument quoted for the shell: `to resume: colligo fetch --config colligo.toml ena:PRJEB12345 gencode:44`. The resume itself is the store journal (SPEC §5): a child process (the test binary) is killed with SIGKILL after the first group of a file is verified, and the next `fetch` reports it, asks for the bytes after that group, and ends with the MD5 the source declares. Tests: `TestAKilledFetchResumesWithTheSourceChecksum` (`internal/fetch/`), `TestAnInterruptedFetchIsReportedWithTheCommandThatResumesIt` and `TestTheResumeCommandQuotesWhatTheShellWouldSplit` (`cmd/colligo/internal/heavy`).

### M8 — Config changed between runs

Half the collection acquired with one set of parameters, half with another. Silent and insidious.

**Defence.** `tool_runs.config_hash` — canonical hash of the effective configuration, after precedence is resolved. A change of hash for the same study → `advisory` on opening, listing which keys changed. A change in a key that affects integrity → `blocking`.

**What `fetch` and `adopt` do (session 6.1).** Those two put files in a study, so they compare. A run keeps its canonical configuration once, in `study_meta` (`configuration:<config_hash>`), so `tool_runs` says with which one each run was made and no table of `CONTRACT.md` changes. The next `fetch` or `adopt` compares its own with the one of the last that recorded something of a file or ended without a fatal failure: a run refused for its reference changed nothing, and its mistake does not become what the study was made with. The keys that changed are named on stderr, never their values. Left out are what only changes the speed (`[download]`, `[verify]`, `rate_limit`), the section of a source or of an experiment that is new, and `[results]`, which only `status` reads.

`[reference] release` or `assembly`, once declared and then changed or taken off, is `blocking`: exit 3, nothing recorded, since the study would hold files made for two references. `--permissive` goes on, says so, and the new one is the one compared from then on. The size of a group and the version of an extractor are not configuration: the first is fixed, and a fact carries the second (SPEC §7). A study of an older version kept only the hash, so its first run compares nothing. Tests: `TestTheKeysThatChangedAreNamedAndNeverTheirValues` (`internal/config`), `TestAChangeOfTheDeclaredReferenceStopsAStudyUntilItIsAccepted` (`cmd/colligo/internal/heavy`).

### M9 — Bug in the tool itself

If the hash computation has an error, everything "verifies" and everything is wrong. No internal defence reaches that, because the defence uses the faulty code.

**Layered defence.**

1. **Known vectors at start-up.** Official vectors of BLAKE3, MD5 and SHA-256 run before any hash is trusted, each on inputs of several blocks too, since the processor runs other code for them. Failure → `fatal`, tool or environment suspect. Costs microseconds.
2. **Canary.** Each study has a 128 KiB canary file of deterministic content and known hash, verified on every run through the same code path as the real files. If the canary fails, the problem is the environment or the tool, not the data — and the message says so, so that you do not go hunting for corruption where there is none. It is `.colligo-canary`, beside the database: written when it is not there and never written over, read by every command that records a run (`status` records none), exit 2 when it differs. Its root and MD5 are in the code, computed with another implementation of BLAKE3.
3. **External cross-verification.** `colligo check --cross-check` emits files in the format of `sha256sum` and `b3sum`, for you to check with a tool that is not ours. In the test suite, when `b3sum` is on the PATH, the hashes are compared against it.
4. **Independent certificate verifier.** `tools/verify_cert.py` recomputes hashes and counts without Colligo code and checks the certificate (SPEC §13). It runs in the suite over the whole synthetic corpus.
5. **Second implementation of the extractor, when it exists.** If the Rust accelerator of `DESIGN.md` enters, its facts and those of the Go extractor are compared byte for byte in the suite, and `check --cross-extract` runs both on the same file in production. Divergence → `fatal` with both values, and the message points at the tool, not the data.

Two independent implementations of the critical check is the only real defence against a bug in the check.

### M10 — Disk space exhausted midway

`statfs` before starting is not enough: another process can consume the disk during a transfer of hours.

**Defence.** Pre-check with a 5% margin beyond the expected size. `ENOSPC` during a write is `fatal`, but the error path **writes the safe offset before aborting** — that is what makes "partial data has value" true under the failure that most threatens partial data. Space re-check every 1 GiB transferred, with a warning at 95% usage.

**What `get` does (session 3.5).** `downloader.SpaceGuard` holds what the run still has to write: the declared size of each file without a final name, less what its `.part` already holds, so a resumed study asks only for what is missing. Before the first request, free space (`statfs`, the blocks an unprivileged user may write) below that need plus 5% is `LowSpaceError`, exit 2, and nothing is requested. During the download, each time the bytes written cross a multiple of 1 GiB, the guard compares free space with what is still to write plus 5%; too little ends the download through the `ENOSPC` path (`LowSpaceError` unwraps to `syscall.ENOSPC`), so the safe offset is committed before the error propagates, and the verified groups stay for the next run once space is freed. Above 95% use, one warning per run. Where the system cannot tell the free space (not Linux today), one warning, and `ENOSPC` itself remains the defence. Tests: `TestSpaceCheckWantsWhatRemainsWithAFivePercentMargin`, `TestSpaceRecheckEndsTheDownloadBeforeTheDiskFillsAndKeepsWhatWasVerified`, `TestNotEnoughSpaceStopsBeforeAnyRequest` and `TestSpaceAlreadyDownloadedIsNotAskedForAgain`.

**A folder that takes no download (session 7.2).** A `.part` takes its final name when the whole file has arrived and was verified, so a filesystem that cannot do it in one step, or a folder that became read-only, was found after hours. `get` and `fetch` now make, write, sync, rename and remove a small file there (`fsaccess.Probe`) after the check of the free space and before the first request: a step that fails is `DiskError`, exit 2, and its message says which. When every file is already in place nothing is tried, so a study on a full disk can still be read again. Test: `TestAFolderThatRefusesAFileStopsBeforeAnyRequest`.

**What a study without room says (session 5.11).** A full disk stops the database too, and then the run cannot be recorded, whatever it found. `status`, `verify`, `adopt` and `recheck` end with exit 2 and `✗ FAILED  the run could not finish or be recorded in the study`, and the reason is on stderr. Before, the first three blamed a file that was as it should be, and `recheck` said `✓ NOTHING CHANGED` with exit 2. Test: `TestNoVerdictBlamesAFileWhenTheStudyCannotRecordTheRun` (`cmd/colligo/internal/heavy`).

### M11 — Divergent chromosome convention

UCSC/GENCODE's `chr1` against Ensembl's `1`. If the conventions do not match between genome and annotation, quantification fails silently: no error, only wrong numbers.

**Defence.** `chromosome_naming` is first-class metadata of every reference asset, detected by sampling the file; `fetch` records it for each file of a GENCODE release (session 6.1, `TestAFileOfAnotherChecksumThanItsReleaseWasPublishedWithIsBlocking`), and the manifest carries it. Registration of a derived artifact whose parents diverge in convention → `fatal`, with nothing recorded (`adopt.NamingError`; `TestAGenomeOfGENCODEAndAnAnnotationOfEnsemblMakeNoFile`, `cmd/colligo/internal/heavy`). Colligo **never converts automatically**; converting silently is creating the error one is trying to avoid.

Generalisation: `colligo compat` compares the coordinate system of heterogeneous files by the `sorted_name_length_pairs` digest of the Sequence Collections standard, and returns the name diff when they do not match. Name convention is the visible case; a divergent length with the same name — a different build — is the invisible case that the lengths also catch. The command compares names and lengths one by one, so that it can also judge a file with part of the sequences, or with no lengths (SPEC §16, "`compat`"). Tests: `TestTextGolden` (`compat-does-not-fit`) and `internal/compat`.

### M12 — Derived artifact without provenance

A GTF merged from GENCODE with Dfam was not downloaded, it was built. If you do not know which version of each parent went in, the result is not reproducible — and the absence is invisible.

**Defence.** `derived_files` and `derived_parents`. Every derivative records parents, builder tool, its version and the hash of the parameters. A derivative without a registered parent is `blocking`. The manifest exports the complete tree.

`colligo adopt --derived-from` registers one (session 7.4, SPEC §6). A parent has to be more than registered: the study answers for it as its last read left it, or nothing is recorded (`adopt.ParentError`), and `--permissive` does not change that. `status` says when a parent was replaced by its source, or left out of the study, after the derivative was made. The manifest gives each parent with its root, also one that the study checks no more. Tests: `TestAFileIsMadeOnlyFromWhatTheStudyAnswersFor`, `TestHowAFileWasMadeIsNeverRewritten` (`internal/adopt/`), `TestADerivedFileIsOutOfDateWithWhatItWasMadeFrom`, `TestAManifestSaysWhatEachFileMadeHereWasMadeFrom` (`internal/custody/`).

### M13 — Wrong clock

Timestamps are the backbone of the audit. A wrong clock corrupts the order of events without corrupting a single byte.

**Defence.** Every timestamp in UTC. When a `fetch`, an `adopt`, a `verify` or a `recheck` begins, if the current time is earlier than the last recorded event, `blocking` with the difference (`store.ClockError`, exit 3) and nothing written. Without NTP, Colligo at least detects the inconsistency.

The last event is the end of the last such run, or, for one that was killed, its last row of `file_events` or its start. A clock that was wrong in an earlier run and is right now looks the same from here, so `--permissive` begins anyway and says so on stderr; the events it writes are then the last ones. `status` writes no event and never refuses: it says that the clock is behind and shows the study. A read dated after now would keep its file inside the window for as long as the clock was wrong, so `status` shows the file as `stale` and a scrub reads it before the others. Tests: `TestAClockBehindTheLastEventStopsARunBeforeItWrites`, `TestTheClockIsComparedWithEveryStepThatRecordsWhatAStudyHolds` (`internal/store/`), `TestAClockThatIsBehindStopsEveryCommandThatWrites` (`cmd/colligo/internal/heavy`), `TestAReadDatedAfterNowIsNotTrustedAndIsTheFirstOfAScrub` (`internal/custody/`).

### M14 — Rotten fixture

The source changed the response format; your suite stays green because it tests against the capture from two years ago.

**Defence.** A weekly drift job, separate from the PR CI, that repeats the request of every recorded fixture against the real API and opens an issue on divergence; it never rewrites a fixture. It compares the structure Colligo reads and the values it uses, so a run of a fixture that the archive suppressed, or whose counts or MD5 changed, is caught as well as a renamed column. A source that does not answer is a failure of the job, never drift, and a moved or extra column is only a note: both would otherwise be alarms that teach people to ignore the issue. Detail in `TESTING.md` §3. The recorded `MD5SUMS` of GENCODE releases 44 and M33 run in the same job (session 3.6): a published release whose `MD5SUMS` changed in any byte, or whose annotation, genome or transcripts changed MD5 or disappeared, is drift. What says that a run was withdrawn (M16) is a list that nobody documents, too large and too new each day for a fixture, so the job asks about five known runs instead (session 5.11): two that were withdrawn, and three that must not be taken for withdrawn.

### M15 — Valid content, but smaller than the source declared

Documented case: an extraction with `fastq-dump` produced a read 2 with 1 bp instead of 98, finished with code 0, and the resulting FASTQ is structurally valid. There is no source MD5 for a locally extracted file, the structure passes, and the error only appears in trimming or alignment — when it appears.

**Defence.** ENA publishes `read_count` and `base_count` per run. The read that validates the FASTQ structure already decompresses everything, so it counts reads and bases at no additional cost. The observed count is compared against the declared one; divergence → `blocking`, with both numbers in `discrepancies`.

The two declared numbers are not equally reliable. Measured on 27 real Illumina runs from DDBJ, NCBI and ENA submissions, 52 files (2026-10-30):

- `base_count` equals the sum of the bases of every file of the run in 27 of 27 runs, whatever the label and the number of files.
- `read_count` has no single meaning, and the `library_layout` label does not predict which one holds:

| Run | Label | Files | `read_count` | Reads per file | It is |
|---|---|---|---|---|---|
| DRR021374 | PAIRED | 2 | 13767 | 13767, 13767 | each file |
| ERR12477684 | PAIRED | 2 | 3524 | 1762, 1762 | sum of the files |
| ERR5060520 | SINGLE | 2 | 8014 | 4007, 4007 | sum of the files |
| ERR5514981 | SINGLE | 3 | 4923 | 7, 2458, 2458 | sum of the files |
| SRR10663037 | PAIRED | 3 | 12859 | 1, 12858, 12858 | the pair count plus the unpaired file |

So the rule is not "R1 plus R2 equals `read_count`": that raises a false `blocking` on ordinary paired runs, and a check that cries wolf teaches users to ignore it. Nor does the label choose the reading. The rule is:

1. `base_count` is the blocking comparison, against the bases of every file listed for the run. Divergence → `blocking` `count_mismatch`. This is what catches the shortened read 2.
2. `read_count` is checked against the three readings seen above: each file, the sum of the files, the pair count plus the unpaired files. A match passes. When `base_count` holds and no reading matches, the content agrees with the declared bases and only the metadata field is unexplained: `advisory`, never `blocking`. When `base_count` fails, the run is `blocking` whatever `read_count` says. When the source declares no `base_count`, see "A source without bases", below.
3. `layout_mismatch`, `advisory`, when the label says single and the files form a pair (`pair_count` and `pair_ids`): the data is intact, the label is wrong, and a pipeline that trusts the label would treat the mates as two samples. A label that says paired for files that form no confirmed pair is not judged, because Colligo does not check for interleaved files, and the report says so (`skipped_by: "no_pair"`, a line under "Not checked", and a verdict with gaps). In the table, ERR5060520 and ERR5514981 (whose `_1` and `_2` are a pair next to an unpaired file) both get it.

`colligo check --source ena:<accession>` applies this rule at the light door (SPEC §16). The bases are compared once per run, when every file of the run was read; a file of a run that fails gets `source_run_failed`, so it never reads `verified`. A count the source left empty is reported as not declared and skipped, never compared as zero.

**A source without bases (session 5.13).** ENCODE publishes the reads of each file and no bases, and a few runs of the ENA have an empty `base_count`. Rule 1 then has nothing to compare, and rule 2 alone let an extracted FASTQ that was cut pass with an `advisory` that called its content intact. So the reads decide there: when none of the three readings holds, `count_mismatch` is `blocking`, with the reads. The MD5 of every file is as good as its bases, so files that all have the one published leave the count an unexplained field of the metadata, as before. A mate cut to one base per read keeps its count, and for that one only `mate_collapsed`, below, speaks. Tests: `TestSourceReadCountDecidesWhenNothingElseVouchesForTheContent`, `TestAShortMateIsStillSaidWhenOnlyTheReadsWereCounted` (`internal/verifier/`).

A renamed download is not a false alarm: the local file is linked to the declared one by its computed MD5 and size when no name matches, and the report says it was linked by content (`linked_by: "md5"`). The link comes after the name and never replaces it, and two candidates are `source_file_ambiguous`, not a guess. What it cannot link is a file that was both renamed and decompressed, whose name and MD5 both fail to match: it stays `source_file_missing` (blocking) for the declared file and `source_file_unlisted` for the local one. That is an incomplete-looking run for intact data, the price of not trusting a name or a hash that the content cannot support; the user restores the name or checks the compressed original.

**Without a source.** `check` with no `--source` cannot compare bases, and a read 2 cut to one base per read passes the structure and pair checks. The advisory `mate_collapsed` (never blocking) covers the extreme case. Measured on 20 real ENA pairs (2026-11-01), including seven single-cell designs:

| Quantity | Legitimate pairs | The M15 case |
|---|---|---|
| shortest mate, mean bases per read | 17 (SRR27469745, SRR27469746) | 1 |
| lowest ratio of the shorter to the longer mate | 0.162 | 0.008 |

The advisory fires when one mate averages fewer than 4 bases per read **and** less than 5% of the other mate; both must hold. Against the measured extremes that is 4.2 times below the shortest legitimate mate and 3.2 times below the lowest legitimate ratio. A barcode or index mate is at least 6 to 8 bases, so no known design is under the limit. It does not catch a mate shortened by half; `--source` does. When `--source` compared the bases of a run, the precise blocking comparison stands and the advisory is dropped. If the source declares no `base_count`, it stays.


Trying several readings of `read_count` is safe because it is not the blocking comparison: with `base_count` independent and blocking, a coincidental match cannot let a shortened run through. Without `base_count` one could: a pair whose two mates were both cut to half passes when the source declares the reads of one of them. ENCODE declares the reads of each file, and Colligo adds them up, so there the count that matches is the sum of the files.

The sample is small: Illumina only, the smallest runs of each label and file count, no long reads. The adapter records every run whose `read_count` no reading explains as a new fixture instead of widening the rule silently.

Regression fixtures are the recorded metadata responses of the runs above, not the files.

It is the cheapest defence per real failure caught in this catalogue: zero extra reading, one metadata query that fetch already makes.

### M16 — The source condemned the data after you downloaded it

A run can be withdrawn after the download. Permanent suppression is for data considered incorrect with no prospect of correction. The pipeline keeps working: nothing on the disk changes, so no local verification detects it, and the ENA takes the run out of its answers without a word (`DESIGN.md` §3, "The source also changes").

**Defence.** `colligo recheck --upstream` re-runs the metadata part of the adapters and compares with what the study holds: record status, set of files, published checksums. Suppressed run → `blocking`. Published checksum that the file does not have → `blocking`, until a `fetch` supersedes the file (M2). A source that last answered longer ago than `[upstream] recheck_window`, 30 days by default → `advisory` in `status`.

At the light door, `colligo check --source` applies the status part at the moment of the check: a run whose status is not `public` is `source_status`, `blocking`, and no file of it is `verified`. The status of a run that the ENA no longer lists comes from the archive that withdrew it; when it cannot be asked, `source_accession_unlisted` says so, because a run that is not listed is not known to be public. `fetch` applies it at each fetch, and keeps the finding on the files of the run (§3).

**A run that vanished from a study (session 5.11).** A withdrawn run is a run that the answer no longer has, so its status never arrives. Before, `fetch` was `blocking` once for the set and then passed; when it was the only run, `fetch` ended with "accession not found" and `status` said `COMPLETE AND VERIFIED`; in both, `source_status` stayed `public`, and Scribo had nothing to warn of. Now each run that `fetch` recorded is looked for in every answer, and the archives are asked about the missing ones (SPEC §16, "`fetch`"). The word goes to `source_status`, the files of the run are `invalid`, and the study is incomplete until the source lists the run again or the configuration leaves it out (M6). Only an answer of the source takes the word back: `adopt`, which asks nobody, reads a file again and leaves it (`TestAnAdoptionKeepsWhatTheSourceSaidOfTheRun`, `internal/store/`). Tests: `TestARunThatVanishedKeepsEveryFetchIncomplete`, `TestAStudyWhoseOnlyRunVanishedIsNotAFailureOfTheSource`, `TestTheWordOfAWithdrawnRunIsKeptWhenTheArchiveIsOutOfReach` (`internal/fetch/`), `TestARunTheSourceListsNoMoreIsOpenOnceWithWhatIsKnownOfIt` (`internal/store/`), `TestAnExperimentWithARunTheSourceListsNoMoreIsIncomplete` (`internal/custody/`), `TestARunWithdrawnAfterTheDownloadIsSaidByEveryFetchAndByStatus` (`cmd/colligo/internal/heavy`).

**A reference that its source withdrew (session 7.3).** A release and an entry of the PDB are withdrawn too: 6,149 entries were by 2026-12-26, most of them because a better one took their place. The search for what the study holds looked at runs alone, and a reference is recorded with another role. So `recheck` and `fetch` said "not found", exit 2, as of a mistyped number, and `status` went on saying `COMPLETE AND VERIFIED`. Now whatever a `fetch` recorded is looked for, and the PDB is asked what became of its entry: 1HHB is `obsolete, replaced by 4HHB`. Tests: `TestAReferenceThatItsSourceNoLongerListsIsNoticed`, `TestAnEntryThatAnotherReplacedLeavesTheStudyIncomplete` (`cmd/colligo/internal/heavy`), `TestOnlyWhatAFetchRecordedIsHeld` (`internal/store/`).

**A source that goes on listing what it condemned (session 5.13).** ENCODE does not hide a file that it revoked: the file stays in the answer, with its status, and so does one that it archived. By its definitions, a revoked file was found to be wrong or far below the standards after its release, and an archived one is superfluous or outdated with nothing wrong in it. The adapter sets both aside (SPEC §15), so a new study takes neither, and `source_runs_set_aside`, `advisory`, says which there are. A run that the study has, or whose file is among the ones checked, comes back to be judged (`internal/upstream`). Revoked is `source_status`, `blocking`, as a run that the ENA suppressed. Archived is `source_archived`, `advisory`: `fetch` and `recheck` say it each time, and it leaves no row in the study, which has nothing to decide. Tests: `TestAFileThatThePortalRevokesIsABlockingDiscrepancy`, `TestARunThatThePortalArchivesStaysInTheStudyAndIsSaidToBeArchived`, `TestAFirstFetchSaysWhichRunsTheSourceSetsAsideAndTakesNone`, `TestARunThatTheSourceDeletedIsNamedWithNoWordOfAnArchive` (`internal/fetch/`).

**Asked without a download (session 5.11).** `fetch` finds all of this, but it also downloads what is new, and it reads a file whose declaration changed. `recheck --upstream` is the same code up to the point where it would touch a file (SPEC §16, "`recheck`"), so the two leave the same rows in the study, and the test that says so compares them over twelve changes of a source. A swap is found by the digests the study kept of the last read, and it is no reason to doubt the file: its custody stays, and its experiment is incomplete. What only a read can tell is not judged. A study that nobody asks about again looks as well as one that was asked yesterday, so `status` says when the last answer of a source is older than `recheck_window`. Tests: `TestARecheckRecordsWhatAFetchWouldAndTouchesNoFile`, `TestARecheckFindsASwappedFileAndOnlyAFetchReplacesIt`, `TestAFetchThatCannotReadAFileKeepsTheSwapThatARecheckFound`, `TestARecheckNeedsTheDigestsOnlyOfAFileDeclaredAnew` (`internal/fetch/`), `TestASwapIsOpenOnceUntilAFileJudgedHasWhatTheSourceDeclares` (`internal/store/`), `TestAnExperimentWithAFileTheSourceSwappedIsIncomplete`, `TestAnExperimentIsDueARecheckWhenItsSourceWasAskedTooLongAgo` (`internal/custody/`), `TestARecheckSaysWhatTheSourceChangedAndStatusSaysItAfter`, `TestARecheckAsksOnlyWhatAFetchRecorded`, `TestStatusSaysThatASourceWasAskedTooLongAgoUntilItAnswersAgain` (`cmd/colligo/internal/heavy`).

### M17 — Library or single-cell chemistry declared wrong

A study is called by one name and holds several kinds of library. Of 175 series of GEO with RNA-Seq runs, 20 also had another kind, such as ATAC-seq or Hi-C (measured on 2026-12-25). Whoever downloads the series for one pipeline gives it the runs of the other. The aligner accepts them, and the numbers of those samples look like the ones of a poor library.

**Defence.** The type that the configuration gives to an experiment is compared with the library strategy and the library source that the source declares for each run: a run of another kind is `library_mismatch`, `blocking`, and nothing of the experiment is downloaded until the type is corrected or the run is left out (session 5.12; SPEC §16, "The type of an experiment"). Only what the source names counts: `OTHER` and an empty label contradict nothing. The label can be the one that is wrong (12 of the runs measured were `ATAC-seq` of a `TRANSCRIPTOMIC` material), so the type `generic` compares nothing. Without a type nothing is compared, and the light door has none. A section that no command finds would turn the defence off in silence, so its accession may be in any letter case. One with a wrong number is the section of another experiment, and no command says yet that the study does not have it. Tests: `TestATypeIsContradictedOnlyByWhatTheSourceNames` (`internal/library/`), `TestARunIsHeldToTheTypeThatTheStudyDeclares` (`internal/verifier/`), `TestNothingIsDownloadedOfAnExperimentThatHoldsAnotherLibraryThanItsType`, `TestAPermissiveFetchDownloadsWhatContradictsTheTypeAndCondemnsNoFile`, `TestARecheckHoldsTheRunsToTheTypeThatIsDeclaredNow` (`internal/fetch/`), `TestFetchSaysThatARunIsNotOfTheTypeAndDownloadsNothing`, `TestTheSectionOfAnExperimentHoldsInAnyLetterCase` (`cmd/colligo/internal/heavy`).

**The chemistry.** Declaring 10x v3 for v2 data, or the other way round, is a common metadata error: of 42 studies whose protocol names the 3' kit v2 or v3, and whose barcodes tell which one it was, 5 name the wrong one (measured on 2026-12-25). The pipeline runs, cuts the UMI in the wrong place, looks for the barcodes in the wrong whitelist, and the result comes out plausible and worse. And the read with the barcodes may not be there at all: when it was deposited as technical, the ENA makes no FASTQ file of it.

**Defence.** The study declares the kit, `chemistry`, and `fetch` holds each run to it (session 5.12; SPEC §16, "The chemistry of an experiment"). A run whose source does not list both reads is `barcode_read_missing`, before anything is downloaded. Then the `barcode` fact of read 1 tells how long the UMI is, by its length (26 bases in 10x v2, 28 in v3) and by where the T that follow the UMI begin, since read 1 is often longer than it needs to be. A kit with another UMI is `chemistry_mismatch`. Both are `blocking`, and hold the experiment back as a wrong type does. Over the first reads of 76 public runs the rule finds 4 of the 5 wrong protocols and accuses none of the 37 right ones; 14 runs do not show their UMI, and the output says that the chemistry is not confirmed. Cell Ranger detects the chemistry by itself, but inside the pipeline; here the divergence appears earlier, against what the study declares. An adopted file is not compared. Tests: `TestAChemistrySaysHowLongItsUMIIs` (`internal/library/`), `TestReadOneIsHeldToTheChemistryThatTheStudyDeclares`, `TestARunOf10xNeedsBothReads`, `TestTheChemistryIsNotJudgedWithoutReadOne` (`internal/verifier/`), `TestARunOfAnotherChemistryIsFoundWhenItsReadsArriveAndHoldsTheExperiment`, `TestNothingIsDownloadedOfAChemistryWhoseRunsHaveOnlyOneRead`, `TestARecheckHoldsTheRunsToTheChemistryByWhatTheStudyKept`, `TestAReadOneThatTheSourceSwappedIsJudgedByWhatItHoldsNow` (`internal/fetch/`), `TestFetchSaysThatARunIsNotOfTheChemistryUntilItIsCorrected`, `TestAChemistryThatTheReadsDoNotShowIsNotConfirmed` (`cmd/colligo/internal/heavy`).

### M18 — GEO matrix incoherent with GEO itself

A supplementary count file with swapped columns, missing samples, column names that do not correspond to the GSMs, or gene IDs from a namespace incompatible with the declared genome. The matrix is a valid TSV; nothing breaks.

**Defence.** None: this mode is not covered, and the work is in `BACKLOG.md`, "Count matrices of a GEO series". The rule planned here, that the columns are the samples of the study and cover them all, was measured on real series before it was written. It would block at least 15 good matrices of 20, and it would let two swapped names through, since both are valid. `adopt` keeps the file by its hashes, so it does not change without a word.

### M19 — The same data deposited twice

Two runs with identical content, or read from the same flowcell and lane, enter as distinct replicates in a meta-analysis and inflate the evidence.

**Defence.** Facts are indexed by the hash root, so identical content across accessions shows up at no cost: `advisory` listing the accessions. The `read_header` fact (instrument, run, flowcell, lane) points to the subtler suspicion — different files from the same lane declared as different samples — also as `advisory`, because there are legitimate designs that produce this.

**In a study.** `status` lists each root that files under custody of two or more samples share, with their paths, samples and experiments, and `adopt` does so for the files it was given (`custody.Duplicates`). Two files of one sample are not listed, nor is a reference, since two releases may well publish the same file. The comparison of flowcell and lane is not built. Tests: `TestOnlyOneContentUnderTwoAccessionsIsADuplicate` (`internal/custody/`), `TestTheSameContentUnderTwoSamplesIsSaid` (`internal/adopt/`).

**Two numbers for the same reads in one experiment (session 5.13).** ENCODE may archive a file and list another with the same reads in its place: of the 1,380 archived FASTQ files of its live experiments, 168 have the library, the end and the count of reads of a released one (2026-12-25). The bytes differ, so the root does not tell. A study that has the first run gets the second beside it at the next `fetch`, and a pipeline that takes both counts every read twice, without an error. The adapter names the newer run in `ReplacedBy` when the portal links the two, or when they have the same library and count. With both in the declaration, `source_run_replaced` is `blocking`, and `fetch` downloads nothing of the experiment until one of the two is in `left_out`. Which one stays is for the study to say, since neither is wrong; a first `fetch` takes only the new one. Tests: `TestARunAndTheOneInItsPlaceAreNotBothTaken`, `TestAPermissiveFetchTakesTheRunInThePlaceOfAnArchivedOneToo` (`internal/fetch/`), `TestAMisdeclaredRunStaysOpenUntilItIsFoundNoMore` (`internal/store/`).

**In a samplesheet.** The same root listed twice is `blocking`, not `advisory`, because a pipeline reads the samplesheet literally: `sheet_duplicate_row` for one sample listed twice with the same files, `sheet_shared_file` for the same content under two samples or as both mates of one line. Lines of one sample with different files are lanes and are not flagged.

### M20 — A crash in the middle of a write leaves a state that lies

Power goes out, the job is killed by the scheduler, the disk vanishes. If the order of the writes is wrong, the resumption finds a file with a final name that was never verified, a group marked `verified` whose content did not reach the disk, or an event in the database without the corresponding file.

**Two-layer defence.**

1. **Formal model.** `spec/resume.tla` specifies the resume protocol, the rename and the state machine in TLA+, and TLC checks it in CI (`TESTING.md` §6.2). In no sequence of power losses, killed processes, full disks, failed `fsync`s, damage to the `.part` between runs, server responses and swaps at the source does a file get its final name without its assertions, is a group left `verified` without an `fsync` of the content it covers, or does the diary claim what the disk does not hold. With bounded crashes and a cooperative server, the file always reaches `done`.
2. **Crash at any point.** The suite enumerates each write, `fsync` and `rename` of a `get` and of a `fetch`, kills the process at each one, resumes, and checks the invariants of the model. `TESTING.md` §6.1.

**Mandatory order, derived from the model.** The diary is the database in `fetch` and the state file next to the data in `get`. Each rule names, in parentheses, the defence of the model that a mutant in `spec/mutants/` turns off; TLC finds a counterexample for every one of them.

1. Create the `.part`, then `fsync` its directory, once per session, before the first group is marked `verified`: a `.part` whose directory entry is lost takes its synced groups with it (`DirFsyncAfterCreate`).
2. Write a group's bytes, `fsync` the `.part`, and only then commit the group `verified` with its CV (`FsyncBeforeVerified`). The captured `etag` goes in the same commit or an earlier one.
3. A failed `fsync` ends the session: no group written since the last successful `fsync` is ever marked `verified`, because a failed `fsync` may drop the dirty pages and a later one that succeeds does not write them again (`AbortOnFsyncError`). The rule holds for every connection of the file, not only for the one whose `fsync` failed.
4. `ENOSPC`, and any other error that ends the session, first commits every group whose bytes were synced (`SafeOffsetBeforeENOSPC`, M10).
5. A restart reconciles against the disk before trusting the diary: it rereads the groups marked `verified`, keeps the longest contiguous prefix whose content matches its CV, and sends the rest back to `pending`, including a group that another connection verified after a gap (`ReconcileAgainstDisk`).
6. A commit that sends a group back to `pending` (the reconciliation, a checksum that does not match, a group that diverges during validation) is durable before the truncation or the rewrite it allows (`DurableWithdrawal`).
7. `downloading → verifying` only when every group is `verified` in the diary, not when the bytes have arrived (`VerifyingAfterAllVerified`), and through `verifying` even when the source declares no checksum, because the root from the CVs is still checked there (`VerifyEvenWithoutChecksum`).
8. On a match of the root and the declared checksums, `verifying → validating` is committed durably before the rename, so that a final name never survives a power loss that the diary cannot explain (`DurableApprovalBeforeRename`). On a mismatch, every group goes back to `pending`: a checksum of the whole file does not say which group is wrong.
9. Rename the `.part` only after every assertion passed (`AssertionsBeforeRename`), then `fsync` the directory, then commit `done` (`DirFsyncBeforeDone`).
10. A restart that finds `validating` and the final name in place validates the file under the final name before it syncs the directory and commits `done`: that the name exists is a `stat`, and a `stat` never stands in for reading the bytes (DESIGN, "Comparing `stat` is not verifying"). The extra read happens only after a crash between the rename and the commit of `done` (`FinishRenamedFile`; without it the protocol stops, which the liveness check catches).
11. Only a `206` under the captured validator is written. A `200` is never a continuation, and it spends the whole budget of attempts at once, so the file goes `failed → abandoned` without asking a server that does not resume again; the `.part` keeps its verified groups (`RejectRangeIgnored`); a `412`, or a different validator, is `superseded` and nothing is written (`SupersedeOnNewValidator`).
12. Events are only appended (`AppendOnlyEvents`), each one a transition of SPEC §4, and a `done` file is never written again: new content at the same URL is `done → superseded` (`NeverOverwriteDone`).
13. An attempt that moved the safe offset forward sets the count of attempts back to 0: only attempts in a row that verified no new group of the contiguous prefix lead to `abandoned` ("partial data has value"). A run whose every cut verified a new group never gives up (`ResetBudgetOnProgress`, checked under `ProgressingSpec`).
14. A new run resumes an `abandoned` file from its verified groups, `abandoned → retrying` with a fresh count, so the progress of an abandoned file is never stranded (`ReviveAbandoned`; without it a file abandoned once never reaches `done`, which the liveness check of `FailingSpec` catches).
15. An attempt over several connections ends only after the last one stopped writing: the failure is recorded, and the next attempt truncates or writes, only then. A write still on its way would land on a group the next attempt had already verified (`StopEveryConnection`).

Every other commit may stay lazy. Losing a commit that adds a claim (a group `verified`, a status moving forward) on a power loss only withdraws a claim the disk still holds, and the next run redoes the work.

**Premises the code must guarantee.** The model assumes them and cannot detect their violation. This list is the checklist of sessions 3.4 (`get`, the state file) and 3.6 (`fetch`, the database).

- **One session at a time.** The model has one session. The chaining value of a group comes from the bytes the session received and wrote, so it holds only while no other process writes the same `.part` or commits to the same diary.

- **Atomic diary commit.** A commit is all or nothing and survives a killed process. Any SQLite transaction does. The state file of `get` is written to a temporary file, synced, renamed over the old one, and its directory synced.
- **Durable commits where the order asks for them.** SQLite in WAL mode with `synchronous=NORMAL` (`CONTRACT.md` §2) keeps a commit across a crash of the process but can roll the last ones back on a power loss. The commits of rules 6 and 8 must be durable when they return, without changing the opening of `CONTRACT.md` §2 (a checkpoint, for example, syncs the WAL first); 3.6 picks the mechanism and measures it.
- **Atomic rename on one filesystem.** After a crash, `rename(2)` of the `.part` over the final name leaves one name or the other, never both or neither; it holds only when both are on the same filesystem (SPEC §17, tried before each download and by `doctor`), and the new name is durable only after an `fsync` of the directory. Creating the `.part` is a directory operation as well.
- **The final name holds only what the protocol renamed there.** The model has a single file, so it cannot see another file already at the final path: an earlier download, or a file the user put there. Rule 10 reads the file under the final name for this reason; what `get` and `fetch` do when the final path already exists before a download is for 3.4 and 3.6 to decide.
- **The `.part` holds only what the protocol wrote there.** The model has one `.part`, its own. The code must not take for it, or cut, a partial file another program left under that name.
- **`fsync` semantics.** A successful `fsync` of the `.part` makes durable everything written to it before the call, truncation included. A failed one leaves unknown which writes reached the disk. A disk whose write cache ignores a flush breaks this premise; the reconciliation of rule 5 limits the damage, it does not remove it.
- **A checksum, or a validator that changes with the content.** When the source declares no checksum of the whole file, its `ETag` or `Last-Modified` must change whenever the content does. The model shows a server that serves new content under the old validator, for a source with no checksum, producing a final file mixed from two versions that no check sees; with a checksum, the mismatch is caught and every group goes back to `pending`.

A source without a checksum also leaves the end user with less: the file that came whole and the one that the server cut before announcing its size are the same to every check of bytes. The verdicts of `fetch`, `status`, `manifest export` and `attest` say how many files that is (SPEC §16, "A source without a checksum"; `TestAStudySaysWhichFilesItsSourcePublishesNoChecksumFor`). A sum of 16 bits, which is all that Ensembl publishes, finds a file cut short and lets 1 damaged file in 65,536 through: it is compared, and the verdict says that too (`TestAStudySaysHowLittleASumOf16BitsIs`).

Inside these premises the diary never claims what the disk does not hold, so the reconciliation of rule 5 finds nothing to withdraw: the model checked with no damage between runs passes with it turned off. It exists for what lies outside them: a `.part` damaged or truncated between runs, a database restored from a backup, a disk that loses a flushed write.

**What each premise became in `get` (`internal/downloader/`, `internal/fsaccess/`).** Session 3.6 fills in the same list for `fetch`.

- **One session at a time.** `acquire.Hold` locks the directory before the first read and until `get` returns (SPEC §5). A second `get` ends with `acquire.BusyError`. Test: `TestASecondGetInTheSameDirectoryIsRefusedAndTheFirstArrivesWhole`. A program that is not Colligo can still write there, and a filesystem without locks gives only a warning.

- **Atomic diary commit.** `downloader.StateFile` writes `<name>.colligo.json.tmp`, a new file each time (`fsaccess.FS.Create`), checks for a short write, syncs it, renames it over the old file with `fsaccess.FS.Replace`, and syncs the directory. `Load` reads strict JSON (no unknown field, nothing after the object, every event a transition of SPEC §4), so a state file that does not parse is a fatal `JournalError`, never a fresh start. `TestStateFileCommitIsAtomicAtEveryCrashPoint` kills each step of a commit and reads back the old state or the new one.
- **Durable commits where the order asks for them.** Every commit of the state file is durable, so `Lazy` and `Durable` (the `downloader.Durability` passed to `Journal.Commit`) behave the same in `get`. The distinction is kept in the interface for the database of 3.6.
- **Atomic rename on one filesystem.** The `.part` sits next to the final name (`<name>.part`), so both are on one filesystem by construction. The directory is synced after the `.part` is opened, once per session (rule 1, `session.download`), and after the rename (rule 9).
- **The final name holds only what the protocol renamed there.** `get` never writes over a file it did not rename. A final path that already exists when the download is still `pending` ends with `FinalExistsError` (blocking) before any request. The rename is `fsaccess.FS.Rename`, which refuses to replace (`renameat2(RENAME_NOREPLACE)` on Linux, a check and then `rename(2)` elsewhere), so a file that appears at the final path during the download also ends with `FinalExistsError`, and the journal stays `validating`. A file that only exists under the final name is never taken for `done`: rule 10 reads it again. Nor is a journal that says `done`: a new run reads the file under the final name again and checks it against the journal's groups, the declared checksums and the assertions before reporting it (`downloader.RecheckError` when it no longer matches), and downloads it again under a new journal when it is gone. A journal `stale`, which `verify` left when the bytes stopped matching, is never repaired by `fetch`: while the file is there nothing is read, requested, written or deleted (`downloader.StaleError`, `fatal`, which says to remove the file to download it again); once it is removed, it is downloaded under a new journal.
- **The `.part` holds only what the protocol wrote there.** The `.part` is created after the durable commit of `queued → downloading`, in `get` and in `fetch`, so a `.part` with content beside a journal still `queued` is not Colligo's: `PartExistsError`, `blocking`, and nothing is read, cut or requested. Tests: `TestAPartialFileOfAnotherProgramIsNeverCut`, `TestAPartIsCreatedOnlyAfterADurableCommitSaysSo`.
- **`fsync` semantics.** `session.syncGroup` syncs the `.part` and then commits the group, one group at a time whatever the connection it came over. A failed sync returns a fatal `DiskError` that ends the session: no connection commits a group after it (`TestAFailedFsyncStopsTheCommitsOfEveryConnection`), and the session commits the groups synced before it as the safe offset. Nothing in `get` can detect a write cache that lies; reconciliation limits the damage.
- **A checksum, or a validator that changes with the content.** A strong `ETag`, or else `Last-Modified`, is the validator. A weak `ETag` never is. A source with neither a checksum nor a validator is never resumed: reconciliation drops every group, truncates the `.part` to zero, and the download starts again from byte 0. Each group is still `fsync`ed and committed, so a crash leaves a state that does not lie, but no group of an earlier session is trusted.

The `internal/downloader/` suite runs these rules through the crash harness of `TESTING.md` §6.1 and through one test for each fault of `CONVENTIONS.md` (short write, failed `fsync`, `ENOSPC`, failed rename, failed truncate), all on `fsfake.Mem`. That simulated disk keeps the two levels of the model, the page cache and what survives a power loss.

**What each premise became in `fetch` (`internal/store/`).**

- **One session at a time.** `store.BeginRun` locks the study for `fetch` and `verify`, and `fetch` locks the directory of each experiment as `get` does, which covers two databases in one root and a `get` into the directory of a study. The lock files are never the database or its `-wal` and `-shm`: closing a second descriptor of those would drop the locks SQLite holds on them.

- **Atomic diary commit.** Each commit of the journal is an event of the writer goroutine and lands in one SQLite transaction; the worker gets the acknowledgement only after the transaction committed, so an acknowledged commit survives a killed process. Several commits of one batch share a transaction, which is still all or nothing.
- **Durable commits where the order asks for them.** A `Durable` commit (rules 6 and 8) closes its batch and, after the transaction, is made durable without touching the PRAGMAs of `CONTRACT.md` §2: in `WAL`, an `fsync` of the `-wal` file, which is what `synchronous=FULL` would add; in both modes, an `fsync` of the directory of the database, which in `DELETE` is what `synchronous=EXTRA` would add. A failed sync is a `store.WriteError` and ends the run. A reader never delays or stops a commit. Measured cost per durable commit on btrfs: 11.7–11.8 ms in `WAL`, 43–46 ms in `DELETE` (SPEC §8). `TestADurableCommitSurvivesAPowerLossAndALazyOneMayNot` stands for a power loss, in both modes, by copying the files of the study at the moment of the sync; `TestADurableCommitDoesNotWaitForAReader` and `TestACommitThatCannotBeMadeDurableStopsTheRun` cover the rest.
- **The diary holds what the disk is checked against.** The chaining values of the verified groups are rows of `file_groups`, and a resume still reads the `.part` again and compares it with them before any request; the store never stands for the disk. `TestADownloadInterruptedResumesFromTheGroupsInTheStore` interrupts a real download through the store, reopens the database in a new run, and requires the request to start at the byte after the verified group and the final MD5 of the source.
- **Crash at any point.** `internal/fetch/crash_test.go` runs the rules through the crash harness of `TESTING.md` §6.1, over the operations on the files and the commits of the database together.
- **Events are only appended.** `State.Succeeds` refuses, in the state file and in the store alike, a commit that would drop or change an event already committed; a new journal over a file whose bytes are gone appends a marker instead of deleting the history. Both journals pass `internal/journaltest`.

---

## 3. Visible custody

Per-file custody state, always available and always exported:

| State        | Meaning                                                                                      |
| ------------ | -------------------------------------------------------------------------------------------- |
| `verified`   | Content read and checked, within the scrub window. The `stat` gate never produces this state |
| `stale`      | Was checked before; window expired or baseline changed                                       |
| `unverified` | Never checked by content                                                                     |
| `invalid`    | Check failed; diverging groups or failed assertion known                                     |
| `adopted`    | Under custody, with no origin checksum to cross against                                      |
| `suspect`    | Added to any state: Scribo observed, after the pipeline, an incoherent result for this input |

Every export carries `custody_state`, `last_verified_at` and `verified_fraction` per row, plus a `.custody.json` sidecar with the study summary. Whoever consumes the TSV downstream sees the state in the file they are already reading, without needing to query the database. `colligo export` writes it (session 7.4, SPEC §16), and the column `incomplete` says beside each file why its experiment was not complete. Tests: `TestATableSaysTheSameOfEachFileInEveryFormat`, `TestATableReplacesOnlyWhatAnExportWrote` (`internal/manifest/`), `TestATableHasARowForEachFileOfTheStudy`, `TestATableOfAStudyThatIsNotCompleteSaysSoInEachRow` (`cmd/colligo/internal/heavy`).

**What `status` derives (session 3.6b).** The custody state is a function computed by `custody.Status` each time, never a column: `invalid` for a file whose status is `stale` (`verify` found its groups or root diverging) or `invalid`, or with a failed check open, found by a `verify`, an `adopt` or a `fetch`; `unverified` for a file neither `done` nor `adopted`, or never read by content; `stale` for one of those gone, whose `stat` differs from the baseline of its last read, or whose last read is older than `[verify] scrub_window` or dated after now; `adopted` for the others that came without a checksum, and `verified` otherwise. The window only classifies: what reads the files before it expires is `verify --scrub`, run often enough for the size of the collection (SPEC §7). Tests: `internal/custody/status_test.go`, `cmd/colligo/internal/heavy/status_test.go` (SPEC §16, "`status`").

**What the pipeline showed (session 5.11).** A file can be byte for byte what its source published and still be of the wrong sample, or of another organism, and no read of it tells. The results do, and Scribo leaves what it saw as a signal on the content (`CONTRACT.md` §3). `status` now says it: a `suspect` file keeps its custody and is listed with the source and the numbers of the signal, and one whose results are of another individual than the declared is `invalid`, as after any other check that failed, so its study is not complete, and no lock pins it. The signal goes with the content and not with the name, and Colligo writes nothing (SPEC §14.1). Tests: `TestASuspectFileKeepsItsCustodyAndItsStudyComplete`, `TestAFileOfAnotherIndividualIsInvalidWhateverConfirmedIt`, `TestNoLockPinsAFileOfAnotherIndividual`, `TestASignalIsAboutTheContentThatWasRead`, `TestAManifestCarriesTheSignalsOnAFileWithoutTheirDetail` (`internal/custody/`), `TestTheSignalThatScriboWroteIsRead`, `TestTheSignalsOnAContentAreTheLastOfEachSource` (`internal/store/`), `TestStatusSaysWhatScriboObservedOfAFileAfterThePipeline` (`cmd/colligo/internal/heavy`).

**A damage is not said once (session 4.5).** A nightly `verify` that found a damage named it that night and never again: a `stale` file is not read twice, and the `stat` of a file that failed a check equals its baseline. The job turned green with the damage still there, and only `status` went on saying it. Each `verify` now gives again, without another read, what an earlier one found and nothing repaired, at its severity (SPEC §7). Tests: `TestADamagedFileFailsEveryVerifyUntilItIsRepaired`, `TestAFailedCheckFailsEveryVerifyUntilAReadPasses` (`internal/custody/`), `TestVerifyFailsEveryNightUntilFetchRepairsTheFile` (`cmd/colligo/internal/heavy`).

**What a fetch finds stays in the study (session 4.9).** A `fetch` judges what no read of one file can: the pair (M5), the bases of a run against the source (M15), its status there (M16). A study that failed one with every file `done` ended with exit 3 and no reason, and `status` called it `COMPLETE AND VERIFIED`. Each failed check is now named by `fetch` and open on the files it condemns, which are `invalid`, until a `fetch` passes them (SPEC §16, "`fetch`"). Tests: `TestTheRunThatFailsIsInTheStudyWithBothNumbersOnItsOwnFiles`, `TestASwapThatBreaksAPairIsFoundInTheFilesTheStudyHoldsNow` (`internal/fetch/`), `TestAFetchReplacesOnlyWhatAFetchFoundInTheFilesItJudged` (`internal/store/`), `TestOnlyACheckThatFailedAgainstTheSourceMakesTheFileInvalid` (`internal/custody/`), `TestFetchNamesWhatKeepsTheStudyIncomplete`, `TestWhatFetchFoundInARunStaysInTheStudyUntilAFetchPasses` (`cmd/colligo/internal/heavy`).

**A damage that a `fetch` sees is a damage (session 4.10).** A `fetch` reads every `done` file again. One that a disk had changed ended with exit 2 and stayed `done`, so `status` went on saying `COMPLETE AND VERIFIED`, a gated `verify` found nothing, since a rotten disk changes no `stat`, and the results that used the file stayed current for Scribo (`CONTRACT.md` §6). `fetch` now takes it to `stale`, as `verify` does. Tests: `TestADoneFileThatChangedOnDiskIsStaleUntilItIsDownloadedAgain`, `TestAnInterruptedFetchKeepsTheChangeItSaw`, `TestAChangeIsForgottenAsSoonAsTheFileIsDownloadedAgain`, `TestADoneFileWithTheContentVerifiedThatFailsACheckKeepsItsStatus` (`internal/fetch/`), `TestADamageThatAFetchSeesIsInTheStudyUntilTheFileIsDownloadedAgain` (`cmd/colligo/internal/heavy`).

`adopted` deserves a note: an adopted file that came without a published checksum has **internal** integrity guaranteed from the moment of adoption, but Colligo cannot claim that it arrived correct. The distinction is recorded instead of being dissolved.

---

## 4. `colligo doctor`

Environment diagnosis (session 7.2, SPEC §16 "`doctor`"). It runs when it is asked. What would waste a long transfer, the free space and a folder where a file cannot take its final name, `get` and `fetch` try by themselves before the first request.

- Free space against the queue's expected size
- Permissions of database, WAL, SHM and directory
- Path inside a cloud-sync directory
- SQLite version and effective PRAGMAs (reads back, does not assume the SET worked)
- Known hash vectors
- Study canary
- Clock sanity
- Presence of a credential per configured source — **presence only**, never the value
- Previous interrupted run
- `.part` and final file on the same filesystem: a file takes its final name in the folder in one step
- Connectivity and effective limit per source

Readable output and `--json`. Zero identifiers, so that it can be pasted in public.

---

## 5. Precedence of the defences

When defences disagree, this is the order. It exists so that there is no doubt in the implementation.

1. Known hash vectors — if they fail, nothing else is trustworthy
2. Study canary
3. Clock sanity
4. Permissions and classification
5. File identity (assembly, release, ETag, file stable during the read)
6. Source checksum
7. BLAKE3 tree
8. Structural format validation
9. Pair invariants
10. Count declared by the source
11. Declared chemistry
12. Completeness of the set
13. Record status at the source
