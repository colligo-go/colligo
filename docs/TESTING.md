# Colligo — Testing

Normative document. What guarantees that a contributor's hidden bug does not reach the user.

Premise: human review does not scale and is not reliable for API parsing logic that nobody but the author knows. What scales is a suite that the contributor's code must **pass**, not one that they must write.

---

## 1. Adapter conformance

The core publishes `sourcetest`. The contributor does not write the invariant tests.

```go
func TestConformance(t *testing.T) {
    sourcetest.Run(t, sourcetest.Case{
        New:          func(net transport.Transport) source.Source { return gencode.New(gencode.WithTransport(net)) },
        Found:        "44",
        FoundBody:    recorded,
        NotFound:     "99",
        NotFoundBody: empty,
        ContentType:  "text/plain",
    })
}
```

`sourcetest.Run` asserts the table below, and the contributor cannot turn any of it off. One row waits for what it checks: the roles for `Profile`. The sentinel is checked when the case names one: `Sentinel` is a value of `FoundBody` that the adapter has no use for, such as the name of a patient.

| Invariant                      | Verification                                                              |
| ------------------------------ | ------------------------------------------------------------------------- |
| One way to the source          | no answer without a request to the transport given; `http.DefaultTransport` replaced by one that fails the test |
| Declared hosts                 | every request and every file listed is on a host of `Hosts()`             |
| Cancellation respected         | ctx cancelled before the call → `context.Canceled`, no sample, no request |
| Determinism                    | the same answers → the same value, from four calls at the same time and from a second adapter |
| Rate limit honoured            | not the adapter's: `transport` spaces the requests of every source, under a fake clock in its own tests |
| Valid roles                    | every `Sample.Role` ∈ `Profile.ValidRoles()` (with `Profile`, `BACKLOG.md`) |
| Safe name                      | each hostile name below, in the place of the one of a file in the recorded answer → no panic, and no name that leads to another folder; what is left the core refuses (`fsaccess.CheckFileName`). When the adapter makes the names, as the one of the PDB does, the hostile one takes the place of what it makes them from (`MadeFrom`) |
| Correct typed errors           | 401, a 429 above the cap and a 503 after every retry → still reachable with `errors.As`; any failure of the transport → `model.SourceError`; an accession that the source does not have, in an empty answer or as a 404 → `model.NotFoundError` |
| Raw persisted before the parse | a parse that fails still leaves an audit trail                            |
| No goroutine leak              | `goleak` at the end of each rule                                          |
| No disk write                  | the working folder, `HOME`, `TMPDIR` and the XDG folders moved to an empty one, which stays empty |
| No access to `Store`           | guaranteed by the signature; the adapter does not receive a `Store`       |
| No query printed               | nothing the adapter returns prints the query of an address, which may carry a credential |
| Sentinel does not leak         | sentinel value in the fixture; grep over all that the adapter returns but `Raw` |
| Declared format is known       | `Artifact.Format` ∈ the `internal/format/` registry                                |
| Declared counts coherent       | `ReadCount`, `BaseCount` ≥ 0; `BaseCount` ≥ `ReadCount` when both present |
| Metadata without download      | `Fetch` never asks for the address of a file that it lists                |
| `Resolve` agrees with `Fetch`  | the files of each sample are the ones that `Fetch` declared for it        |
| A run set aside says why       | each run is in `Samples` or in `SetAside`, once, and one set aside has a status that is not `public`, its own or of a file, and names as its replacement only a run of `Samples` or of an issue; the rows on hosts, names, formats and counts hold for it too |

`storetest` and `profiletest` will follow the same pattern; neither exists yet. `storetest` comes with the second implementation of `Store`, which has to pass it.

**`sourcetest` is public API.** Adding an assertion breaks existing adapters, therefore it is a semver event, decided consciously.

### Hostile fixtures, always included

Every adapter is tested against its own recorded answer with each of these in the place of the name of a file:

```
../../etc/passwd
..\..\windows\system32
name\x00null
name/with/separator
<255+ bytes>
аrquivo.fastq.gz          (Cyrillic а, homoglyph)
CON, NUL, PRN             (Windows reserved names)
file .fastq.gz            (leading and trailing space)
-rf                       (looks like a flag)
```

None of these may produce a write outside the study root, and none may make the adapter panic.

---

## 2. Fixtures

Two categories, never mixed.

### `testdata/synthetic/` — versioned

The same **shape** as the real response, invented values. It is what runs in CI and for any contributor. It contains the leak sentinels.

For the format validators, the synthetic corpus is produced by a versioned generator, `internal/corpus`: `go test ./internal/corpus -record` writes the files and a sibling `.meta.json` with generator, size, SHA-256, recording date and what the generator knows it wrote — count of records and bases, and which assertions must fail. Without the flag, the test fails if a file diverges from the generator or if a file the generator does not produce shows up. The expected never comes from a parser: `check` over the directory and the Python verifier are checked against it. The generator compresses with `klauspost/compress`, pinned in `go.sum`: the output of the stdlib's `compress/gzip` changes between Go versions, and the corpus needs the same bytes under any toolchain.

To re-record the corpus after changing the generator or the version of an extractor:

```
go test ./internal/corpus -record
git diff --stat testdata/synthetic
```

Review the diff before committing: a file that changed without the generator having changed is a sign of a bug.

### `testdata/real/` — never versioned

Real captures. It stays on the machine of whoever has access. Blocked by `.gitignore` and by a CI check that fails if any file under that path is tracked.

### Recording rules

- A fixture is **recorded, never written by hand**: `go test -record` hits the real API, writes the file and removes credentials.
- Each fixture has a sibling `.meta.json`: URL, capture date, tool version, hash. Without that, in two years nobody knows whether the fixture reflects reality.
- `internal/md5sum/testdata/gsa_CRA021161.md5sum.txt` is the list of a study of the GSA as its server gave it on 2026-12-25 (`https://download.cncb.ac.cn/gsa4/CRA021161/md5sum.txt`).
- A fixture is never edited after being recorded. Mutation for testing happens **in the test code**, so that the diff is visible in review.

### Tests that depend on a real fixture

Behind the `restricted` build tag. Without the tag, they do not compile.

With the tag and without the fixture present: **`t.Fatal`, not `t.Skip`.** Skipping silently is exactly the silent error this project exists to avoid — a badly configured CI would pass green without running anything.

A failure involving a real fixture prints hash and offset. Never content.

---

## 3. Drift

The PR CI is 100% offline and deterministic. That is incompatible with detecting API change — unless the jobs are separated.

**Separate weekly job:** re-records all fixtures against the real APIs, compares with the versioned ones, and opens an issue on divergence with the structural diff (fields that appeared, disappeared or changed type), never with values.

The `drift` job of `weekly.yml` runs `internal/drift/cmd/drift`. For every recorded ENA response in `source/ena/testdata` it checks the SHA-256 in the meta file, repeats the request the adapter makes, and compares the live answer with the recording on five points: the HTTP status and media type, the columns, the class of each column's cells (integer, md5, path, word, empty, or a list of them), what the adapter made of it (parsed, not found, which typed error, which defect codes), and the values Colligo uses, as the adapter reads them from both answers (the runs returned, each run's status, layout, `read_count` and `base_count`, its sample of GEO, what its library is, and the name, size and MD5 of each file). Three of the recorded answers are of the `search` that opens a number of GEO: a series, one of its samples, and a SuperSeries, which has no run (`source/ena/url_test.go` checks that each recording is of the request the adapter makes). A disappeared column, a changed class, a changed value or a run that is no longer returned is drift. A column that moved or one that appeared is printed as a note and is not drift, because the adapter reads the columns by name and asks for the ones it uses: alarming on it would teach people to ignore the issue. The values are public metadata of the recorded runs, which the fixtures already hold, so the report shows them (`run DRR021374: status was public, is now suppressed`). Exit 0 is clean, 1 is drift and opens, or comments on, the open issue labelled `fixture-drift`, and 2 is a failure of the job itself. A source that does not answer (network, 5xx after retries) is exit 2, never drift: an outage must not teach anyone to ignore the issue. Nor does it hide what another check of the job found: with both, the exit is 1. A recorded fixture is never rewritten by the job; a person re-records it after reading the issue.

The same job compares the recorded GENCODE `MD5SUMS` of `source/gencode/testdata` (releases 44 and M33) with the live files: the SHA-256 in the meta file, what the adapter made of each (with the three assets, `gtf`, `fasta` and `transcripts`), the name and MD5 of each declared file, and the bytes of the body, since the `MD5SUMS` of a published release never changes. The server sends `MD5SUMS` without a media type, so there is no envelope to compare. `source/gencode/gencode_test.go` covers the adapter with the recorded and the synthetic fixtures, and checks that every file it declares for 44 and M33 has the MD5 of the identity table, under the same name and release.

It compares in the same way each `CHECKSUMS` of `source/ensembl/testdata` (the human in releases 75 and 116, the fly in 116), with the one asset that the list is of, and each MD5 of `source/dfam/testdata` (releases 3.7, 3.8 and 4.0).

Of the recorded entry of the PDB (`source/pdb/testdata`) it compares only what the adapter made of the answer: an entry gets a new revision now and then, and that is what `recheck` is for, not drift.

And it repeats the 12 recorded searches of ENCODE in `source/encode/testdata`. The request names the fields it wants, so there is no table to compare: what the adapter makes of both answers is, with the runs that it sets aside. For each run that is whether a study takes it, its status, its layout, its library, its `read_count` and the run in its place, and for each file its name, size, MD5 and status. Three of the recordings hold revoked files and four hold archived ones, so a portal that no longer listed them, which would leave Colligo without the word it relies on (M16), is drift. So is one file that the portal condemned since: a person records the answer again.

No fixture can hold the list of runs of the NCBI, 4.4 GB that change every day, and the tests of the adapter search generated ones (§6.5). So the job also asks the archives about five known runs with `ena.Source.Withdrawn` (SPEC §9): one that is out of the public at the NCBI, one that is so at the DDBJ too, one that the DDBJ and one that the ENA still have in the public, and a number that no archive gave to a run. The first two must have their word and the others none. A list in another form or order, one that moved to another host or address, a server that ignores ranges, and an archive that stops showing a public run, which would make Colligo condemn good data, are drift. So is a known run that its archive released or withdrew since: a person puts another in its place. It asks the PDB in the same way about four known entries: one that another replaced, one taken out with nothing in its place, a model that went to another archive, and one that is there.

For restricted sources, the job runs on the institution's infrastructure and never publishes the diff.

---

## 4. Fuzzing

A contract test catches what you foresaw. Fuzzing catches the rest. One target per source parser, plus one per format validator.

```go
func FuzzParseGEO(f *testing.F) { ... }
func FuzzValidateGzip(f *testing.F) { ... }
```

Seed with the synthetic fixtures. Invariants:

- Never panics
- Never returns a role outside `ValidRoles()`
- Never produces a path that escapes the study root
- Allocation does not grow disproportionately to the input
- Never returns a format outside the registry

Every PR runs each target for 60 s in the `fuzz` job of `ci.yml`, parallel to `test` and informative: it is not in `.github/rulesets/main.json`, because fuzzing is random and could block a PR over an old bug. The weekly job (`weekly.yml`) runs each target for 30 min, one job per target, restoring and saving the fuzz corpus with `actions/cache` between weeks. A target that finds a failure uploads the input as an artifact, and one that fails with no input to keep says so in the run. `TestEveryFuzzTargetRunsAndKeepsTheInputThatMakesItFail` (`internal/archtest/`) holds both workflows to that: from the move of the packages to `internal/` until session 5.12 the path of the artifact found none of them, and a failing input was lost.

Every case fuzzing finds becomes a file at `<package>/testdata/fuzz/<Target>/`, inside the package that owns the target (for example `internal/format/testdata/fuzz/FuzzValidateFastq/`; never in a `testdata/fuzz/` at the repository root), committed with the fix. That is the directory `go test` reads on its own, so the required `test` check replays the case on every run, deterministically.

This is the item of highest value per line written against a bug that nobody imagined.

---

## 5. Property tests

**Resume.** Kill the download at a random offset N times; the final checksum always matches. It is the central test of the project.

**BLAKE3 tree.** For a random file size: 8 MiB groups with the sum of sizes equal to the total, contiguous offsets, no gap or overlap, and the root derived from the CVs equal to the BLAKE3 of the whole file, checked against `b3sum`. The last group, and the one-group file, are where the off-by-one lives.

**Single read.** An instrumented reader counts bytes read. In `check` and in an uninterrupted download, bytes read = file size. Any re-read fails the test.

**Facts are pure functions.** The same content with different names, paths and mtimes → the same facts, byte for byte. Changing an extractor's version invalidates only the facts of that `kind`.

**State machine.** Random sequences of events; only transitions of the table in SPEC §4 persist. The test reads the transition map — the test *is* the spec, not a copy of it.

**Equivalent extractors.** When an external extractor exists, for every file of the synthetic and fuzz corpus, the facts of the Go extractor and of the external one with the same `extractor_version` are identical byte for byte. A divergence automatically reduces the file to the smallest prefix that still diverges, so that the report points at the culprit record.

**Debug log.** `--debug` is tested end to end with the sentinel of CONFIDENTIALITY §6: the files sit in a folder named after it, the `--source` address carries it as user, password, query and fragment, and the answer carries it in a column and in a `Set-Cookie` header. The answer comes from a `RoundTripper` put in place of `http.DefaultTransport`, so the real `transport.Client` that the CLI builds is the one logging. Neither the `--debug` stderr, nor the `--json` stdout, nor the request holds the sentinel, stdout parses as one JSON document, and the log has every field SPEC §16 lists. `transport` checks the same for a retried request (query, body and cookie absent, `Retry-After` present), and `logf` for each typed field written through `slog`. The `noleak` analyzer has a fixture of the logging forms (`testdata/src/debuglog`): a `Reveal` inside a log call and a raw `string` field or parameter named like a URL or file are reported.

**Key of a source.** `TestTheKeyOfASourceIsInNothingThatColligoWrites` (`cmd/colligo/internal/heavy`) gives `fetch` a canary key in a `0600` file, over the `transport.Client` it builds itself, and asks a source that says the key back when it refuses. The key reaches the API and no server of files. It is in none of these: what `fetch`, `status`, `verify`, `lock` and `manifest export` print, `--debug` and `--json` included; the database, whose stored answers are decompressed; the lock, the manifest, a certificate and every other file of the study.

**Both classes.** The same files go through `check --source`, `get`, `fetch` and `adopt` twice, under public names and under restricted ones that print an opaque id, and must end the same: findings, status, exit code, bytes on disk and rows of the database. Only what is shown differs, and it holds no real name (`TestRestrictedNamesGiveTheFindingsOfPublicOnesAndAreNotShown`, `TestRestrictedNamesArriveAsPublicOnesAndAreNotShown`, `TestAFetchIntoARestrictedFolderRecordsWhatItDoesInAPublicOne`, `TestRestrictedNamesAreAdoptedAsPublicOnes`). The text report of the restricted files is the public one with the names replaced (`TestAReportOnRestrictedNamesIsThePublicOneWithOtherNames`). What a restricted study creates is looked at with `stat` while it is open, the files that SQLite makes included (`TestAllThatAFetchWritesInARestrictedStudyIsForItsOwnerAlone`, `TestEveryFileOfARestrictedDatabaseIsForItsOwnerAlone`), and its certificate has every read and sequence named after the sentinel (`TestTheCertificateOfARestrictedFileHoldsNoNameOfItsContent`).

**A whole restricted study.** `TestNothingThatARestrictedStudyWritesNamesWhatItHolds` runs `fetch`, `adopt`, `recheck`, `status`, `lock`, `manifest export` and `verify` over a restricted study whose files, samples, experiment, lists and reads are named after the sentinel, the ones that fail included, then damages a file, takes a run out of the source and runs them again. No output and no manifest has the sentinel, an accession, a path or the salt; `raw_responses` has no body; and `attest` with the list of names finds the damaged file. `TestARestrictedStudyIsOpenedOnlyWithItsNameAndNoDebugLog` has the refusals, `TestWhatComesOutOfARestrictedStudyStaysOutOfACloud` the exports, and `TestARestrictedStudyAsksOnlyTheHostsOfItsSources` records each host asked. `TestWhatStopsARestrictedStudyIsSaidWithoutItsNames` has what stops a study: a changed source, an impossible name, a refused download, a changed configuration, an interrupted run. The reports are filled by reflection with the sentinel in every text (`internal/sentineltest`), and each one that is left after they are concealed has to be in a list of what colligo writes itself: a new field fails the test until someone decides. `examples/clinic` does the same with an adapter that imports only public packages.

**Redaction.** For every exported domain type, format with `%v`, `%s`, `%+v`, `%#v` and `json.Marshal`, and assert that the sentinel does not appear. By reflection over the package, so that a new type enters the test automatically.

**Idempotence of `files.id`.** Fetch the same fixture twice → the same id, no duplicate row.

**Manifest and attestation.** A manifest exported and re-attested against its own collection always matches. Corrupt a known group → the attestation points at exactly that index (`TestAStudyAttestsAgainstItsOwnManifestAndACorruptedGroupIsNamed` in `internal/custody/`, `TestADamagedByteIsNamedByItsGroup` in `internal/manifest/`, at the first and the last byte of a group). Lose a file of the study → no manifest is written, and the one `--permissive` writes says so to who attests a copy (`TestAManifestSaysWhichFilesNoLongerHaveTheTrustOfTheStudy`).

**Lock.** Replace a reference by another release → one line of `colligo.lock` changes (`TestTradingOneReleaseForAnotherChangesOneLineOfTheLock`). The lock of a study and the one of its files, given as paths, are the same bytes (`TestTheLockOfAStudyIsTheOneOfItsFiles`). What `lockfile.Write` writes, `lockfile.Read` reads back, for any name.

---

## 6. Hostile filesystem and environment

FS wrapper injecting:

- `ENOSPC` on write
- `EIO` on read
- short write
- `fsync` that returns an error
- `rename` that fails
- mtime that goes backwards
- inode that changes between stats

This is where "partial data has value" is proven or revealed to be a slogan. The critical case: `ENOSPC` must write the safe offset before propagating.

Every write of the downloader and of the state file of `get` goes through `fsaccess.FS`, whose methods take a `secret.Name`'s `Raw`, or the whole name to create a file (`CONFIDENTIALITY.md` §5.2), never a string. Three implementations: `fsaccess.OS`, the real disk, whose `Rename` never replaces a file (`renameat2` with `RENAME_NOREPLACE` on Linux, a check before the rename where the filesystem refuses the flag); `fsfake.Mem`, a simulated disk with the two levels of the model, where a write reaches the durable level only through `Sync` of its file and a name only through `SyncDir` of its directory, and `PowerLoss` keeps only the durable level; and `fsfake.Faulty`, which wraps either, numbers every operation that changes the disk, and asks a rule before each one. An error from the rule is what the operation returns: a write first stores half its bytes, as a disk that fills up mid-write does (`ENOSPC`, `EIO`); `ErrShortWrite` stores half and reports no error, as a filesystem that breaks the `io.WriterAt` contract would; `ErrHalted` does nothing at all, the process being gone. mtime and inode changes are not injected through it: the light door's read is checked for them with a real file (RELIABILITY M2).

Environment: clock going backwards, loose permission on the database, a PRAGMA that does not take effect, `.part` and final on different filesystems.

---

## 6.1 Crash at any point

The FS wrapper numbers each write, `fsync`, `rename` and database commit of a reference run of `get` and of `fetch`. For each number N, the suite runs again, kills the process with `SIGKILL` exactly at operation N, discards what did not receive `fsync` (simulating loss of the operating system's cache), resumes, and checks:

- No file with a final name without all assertions passed.
- No `verified` group whose content on disk does not match the CV.
- No event in the database pointing to a state that the disk does not support.
- The final file, when finished, is identical to that of the run without failure.

High cost: runs in the full weekly job and on a random sample of points in every PR.

In `get` this is `internal/downloader/crash_test.go`, on `fsfake.Mem` behind `fsfake.Faulty`. A reference run numbers every operation that changes the disk, the state file's included. The suite then halts the run at operation N: from N on, every operation does nothing (`ErrHalted`), as with a killed process. It runs every point once as a killed process, and once more followed by `Mem.PowerLoss`, which drops what never reached `fsync` and every name whose directory was not synced. After the crash and again after the resume it checks the invariants of `spec/resume.tla` (`internal/crashtest`): `FinalNameOnlyAfterAssertions`, `VerifiedGroupsMatchDisk` (each `verified` group is hashed again from what is on disk), `DiaryClaimsSustained` and `FinalFileIsSourceContent`. The resume must reach `done` with the source's bytes. The variants are a fresh download, a download that resumes after a cut body, a source with no checksum, a source with neither checksum nor validator, and a journal in another directory than the `.part`. In a PR each variant crashes at the first and the last operation, at every `fsync`, directory `fsync` and truncate of the `.part`, at every rename and the operation right after it, and at a few random points, capped at 6 for the slower variants. With `COLLIGO_SLOW=1` (the weekly job) it crashes at every operation. Two more variants download over three connections, one of them with a connection that is cut in the middle of a group. There the order of the operations changes from run to run, so a number would not name the same step twice: the crash comes at, or right after, the n-th step of one kind (first write of a group, `fsync` of the `.part`, `fsync` of the journal, commit, directory `fsync`, rename), one of each kind in a PR and all of them with `COLLIGO_SLOW=1`. A property test kills three downloads in a row at random offsets, with or without a power loss, over one connection and over three, and the resume always ends with the source's checksum. Three tests damage the `.part` between runs. One flips a byte inside a verified group before a resume: reconciliation withdraws that group and every one after it. One flips a byte while the journal is in `verifying` for a source without a checksum: the root from the chaining values catches it, every group goes back to `pending`, and the next attempt ends in `done`. One swaps a single base while the journal is in `validating`, leaving the FASTQ valid: only the comparison of the groups with the journal catches it, and the file is `invalid` with that group alone back to `pending`. Two tests take a `done` journal to `stale`: with the damaged file still there, `get` returns `StaleError` without reading it, requesting it, writing a `.part` or adding an event; with the file removed, it downloads it again under a new journal (`internal/downloader/budget_test.go`).

In `fetch` this is `internal/fetch/crash_test.go`, with the files on `fsfake.Mem` and a real study database, whose syncs go through `fsfake.Faulty` too (`store.WithFS`). An operation is a write, sync, rename or directory sync of either. The commits of the database are the other half: SQLite appends each one to the `-wal`, so the database after any commit is the main file and the `-wal` cut at the end of that commit. The suite halts the run at an operation and goes on from every commit made since the operation before it, once as a killed process and once as a power loss; a power loss is also tried with the database back at the last commit it had synced. Each time it checks the same invariants for every file of the study, and that no file is recorded as verified without its root, its baseline and its final name; then the next `fetch` must complete the study. Four runs are crashed: a first fetch of a paired run, a fetch that resumes a file of two groups, the one that supersedes a file the source swapped, and the one that finds its file replaced during the download. In a PR each is crashed at its first operation and right after each `fsync` of a `.part` and each rename; with `COLLIGO_SLOW=1`, at every operation (250 crashes, about 20 s without `-race`).

`internal/downloader/fault_test.go` has one test for each fault of `CONVENTIONS.md`, at a fixed offset inside a later group: a short write, a failed `fsync`, `ENOSPC`, a failed rename and a failed truncate. Each checks that no group past the fault is `verified`, that the safe offset was committed where the list asks for it, and that the next run ends in `done`. A fault on a read of the light door goes through the same idea without the seam. `internal/verifier/readfailure_test.go` gives `facts.Compute` a reader that fails halfway, checks that `check` and `identify` report `unreadable`, and checks that the path never appears in the detail.

## 6.2 Formal model

`spec/resume.tla` specifies the resume protocol, the rename and the state machine in plain TLA+, without PlusCal and without comments. The invariants of the model are those of §6.1: the model proves them for the protocol, the crash test checks that the code follows the protocol.

What the model holds: the source content group by group, with one swap of the file at the source; whether the source declares a checksum of the whole file, and whether its content passes validation, both left free in the initial state; the `.part` in two levels, page cache and durable; its name and the final name, durable only after an `fsync` of the directory; the diary (the database of `fetch`, the state file of `get`), committed atomically, in two levels as well, because SQLite with WAL and `synchronous=NORMAL` can roll back the last commits on a power loss; groups written in any order, as with several connections (SPEC §12); one write of a connection that was not stopped, which lands after its attempt failed; the responses `206`, `206` under a stale validator, `412` or a different validator, `200` and a network error; and, at any step, a power loss, a killed process, `ENOSPC`, a failed `fsync` or damage to the `.part` between runs.

| Property                        | Kind      | What it says                                                                                          |
| ------------------------------- | --------- | ----------------------------------------------------------------------------------------------------- |
| `FinalNameOnlyAfterAssertions`  | invariant | a final name exists only with every assertion passed and the diary in `validating` or later           |
| `VerifiedGroupsMatchDisk`       | invariant | no group `verified` in the diary whose durable content does not match its CV                          |
| `DiaryClaimsSustained`          | invariant | no status in the diary that the disk does not hold                                                    |
| `FinalFileIsSourceContent`      | invariant | the final file is one version of the source, the declared one when there is a checksum                |
| `TransitionsFollowTable`        | action    | every event appended is a transition of SPEC §4 from the current status                               |
| `EventsOnlyAppended`            | action    | events are only appended; a power loss can only drop a suffix that was not durable                    |
| `DoneFileNeverOverwritten`      | action    | once the final name is durable, the file never changes, whatever the source does (M2)                 |
| `SafeOffsetWrittenBeforeENOSPC` | action    | `ENOSPC` commits every synced group before the session ends (M10)                                     |
| `EventuallyDone`                | liveness  | under `CooperativeSpec` (no swap, valid content, only `206`, no damage, bounded crashes) the file reaches `done` |
| `ProgressNeverAbandoned`        | invariant | under `ProgressingSpec`, where every cut comes after a new group was verified, the file is never `abandoned` (`spec/progress.cfg`, with a budget of 1 attempt) |
| `EventuallyDone`                | liveness  | under `ProgressingSpec`, the same run reaches `done` (`spec/progress.cfg`) |
| `EventuallyDone`                | liveness  | under `FailingSpec`, where attempts fail until the budget of 0 runs out and the file is `abandoned`, the next runs revive it and it reaches `done` (`spec/failing.cfg`) |

Parameters, in `spec/resume.cfg`: 3 groups, 2 failures (power loss, killed process, `ENOSPC`, failed `fsync`, damage between runs), 2 restarts and 1 attempt without progress, which bounds the responses other than `206`; `CONSTRAINT ShortDiary` stops a behaviour at 13 events in the diary, the longest the model reached before the budget counted only attempts without progress, which let a behaviour cut, verify and cut again without end. TLC explores 8,782,105 distinct states to depth 49, in about 14 minutes on 8 cores; `spec/liveness.cfg` checks `EventuallyDone` over 20,650 states, `spec/progress.cfg` and `spec/failing.cfg` check the two new liveness properties over 410 and 5,144 states, each in seconds.

Each defence of the protocol is a name inside `On("…")` in the model, and `spec/mutants/<Defence>.cfg` turns that one off and names the property that must fail. `spec/check.sh` runs the model, the liveness check and every mutant, and fails if the model breaks a property, if a mutant breaks none, or if a defence has no mutant. RELIABILITY M20 lists the 19 defences in the order the code must follow.

To run it locally, with Java 11 or later:

```
curl -fsSL -o /tmp/tla2tools.jar https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
echo "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88  /tmp/tla2tools.jar" | sha256sum -c -
spec/check.sh /tmp/tla2tools.jar
```

To explore one configuration by hand: `java -cp /tmp/tla2tools.jar tlc2.TLC -workers auto -config resume.cfg resume.tla` inside `spec/`.

The `model` job of `ci.yml` runs `spec/check.sh` on every PR and push to `main` that touches `spec/` or `ci.yml`, with `tla2tools.jar` pinned by version and SHA-256. TLC reads only `spec/`: on a change to `internal/downloader/`, `internal/store/` or `internal/verifier/` that leaves the model alone, it would repeat the result of `main`. What ties the code to the model is the crash test of §6.1 and `TestTransitionsAreTheOnesTheModelChecks` in `model`, which parses `Transitions` and `Statuses` out of `spec/resume.tla` and compares them with the table of SPEC §4 that the journal enforces; a change on either side alone fails `go test`. The job always runs and reports a status, and skips TLC when neither path changed.

## 6.3 Certificate and independent verifier

For every file of the synthetic corpus and of the mutants, `check --certificate` and `tools/verify_cert.py` are executed; the verifier must agree with each hash and count of the certificate, and reject every tampered certificate, including the `passed` of the assertions of an invalid file. The verifier recomputes `read_order` on its own (the BLAKE3 of every normalised ID followed by `\n`), so a certificate with a tampered order digest is rejected, and `read_order` is never reported as unchecked. It does the same with the four counts of `barcode`.

## 6.4 Adaptive concurrency

A fake server with configurable capacity, latency and 429 above a connection limit. Adaptive concurrency must converge to near the capacity, never exceed the configured ceiling, honour `Retry-After` and finish without a permanent error. Fake, deterministic clock.

`internal/downloader/aimd_test.go` has three levels. Unit tests cover each rule: the start at 1, additive growth up to the ceiling, holding while throughput is flat, halving on a drop above 20% and on each signal down to 1, a body cut by a reset, a `Retry-After` that holds back every new connection and that a shorter one never shortens, idle windows that decide nothing, and the debug line of each decision. A deterministic simulation drives 120 jobs through a server that answers 429 with `Retry-After` above 4 connections, under a ceiling of 6, on the fake clock. The limit must reach the capacity, keep a mean of at least half of it, never pass the ceiling, and finish every job. An integration test runs 16 `get`s in parallel through a real `httptest` server that throttles above one request in flight. They share one `AIMD`, reach `done`, and never have more requests in flight than the ceiling.

`internal/downloader/slices_test.go` is one file over several connections (SPEC §12). The fake server records every range, every `If-Range` and the bytes it served, which must be the size of the file, so nothing is asked for twice: with three connections side by side, with one of them cut once, and with every connection cut before a whole group arrived. A connection that brings nothing asks again while the test holds the others at work, and the attempt ends when none brings anything. The rest is what must stop or must not: a server without ranges, a file with neither checksum nor validator, a file swapped between two slices or in the middle of a group, slices of two versions caught by the checksum, an HTML page whose first byte arrives alone, a failed `fsync`, a full disk, a failed write or a failed commit on one connection, a cancellation after which nothing writes, and the limit of the domain, which the connections never pass and which never holds back a file that is already whole.

## 6.5 `colligo get` end to end

`internal/enafake` is an ENA for tests: one `httptest` server answers the filereport of the Portal API and the search by the names of GEO, and serves the FASTQ files under the paths of `ftp.sra.ebi.ac.uk`, with `Range`, `If-Range` and an Apache-style `ETag`. Its `HTTPClient` sends every request there whatever its host, so the real adapter and the real transport run unchanged. A test can replace a file under a new `ETag`, answer a file with a status, cut a body once, ignore `Range`, or declare another `base_count`, status or library for a run. It also answers for the NCBI and the DDBJ: `Withdraw` takes a run out of every filereport and puts it, under a word, in the list of runs that are not public. Only tests import it.

`internal/compat/read_test.go` reads one file of each format, plain and in gzip, in halves of a read, and then every way in which one does not say its coordinates, a BAM header cut at each byte included; a failure of the disk is never taken for a damaged file. `compat_test.go` holds the table of what fits a reference. `FuzzRead` holds any bytes to a system or an `InvalidError`, and each file to fitting itself.

`internal/encodefake` is an ENCODE portal in the same way. The search answers with the fields that the request names, so an adapter that asks for less gets less, and a download is sent to a signed address of the public bucket, or of the private one for a revoked file. A test can archive, revoke, replace or delete a file. `internal/fetch/portal_test.go` is what a study makes of it, and has the criterion of Slice 5 for ENCODE: a file becomes `revoked` after the download, `fetch` and `recheck` end with exit 3 and one open `blocking` row for each file of the run, and no file on disk changes. The `portal_test.go` of `cmd/colligo` and of its `internal/heavy` run the commands, and look for the signature of an address in all that they write: the output, the log, the study database and every file.

`source/ena/withdrawn_test.go` searches generated lists of 1 to 9,000 withdrawn runs, served by ranges as the NCBI does, and compares each answer with the whole list: the first and the last run, public ones, numbers in no list, and the rows that a request starts in the middle of. It counts the requests and the bytes, breaks the form and the order of the list in ten ways, and replaces it during a search. A run that the ENA still lists is never withdrawn, whatever the list says of it. `internal/upstream/upstream_test.go` asks through both: a run held is asked about only when the answer does not list it, an accession with no row says why, a word found before an archive failed is kept, and a cancellation is not an archive that did not answer.

`internal/acquire/acquire_test.go` runs on `fsfake.Mem`: a study of a paired and a single run arrives as the expected samplesheet and lock; a second run requests nothing and reads every file again, and a file damaged on disk is then `RecheckError` and takes the samplesheet away; an incomplete study writes nothing and removes what an earlier run wrote; `--permissive` keeps only the runs whose files are all `done`; a file swapped at the source stops as `superseded`; a run whose files are all `done` but whose `base_count` disagrees is not complete; a study with no file is never complete; free space below the need stops before any request, and the need leaves out what the final names and the `.part`s already hold; unsafe and repeated names are refused before any request; a run with an extra unpaired file keeps its pair in the samplesheet and the extra file in the lock; a file the source serves truncated is reported by its failed check, never as missing, in the first run and in the next, which requests nothing.

`cmd/colligo/get_test.go` runs on the real disk, in `t.TempDir()`, through `fsaccess.OS`: the samplesheet `get` writes passes `check --samplesheet --source` against the same fake ENA, which is the criterion of the command; that of a series of GEO names its samples by `GSM`, with the runs of one sample together, and a sample that loses one of its runs is said to be incomplete; an incomplete study exits 3 with the way out of each file, and `--json --permissive` writes the partial samplesheet; a server that ignores `Range` on a file larger than one group ends `abandoned` in two runs in a row without the `.part` losing its verified group, and the message says how to start over; an `invalid` file names its failed check and its way out in two runs in a row, and the closing line promises a resume only when a file would move.

`cmd/colligo/withdrawn_test.go` is the criterion of M16 at the light door. A study arrives by `get` and passes `check --source`, by its folder and by its samplesheet; one run is then withdrawn at the fake ENA, and the same commands exit 3 with its status, none of its files `verified` and the other run as it was. The same goes for the run alone, for `get` of it, which downloads nothing, for a list out of reach and for a number that no archive knows.

`cmd/colligo/internal/heavy/leftout_test.go` is the same story in a study: the run is withdrawn, `fetch` exits 3 and points at `left_out`, and with the run named there `fetch`, `status`, `lock` and `manifest export` pass, each naming it with its reason, as does `attest` of that manifest.

---

## 6.6 The study database

`internal/store/contract_test.go` tests `CONTRACT.md` across the two implementations in both directions with Scribo's own code, never with a DDL copied by hand. `internal/store/testdata/contract/scribo_tool_runs.sql` is a `tool_runs` that Scribo created, with one row Scribo wrote, dumped as SQL (`*.db` is not versioned); `scribo_links.sql`, beside it, is what five writes of Scribo left in `result_inputs`, `input_signals` and two data tables, for the tests of what Colligo reads there. Their `README.md` says how to regenerate them from a Scribo checkout. Colligo opens it, keeps Scribo's row and adds its own. Seven variants of the same dump, each with one change (a column missing or extra, a type, a `NOT NULL`, a default, a foreign key, `STRICT`), are refused with `contract_mismatch`, and the refused database is left without a new row or table; so are a `result_inputs` without its foreign key and an `input_signals` that is not `STRICT`. Three tests read `docs/CONTRACT.md`: the `tool_runs` block equals `store.ToolRunsDDL` byte for byte, the version equals `store.ContractVersion`, and the list of names equals the tables an opened database has, since Scribo refuses to write only to the tables of that list.

`internal/store/schema_test.go` runs the SQL blocks of SPEC §3 in an empty database and compares every table and index with the migration. `internal/store/open_test.go` covers the read-back of the PRAGMAs on each new connection (an in-memory database asked for `WAL` is `pragma_ineffective`), the journal mode for a local, a network and an unknown filesystem and for a database behind a symbolic link, the override, and the row of `tool_runs`. `internal/store/fsdetect_test.go` compares the local filesystems of the code with the table of `CONTRACT.md` §2. `internal/store/interrupted_test.go` covers RELIABILITY M7.

`internal/store/writer_test.go` runs under `-race`: 250 concurrent events commit in batches of at most 100, a batch with no time to wait holds one event, a durable or a `fatal` event closes the batch it joins, every event carries the `run_id`, a write error reaches the sender and every later sender and still lets `End` write the exit code, and `End` commits every event it accepted before writing the end, while the ones sent after it get `ErrClosed`. A durable commit is checked, in both journal modes, against a stand-in for a power loss: the files of the study copied at the moment of the sync hold it, and a lazy commit syncs nothing. A sync that fails stops the run, and a reader with an older snapshot delays nothing (`TestADurableCommitDoesNotWaitForAReader`). `BenchmarkCommit` measures a lazy and a durable commit in both journal modes.

`internal/journaltest` is the contract of `downloader.Journal`, run on `downloader.StateFile` (over the simulated disk, whose `PowerLoss` keeps only what was synced) and on `store.Journal` (whose power loss is the files of the study as they were at the last sync): a fresh journal, load after commit in the same process and after reopening, a state without size, an empty file with one group, events only appended (a dropped or a changed event is refused and the stored state is unchanged), the new journal of a file whose bytes are gone, groups that must match the size and be verified when the status claims them, an event outside the table, and a durable commit that survives a power loss. `internal/store/journal_test.go` adds what only the store has: one row of `file_events` per event with the failure as its `reason`, a refused commit that does not stop the writer, the validator in `etag` or `last_modified`, a file saved twice keeping its progress, a file outside the study root refused, the id of a file blind to the query of its URL, and a fact never replaced once recorded.

`internal/config/config_test.go` reads the TOML block of SPEC §14 and requires it to load, covers every construct outside the subset with the line of its error, a credential key in any section (the message holds the key and the line and never the value), a decoy in 20 wrong places that no message shows, a source without classification, the seven types and the eight chemistries an experiment takes and no other, the precedence of defaults, TOML, environment and flags, and a hash that ignores the order of keys and what is about this machine, and changes with each setting that changes the data. `FuzzParse` requires every error to be one of the four types and to carry its line, and every accepted source to be `public` or `restricted`.

`sourcetest` is the conformance suite every adapter runs (`CONTRIBUTING.md`, "Running `sourcetest`"); every adapter of `source/` passes it with its recorded fixtures. `sourcetest/sourcetest_test.go` breaks an adapter in one way for each rule, in a process of its own, and requires the message of that rule. Its check that no URL with its query appears in what the adapter returns fails when the ENA adapter is made to copy the request URL into a field of `Raw`.

## 6.7 `colligo fetch` end to end

`internal/fetch/fetch_test.go` runs on the real disk with a real study database and the fake ENA of §6.5. A study of a paired and a single run arrives as rows: three files `done` with their root and their facts, paths relative to the study root, the samples paired or single, the source with its classification, and the filereport kept zstd-compressed in `raw_responses`. A second fetch makes no file request and records no fact again. A file the source answers with 404 leaves the study incomplete; a source that answers no run keeps its response and records no file. A source that declares another file under the same URL (M2): before the file is `done`, the row takes the new declaration and the download is judged against it; once it is `done`, the file is read again against the declaration it was downloaded against; the same file also damaged on disk is still `RecheckError`, `fatal`; and a value the source now declares that the bytes have is no swap. `internal/fetch/changed_test.go` flips a byte of a `done` file: the `fetch` that reads it, even one interrupted right after, takes it to `stale` with its group and one open row, the next one adds nothing, and the one after the file is removed closes it. `internal/fetch/supersede_test.go` covers what follows a swap (`enafake.Server.Swap` serves new bytes with their declaration): the old row is `superseded` by an event of the detecting run, keeps its root, path, declaration and bytes byte for byte; the new row has the id of SPEC §18, the new MD5, the path `<experiment dir>/<8 hex>/<name>`, and its file is the one served, with one file request; the run is `blocking`, its message names both paths, and the `swapped_*` rows are resolved once the new file is `done`. The run after it is complete, requests nothing, opens no source-set change and leaves no discrepancy open, and a swapped R1 still passes `pair_order` with its R2 from its own directory. Two swaps in a row leave three rows, each superseding the one before from its own directory, each with its version on disk. A new file that fails (a 404) keeps its row and its swap open until the next run downloads it. A child process killed after the first verified group of the new file is resumed by the next fetch, which reports one file not done (the superseded one counts nowhere), asks for the bytes after that group in the new directory, and ends with the source's MD5 and the old file unchanged. A file `stale` after `verify` (one byte flipped on disk, `Run.MarkStale`) stops the next fetch with `downloader.StaleError`, exit 2 even with `--permissive`: no request, no `.part`, the bytes unchanged, the status still `stale`; once removed, the next fetch downloads it under a new journal (an event from nothing to `pending` whose reason says it was `stale`) and it ends `done` with its groups `verified`. A source that drops a run and adds another (`enafake.Server.RemoveRun`) makes the next fetch `blocking` with `SourceSetError`, a `source_set_added` naming `SRR0000004/SRR0000004.fastq.gz` and a `source_set_removed` naming the path of the dropped file, a new `expected_set_hash` and `expected_file_count`; the fetch after it, of the same set, is no change, and is still incomplete for the run that is gone. A run declared again after it was dropped closes its `source_set_removed` and is one `source_set_changed`, which the fetch after it closes. `internal/fetch/unlisted_test.go` takes a run out of the ENA, with and without a word for it at the NCBI, and requires the same outcome of three fetches in a row: incomplete, one open row for the run and one for each of its files, `source_status` with the word, or NULL when no archive has one. It does the same to the only run of a study and to a file of a run that is still listed, and stops the archive before and halfway through its answers: no word already known is lost, and no other run takes one. `internal/fetch/library_test.go` declares a study `rnaseq` in which one run is Hi-C: two fetches in a row ask for no file and leave the same open row, and each of the three ways out (the type corrected, taken away, the run left out) downloads the rest and closes it. With `Permissive` everything is downloaded and no file is condemned, and a `recheck` holds the files already there to the type declared now. `internal/fetch/chemistry_test.go` does the same with a study of two kits of 10x declared as `SC3Pv3`: the run with a read 1 of 26 bases is found when it arrives, the next fetch asks for nothing, not even for a run that the source added since, and each way out closes the row. A run with one read is found before any request. A `recheck` judges what the study kept, says nothing of a study without the `barcode` fact, and a read 1 that the source swapped is judged by the new one. A GENCODE release served by an `httptest` origin from synthetic files gets its two `reference_assets` rows `inferred`, `release_unconfirmed` `blocking` in `discrepancies`, and exit 3; the official MD5 of the 44 annotation confirms 44 and nothing else.

`TestAKilledFetchResumesWithTheSourceChecksum` runs the test binary again as a child process (`TestFetchChildProcess`, skipped unless `COLLIGO_FETCH_CHILD` names the fake server), whose transport slows the body so the file takes a few seconds. The parent polls the database until one group of the 18 MiB file is `verified`, kills the child with SIGKILL, finds the `.part` and no final name, opens the store (which reports the killed run, M7), fetches again, and requires one file request whose `Range` starts after the verified group, a final file with the source MD5, and events from the two runs. `TestAKilledFetchOverSeveralConnectionsResumesWithTheSourceChecksum` does the same to a file of 5 groups over three connections, killed once 3 groups are `verified`, and requires more than one request in the resume, none of them from byte 0. Both are skipped with `-short`. Turning off the load of the verified groups from `file_groups` makes the resume ask for `bytes=0-` and the test fail.

`cmd/colligo/internal/heavy/heavy_test.go` runs the command: a fetch with `--config` exits 0 and writes its `tool_runs` row with the argv shape, the config hash and exit 0; a source without classification is refused with exit 1 before any request and before the database exists; `resume = false`, an unknown source or flag, an empty accession, `--jobs 0` and a bad `--journal-mode` are exit 1; an interrupted GENCODE fetch is reported with the command that resumes it, quoted for the shell. `internal/archtest` requires that no file of `cmd/colligo` but `heavy.go` imports the heavy door, that `heavy.go` declares nothing but the dispatch, that only `run` in `main.go` calls it, and that no import of the light files reaches `store`; adding an import of `fetch` to `get.go` fails it.

## 6.8 `colligo verify`

`internal/custody/verify_test.go` runs on the real disk over a study that `fetch` downloaded from the fake ENA of §6.5 (built once per package and copied for each test, with the baseline rewritten to the copies): a paired run of two small files and a single file of 3 groups of 8 MiB. Right after the fetch, the gated mode reads nothing, claims nothing and moves no `last_verified_at`. `--deep` reads every file, moves `last_verified_at` on each, and takes facts again only for the file whose stored `structure` fact was set to an older extractor (`facts_extracted`). One byte flipped in group 1 with the modification time put back passes the gate, and `--deep` makes the file `stale`: the event `done → stale`, group 1 `diverged` with its old `cv`, a `fatal` `groups_diverged` naming `group 1 of 3`, exit 2 even with `--permissive`, `last_verified_at` unchanged. The stale file is not read again, and every later `verify`, in each of the four modes, reports it with its group and exits 2. A touched file is read and verified with its new baseline; a touched and flipped one is `stale`. `--trust-mtime` exits 5 with nothing changed and 3 (5 with `--permissive`) for a touched file, reads nothing and leaves the status `done`. A file that is gone is `fatal` and stays `done`. A recorded MD5 changed in the database makes the file `invalid` with an open `checksum_mismatch`, which the gated mode and `--trust-mtime` report again without a read, and which the next read that passes closes; a recorded root that is not the content's is `stale` with `root_mismatch`. A file that grew is `stale` naming both sizes and its group; one truncated after its first group is `stale` naming groups 1 and 2 of 3 while group 0 still matches. `--trust-mtime` on a file without a baseline says so, reads nothing and exits 3. `internal/facts/stored_test.go` checks that a read without extractors completed from the store equals the full read for plain, gzip and BGZF, and that facts of an older extractor are not reusable.

`cmd/colligo/internal/heavy/verify_test.go` runs the command after a `fetch`: without a database it exits 1, names the path and creates nothing; the gated run exits 0 with `NOTHING FOUND` and says aloud that a `stat` is not a verification; `--deep` exits 0 with `VERIFIED` and writes its `tool_runs` row; a flipped byte under the same `stat` passes the gate and `--deep --permissive` exits 2 naming the file and its group; `--trust-mtime` exits 5; `--deep --trust-mtime`, a path, `--jobs 0` and an unknown flag exit 1. Four scrubs in a row exit 2 over one flipped byte, and the one after `fetch` downloaded the file again exits 0; an adopted file does the same once its content is back and `adopt` takes it.

`internal/custody/scrub_test.go` runs `--scrub` over the same study. With a ceiling of 1 byte, three scrubs in a row read one file each, the one left unread the longest, the large one included. A scrub stops at the first file that does not fit and does not take the small one behind it. A file whose `stat` changed is read before older ones, and one that changed and found no room is `CHANGED`, exit 3. A file that is gone, `stale` or without permission to open takes no room. A file that fails a check is read once and then left behind the others, which are all read, while every run still exits 2 for it. With results of Scribo in `result_inputs`, three scrubs in a row read the file with two results, the one with one and the one with none, whatever their last reads; a file that waited more than twice as long as the ones with results comes before them; a changed file without results comes before an unchanged one with them; and a file that fails a check does not count as the one left unread the longest. `internal/store/results_test.go` counts the results on what the real Scribo wrote (`testdata/contract/scribo_links.sql`), and on rows where a value made again from other bytes, two values of one record and a result used by another must not count.

## 6.9 `colligo status`

`internal/custody/status_test.go` runs on the study of §6.8. Right after the fetch every file is `verified` and the experiment complete, with its two samples. A clock 91 days later makes every file `stale` with the reason naming the window of `90d`, exit 0 and still complete; a window of 92 days makes them `verified` again. One byte flipped under the same `stat` leaves status unaware until `verify --deep` takes the file to `stale`: then its custody is `invalid`, the open `groups_diverged` is `fatal`, the exit is 2 and the experiment is incomplete. A touched file is `stale` for its `stat`; a removed one is `stale`, gone, and exit 2. A `done` file without `last_verified_at` and a `failed` file are `unverified`, the study incomplete and the exit 0. A `checksum_mismatch` found by `verify` makes its file `invalid`. A `superseded` file counts nowhere but is listed apart (`Report.Superseded`) with the path of the row that superseded it, and the experiment is complete once the source declares the files the study holds; a source that declares more is incomplete.

`cmd/colligo/internal/heavy/status_test.go` runs the command: without a database it exits 1, names the path and creates nothing; after a fetch the JSON and the text show the funnel `2 → 2 → 2`, `✓ COMPLETE AND VERIFIED`, and each run is a row of `tool_runs` with `step` `status`; after `verify --deep` found a byte, the file is listed `invalid`, the `fatal` discrepancy is named with its file and group, and the exit is 2; a `fetch` left without `ended_at` is reported with `to resume: colligo fetch --config … ena:PRJEB0001`; an argument, an unknown flag and a window of `0d` exit 1. A source that drops a run makes `fetch` exit 3 naming the file no longer declared, and `status` then shows the experiment incomplete with 3 files held and 2 declared, and the `blocking` `source_set_removed`, with exit 0. `unlisted_test.go` withdraws a run after the download and reads the text and the JSON of three `fetch` and of `status`: each names the run and its word, `lock` refuses its files, and once the ENA lists the run again the study is `✓ COMPLETE AND VERIFIED`.

`internal/custody/results_test.go` takes the study of §6.8 to its results, one write at a time: no table, no record, a record without a value, every value. Then each of the five ways an input stops holding (`stale`, `invalid`, `superseded`, a run its source withdrew, a content of another individual) makes stale the field that was made from it, until it is made again from what holds. Results made from results, in a cycle too, an edge of a whole record, another table and a file that was never read have their cases, and nothing is expected of a reference nor of a run left out. `internal/store/results_test.go` reads edges and values on what the real Scribo wrote, and on names with quotes, a key of two columns and a column that ignores case. `cmd/colligo/internal/heavy/results_test.go` runs the command through a file that its source swaps, with the new result after it.

`cmd/colligo/internal/heavy/library_test.go` reads what `fetch`, `recheck` and `status` say of a series with a run of another type, in the text and in the JSON, and that `--permissive` does not hide a file that failed beside it. `chemistry_test.go` does so for a run of another kit, for one without its barcodes, and for one whose reads do not show their UMI, which is said and fails nothing.

A table takes the same study through every reason not to be complete, one change at a time and then two at once, to fix which reason comes first, and gives for each the exit code with and without `--require-complete`. The command is asked with that flag, under `mode = "permissive"`, after a `stat` that changed and the `verify` that settles it, after the source declared a run more and the `fetch` that downloads it, and after a file is removed, which is 2 and not 3.

`cmd/colligo/internal/heavy/checks_test.go` spoils the study at the source in five ways that leave its files downloaded: the bases of a run, its status, the mates of a pair, a file broken before it was published, and a record that cannot be used. `fetch` names each one in the text and in the JSON, also with `--quiet` and `--permissive`, `status` keeps it after any `verify`, `lock` refuses the files, and the first `fetch` that passes closes it.

`internal/custody/adopted_test.go` gives the custody of an adopted file in each state (with and without its checksum, read long ago, not read yet, gone, touched, damaged), and the completeness of an experiment that has adopted files alone, beside the downloaded ones, and in the place of one that failed.

## 6.10 `colligo adopt`

`internal/adopt/adopt_test.go` runs on the real disk with a real study database. The criterion of the slice: a file that starts as an SRA archive, of 3 groups, is adopted, one byte of group 1 is flipped under the same `stat`, and `verify --deep` names `group 1 of 3`. The adopted file is the same inode with the same content, time and mode, and nothing appears beside it. A table gives what each content, MD5 and declared format ends in, and `verify` agrees with it. Adopting again reads only what is not under custody, a new declaration is judged on a new read, and a content that is not the one the study took stays `stale` however many times it is adopted. Mates adopted in two batches are compared, files of two samples numbered `_1` and `_2` are not, and a pair that could not be compared is said.

`internal/adopt/check_test.go` gives a request with a problem of every kind: each one is named with its line, and the study holds nothing after it. It also reads the lists: the order of the columns, a byte order mark, CRLF, quoted and empty fields, a spreadsheet, and every refusal with its line.

`cmd/colligo/internal/heavy/adopt_test.go` runs the command: a list with one MD5 is adopted, `status`, `verify` and a second `adopt` agree on it in text and in JSON; every usage error exits 1, says that nothing was adopted and creates no database; a download into an adopted path is refused; and a clock behind the last event stops `fetch`, `adopt` and `verify` until `--permissive`.

## 7. Mutants: benchmark of silent failures

Versioned in the repository, reproducible by anyone. It is not optimisation — it is the evidence that "robust" is a measurement, not an adjective. It is also the project's publishable asset: no other benchmark is known that measures which silent failures each bioinformatics tool lets through (`RELATED.md` §4).

`internal/mutants` makes small studies and damages each one on purpose (session 7.5). Each class declares which failure mode of `RELIABILITY.md` it stands for, the command of Colligo that finds it, and the exit code. The results of Colligo and of eleven other programs are in `BENCHMARK.md`.

| Class             | Mutation                                                          | Mode    |
| ----------------- | ----------------------------------------------------------------- | ------- |
| `truncate`        | cuts at a random offset, including in the middle of a gzip member | M4      |
| `truncate-record` | removes the whole last record, file remains well formed           | M6, M15 |
| `html-body`       | HTML error page with the format's extension                       | M3      |
| `flip-byte`       | one byte changed at a random offset                               | disk    |
| `shift`           | bytes inserted or removed in the middle                           | disk    |
| `short-mate`      | R2 with shortened reads, valid structure                          | M15     |
| `pair-desync`     | one read removed from R2 only                                     | M5      |
| `pair-swap`       | R2 of another sample                                              | M5      |
| `pair-reorder`    | two reads of R2 swapped in the middle; count and ends unchanged   | M5      |
| `chrom-rename`    | `chr1` → `1` in the annotation                                    | M11     |
| `release-swap`    | GTF of another release with the same name                         | M1      |
| `superseded`      | source publishes a different checksum at the same URL             | M2      |
| `suppressed`      | source marks the run as suppressed                                | M16     |
| `chemistry-swap`  | R1 of 10x v2 with metadata declaring v3                           | M17     |
| `matrix-colswap`  | two matrix columns with swapped names; one column removed (no defence yet, `BACKLOG.md`) | M18     |
| `duplicate-run`   | same content under two accessions                                 | M19     |

Three uses:

- **Project suite**, in every PR. `TestEachKindOfDamageIsCaughtAndTheIntactFilesAreNot` runs the real program over the 16 classes, the drawn ones at 12 places each, and asks for the exit code and the finding of each one, and for exit 0 over the same files intact. For `matrix-colswap` it asks that Colligo says the same of both, so that the table changes on the day it learns to tell them apart. A new class enters together with the defence that catches it. `TestTheIndependentVerifierAgreesOnEveryDamagedFile` has every damaged file judged by the independent verifier too (§6.3).
- **Benchmark**, weekly. `TestBenchmarkOfTheKindsOfDamage` gives the same folders to `md5sum -c`, `gzip -t`, `samtools quickcheck`, `seqkit`, `fastq_info`, `fqtools`, FastQC and iSeq. A tool counts only when it accepts the intact files.
- **Failures of a download**, weekly. `TestBenchmarkOfTheFailuresOfADownload` has `colligo get`, `wget -c`, `curl -C -` and `prefetch` download one file while something goes wrong: `{Range ignored, short answer, reset in the middle, 429, a file swapped at its source, ENOSPC}`, at five places of the file each. It records what is on the disk in the end, how many times the command had to be typed, the bytes sent again and the time.

The programs are the real ones, in their own processes, and none of them reaches the network: `enafake` answers for every host behind a proxy (`Server.Environment`), under an authority that lives as long as the test. The disk that fills up is a `tmpfs` in a user namespace.

The tables of `BENCHMARK.md` are written by the tests with `-update`, and compared without it, so that a regression shows up in a diff. The times and the bytes are shown and not compared.

---

## 7.1 Performance

Speed is a measured requirement, not an impression. A versioned benchmark, running on the reference machine declared in the result itself (CPU, disk, filesystem).

| Measurement                                | Comparison floor                                             | Goal                         | Measured today?                                 |
| ------------------------------------------ | ------------------------------------------------------------ | ---------------------------- | ----------------------------------------------- |
| Full `check` of `.fastq.gz`                | pure-Go gunzip (`klauspost/compress`), same file and machine | ≤ 110% of the floor; `zcat \| wc -l` measured and reported | yes, `TestPerformanceFloor`; 107.7% (below) |
| Full `check` of a FASTQ in BGZF            | the same file, one block at a time                           | ≥ 3 times faster on 8 processors | yes, `TestPerformanceOfBlocksInParallel`; 3.4 times (below) |
| Full `check` of BAM                        | `samtools view -c`                                           | ≤ 110% of the floor          | no; BAM does not have a validator yet           |
| Hash of an uncompressed file               | the slowest of `md5sum`, `sha256sum`, `b3sum -j1`            | ≤ 120% of the floor          | yes, `TestPerformanceHash`; goal not met (§7.1) |
| Second run, 10 thousand unchanged files    | —                                                            | ≤ 5 s on SSD                 | yes, `TestPerformanceSecondRunOfTenThousandFiles`; 0.5 s with 100 groups a file |
| Allocations per record in the FASTQ parser | —                                                            | 0                            | yes, `testing.AllocsPerRun` in `format`         |
| `get` with full verification               | plain `curl`, same file and local server                     | ≤ 105% of the floor          | yes, `TestPerformanceGetAgainstCurl`; see below |

The reference machine and the baseline live in `testdata/perf/<machine>/`: `machine.md` (hardware, governor, power), `baseline.json` (three recorded runs per test) and the CPU and memory profiles `cpu.pprof` and `mem.pprof`. The profiles are built with `-trimpath` and scrubbed of the binary path, and nothing with a user name or a directory is committed.

**Regression gate.** With `COLLIGO_PERF_MACHINE=<machine>`, `TestPerformanceFloor` and `TestPerformanceHash` measure five rounds, take the median of each gated measurement (the time of `Compute` and its ratio to each floor) and compare it with the median of the recorded runs. The test fails when the median is worse than the tolerance recorded in `baseline.json` (`tolerance_percent`, 5% when absent; 10% on the reference machine, see its `machine.md`). The median, not the best, because a baseline made of best times is a number the machine reaches only on its best day. The baseline is recorded in quiet conditions: mains power, turbo off for the duration of the measurement, no other programs, five runs appended with `COLLIGO_PERF_RECORD=1`. The conditions the machine exposes are recorded in `baseline.json` (`conditions`: `intel_pstate_no_turbo`, `cpu_governor`, `on_mains_power`, read from `/sys`); a condition the machine does not expose is neither recorded nor required. Before measuring, the gate compares the current conditions with the recorded ones and refuses to compare when they differ, naming the condition that changed and the command that restores it; recording refuses to mix runs made under different conditions. Load on the machine is not exposed and is not checked. If identical measurements still spread by more than the tolerance, `machine.md` says the machine is not a valid reference. It is a local check and never runs in CI: the GitHub runner is a different, shared machine in every run, so a time recorded here means nothing there and the variation between runners is larger than the tolerance.

**Last measurement.** Session 3.3 added the read-order digest to the FASTQ extractor (`fastq-5`, RELIABILITY M5). Measured on the reference machine under the recorded conditions, with go1.26.3, against `main` just before it: `check` takes 15.72 s, 107.7% of the pure-Go gunzip (14.52 s) and 135.2% of `zcat | wc -l`, against 15.70 s and 108.0% on `main`. The difference is within the spread between rounds (1.8% to 4.2%), the 110% goal holds, and the gate passes (2.4% above the median of the recorded `check_s`, tolerance 10%).

**`fastq-6`.** The extractor now looks at every byte of the sequence and quality lines, and parses in a goroutine of its own beside the inflate. On the same machine, not under the recorded conditions (another program was running), with go1.27.5 and `perf_256mb.fastq.gz`, three alternated runs: `Compute` with hashes takes 5.82 s against 6.38 s before the change.

**Blocks in parallel (session 7.5).** `colligo validate` of a FASTQ of 192 MiB in 88 MB of BGZF, by the program before the change and by the one after it, in turns, on the laptop of `testdata/perf/i5-8250u-sata-btrfs` (4 cores, 8 threads), not under its recorded conditions (turbo on, desktop open), with go1.26.12. Medians of 7 rounds with 8 processors and of 3 with fewer (`taskset`):

| Processors | One block at a time | In parallel | |
| --- | --- | --- | --- |
| 1 | 3.44 s | 3.35 s | 1.0 times |
| 2 | 2.98 s | 1.75 s | 1.7 times |
| 4 | 2.93 s | 0.93 s | 3.2 times |
| 8 | 2.97 s | 0.88 s | 3.4 times |

The first version was only 2.2 times faster with 8 processors, and used almost twice the processor time of the sequential reader. The goroutines each had a reader of its own, but the readers were small and side by side in memory, on one cache line, and each byte that one of them read took the line from the others. Each goroutine now has its state in one allocation. After that the FASTQ parser, which is one goroutine, was what took longest: it looks at the bases 8 at a time, as it did with the qualities. A file that compresses better leaves less to gain, because there the parser is a larger part of the time.

**Real reads (session 7.6).** The file above is drawn at random, and compresses less than what a sequencer writes. In a real file with reads of 125 bases the gain was 2.1 times, and 1.8 with reads of 50, since the parser took more time by the read than by the base. It now takes a record that is whole and ordinary at once, and counts the reads of one length together: 3.0 and 2.4 times. Long reads were at 3.4 and 3.5 before that, and still are. The four files are in `VALIDATION.md`, "The trial of slice 7".

**Hash floor.** `Compute` computes BLAKE3, MD5 and SHA-256 in parallel from one read (SPEC §7), so the floor is the slowest of the three run alone on the same file: `md5sum`, `sha256sum` and `b3sum --num-threads 1`. On the reference machine, without SHA-NI, that is `sha256sum`. The goal is 120% of that floor, and the test enforces it. `b3sum` with all threads is only reported: it computes one hash on every core.

The switch from `compress/gzip` to `klauspost/compress/gzip` only enters with the result of this benchmark showing a gain.

**`get` against `curl`.** `TestPerformanceGetAgainstCurl` (in `acquire`, opt-in with `COLLIGO_PERF=1`) serves `perf_1024mb.fastq.gz` from `COLLIGO_PERF_DIR` (1 GiB of FASTQ, 433 MiB gzipped) on a local `httptest` server with an `ETag`, and alternates `curl -sS -o` with `acquire.Get` of one declared run, `--jobs 1`, for `COLLIGO_PERF_ROUNDS` rounds (default 3); it logs the medians and the ratio and fails only if a download fails. `COLLIGO_PERF_RATE_MB` throttles the server, so the network is the bottleneck as with a real source: the goal of 105% holds there. Unthrottled, the test reports the ceiling instead, which is the speed of the verification that `curl` does not do. Measured in session 3.5 on the laptop of `testdata/perf/i5-8250u-sata-btrfs`, not under its recorded conditions (turbo on, desktop open), with go1.26.3, medians of 3 rounds:

| Server | `curl` | `get` | `get` / `curl` |
| --- | --- | --- | --- |
| 20 MiB/s | 21.66 s | 21.68 s | 100.1% |
| 24 MiB/s | 18.05 s | 18.36 s | 101.7% |
| no limit | 0.51 s | 17.61 s | ceiling: about 25 MiB/s of gzip, 58 MiB/s of FASTQ |

The verification runs while the bytes arrive, so below its ceiling `get` costs what the network costs. No group-level fsync batching was needed. A real ENA file of 1 GB could not be the floor from this machine: the link gives 30 to 150 KB/s per connection and `curl` died with a reset on two of three tries (VALIDATION, "`colligo get`").

---

## 7.2 Resources and limits

`Compute` is measured against hostile or large input, so that a memory regression breaks the suite instead of showing up on a server.

| Test                                       | Input                                                                      | What it asserts                                                                                                                                                      |
| ------------------------------------------ | -------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| gzip with a huge ratio                     | 2 GiB of zeros, ~2 MiB compressed, generated in streaming                  | terminates, exact `uncompressed_bytes`, heap peak ≤ 32 MiB above the baseline                                                                                        |
| BGZF with a huge ratio                     | 4,096 blocks of 64 KiB of zeros, and 6 of 16 MiB, which no block can hold  | exact `uncompressed_bytes`, heap peak ≤ 32 MiB above the baseline: few blocks wait at a time, and one that inflates to more than a block can hold is not kept          |
| 20 million short reads (`COLLIGO_SLOW=1`)  | ~1.1 GiB generated in streaming, lengths 20 to 24                          | exact histogram, `read_ends`, MD5 and counts; peak ≤ 32 MiB; last quarter does not grow                                                                              |
| file that shrinks or grows during the read | truncated or appended when half was read                                   | `Compute`: size and hashes are of the bytes actually read and it does not flag the change; what flags it is `CheckFile` (`changed_during_read`, `RELIABILITY.md` M2) |
| allocations per MiB read                   | plain FASTQ, gzip FASTQ and BGZF FASTQ, slope between a small and a large input | ≤ 100 allocations and ≤ 16 KiB allocated per additional MiB                                                                                                          |
| single read                                | `CheckFile` and `CheckAll`, measured by `rchar` of `/proc/self/io` (Linux) | each byte read exactly once; `Discover` reads at most 64 KiB per file                                                                                                |
| long reads (`internal/facts/longread_test.go`)      | Nanopore and PacBio headers, reads of 1 b to 3.1 Mb (one of 2 MiB), `\n` and `\r\n`, plain and gzip | every read and base counted, the 2 MiB and 3.1 Mb lengths in the histogram, `read_ends` of the first and last read; a long read cut inside its sequence or quality, plain or inside a whole gzip, is invalid; 5000 distinct lengths fill the 4096 buckets and count the rest in `length_overflow` with every base still counted |

The limits start from the structural floor, not from what today's machine does: the read ring has 8 buffers of 1 MiB, made as they are needed, the ring of the content 4 of 256 KiB, and the decompressor plus the extractor stay below 1 MiB, so the measured peak is between 4 and 13 MiB and the 32 MiB ceiling leaves headroom for the garbage collector. Retaining more than 1.5% of the decompressed output (32 MiB of 2 GiB) already exceeds the ceiling. The measured allocation slope is one or two allocations per MiB on an idle machine and up to some tens on a busy one, where the goroutines take turns more often; the limits catch one allocation per record (thousands per MiB) or a new buffer per chunk (1 MiB per MiB).

Long reads (session 3.7) are the first data of their kind. The FASTQ extractor keeps at most 64 KiB of a line, enough for any read ID, and counts the length of every line whole, so a sequence or quality line of any length costs no memory beyond that; detection reads the first byte, and `check --quick` the first 64 KiB and the last byte, so neither needs a whole record. The search for a line buffer with a fixed limit (`bufio.Scanner`, whose default is 64 KiB, or a fixed array) found none on the path of a FASTQ line; the tests fix that.

`COLLIGO_SLOW=1` turns on the tests that take minutes (20 million reads: about 9 s without `-race` and 50 s with). Without the variable they skip and the message says how to turn them on. CI does not set it.

---

## 8. Mechanical rules

A rule that a tool checks does not depend on someone remembering. The last column says what runs today.

| Rule                               | Tool                                               | Today                        |
| ---------------------------------- | -------------------------------------------------- | ---------------------------- |
| Core does not import `source/*`    | test in `internal/archtest`, over the import graph | runs                         |
| Light door does not import `store` | same test                                          | runs                         |
| Raw `string` where `secret.*` fits | own `go/analysis` analyzer (`noleak`)              | runs                         |
| Only adapters' packages are public | test in `internal/archtest`                        | runs                         |
| No `init()` with side effects      | test in `internal/archtest`                        | runs                         |
| Comments are short GoDoc           | test in `internal/archtest`                        | runs                         |
| No `go run` in CI or the Makefile  | test in `internal/archtest`                        | runs                         |
| Actions of GitHub alone, by commit | test in `internal/archtest`                        | runs                         |
| Names of files, JSON keys, flags   | test in `internal/archtest`                        | runs                         |
| Packages and flags of the SPEC     | test in `internal/archtest`                        | runs                         |
| Case of initialisms, receivers     | `staticcheck`, with `staticcheck.conf`             | runs                         |
| Race                               | `go test -race -count=2 ./...`                     | runs                         |
| Tracked real fixture               | `git ls-files` matched against forbidden patterns  | runs                         |
| Secret in the history              | `gitleaks` in CI and before each commit            | runs                         |
| Goroutine leak                     | `goleak` in every concurrency test                 | in `facts` only              |
| Stable public surface              | `apidiff` against the last tag                     | planned (§9)                 |
| No non-configured host             | instrumented transport under a restricted study    | runs today                   |
| Real assertion coverage            | `gremlins` (mutation), quarterly, core only        | planned (§9)                 |

The repository lets a workflow use the actions of GitHub alone, and refuses any other after the merge, when a weekly workflow runs for the first time. A tool that has no such action is downloaded by version and SHA-256, as `tla2tools.jar` and `micromamba` are.

`-count=2` catches state leaking between runs. Mutation score is the only metric that answers "would my suite catch a hidden bug?" — coverage only says how much code ran.

---

### External tools

Some tests compare Colligo with programs that are not ours: the verifier `tools/verify_cert.py` (Python with the `blake3` package) and `b3sum`. A test that depends on them never passes silently without having run:

| Situation                                                         | Result                                                          |
| ----------------------------------------------------------------- | --------------------------------------------------------------- |
| `COLLIGO_PYTHON` set and the interpreter does not import `blake3` | fails                                                           |
| `COLLIGO_REQUIRE_PYTHON=1` and no Python with `blake3`            | fails                                                           |
| nothing set and no Python with `blake3`                           | skips, and the message says how to turn the skip into a failure |
| `COLLIGO_REQUIRE_B3SUM=1` and no `b3sum`                          | fails                                                           |
| no `b3sum` and no variable                                        | the comparison does not run and the test logs that              |

CI sets `COLLIGO_REQUIRE_PYTHON=1` and `COLLIGO_REQUIRE_B3SUM=1`. The performance benchmark is opt-in via `COLLIGO_PERF=1`, because it measures speed and not correctness. The resource tests that take minutes are opt-in via `COLLIGO_SLOW=1`, because they cost time and no extra correctness in day-to-day work.

### `COLLIGO_*` variables

| Variable                 | Effect                                                                                                                                                           |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `COLLIGO_PYTHON`         | path of the Python interpreter with `blake3` used by the `tools/verify_cert.py` tests; if set and the interpreter does not import `blake3`, it fails             |
| `COLLIGO_REQUIRE_PYTHON` | `1` turns the absence of Python with `blake3` into a failure, instead of a skip                                                                                  |
| `COLLIGO_REQUIRE_B3SUM`  | `1` turns the absence of `b3sum` into a failure, instead of a log record                                                                                         |
| `COLLIGO_PERF`           | any non-empty value turns on `TestPerformanceFloor`; without it the test skips                                                                                   |
| `COLLIGO_PERF_DIR`       | directory where the benchmark stores and reuses the generated `.fastq.gz`; without it, it uses a temporary directory of the test and generates again on each run |
| `COLLIGO_PERF_MACHINE`   | name of the directory in `testdata/perf/` with the baseline of this machine; turns on the 5% regression gate of §7.1                                             |
| `COLLIGO_PERF_TOLERANCE_PERCENT` | with `COLLIGO_PERF_RECORD`, stores this tolerance in `baseline.json` |
| `COLLIGO_PERF_RECORD`    | any non-empty value appends the run to `baseline.json` instead of comparing (needs `COLLIGO_PERF_MACHINE`)                                                       |
| `COLLIGO_BENCHMARK`      | any non-empty value turns on the comparison with other tools (§7); one that is missing is a failure, and `internal/mutants/environment.yml` lists them                 |
| `COLLIGO_SLOW`           | any non-empty value turns on the resource tests that take minutes (§7.2)                                                                                         |

### Performance benchmark

```
COLLIGO_PERF=1 COLLIGO_PERF_DIR=/path/with/space go test ./internal/facts -run TestPerformance -v
```

The test generates a `.fastq.gz` with 1 GiB of decompressed FASTQ (100-base reads, fixed seed), measures three times (best time) the pure-Go gunzip, `zcat | wc -l` and `Compute` with hashes, and prints the three times and the ratios. It fails if `Compute` exceeds 110% of the pure-Go floor; the ratio against `zcat | wc -l` is only reported. `TestPerformanceHash` generates 1 GiB of uncompressed FASTQ and measures `Compute` with hashes against the slowest single hash (goal 120%, enforced) and against `b3sum` (reported). It needs `b3sum`, `md5sum` and `sha256sum`, and `COLLIGO_REQUIRE_B3SUM=1` turns the absence of `b3sum` into a failure. `TestPerformanceFloor` requires `zcat` on the `PATH`. `go test ./internal/facts -bench ComputeFastqGz` measures the same `Compute` over a generated file with 256 MiB decompressed as a plain Go benchmark, with no goal.

---

## 9. What CI runs

| Check                                                                                                                                         | When          | Runs today / planned         |
| --------------------------------------------------------------------------------------------------------------------------------------------- | ------------- | ---------------------------- |
| branch name, PR title and message of each commit (`.github/check-names.sh`, which also self-tests)                                            | PR            | runs today                   |
| `gitleaks` over the history, and the self-test of the pre-commit hook (`.github/check-pre-commit.sh`)                                         | PR and `main` | runs today                   |
| tracked real fixture (`git ls-files testdata/real`)                                                                                           | PR and `main` | runs today                   |
| `gofmt`, `go build`, `go vet`, and `go vet` for macOS and Windows, which compile and are not tested | PR and `main` | runs today |
| `secret` type analyzer (`noleak`)                                                                                                             | PR and `main` | runs today                   |
| `go test -race -count=2 -timeout 20m` over every package, in two jobs (`packages`), which includes the import-graph and two-doors rule tests, the Python verifier and the comparison with `b3sum` | PR and `main` | runs today                   |
| `Fuzz*` targets running only the corpus seed (inside `go test`)                                                                               | PR and `main` | runs today                   |
| TLC over `spec/resume.tla`: the model, its liveness and one mutant per defence (`spec/check.sh`, `model` job, not required)                      | PR and `main` touching `spec/` | runs today |
| `staticcheck`, pinned by version | PR and `main` | runs today |
| `govulncheck` over the dependencies and the standard library (`vulnerabilities` job, not required: an advisory published today is not the fault of the PR open today) | PR, `main` and weekly | runs today |
| `sourcetest` of all public sources (inside `go test`) | PR and `main` | runs today |
| Colligo's mutant suite (inside `go test`), §7                                                                                                  | PR and `main` | runs today                   |
| fuzz 60 s per target (`fuzz` job, parallel to `test`, informative, not required)                                                              | PR            | runs today                   |
| `apidiff` against the last tag                                                                                                                | PR            | planned, for `v1.0.0`: until then any minor may change the interface |
| `COLLIGO_SLOW=1 go test -race ./...` (`slow` job of `weekly.yml`)                                                                             | weekly        | runs today                   |
| fuzz 30 min per target, corpus cached between weeks (`fuzz` job of `weekly.yml`)                                                              | weekly        | runs today                   |
| fixture drift (`drift` job of `weekly.yml`, §3) | weekly | runs today |
| tables of `BENCHMARK.md` against the tools of `internal/mutants/environment.yml` (`benchmark` job of `weekly.yml`) | weekly | runs today |
| performance benchmark and 5% regression gate (`TestPerformance*`)                                                                             | by hand       | never in CI                  |
| mutation testing                                                                                                                              | quarterly     | planned                      |

CI runs on `pull_request` and on `push` to `main`, never on the push of a branch without a PR. The weekly workflow runs on `schedule` and `workflow_dispatch`. GitHub disables scheduled workflows after 60 days without activity in the repository; a quiet repository needs a manual `workflow_dispatch` (or any commit) to bring the weekly job back.

**One check is required.** The branch rule asks for `test` alone, a job that runs nothing but the question whether `checks` (names, secrets, formatting, vet, analyzers) and `packages` (the tests) passed. It runs even when one of them failed (`if: always()`): GitHub counts a skipped job as passed, so without it the failure would let the merge through. A new job that must block a merge goes into its `needs`.

**The slowest packages have a job of their own.** `downloader`, `facts` and `cmd/colligo` take 6 to 8 minutes each beside the others, and `go test` gives up at 10 by default: a slower runner failed them without a defect. They run apart, and every package has 20 minutes. The rest is what `go list` gives without those three, so a new package is always in one of the two.

**Never in CI:** any test with the `restricted` build tag.
