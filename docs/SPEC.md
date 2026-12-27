# Colligo — Technical Specification

Declarative document. It describes **what exists**, without narrative. For the why, see `DESIGN.md`. For the defences against silent error, `RELIABILITY.md`. For leakage of restricted data, `CONFIDENTIALITY.md`. Implement from here.

Module: `github.com/colligo-go/colligo`
Go: the version pinned in `go.mod`.
SQLite driver: `modernc.org/sqlite`.
BLAKE3: `lukechampine.com/blake3`.

---

## 1. Package structure

```
colligo/
├── cmd/colligo/      CLI: light door, with the heavy door in cmd/colligo/internal/heavy (§16)
├── model/            exported core types
├── secret/           Secret, Name, Endpoint
├── logf/             typed log fields; no `string` field for path, URL or credential
├── transport/        HTTP over the declared hosts: metadata, and data with `Range` and `If-Range`; minimal surface
├── source/           one sub-package per source, with no access to disk or database
│   ├── dfam/
│   ├── ena/
│   ├── encode/
│   ├── ensembl/
│   ├── gencode/
│   └── pdb/
├── sourcetest/       adapter conformance suite
├── examples/         `clinic/`, an adapter of another module, with its test
├── internal/         everything else, closed to other modules
│   ├── facts/        single streaming read: BLAKE3 tree with Bao outboard, MD5, SHA-256 and format facts
│   ├── format/       structural validators that also extract facts
│   ├── checksum/     known vectors of BLAKE3, MD5 and SHA-256, run before any hash
│   ├── identity/     identification by content: seqcol, GTF header, hash against official checksums
│   ├── compat/       comparison of coordinate systems by Sequence Collections (§16 "`compat`")
│   ├── library/      the types of an experiment, and which libraries of a source contradict each one (§16 "`fetch`")
│   ├── verifier/     the assertions of a file, of a pair and of a source declaration, from the facts of one read
│   ├── diagnoses/    versioned catalogue of diagnoses: observation, probable cause, action
│   ├── request/      turns what the user typed into one request: paths, folders, list files, samplesheets, source references (§16 "Input"); reads no data file, only the first 64 KiB of a folder entry to tell data from clutter
│   ├── samplesheet/  reads nf-core samplesheets (rnaseq and generic) and resolves their paths; never opens a data file
│   ├── md5sum/       reads the MD5 list that comes with a download and finds the file that each line names (§16 "Input"); never opens a data file
│   ├── listing/      the small file in which a source publishes the checksums of a folder, such as the `MD5SUMS` of GENCODE (§15)
│   ├── render/       presentation of a report, apart from the checks: text, json, theme, format, progress (§16 "Text output")
│   ├── lockfile/     reads and writes `colligo.lock`, the lock of an analysis (§13)
│   ├── manifest/     the portable manifest of a study, its attestation, the table of its files, and the certificate of a file (§13)
│   ├── downloader/   the resumable download of one file to `.part`, over one connection or several, its progress journal and state file, the free-space guard, and AIMD per domain (§5, §12)
│   ├── acquire/      the downloads of one accession, judged against its declaration; `get` and `fetch` share it
│   ├── config/       the configuration of the heavy door, a strict subset of TOML (§14)
│   ├── store/        the study database, opened per §2; embedded migrations
│   ├── fetch/        `colligo fetch`: metadata, downloads and facts into the study database
│   ├── adopt/        `colligo adopt`: takes files already on disk under custody (§6)
│   ├── doctor/       `colligo doctor` and `colligo redact-report`: examines where a study runs, and names nothing of it (§16)
│   ├── custody/      `colligo verify` and `colligo status` over the study database: the funnel and the scrub over the files under custody, and the custody of each one in time; the lock and the manifest of what a study holds (§13)
│   ├── upstream/     what a source declares now, and what its archive says of the runs it no longer lists; both doors ask through it (§9)
│   ├── drift/        the weekly job that compares the recorded fixtures with the live sources
│   └── …             helpers: noleak, fsaccess, exttool, corpus, buildinfo, archtest, suggest, csvtable, printable, guard, and the test helpers enafake, encodefake, fsfake, journaltest, sentineltest, crashtest and mutants, which the program never reaches (verified in test)
├── spec/             TLA+ model of resume, rename and the state machine, checked by TLC in CI (`TESTING.md` §6.2)
└── tools/            independent certificate verifier, the checksum table generator and the MultiQC plugin (Python)
```

The tree is what exists, and a test holds it to the folders of the repository, as it holds every flag that this document names to the code. Until session 7.1 it was "the destination", with the packages of later slices in it, and nobody could tell a promise from a fact. What comes next is in `ROADMAP.md`, and what was postponed in `BACKLOG.md`. The coverage of failure modes comes from the versioned synthetic corpus and from the tests of each defence.

**Public packages, verified in test:** only what an adapter written outside this repository needs is public: `model`, `secret`, `logf`, `transport`, `source/*` `sourcetest`, and `cmd/colligo/study`, which runs the commands with that adapter. `examples/clinic` uses them as another module would. The rest is in `internal/`, which the Go compiler closes to other modules, so it changes without breaking anyone (`DESIGN.md` §3).

**Import graph rule, verified in test:** `model`, `store`, `adopt`, `downloader`, `verifier`, `facts`, `format`, `checksum`, `identity`, `samplesheet`, `lockfile`, `manifest`, `compat` and `request` do not import `source/*`; `request` does not import `verifier`, `facts`, `store`, `transport`, `source/*` or `render`; `transport` imports neither `store` nor `source/*`. An adapter is built where it is used, never registered by an `init()` with side effects.

**Two-doors rule, verified in test:** the path of `colligo check`, `validate`, `identify`, `get`, `lock` of loose files, `attest` and `compat` does not import `store`: neither `acquire`, `verifier`, `identity`, `config`, `lockfile`, `manifest`, `upstream`, `source/*` and `sourcetest` nor any file of `cmd/colligo` reaches it, except `cmd/colligo/heavy.go`, which holds only the dispatch to `cmd/colligo/internal/heavy` and is called only from `run` in `main.go`. A rule of these tests about a package that does not exist fails, so a folder that moves takes its rules with it. `facts`, `format`, `samplesheet`, `request`, `identity`, `compat`, `transport` and the metadata part of `source/*` do not depend on a database.

---

## 2. PRAGMAs

Opening per `CONTRACT.md` §2, identical in Scribo. Apply on every connection and **read back** to confirm they took effect.

```
foreign_keys = ON
journal_mode = <resolved by the filesystem>
synchronous  = NORMAL
busy_timeout = 5000
```

Journal mode: `statfs` on the directory of the database file, once symbolic links are followed; a filesystem that `CONTRACT.md` §2 lists as local → `WAL`; any other → `DELETE`, with a warning. WAL requires shared memory between processes on the same host; over NFS it is silent corruption. An explicit override is recorded in `tool_runs`. Write transactions open with `_txlock=immediate`.

`*sql.DB` is a pool; a PRAGMA via `db.Exec` configures only one connection. The PRAGMAs go in the DSN, which the driver applies to every new connection:

```
file:study.db?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate
```

The read-back runs in the new-connection hook, not once at opening. A divergence between the requested value and the value read → `fatal` error. Tables use `STRICT` (SQLite 3.37+). `mmap_size` and `cache_size` are tunable.

What `store.Open` does (session 3.6):

- **Journal mode.** `statfs` on the directory of the database file (`syscall.Statfs`: `f_type` on Linux, `f_fstypename` on macOS), compared with the local filesystems of `CONTRACT.md` §2. A symbolic link is followed first (`fsaccess.RealDir`), also when the file it leads to does not exist yet, because SQLite creates it there; `files.path` still starts from the directory of the link. Listed → `WAL`. Any other, a filesystem nobody has heard of included, → `DELETE` and a warning that the CLI prints on stderr with its name, or its `f_type` in hexadecimal: `DELETE` is safe everywhere, `WAL` is not. On a system other than these two every filesystem is `unknown`. `--journal-mode delete` (`store.WithJournalMode`) overrides a local `WAL`; `--journal-mode wal` on a filesystem that is not listed is refused before the database is opened. The override is part of the effective configuration, so it reaches `tool_runs` through `config_hash`, and the flag through `argv_shape`.
- **Connections.** Each `Store` builds its own `modernc.org/sqlite` `Driver` with the read-back registered as its connection hook (`Driver.RegisterConnectionHook`) and opens the pool through a `driver.Connector` of its own (`sql.OpenDB`), so no `init()` and no process-wide hook is needed. The hook reads back every `_pragma` of the DSN (`foreign_keys`, `journal_mode`, `synchronous`, `busy_timeout`) and returns `store.PragmaError`, code `pragma_ineffective`, `fatal`, on a divergence; the connection is then refused. `_txlock=immediate` is a setting of the driver, not a PRAGMA, so it has nothing to read back.
- **Contract tables.** Before anything is written, the shape of `tool_runs`, and of `result_inputs` and `input_signals` when Scribo has created them, is compared with the DDL of `CONTRACT.md` §3 the way Scribo compares it: `pragma_table_info` (position, name, type, `NOT NULL`, default, primary key), `pragma_foreign_key_list` and the `strict` column of `pragma_table_list`, against the same DDL executed in an in-memory database. A difference is `store.ContractError`, code `contract_mismatch`, `fatal`, and the database is left untouched. Then `tool_runs` is created with the contract's DDL when it is missing, and the migrations of §3 run. Colligo never creates `result_inputs` or `input_signals`.

---

## 3. SQLite schema

```sql
CREATE TABLE schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
) STRICT;

CREATE TABLE study_meta (
    key        TEXT PRIMARY KEY,
    value      BLOB NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE sources (
    id             TEXT PRIMARY KEY,
    classification TEXT NOT NULL CHECK (classification IN ('public','restricted')),
    declared_at    TEXT NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS tool_runs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    contract_version INTEGER NOT NULL,
    tool             TEXT NOT NULL CHECK (tool IN ('colligo','scribo')),
    tool_version     TEXT NOT NULL,
    git_sha          TEXT NOT NULL,
    go_version       TEXT NOT NULL,
    host             TEXT,
    step             TEXT,
    config_hash      TEXT,
    argv_shape       TEXT NOT NULL,
    started_at       TEXT NOT NULL,
    ended_at         TEXT,
    exit_code        INTEGER
) STRICT;

CREATE TABLE experiments (
    id                  TEXT PRIMARY KEY,
    source              TEXT NOT NULL REFERENCES sources(id),
    type                TEXT NOT NULL,
    condition           TEXT,
    organism            TEXT,
    declared_at         TEXT NOT NULL,
    fetched_at          TEXT,
    expected_file_count INTEGER,
    expected_set_hash   TEXT,
    status              TEXT NOT NULL DEFAULT 'pending'
) STRICT;

CREATE TABLE samples (
    id                 TEXT PRIMARY KEY,
    experiment_id      TEXT NOT NULL REFERENCES experiments(id),
    accession          TEXT NOT NULL,
    role               TEXT NOT NULL,
    replicate          TEXT,
    paired             INTEGER,
    confidence         TEXT NOT NULL,
    source_status      TEXT,
    source_checked_at  TEXT,
    UNIQUE(experiment_id, accession)
) STRICT;

CREATE TABLE files (
    id                 TEXT PRIMARY KEY,
    sample_id          TEXT NOT NULL REFERENCES samples(id),
    origin             TEXT NOT NULL CHECK (origin IN ('fetched','adopted')),
    url                TEXT,
    url_query_stripped INTEGER NOT NULL DEFAULT 0,
    path               TEXT,
    path_part          TEXT,
    format             TEXT,
    format_confidence  TEXT,
    size_expected      INTEGER,
    md5_expected       TEXT,
    sha256_expected    TEXT,
    reads_expected     INTEGER,
    bases_expected     INTEGER,
    blake3_root        TEXT,
    outboard_path      TEXT,
    etag               TEXT,
    last_modified      TEXT,
    pair_id            TEXT,
    supersedes         TEXT REFERENCES files(id),
    status             TEXT NOT NULL DEFAULT 'pending',
    attempts           INTEGER NOT NULL DEFAULT 0,
    last_verified_at   TEXT,
    verified_size      INTEGER,
    verified_mtime     TEXT,
    verified_inode     INTEGER,
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL,
    UNIQUE(sample_id, url, supersedes)
) STRICT;

CREATE TABLE file_groups (
    file_id     TEXT NOT NULL REFERENCES files(id),
    idx         INTEGER NOT NULL,
    byte_offset INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    cv          TEXT,
    state       TEXT NOT NULL DEFAULT 'pending',
    PRIMARY KEY (file_id, idx)
) STRICT;

CREATE TABLE facts (
    root              TEXT NOT NULL,
    kind              TEXT NOT NULL,
    extractor_version TEXT NOT NULL,
    value             BLOB NOT NULL,
    extracted_at      TEXT NOT NULL,
    run_id            INTEGER REFERENCES tool_runs(id),
    PRIMARY KEY (root, kind, extractor_version)
) STRICT;

CREATE TABLE file_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    file_id     TEXT NOT NULL REFERENCES files(id),
    from_status TEXT,
    to_status   TEXT NOT NULL,
    reason      TEXT,
    occurred_at TEXT NOT NULL
) STRICT;

CREATE TABLE raw_responses (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id        INTEGER NOT NULL REFERENCES tool_runs(id),
    source        TEXT NOT NULL REFERENCES sources(id),
    endpoint      TEXT NOT NULL,
    accession     TEXT NOT NULL,
    body          BLOB,
    body_encoding TEXT NOT NULL CHECK (body_encoding IN ('zstd','none','hash_only')),
    body_hash     TEXT NOT NULL,
    body_size     INTEGER NOT NULL,
    fetched_at    TEXT NOT NULL
) STRICT;

CREATE TABLE discrepancies (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id        INTEGER NOT NULL REFERENCES tool_runs(id),
    experiment_id TEXT REFERENCES experiments(id),
    file_id       TEXT REFERENCES files(id),
    field         TEXT NOT NULL,
    declared      TEXT,
    observed      TEXT,
    severity      TEXT NOT NULL CHECK (severity IN ('fatal','blocking','advisory')),
    resolved      INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL
) STRICT;

CREATE TABLE reference_assets (
    id                 TEXT PRIMARY KEY,
    experiment_id      TEXT NOT NULL REFERENCES experiments(id),
    asset_kind         TEXT NOT NULL CHECK (asset_kind IN ('fasta','transcripts','gtf','gff3','blacklist','proteome')),
    assembly           TEXT NOT NULL,
    release            TEXT,
    release_confidence TEXT NOT NULL,
    chromosome_naming  TEXT,
    seqcol_digest      TEXT,
    coord_digest       TEXT,
    file_id            TEXT NOT NULL REFERENCES files(id)
) STRICT;

CREATE TABLE experiment_references (
    experiment_id TEXT NOT NULL REFERENCES experiments(id),
    asset_id      TEXT NOT NULL REFERENCES reference_assets(id),
    PRIMARY KEY (experiment_id, asset_id)
) STRICT;

CREATE TABLE derived_files (
    id               TEXT PRIMARY KEY,
    path             TEXT NOT NULL,
    format           TEXT,
    blake3_root      TEXT,
    classification   TEXT NOT NULL,
    builder          TEXT NOT NULL,
    builder_version  TEXT NOT NULL,
    params_hash      TEXT NOT NULL,
    built_at         TEXT NOT NULL,
    run_id           INTEGER NOT NULL REFERENCES tool_runs(id)
) STRICT;

CREATE TABLE derived_parents (
    derived_id  TEXT NOT NULL REFERENCES derived_files(id),
    parent_kind TEXT NOT NULL CHECK (parent_kind IN ('file','derived')),
    parent_id   TEXT NOT NULL,
    PRIMARY KEY (derived_id, parent_kind, parent_id)
) STRICT;

CREATE TABLE chipseq_samples (
    sample_id       TEXT PRIMARY KEY REFERENCES samples(id),
    target          TEXT,
    input_sample_id TEXT REFERENCES samples(id),
    antibody        TEXT
) STRICT;

CREATE TABLE rnaseq_samples (
    sample_id    TEXT PRIMARY KEY REFERENCES samples(id),
    treatment    TEXT,
    strandedness TEXT,
    time_point   TEXT
) STRICT;

CREATE TABLE singlecell_samples (
    sample_id    TEXT PRIMARY KEY REFERENCES samples(id),
    library_type TEXT,
    chemistry    TEXT,
    barcode_read TEXT
) STRICT;

CREATE TABLE tabular_samples (
    sample_id   TEXT PRIMARY KEY REFERENCES samples(id),
    kind        TEXT,
    row_count   INTEGER,
    column_hash TEXT
) STRICT;
```

Schemas of `atacseq_samples`, `methylation_samples` and `wgs_samples` to be defined when each profile is implemented.

The schema is one embedded migration (`internal/store/migrations/0001_schema.sql`), applied in a transaction together with its row in `schema_migrations` (CONVENTIONS, "A migration runs in a transaction"); a database whose `schema_migrations` holds a version newer than the tool knows is refused (`store.SchemaError`). `tool_runs` is not part of the migration: it is a contract table, created before it with the DDL of `CONTRACT.md` §3 (`store.ToolRunsDDL`), which a test compares with the document. A test runs the two SQL blocks of this section in an empty database and compares every table (columns, types, `NOT NULL`, defaults, keys, foreign keys, `STRICT`) and every index with the ones the migration creates. Session 3.6 fills `sources`, `experiments`, `samples`, `files`, `file_groups`, `file_events`, `facts`, `raw_responses` and `reference_assets`; the other tables exist and stay empty.

`study_meta` holds: `study_id`, `classification`, `created_at`, written when the database is created; `configuration:<config_hash>`, the canonical configuration of the runs with that hash (`RELIABILITY.md` M8); `salt`, 32 random bytes, only in a restricted study (`CONFIDENTIALITY.md` §4). The hash of the canary is not there: it is the same in every study and is in the code, where what damages a database cannot reach it. The schema version is in `schema_migrations`. The `salt` never leaves here. The classification never changes: opening a study with another classification is a `store.SchemaError`, and a study is `restricted` when any `[sources.*]` of its configuration is.

`argv_shape` holds the shape of the command with values removed (`fetch --config <value> --jobs <value> <accession>`), never the values.

### Facts and assertions

`facts` is indexed by the BLAKE3 root of the content, not by file. A fact is a pure function of `(content, extractor, version)`: it is never recomputed while the root and the extractor version do not change, and two files with the same content share facts. `value` is canonical JSON.

Fact kinds of v1:

| `kind`        | Content                                                      |
| ------------- | ------------------------------------------------------------ |
| `digests`     | MD5, SHA-256, size                                           |
| `bsd_sum`     | the checksum of the command `sum -r`: 16 bits (`sum`) and the count of blocks of 1 KiB (`blocks`). Taken only when the source declares one |
| `structure`   | detected format, valid or not, reason, offset of the problem; `no_final_newline` when the last line has no line break; `ended` when a CIF or a PDB file shows its own end (`RELIABILITY.md` M4) |
| `records`     | count of records and bases, length histogram; of a structure, the count of atoms |
| `read_ends`   | first and last read ID, without pair suffix; `mate`, 1 or 2 when every read says it is that mate, else 0; `reads`, BLAKE3 of the first 1,000 sequences, empty when they hold no called base |
| `read_order`  | BLAKE3 of every read ID in file order, without pair suffix, each followed by `\n` |
| `seq_names`   | sampled sequence names; inferred chromosome convention; `repeated`, the first name a FASTA gives to two sequences |
| `seqcol`      | Sequence Collection digest, the digest of `names`, `lengths` and `sequences`, `coord_digest`, the one of `sorted_name_length_pairs`, and the count of sequences |
| `gtf_header`  | pragmas of the GTF/GFF3 header                               |
| `entry`       | the entry of an archive that a CIF or a PDB file says it is: `id`, `revision` and `date`. Absent when it says none |
| `read_header` | instrument, run, flowcell and lanes observed in the read IDs |
| `barcode`     | where the T after a 10x barcode and its UMI begins: `after_umi_10`, the reads of 28 bases or more and how many have T at 27 and 28; `after_umi_12`, the ones of 31 or more and how many have T at 29 to 31 but not at both 27 and 28 |
| `matrix`      | (postponed, `BACKLOG.md`) column names, row count, gene ID namespace |

Assertions have no table. They are comparisons computed on demand between facts, `*_expected` columns and declarations of the TOML. An assertion that fails becomes a row in `discrepancies`. A file's custody state is a function of the set of assertions; there is no custody column updated by hand.

`file_groups` holds the chaining values (CVs) of the nodes of the BLAKE3 tree at the 8 MiB level. The complete outboard, in `outboard_path`, is reconstructible from them. The root derived from the CVs is equal to `blake3_root`; a divergence is `fatal`. `state` is `pending` or `verified` while the file is downloaded, and `diverged` for a group whose content no longer matches its `cv` when `verify` read a `done` file again (§7); the `cv` of a diverged group stays the one verified at download.

Rows of `discrepancies` written by `verify` (§7) carry the `run_id` of a `verify` run: `groups_diverged` and `root_mismatch`, `fatal`, and the id of each failed assertion at its severity. A later read of the file that passes sets `resolved` on the rows that `verify` runs wrote for it. `fetch` writes the `blocking` and `fatal` checks that a file, its pair or its run failed (§16). A later `fetch` that judges the file again resolves them, or an `adopt` that compares its pair again, and a `verify` never does: it reads one file, and judges no pair and no run. For a `done` file that it read again and that changed, `fetch` writes `groups_diverged` as `verify` does, and the read that passes once the file was downloaded again resolves it.

`derived_files` says how a file of the study was made from others of it (§6). Its `id` is the one of the row of `files` that holds the same file, of `origin` `adopted`: the groups, the baseline and the last read are there, so a derived file is verified as any other. `derived_parents` has the ids of the files it was made from, in the order they were given, and `parent_kind` is `derived` for one that was made too. `params_hash` is the BLAKE3 of how the program was run, and `built_at` the modification time of the file when it was adopted. These rows are written once and never changed.

`supersedes` is set on a row that replaces a `done` file the source swapped under the same URL (§16, "`fetch`"; `RELIABILITY.md` M2): it holds the id of the row it replaces, which went `done → superseded` in the same transaction and keeps its root, its path and its bytes. A sample and a URL can have many rows, a chain of superseding rows, and exactly one of them is not `superseded`: the row that stands for the file now, which `store.Run.SaveFile` finds whatever row a fetch names. A superseding row has its own path, `<experiment dir>/<first 8 hex digits of its id>/<name>`, so no two rows ever share a path (`idx_files_path_unique`).

`last_verified_at` and the baseline (`verified_size`, `verified_mtime` and `verified_inode`) are written together, only by a read of a `done` file that passed every check, and never by a `stat` alone (`store.Run.MarkVerified`, which refuses a file that is not `done`). The baseline is the `stat` taken with that read: the size, the modification time in UTC to the nanosecond (`2006-01-02T15:04:05.000000000Z`) and the inode, 0 where the system has none (`store.Baseline`). `fetch` writes them when a file becomes `done` and each time a `done` file read again passes (§16, "`fetch`"), so a file just downloaded is not `unverified`. The baseline is the `stat` of the final name right after the read; a change in the instant between the two is not seen by the gate of §7, and `verify --deep` reads it.

### Indexes

```sql
CREATE INDEX idx_files_status        ON files(status);
CREATE INDEX idx_files_sample_id     ON files(sample_id);
CREATE INDEX idx_files_verified      ON files(last_verified_at);
CREATE INDEX idx_files_pair          ON files(pair_id);
CREATE INDEX idx_groups_file         ON file_groups(file_id, state);
CREATE INDEX idx_files_root          ON files(blake3_root);
CREATE INDEX idx_samples_exp_id      ON samples(experiment_id);
CREATE INDEX idx_samples_role        ON samples(role, experiment_id);
CREATE INDEX idx_raw_responses_acc   ON raw_responses(accession, source);
CREATE INDEX idx_discrepancies_open  ON discrepancies(resolved, severity);
CREATE INDEX idx_events_file         ON file_events(file_id, occurred_at);
CREATE INDEX idx_events_run          ON file_events(run_id);
CREATE INDEX idx_derived_parents_rev ON derived_parents(parent_id);
CREATE UNIQUE INDEX idx_files_path_unique ON files(path) WHERE path IS NOT NULL;
CREATE UNIQUE INDEX idx_files_part_unique ON files(path_part) WHERE path_part IS NOT NULL;
```

---

## 4. File state machine

Each transition is a new row in `file_events`, with `run_id`. Never a destructive UPDATE.

| From        | To          | Trigger                                            |
| ----------- | ----------- | -------------------------------------------------- |
| pending     | queued      | enqueued                                           |
| queued      | downloading | worker picked it up                                |
| downloading | verifying   | bytes complete                                     |
| downloading | failed      | network/server error                               |
| downloading | superseded  | `412` or a different validator during the download |
| verifying   | validating  | global checksum matches                            |
| verifying   | failed      | checksum does not match                            |
| validating  | done        | format and pair invariants match                   |
| validating  | invalid     | format or pair does not match                      |
| failed      | retrying    | within the attempt limit                           |
| retrying    | downloading | new attempt                                        |
| failed      | abandoned   | attempts exhausted                                 |
| abandoned   | retrying    | a new run resumes the file with a fresh budget     |
| done        | stale       | reverification detected a change (`verify`, or a `fetch` that read the file again: a group, the size or the root diverges) |
| stale       | verifying   | revalidation triggered                             |
| invalid     | verifying   | revalidation triggered                             |
| done        | superseded  | source published different content at the same URL (`fetch` re-read the bytes against the declaration they were downloaded against, and the source declares now what they do not have; a new row supersedes it) |
| pending     | adopted     | `adopt` registered a pre-existing file             |
| adopted     | verifying   | content verification triggered                     |
| adopted     | stale       | reverification detected a change, as for `done`    |

Only `done` counts toward the completeness a source declared; an `adopted` file is counted beside it (§16, "`status`"). The table is the code: the map of valid transitions is a variable of `model` (`model.CanTransition`, `model.Statuses`) and the tests read from it. `spec/resume.tla` holds the same table as `Transitions`, and TLC checks every event the model commits against it; a Go test parses `Transitions` and `Statuses` out of `spec/resume.tla` and fails on any pair or status that one side has and the other lacks. A journal refuses an event outside the table (`downloader.TransitionError`), and loading a journal whose events do not chain from `pending` through the table is an error, never a guess.

---

## 5. Resume contract

Input: a `File` with an existing `path_part` and `file_groups`.

**One process at a time.** Every step below supposes that no other process writes the same files. So `get` and `fetch` hold a lock on each directory they download into (`acquire.Hold`, the file `.colligo-mutex` in it), and a run of `fetch`, `verify` or `recheck` holds one on the study (`store.BeginRun`, the file `<database>-mutex` beside it), from before the first read to the end. A second process stops with `BusyError`, exit 1, before it reads, requests or writes anything. The lock is an `flock(2)`, which the kernel drops with the process: a killed process holds nothing, and the file it leaves behind stops nobody. A normal end removes the file. `status` takes no lock: it looks at the one of the study to tell a run still going from a killed one. Where the filesystem has no locks, and on systems other than Linux, macOS and the BSDs, one warning says to run one colligo at a time.

1. `stat` on the `.part` → actual size on disk.
2. Re-read from disk the groups marked `verified` and recompute their CVs. Safe point: the end of the longest contiguous prefix of groups whose recomputed CV matches AND ≤ size on disk. Every group after the safe point goes back to `pending`, including one that another connection verified after a gap (§12), in one commit that is durable before step 3.
3. Truncate the `.part` to the safe point.
4. Request `Range: bytes=<safe_point>-`, or, over several connections, one range of whole groups per connection (§12), with `If-Range` of the `etag` or `last_modified` when available.
5. Response `200` with the same validator to a request from a safe point > 0 → `RangeUnsupportedError`, do not write. A request from byte 0 may receive a `200` with the whole body, which is written as if it were a `206` of the whole file: "requires `206`" holds for a resume, not for a first request.
6. Response `412`, or a `200` or `206` with a divergent validator → file swapped at the origin: `downloading → superseded`, `blocking`, do not write. The next `fetch` records the new file in its place (§16, "`fetch`").
7. Response `206` → write from the safe point, computing the CV of each group. A group is marked `verified` only after an `fsync` of the `.part` that covers its bytes, and only once the directory holding the `.part` was synced in this session; the `etag` is committed with the first group or before it.
8. When the session writes byte 0, check the first 64 KiB (the whole file when it is smaller) as soon as they are all there, however small the pieces they arrive in: an HTML page (an error or login page served as the file) is refused whatever the declared format, and the magic bytes of the declared format must match. A group that starts after byte 0 is never checked, because its first bytes are the middle of the file. Divergence → `MagicError`, `fatal`, `.part` preserved, the attempt recorded as `failed`.
9. On completion: MD5, SHA-256 and the format extractors (§7) must have seen the whole file. Uninterrupted download over one connection: they ran during the streaming of step 7, with no re-read. Resumed download, or one over several connections: no single stream brought the whole file, so a read of the whole `.part` feeds them. The file enters `verifying` only when every group is `verified` in the database, never because the bytes have arrived, and passes through it even when the source declares no checksum. The root derived from the CVs must equal the computed root. Matches `md5_expected`/`sha256_expected` → `validating`, in a commit that is durable before step 10. A mismatch → `verifying → failed`, with every group back to `pending` in a durable commit: a checksum of the whole file does not say which group is wrong, so the next attempt starts from offset 0. A `.part` that is gone when the file is in `verifying` counts as a mismatch.
10. In `validating`: structure assertions, pair assertions if there is a `pair_id`, and count assertions if there is `reads_expected`/`bases_expected`; the same read recomputes the root from the CVs, and a group that diverges is `invalid` (§7). All match → rename `.part` → final, `fsync` of the directory, then `done`.

A restart resumes from the status in the database: `downloading` from step 1; `verifying` from step 9, with a read of the whole `.part`; `validating` from step 10, on the `.part`, or, when the final name is already in place, on the file under the final name, followed by the `fsync` of the directory and `done`. The final name alone never makes a file `done`: its existence is a `stat` (`RELIABILITY.md` M20, rule 10).

A failed `fsync` of the `.part` ends the session: a group written since the last successful `fsync` is never marked `verified`, even if a later `fsync` succeeds. Over several connections that holds for the groups of all of them, and the failed `fsync` is what the session reports, whatever else failed beside it.

`get` (the `downloader` package) takes these decisions on top of the steps:

- **The size must be declared.** The first response must carry the total size (`Content-Length` of a `200`, the total of `Content-Range` of a `206`); without it the groups cannot be laid out, and the download ends with `SizeUnknownError`, permanent. A later response with another total is `SizeChangedError`, handled as `superseded`.
- **The served size must be the declared one.** When the request declares the size of the file (`Expected.Size`, such as the `fastq_bytes` of the ENA), a response whose total differs ends the download with `DeclaredSizeError`, before any byte is written: what the source serves is not the file it describes, and downloading it would only end in a checksum mismatch, once per attempt. The file is `failed`, not `superseded`: nothing says which of the two is wrong, and a new run asks the source again for both.
- **No checksum and no validator: never resume.** When the source declares neither MD5 nor SHA-256 and the response carries no strong `ETag` and no `Last-Modified`, nothing tells a resume that the bytes on disk and the bytes still to come belong to one version (`RELIABILITY.md` M20, last premise). Step 2 then trusts no group: the `.part` is truncated to 0 and the download starts again from byte 0. Within one session the groups are still synced and committed, so a crash never leaves a state that lies.
- **A final path that already exists is never overwritten.** If a file is already at the final path when the download is `pending`, the download ends with `FinalExistsError`, `blocking`, before any request. The rename of step 10 refuses to replace a file (`renameat2(RENAME_NOREPLACE)` on Linux), so a file that appears there during the download also ends with `FinalExistsError`, and the journal stays `validating`. Where the filesystem refuses the flag, and on other systems, the rename is a check followed by `rename(2)`: a file created in the instant between the two can still be replaced. A file found only under the final name is read again before `done` (the restart rule above).
- **A `.part` Colligo did not write is never cut.** When the journal is `queued`, so nothing was ever downloaded, and a `.part` with content is already there, another program wrote it: the download ends with `PartExistsError`, `blocking`, before any request, and the file stays as it is. For that to hold after a power loss, the first commit of `downloading` is durable, and the `.part` is created only after it.
- **Groups are committed as soon as they are synced.** Each group is committed right after the `fsync` that covers it, so the safe offset written on `ENOSPC`, on a failed `fsync` or on cancellation only adds the size and the validator to what is already there.
- **Only an attempt without progress counts.** `State.Attempts` counts the attempts in a row that did not move the safe offset (the end of the contiguous prefix of verified groups) forward. A failure whose commit holds a safe offset beyond the one the attempt started from sets the count back to 0, so a file whose every attempt verifies at least one new group is never abandoned; four cuts on a file of five groups end in `done`. A group verified after a gap does not count, because the next reconciliation withdraws it: counting it would let a server that always cuts the first slice retry forever. A checksum mismatch sends every group back, so it never counts as progress. `WithMaxAttempts` (default 3) bounds the attempts in a row without progress.
- **A new run resumes an abandoned file.** A journal that was `abandoned` in an earlier call goes `abandoned → retrying` with the count at 0, and resumes from its verified groups after the reconciliation of step 2. Within the call that gave up, `abandoned` ends the call. A `.part` that nothing may resume has no value, and abandoning is a decision about this run, not about the data already verified.
- **A server that does not resume ends `abandoned`.** A `200` to a request from a safe point above 0 is `RangeUnsupportedError` (step 5): the attempt is recorded as `failed` with the whole budget spent, and the download goes `failed → abandoned` in the same call, without asking again. The `.part` keeps its verified groups and is never truncated to 0 on the tool's own initiative: starting over is the user's decision, by removing the `.part` and the state file, and `get` says so. A new run revives the file as any abandoned file and meets the same answer.
- **Free space is checked before and during the download** (`RELIABILITY.md` M10). `downloader.SpaceGuard` holds what the run has still to write: `get` adds the declared size of each file without a final name, less the bytes its `.part` already holds. Before any request, free space below that need plus a 5% margin is `LowSpaceError`, and nothing is requested. During the download the guard checks again each time the bytes written cross a multiple of 1 GiB, against what is still to write: too little room ends the download the same way, through the `ENOSPC` path, so the safe offset is committed first. A filesystem more than 95% full gets one warning per run. Where the system cannot report free space (`errors.ErrUnsupported`, any system but Linux today), the check is skipped with one warning, and `ENOSPC` itself remains the defence.
- **`done` in the journal is read again.** A journal already `done` at the start of a call never stands for the file: the file under the final name is read once more, and its size, its groups against the chaining values of the journal, the declared MD5 and SHA-256, and the assertions of step 10 must still hold. A file that no longer matches is `RecheckError`, `fatal`, and the journal is left as it is, so a file put back in place passes the next `get`. In a study, `fetch` takes a file whose size or groups changed to `stale`, as `verify` does (§7, §16). A file that is gone is downloaded again under a new journal (`NewState`), whose first commit replaces the old state file.
- **`stale` in the journal is never repaired.** A journal `stale` (a `verify` or a `fetch` found that the bytes under the final name no longer match what was verified, §7) is not read, requested or written while the file is under its final name: the call returns `StaleError`, `fatal`, and the message says that the file stays where it is, that nothing was written or deleted, and that removing it is what lets the next `fetch` download it again. Downloading only the groups that changed is in `BACKLOG.md` ("Granular repair"). A `stale` file that was removed is downloaded again under a new journal, as for `done`.
- **`invalid` in the journal is read again and stays `invalid`.** A journal already `invalid` at the start of a call is never left on its own word either: the bytes it kept, in the `.part` or else under the final name, are read once more, and the call returns their facts and the assertions that failed, without a request and without a new event. Bytes that pass every check now are `StateError`, `fatal`. A journal whose bytes are gone is downloaded again under a new journal, as for `done`.

The progress lives in a journal, `downloader.Journal`: `Load` and an atomic `Commit` of a `downloader.State` (the events, the size, the validator, the chaining value of each verified group, the attempts, and the text of the last failure, which an abandoned download names even when the failure happened in an earlier run), with a `Durability` that is `Durable` where M20 asks for it. `get` uses `downloader.StateFile`, a JSON file named `<file>.colligo.json` next to the file: a commit writes `<file>.colligo.json.tmp`, syncs it, renames it over the state file and syncs the directory, so every commit is durable. A state file that does not parse, has unknown fields or trailing data, or whose groups do not match its size is a `JournalError`, `fatal`. Every journal refuses to load or commit a state that fails `State.Validate` (its events chain from `pending` through the table of §4, its groups match its size, a status that claims every group has them all verified), and refuses a commit that does not `Succeed` the last state: events are only appended, except for the new journal of a file that was `done` or `invalid` and lost its bytes, whose events start again from `pending`. `internal/journaltest` holds the tests every journal passes.

The store of `fetch` implements the same interface (`store.Journal`, from `Run.Journal`). The events are rows of `file_events`, appended through the writer with the `run_id`; the failure a commit records is the `reason` of the event that reports it, and a changed failure without an event is refused. The chaining value of each group is a row of `file_groups` (`state` `verified` with its `cv`, or `pending`), created when the size is first known, so the size is the end of the last group and a file without groups has no size yet; a size, once known, never changes. The status, the attempts and the validator are columns of `files` (a strong or weak `ETag` in `etag`, a date in `last_modified`). A file is declared with an event from nothing (`from_status` NULL) to `pending`; the new journal of a file whose bytes are gone (`done`, `invalid` or `stale`) appends another such event, deletes its groups and clears `blake3_root`, and `Load` reads only the events after the last one, so the history of every journal stays in `file_events`. A commit the journal refuses is refused before it reaches the writer and never stops the run; the same checks run again inside the transaction, where a failure would mean another writer changed the file, and stop it. The reconciliation against the disk is unchanged: the `.part` is read again from byte 0 up to the safe offset and compared with the chaining values in `file_groups` before any request.

The order of these steps is the one `spec/resume.tla` checks; `RELIABILITY.md` M20 lists it with the premises the code must guarantee.

The source publishes `base_count` and `read_count` per run, not per file, and `read_count` does not always count what one file holds (`RELIABILITY.md` M15). So `reads_expected` and `bases_expected` hold a value only when the source declares it for that file or the user passes `--expected`. The comparison against the run's `base_count` happens once every file of the run is in `validating`, over the sum of their bases.

On the uninterrupted path over one connection, the file is read exactly once: while it arrives from the network. Any additional read outside the resume case and the several connections of §12 is a bug.

Invariant: after any interruption and resumption, the final global checksum always matches. Guaranteed by a property test.

`ENOSPC` at any point: write the safe offset **before** propagating the error, committing every group whose bytes were synced.

---

## 6. `adopt` contract

Registers a file that arrived from outside — `prefetch`, Globus, a physical disk, an institutional share. It is the main path for controlled data.

Input: path on disk, source, experiment, sample, declared format, expected checksum (optional).

1. Check every file of the request before the study is opened, and refuse the whole request when one has a problem, naming all of them: a path outside the study root, missing, a folder, a pipe or a device, empty, a `.part`, a file Colligo itself writes, or given twice; a sample that is not a name without spaces; an MD5 that is not 32 hex digits; a content that nothing names. A path is judged as it is written: a symbolic link inside the root is allowed.
2. Check the request against the study: a path that `fetch` downloaded (also one of a run that is left out, §16) or that another sample holds, an experiment recorded under another source, or an MD5 other than the one a `done` file was verified against refuses it in the same way.
3. Record the experiment, the samples and the files, `pending`, in one Durable transaction, with `origin='adopted'`, `url = NULL` and the `path` relative to the root. A run killed from here on leaves files that the same command takes up again.
4. Read each file once, on one descriptor whose `stat` is the same before and after: the group CVs, the root, MD5, SHA-256 and the facts of the format. The root is only known at the end of the read, so the extractors of a new file always run.
5. Judge the read against the declaration, with the assertions of the download: MD5, structure, format.
6. Record in one transaction the events, `file_groups`, the root, the format, the baseline of the read when it passed, and a row of `discrepancies` for each check that failed in place of the ones of the read before.
7. Compare the mates of each sample touched, those of an earlier adoption and the ones `fetch` downloaded and the study does not leave out included. A pair that fails is a row of `discrepancies` for both files, whose status stays what their own read gave them.

| Ends in   | When                                                          |
| --------- | ------------------------------------------------------------- |
| `done`    | it has the MD5 it was given with, and every check passed      |
| `adopted` | no MD5 was given, and every check passed                      |
| `invalid` | a check other than its MD5 failed                             |
| `failed`  | its MD5 is another: neither its root nor its groups are kept  |

The file is **neither copied nor moved**. Adoption is registration, not transfer.

**A derived file** (session 7.4; `RELIABILITY.md` M11 and M12). A file that a program made from others of the study, such as an annotation merged from two or the index of an aligner, is adopted with its parents, the name and the version of the program, and how it was run, of which only the hash is kept (`adopt.Derivation`). Before anything is recorded:

- No parent, the same one twice, a file among its own parents, or a program or a version without a name are problems of the request, as in step 1.
- Each parent is under the custody of the study as its last read left it: `done` or `adopted`, with the `stat` of its baseline, no check that failed, not superseded and not left out. Another one is a `ParentError`, `blocking`, whatever `--permissive` says.
- Two parents that name the chromosomes one as UCSC does (`chr1`) and the other as Ensembl (`1`) are a `NamingError`, `fatal`. Colligo converts neither. A parent says nothing here when its names are of neither kind, as in a library of repeats, or of both, or when no extractor reads it.
- A file that the study holds as made in another way is refused, and so is one that its new parents were made from. How a file was made is never rewritten: a file that was made again is adopted under another name. A file adopted without parents may be given them later.

Its class is the strictest one of its source and of its parents (`CONFIDENTIALITY.md` §2). Its sample has the role `reference` when every parent is of a reference, and `run` otherwise.

Without `url`, there is no resume — there is nowhere to resume from. Reverification and scrub work identically to downloaded files, which is the entire purpose.

**Adopting again** reads only what needs it. A file under custody whose `stat` equals its baseline, with facts of the current extractors and nothing new declared, is `unchanged`; an MD5 or a format that is not given again means "not said", never "taken back" (a format that nothing else tells has to be given each time). A file read again whose content is not the one the study took goes to `stale` and stays so: a new content is never accepted in the place of the one that was judged, since results may stand on it. It is adopted under another name, or the old content is put back and adopted again.

**The format.** `--format` or the column `format`, else the name, else what the content shows. One that no extractor reads (`sra`, `bam`, `vcf`, any label) keeps the hashes and the groups, and every output says that the content was not checked: `format_unknown` is skipped by `no_extractor`. A label Colligo recognises by its magic (`sra`, `bam`, `cram`, `sam`, `zip`) on another content is `format_declared`, `blocking`. `files.format_confidence` is `declared` for a format that was given and `inferred` otherwise.

`colligo adopt --manifest list.csv` adopts in batch from a CSV with the columns `path` and `sample`, and optionally `format` and `md5`; another column is refused, and a relative path is relative to the folder of the list. The library is the `adopt` package (`Check`, `Adopt`, `ReadList`); the command is in §16. The outboard file of each one is written by `manifest export` (§13).

---

## 7. Verification funnel

```
verify(file):                          # every file whose status is done, adopted or stale
    if status == stale:
        return STALE                       # not read again; fatal until it is repaired
    if mode != deep and baseline exists and current stat == baseline:
        return UNCHANGED                   # not read; custody stays what the last read gave it
    if mode == trust-mtime:
        return CHANGED                     # not read; blocking; never VERIFIED
                                           # (both INVALID while a check an earlier verify failed is open)
    read file once, recomputing the group CVs and the root
    if size or any CV diverges from file_groups, or root != blake3_root:
        status done or adopted → stale; mark the diverging groups; fatal discrepancy; return STALE
    for each fact kind:
        if facts has (root, kind, current version): reuse
        else: extract in the same read
    evaluate assertions against the declaration of the file
    if any fails (blocking or fatal): open discrepancy; return INVALID
    update last_verified_at and baseline
    return VERIFIED
```

`UNCHANGED` is not `VERIFIED`. The `stat` gate decides what needs to be read; it does not update `last_verified_at` nor take the custody state to `verified`, because silent disk corruption changes neither size nor mtime. "Invalid" in the funnel is the custody state of `RELIABILITY.md` §3, derived; the status of a file whose groups or root diverge goes to `stale`, the one transition SPEC §4 allows from `done` or `adopted` on a reverification, and that status is what makes every result that used the file stale (`CONTRACT.md` §6).

The same hash implies the same structure: with the root matching, format facts are only re-extracted when the extractor version changes.

Modes (resolved in session 3.6b, where the text left the default and `--trust-mtime` alike):

- **Gated** (the default): the gate decides. A file whose size, modification time and inode equal its baseline is `UNCHANGED` and not read; every other file, and every file without a baseline, is read.
- **`--deep`**: every file is read, whatever its `stat`; facts are reused when the root matches.
- **`--scrub`**: as much as fits in `[verify] scrub_io_cap`, as described below.
- **`--trust-mtime`**: the gate alone. Nothing is read: a file whose `stat` differs from its baseline, or that has none, is `CHANGED` (`blocking`), and the others `UNCHANGED`. It never produces `VERIFIED` and never makes a file `stale`, since a `stat` is not a read; with nothing changed its exit code is 5, as for `check --quick`.

No command extracts again the facts of a file whose root matches.

What `verify` does (session 3.6b, `custody.Verify`). It takes every file under custody, `done` or `adopted`, and the `stale` ones, which it reports and does not read; the others are counted and not read. Each file goes through the gate; a file it lets through is opened once, its `stat` is taken on the open descriptor before and after the single read, and a difference (size, modification time to the nanosecond, inode) or a read whose length is not the size is `UNREADABLE`, `blocking`, with nothing recorded: the read describes no single version of the file. A file that is gone, that is not a regular file (a pipe is never opened), or that cannot be opened or read, is `UNREADABLE`, `fatal`, and keeps its status: `fetch` downloads it again when it was downloaded. The chaining value of each group is compared with `file_groups`, the size with the end of the last group, and the root with `blake3_root`; any difference is `store.Run.MarkStale`, one transaction committed at once like every `fatal` event: the event to `stale` with its reason, the diverging groups marked `diverged` in `file_groups` with the chaining value verified before kept beside them, and a `fatal` row of `discrepancies`, `groups_diverged` (naming the groups: `group 1 of 3`, counted from 0) or `root_mismatch`. A file whose facts for its root are of the current version of every extractor that read it (`facts.Reusable`: each format named by a `structure` fact has one from its current extractor, and one of them is what the file holds and not only its container, since a BAM has the fact of its BGZF alone) is read with no extractor (`facts.Options.SkipExtractors`), and its facts come from the store (`facts.WithStored`); otherwise the extractors run in the same read and the new facts are recorded. The assertions are those of the download (`verifier.Evaluate`) against the declaration recorded for the file: a failure is `INVALID` with a row of `discrepancies` per failed check at its severity (`store.Run.SaveFinding`), and the status stays what it was, since the content is the one verified; such a row stays open until a later read of the file passes. Only a read that passed calls `store.Run.MarkVerified`, which writes `last_verified_at` and the baseline and closes the rows an earlier `verify` opened for the file. Pair assertions are not evaluated again: their facts are functions of the roots, which matched. Files are read `[verify] workers` at a time (2 by default, `--jobs`), in one `errgroup` with `SetLimit`; a failed write or a cancellation stops the others.

**What was found stays found** (session 4.5). A job that runs every night looks at the exit code of the last run, so a damage named once and then left out would turn green on the second night. A file that this run did not read is `STALE`, `fatal`, while its status is `stale`, and `INVALID`, at the severity of the finding, while a check that an earlier `verify` failed is open. The reason says that it was found by an earlier run and not read again, what was found, and what repairs it: `fetch` for a downloaded file that was removed, `adopt` for an adopted one whose content is back at its path, and a read that passes (`--deep`) for a failed check. A pair or a run that `adopt` or `fetch` found wrong is shown by `status`: `verify` judges neither.

**Scrub.** `verify --scrub` is for a job that runs every night: a full read of a large collection does not fit in one, and a damage nobody reads stays unknown. Each run reads the files whose `stat` changed, that were never read or whose last read is dated after now (`RELIABILITY.md` M13), then the ones with the oldest `last_verified_at`, and stops at the first that does not fit in `[verify] scrub_io_cap`. The ones with a failed check open come after all of them: a read that fails does not move `last_verified_at`, so such a file would be the first of every run, and one larger than the ceiling the only one ever read. A file that is gone, `stale` or cannot be opened takes no room. It never skips a large file to read a smaller one behind it, which would leave the large one unread for ever, and it always reads one file, even one larger than the ceiling. The files left are `UNCHANGED`, or `CHANGED` (`blocking`) when their `stat` says so and there was no room for them. Each read is that of `--deep`, so it moves `last_verified_at` and the next run goes on from there: the collection is covered in as many runs as it has ceilings. A scrub that was killed forgot nothing, so it is not reported as one (`RELIABILITY.md` M7). With Scribo, the number of results made from a file, the distinct records of its current edges in `result_inputs`, comes before `last_verified_at`, so that the greater risk is covered with the same I/O (`CONTRACT.md` §8, session 5.11). It decides among the files that are due, the ones that waited at least half as long as the one left unread the longest: without that limit the most used files would be the first of every run and, in a collection larger than the ceiling, the only ones ever read. So a file with many results is read about twice as often as one with none, and every file is read. Among the files whose `stat` changed, the ones with more results come first too.

Verification concurrency: default 2 (`[verify] workers`, `--jobs`), configurable, rises only on flash storage.

`check`, `validate` and `verify` standalone, stateless, with no database: accept a loose file with `--expected`, a checksums file (`check --md5sum`, §16 "Input"), or `--source` (Slice 2) to compare against the source. `--cross-check` emits output compatible with `sha256sum` and `b3sum`.

### Single read

One read of the file feeds all the consumers: BLAKE3 tree, MD5, SHA-256, and the extractor of the declared format, which receives the already decompressed stream when the format is compressed. No consumer reads the file on its own.

Distribution in parallel, not in series. `io.MultiWriter` calls each consumer in sequence on the same goroutine, and the cost becomes the sum of all of them; it is forbidden on this path. The reader fills buffers of a reused ring and hands the same slice, read-only, to one goroutine per consumer. The buffer goes back to the ring when all have acknowledged. It is made when it is first needed, so a small file does not cost 8 MiB. The content of a compressed file goes through a second ring, so that it is parsed beside the inflate, and what was inflated before a failure is still extracted. Total cost of the read: that of the slowest consumer, not the sum. See §12, "Performance".

Before any verification: known hash vectors and the study canary, `.colligo-canary` in the folder of the database. See `RELIABILITY.md` §M9.

---

### Discovery and diagnosis

`check .` and `get` classify each file by the magic bytes and the first line, never by the extension alone; a divergence between extension and content is `advisory`. A `.gz` or `.bgz` name on bytes that are not gzip is `magic_mismatch`, `fatal`, until a checksum of the whole file or the lock shows that the source published these bytes under this name (`RELIABILITY.md` M3); then it is `advisory` too. Pairs are formed by suffix (`_R1`/`_R2`, `.R1`/`.R2`, `_1`/`_2`, `.1`/`.2`, with the chunk number `_001` when there is one, which must be equal in both; and, after the number of a run of the GSA, `CRR…_f1` or `CRR…_r1` with `CRR…_r2`) and confirmed by the `records`, `read_ends` and `read_order` facts; a pair whose suffix matches but whose IDs do not is `blocking`. BGZF under a `.gz` name is not a divergence: every BGZF is a gzip.

The FASTQ extractor looks at every byte of the sequence and quality lines (`RELIABILITY.md` M4). A read has four lines: one whose sequence takes more, which the format allows and few programs write, is `structure_invalid` (`BACKLOG.md`). Since `fastq-5` it computes `read_order` in the same read: it strips the mate suffix of each ID exactly as `read_ends` does (`/1`, `/2`, a Casava comment, an archive rewrite), appends `\n` and feeds an 8 KiB buffer that goes to BLAKE3 when full, so there is no allocation per record. The fact exists only for a structurally valid FASTQ read whole, never with `--quick`. The hash was chosen by benchmark among BLAKE3, CRC32C, CRC64, FNV-1a, MD5 and SHA-256: buffered BLAKE3 was the fastest (≈1.4 GB/s of IDs on the reference machine) and a collision-resistant digest costs nothing more. The four pair assertions run in order and each only when the previous one passed, so one cause gives one diagnosis: `pair_count`, then `pair_ids` (first and last read), then `pair_order` (`blocking`, M5), which catches mates with the same count and the same ends whose reads in between are in a different order, then `pair_same_reads` (`blocking`, M5; `fastq-6`), which catches two mates that hold the same sequences. `declared` and `observed` show the first 12 hex digits of each digest. Facts that carry no `read_order` (taken by an extractor older than `fastq-5`, as a store of facts may hold) never pass the order in silence: `pair_count` and `pair_ids` still run, `pair_order` is recorded with `skipped: true` and `skipped_by: "no_read_order"`, the pair is not confirmed for the readings of `read_count` or the layout, and the text report lists the mates under "Not checked" and does not claim the read order among what was checked.

The same extractor counts the `barcode` fact (session 5.12; `RELIABILITY.md` M17). Read 1 of a 10x library is a cell barcode of 16 bases, a UMI of 10 or of 12 by the kit, and then what the kit put after it, which begins with T: the poly-T of a 3' kit, or the switch oligo of a 5' one. Every valid FASTQ has the fact, whatever it holds, because an extractor knows only the content; the numbers mean something to whoever knows that the file is that read 1. It has a version of its own, `fastq-barcode-1`, so the facts that a study keeps of its files stay reusable, and no file is read again only to have it. A file whose facts are older has none until a `fetch` reads it.

Every assertion that fails references an entry of the `internal/diagnoses/` catalogue, versioned with the code. Each entry has: identifier, failure mode of `RELIABILITY.md`, observation sentence with the values, probable cause, suggested action. The readable output prints the sentence; `--json` includes the identifier. An assertion without an entry in the catalogue is a bug and fails the suite.

---

## 8. Writer goroutine

```
workers → event channel (each event + chan error) → writer → SQLite
```

A single writer serialises writes. The worker sends an event and waits for the ack. A write error propagates and aborts the pipeline.

Every event carries the current `run_id`.

Shutdown: cancel context → stop accepting events → drain channel → final commit → fsync → write `ended_at` and `exit_code` in `tool_runs` → exit.

Batch: 100 events or 50ms, whichever comes first, with a forced commit on cancellation. `fatal` transitions are committed immediately, without batching. A commit that sends a group back to `pending`, and the commit of `verifying → validating`, are durable before the writer acknowledges them; any other commit may be lost on a power loss without harm (`RELIABILITY.md` M20).

What `store` does (session 3.6). `Store.BeginRun` writes the row of `tool_runs` and starts the writer: one goroutine in an `errgroup`, holding one `*sql.Conn` of its own, that receives each event with a `chan error` and applies it with the `run_id` of the run. Before it writes that row it takes the lock of the study (§5), unless the step is `status`; a study held by another process is `store.BusyError` and gets no row. The sender waits for the acknowledgement, which comes only after the transaction holding the event has committed, so a commit acknowledged survives a killed process (the first premise of M20). A batch takes the events that are already waiting, up to 100, and closes at 50 ms or as soon as no other event is waiting: every sender blocks until its batch commits, so waiting for more events than are queued would only delay all of them. A `fatal` or a durable event closes the batch it joins. A batch is one transaction, so a batch is all or nothing. A failed transaction, or a failed durability step, is a `store.WriteError` for every event of the batch and for every event after it: the run stops writing and the error reaches each worker, which aborts. `Run.End` stops accepting events (`store.ErrClosed` after it), waits for the ones already sent, commits them, and writes `ended_at` and `exit_code` in a durable commit, even after a failure. `Store.Close` drains a run that was never ended and leaves it without `ended_at`, as a killed process does, so the next opening reports it (M7).

A durable commit stays inside the PRAGMAs of `CONTRACT.md` §2. In `WAL` with `synchronous=NORMAL` a commit does not sync the WAL (SQLite, `wal.html` §2.3); after the commit the writer syncs the `-wal` file itself, which holds every frame of the commit, and the directory that holds it. That is what `synchronous=FULL` adds to a commit, for that commit alone, and it needs nothing from the other connections: a reader that holds an older snapshot, Scribo for example, delays no commit. The writer reaches the `-wal` through a descriptor of its own, opened and closed at each durable commit. SQLite holds no lock on that file; the database file and its `-shm` do carry locks, which closing a second descriptor would drop, so the writer never opens those. In `DELETE` the commit point is the unlink of the rollback journal, which SQLite syncs only under `synchronous=EXTRA` (`pragma.html`); the writer syncs the directory of the database after the commit, which is what `EXTRA` does, for that commit alone. A failed sync is a `WriteError`. The `-wal`, the directory and the lock of the study are those of the file a symbolic link leads to, as for SQLite. Measured on btrfs over a SATA disk, 300 commits of one row, three runs: a lazy commit 0.11–0.13 ms in `WAL` and 32–34 ms in `DELETE`; a durable commit 11.7–11.8 ms in `WAL` and 43–46 ms in `DELETE` (`BenchmarkCommit` in `store`, with `COLLIGO_BENCH_DIR` on the disk to measure). A download commits durably about twice per file (the first `downloading`, before its `.part` exists, and `verifying → validating`) and once more per withdrawal.

---

## 9. Public interfaces

Adapters are **pure**: they do not receive a `Store`, do not receive a disk path, do not open files, do not write. The metadata part of an adapter — `Fetch` and `Resolve` without download — is what the light door uses in `check --source` (Slice 2) and what `recheck --upstream` re-runs.

The extractor receives the content through `Write`, in the single read, and returns facts in `Finish`. It does not open files, does not seek, does not read twice. A format whose validation requires random access is modelled as an extractor that accumulates only what is necessary — the BGZF EOF block is the last 28 bytes.

**Substitution boundary.** The extractor is the only piece that may have an implementation outside Go. Contract of an external extractor:

- Executable on the PATH named `colligo-<format>`; Colligo discovers it, never requires it.
- Receives the content on stdin and the format and the expected `extractor_version` as arguments.
- Writes the facts to stdout as canonical JSON, in the same schema as the `facts` table, and exits with 0; any other output is an error of the extractor, not of the file.
- A version different from the expected one → Colligo refuses and uses the Go extractor.
- Never reads a path, the network, config or the database; never writes a file.

Every external extractor goes through the differential test against the Go extractor of the same version before being accepted in the suite.

```go
type Source interface {
    ID() string
    Hosts() []string
    Fetch(ctx context.Context, accession string) (Fetched, error)
    Resolve(ctx context.Context, s model.Sample) ([]model.Artifact, error)
}

type Keyed interface {
    Source
    Key() Key
}

type Key struct {
    Host   string
    Header string
    Rate   int
}

type Reference interface {
    Source
    Asset(fetched Fetched, file secret.Name) (Asset, bool)
}

type Asset struct {
    Kind     string
    Assembly string
    Release  string
}

type Fetched struct {
    Experiment model.Experiment
    Samples    []model.Sample
    SetAside   []model.Sample
    Raw        []model.RawResponse
    Issues     []model.ValidationIssue
}

type Sample struct {
    ID              string
    ExperimentID    string
    Accession       string
    GEOSample       string
    Layout          string
    LibraryStrategy string
    LibrarySource   string
    SourceStatus    string
    ReplacedBy      string
    Declared        RunCounts
    Artifacts       []Artifact
}

type RunCounts struct {
    ReadCount *int64
    BaseCount *int64
}

type Artifact struct {
    URL          secret.Endpoint
    Name         secret.Name
    Size         int64
    MD5          string
    SHA256       string
    Format       string
    PairID       string
    SourceStatus string
}

type Transport interface {
    Get(ctx context.Context, url secret.Endpoint, rng *ByteRange) (*Response, error)
}

type ByteRange struct {
    Start   int64
    End     int64
    IfRange string
}

type Response struct {
    Status        int
    ContentType   string
    ContentLength int64
    Start         int64
    Total         int64
    Validator     string
    Body          io.ReadCloser
}

type FormatValidator interface {
    Format() string
    Version() string
    MagicPrefix() []byte
    Compressed() bool
    NewExtractor() Extractor
}

type Extractor interface {
    io.Writer
    Finish() ([]model.Fact, error)
}

type Store interface {
    BeginRun(ctx context.Context, meta RunMeta) (int64, error)
    EndRun(ctx context.Context, runID int64, exitCode int) error
    SaveExperiment(ctx context.Context, exp model.Experiment) error
    SaveSample(ctx context.Context, s model.Sample) error
    SaveFile(ctx context.Context, f model.File) error
    SaveGroups(ctx context.Context, fileID string, groups []model.Group) error
    UpdateFileStatus(ctx context.Context, id string, status model.Status, reason string) error
    UpdateGroupState(ctx context.Context, fileID string, idx int, state string) error
    GetPendingFiles(ctx context.Context) ([]model.File, error)
    GetGroups(ctx context.Context, fileID string) ([]model.Group, error)
    SaveFacts(ctx context.Context, root string, facts []model.Fact) error
    Facts(ctx context.Context, root string) ([]model.Fact, error)
    UpdateSourceStatus(ctx context.Context, sampleID string, status string) error
    SaveRawResponse(ctx context.Context, r model.RawResponse) error
    SaveSwaps(ctx context.Context, experiment string, judged []FileID, swapped []Discrepancy) error
    Files(ctx context.Context) ([]FileRecord, error)
    MarkVerified(ctx context.Context, id FileID, root string, b Baseline) error
    MarkStale(ctx context.Context, id FileID, diverging []int, f Finding) error
    SaveFinding(ctx context.Context, id FileID, f Finding, severity model.Severity) error
    Completeness(ctx context.Context) (model.Completeness, error)
    Classification(ctx context.Context) (string, error)
}

type Profile interface {
    Type() string
    ValidRoles() []string
    RequiresControl() bool
    LinkStrategy() LinkStrategy
    Validate(s model.Sample) []model.ValidationIssue
}

type Logger interface {
    Debug(msg string, fields ...logf.Field)
    Info(msg string, fields ...logf.Field)
    Warn(msg string, fields ...logf.Field)
    Error(msg string, fields ...logf.Field)
}
```

`transport.Client` is the HTTP implementation, for metadata and data. A `nil` `ByteRange` is a metadata request: `Response.Body` is bounded by a size limit (16 MiB by default), the request has a timeout (30 s per attempt, body included), and a 2xx answer whose media type is not in the allowed list (text, TSV, CSV, JSON, XML by default) is a `ContentTypeError`, never a body: an HTML page served where a TSV was expected must not reach a parser. A `ByteRange` makes a data request: `Range: bytes=<Start>-[<End>]` (a negative `End` leaves it open), `If-Range` with `IfRange` when it is set, and `Accept-Encoding: identity`, so a compressed file is never decompressed on the way; the body is streamed with no size limit and no media type check, and the 30 s timeout applies to the headers and then to each read of the body, never to the whole transfer nor to the time between two reads, which colligo spends on the disk. The answers follow §5, steps 4 to 6: a `206` whose `Content-Range` starts at `Start` is accepted; a `200` is accepted only when `Start` is 0 and is otherwise a `RangeUnsupportedError`; a `412`, a `200` under a validator other than `IfRange` (none included) and a `206` under another validator are a `SupersededError`; a `206` for any other range is a `RangeUnsupportedError`. `Response.Validator` is the strong `ETag`, else `Last-Modified`, else empty: a weak `ETag` cannot be sent in `If-Range`. `Response.Total` is the size of the whole file, from `Content-Range` or the `Content-Length` of a `200`, or -1. `Reveal` on `secret.Endpoint` is called only there.

A `Sample` is one run. `Declared` holds the totals the source publishes for the whole run, summed over its files: `ReadCount` and `BaseCount` are not per file, and `Artifact` has no field for them. `Artifact.PairID` is the run accession when the file name carries a `_1` or `_2` mate suffix, and empty for a file without one. `Layout`, `LibraryStrategy` (`RNA-Seq`, `ChIP-Seq`) and `LibrarySource` (`TRANSCRIPTOMIC`, `TRANSCRIPTOMIC SINGLE CELL`) are the source's own labels, never verified by the adapter. `Fetch` fills `Raw` even when it also returns an error. An empty field does not drop the run: an empty `read_count` or `base_count` is `nil`, not declared, which is not zero, so a comparison against it is skipped rather than failed; an empty `library_layout`, `status` or count is an `advisory` `ValidationIssue`; and a run whose three file columns are all empty is kept with no artifacts and its status, so that a status other than `public` reaches the source checks (`RELIABILITY.md` M16). Only an empty `run_accession`, a malformed value, misaligned file lists or file columns that are only partly empty make a row defective: a blocking `ValidationIssue`, and the run is left out of `Samples`; a response that is not a table, lacks a column or lists no usable run is a `*model.SourceError`; an accession with no row is a `*model.NotFoundError`. The ENA gives the rows of a study in another order in each answer, so the samples are in the order of the number of their run, and the issues in the order of what they are about: two answers with the same rows make the same report and the same samplesheet.

`SetAside` has the runs that a source lists and that a new study does not take, such as the revoked ones of ENCODE (§15). A run is in `Samples` or in `SetAside`, once, and the `SourceStatus` of each one set aside, or of a file of it, is not `public`: it says why. `ReplacedBy` names the run that the source lists in the place of one set aside, with the same reads. The ENA lists only the runs that are public, so its adapter sets none aside.

**GEO.** The ENA adapter takes the number of a GEO series (`GSE`) or sample (`GSM`) as well (session 5.12; why there is no adapter for GEO is in `DESIGN.md` §3). GEO sends the reads of a series to the SRA as a study under the name `GSE…`, and those of a sample as an experiment whose name begins with `GSM…`. The `filereport` refuses both numbers, so `Fetch` asks `search` for those names, with the same fields: `study_alias="GSE…"`, or `sample_alias="GSM…" OR experiment_alias="GSM…_r1" OR experiment_alias="GSM…"`. `GEOSample` is the `GSM` that begins the name of the experiment of a run, whatever number was asked for, and is empty when the name has none. The experiment is the number asked for, so two series, or a series and its BioProject, are two experiments.

An accession with no row may be mistyped or withdrawn: the ENA answers the same for both. `ena.Source.Withdrawn` tells which, for runs. It asks the ENA for each run by its own number, 100 in a request (`search` with `includeAccessions`), and a run that has a row is not withdrawn, whatever another archive says of it (why is in `DESIGN.md` §3). For the others it gives the word of the NCBI (`suppressed`, `unpublished`) if its list keeps the run out of the public: `https://ftp.ncbi.nlm.nih.gov/sra/reports/Metadata/SRA_Run_Members.tab`. The list is never downloaded: requests of 4 KiB halve it until 64 KiB are left, and those are read, all under the validator of the first request. The runs out of the public come first, with `-` as their experiment, in the order of the text of their number. A header without the columns, a first row of a public run, a row that breaks the order, a list replaced during the search or a server without ranges is a `*model.SourceError`, never "not listed". A `DRR` run is withdrawn only if the DDBJ, its archive, has no page for it either (`https://ddbj.nig.ac.jp/search/api/entries/sra-run/<run>` answers 404). The answers of the ENA and each block that holds a run found are returned as `model.RawResponse`, to be kept as evidence.

`upstream.Fetch` is how a command asks a source: `Fetch` of the adapter, with the runs that the command holds, by the names of its files or by the study database. A run held that the source sets aside goes back among the `Samples`, to be judged with the others. For the ones that are nowhere in the answer, and for an accession with no run, it then asks `Withdrawn`, if the adapter has it; one whose answer has every run held is asked nothing more. The answer carries the runs missing from it, the word for each one withdrawn, and the reason when the archive could not be asked. An accession with no run to take and none held is a `*NotListedError`, which says that the archive withdrew it, which runs the source sets aside, or that the number may be mistyped and what could not be ruled out: for a number of GEO, also that it may be that of a SuperSeries, which only joins other series, or of a microarray, which has no reads; for one of ENCODE, that of an experiment without FASTQ files or not released yet, or of a series or a project, which only join experiments.

`SaveRawResponse` decides on its own whether to store the body or only the hash, consulting the classification. The caller has no choice.

`Profile` is not built (`BACKLOG.md`): the one rule of a type today, over the libraries that its runs may have, is in `internal/library`.

The sketch above is the shape, not the code: the writes of a run are methods of `store.Run` (`MarkVerified`, `MarkStale`, `SaveFinding`, written by the store's single writer at the urgency of §3), and the reads, `Files` and `Facts`, are methods of `store.Store`. `Files` returns every file with its declaration, root, the chaining values of its groups, its baseline and `last_verified_at`, which is what `verify` and `status` read (session 3.6b).

**Wiring.** No package opens a study with its sources in one call. Each command builds the adapter that the accession names (`adapterFor` in `cmd/colligo/source.go`, `adapter` in `cmd/colligo/internal/heavy/heavy.go`) and passes it on as a `source.Source`. An adapter from another module can be compiled and run through `sourcetest`, and `study.Run` (`cmd/colligo/study`) runs the commands of a study with it: `fetch` and `recheck` take `<id>:<accession>`, and its class is that of `[sources.<id>]`. Its id cannot be that of a source of this repository. The light door takes none.

`sourcetest` is public API: adding an assertion is a semver event. `storetest` will be, once a second `Store` exists.

---

## 10. Typed errors

Every failure a caller may want to tell apart is a type, read with `errors.As`. The ones that weigh on a file or a run carry `Severity()`; an error of usage (`config`, `request`) does not. On the light door the failure of a file is not one of these errors: it is an assertion of the `internal/diagnoses/` catalogue with a severity, and `check` does not abort because of it.

| Package | Errors |
| --- | --- |
| `transport` | `NotFoundError`, `AuthError`, `StatusError`, `ContentTypeError`, `ResponseTooLargeError`, `RetryAfterError`, `RetryExhaustedError`, `RangeUnsupportedError`, `SupersededError`, `InsecureRedirectError`, `ForeignHostError`, `UnsupportedEndpointError` |
| `model` | `SourceError` (a source response that cannot be trusted), `NotFoundError` (an accession with no run) |
| `downloader` | `JournalError`, `TransitionError`, `StateError`, `DiskError`, `DiskSpaceError`, `LowSpaceError`, `MagicError`, `FinalExistsError`, `PartExistsError`, `IncompleteError`, `SizeUnknownError`, `SizeChangedError`, `DeclaredSizeError`, `ChecksumError`, `RootMismatchError`, `AbandonedError`, `StaleError`, `RecheckError` |
| `acquire` | `NameError`, `BusyError` (another process is writing in the directory) |
| `fetch` | `SourceFailedError`, `SourceSetError`, `SwappedError`, `ReplacedError`, `ChangedError` (a done file that changed on disk), `UnconfirmedError` |
| `store` | `ContractError`, `PragmaError`, `JournalModeError`, `OpenError`, `BusyError` (another process holds the study), `ClockError` (the clock is behind the last event), `AdoptedPathError` (a download at the path of an adopted file), `SchemaError`, `WriteError` |
| `adopt` | `RefusedError` (every problem of the request), `ParentError` (a file made from one that the study does not answer for), `NamingError` (a file made from two that name the chromosomes in different ways), all with nothing recorded |
| `config` | `SyntaxError`, `KeyError`, `CredentialError`, `ClassificationError`, `EnvError` |
| `checksum`, `identity` | `SelfTestError`; `identity.TableError` (an embedded checksum table that cannot be trusted) |
| `verifier` | `FetchError` (the source could not be queried, wrapping one of `transport`) |
| `request`, `samplesheet` | `UsageError`; `FormatError` |

`GroupMismatchError`, `UpstreamChangedError` and `IncompatibleError` arrive with what raises them. Every path, URL or credential field uses the types of `secret/`.

---

## 11. Network error strategy

| Error                      | Strategy                                |
| -------------------------- | --------------------------------------- |
| Timeout / 5xx              | Retry with exponential backoff + jitter |
| 429 / 503 with Retry-After | Honour the header above its own backoff |
| Diverging group CV         | Re-download only the group              |
| 200 when 206 was expected  | Permanent (`RangeUnsupportedError`)     |
| 412 or diverging ETag      | `SupersededError`, blocking             |
| 404                        | Permanent                               |
| 401 / 403                  | Permanent, warns the user               |
| https redirected to http   | `InsecureRedirectError`, not followed   |
| A host not declared        | `ForeignHostError`, not contacted       |
| ENOSPC                     | `fatal`, after writing the safe offset  |

Backoff: `min(2^N, 300s) + jitter`. Rate limiter shared per API key.

The client applies the rows that concern a GET, to metadata and data alike, before the body arrives: timeout and 5xx retry with the backoff above (1 s, 2 s, 4 s, up to 4 attempts, jitter at most a quarter of the delay); 429 and 5xx honour `Retry-After` when it is larger than the backoff, in seconds or as an HTTP date; a `Retry-After` above the 300 s cap is a `RetryAfterError` and the client neither waits nor retries; 404 and 410 are `NotFoundError`, 401 and 403 are `AuthError`, any other 4xx is a `StatusError`, none of them retried. A redirect is followed, up to 10 in a row, but never from https to plain http, where the answer could be changed on the way: that is an `InsecureRedirectError`, not retried either. A client is made with the hosts its sources declare (`Source.Hosts`), which stand for their subdomains too, and asks nothing of any other: neither an address that the metadata lists nor a redirect leads out of them. That is a `ForeignHostError`, not retried. No request carries a `Referer`, and no message shows the address of a redirect beyond its host. The key of a source (`WithKey`) goes in a header, over https alone, to the host it was given for and its subdomains. It is put on the copy of the request that leaves, so neither `http.Client`, which would carry it through a redirect, nor an error has it; an error of the network that holds the key all the same is replaced. When retries run out the last error is wrapped in `RetryExhaustedError`. Errors and logs carry the endpoint through `secret.Endpoint`, so the query string never appears. A data request adds the rows of a range: a `200` to a resume is a `RangeUnsupportedError` and a `412` or a changed validator a `SupersededError`, neither retried. A failure after the body has started (a reset, a body that stalls for 30 s, a body shorter than declared) is not retried by the client: it reaches the downloader, which records the safe offset and starts a new attempt from it (§5). Each 429 or 503, timeout and reset is also handed to `WithObserver`, the input of the adaptive concurrency of §12.

---

## 12. Concurrency

```
Metadata pool  → 20–50 goroutines, rate limited per domain
Download pool  → 4–8 goroutines, connection limit per domain
Verify pool    → 1–2 goroutines
```

Per-domain limits (default, configurable): `ebi.ac.uk` (the ENA Portal API and `ftp.ebi.ac.uk`) 4, `ftp.ensembl.org` 2, `ncbi.nlm.nih.gov` 3, `www.cbioportal.org` 2, `rcsb.org` and `wwpdb.org` 4, `dfam.org` 2.

For the metadata pool the number is a ceiling of requests per second: the client spaces the start of consecutive requests to a domain by at least `1/N` of a second, retries included, so no window of one second holds more than `N` starts. A domain matches itself and its subdomains, the longest match wins, and every host under it shares that one ceiling (`www.ebi.ac.uk` and `ftp.sra.ebi.ac.uk` together stay under the 4 of `ebi.ac.uk`); a host without an entry gets 2 of its own, as the portal of ENCODE does, which allows 10. `WithRate` and `WithDefaultRate` change it. A source that takes an API key says how many requests a second it allows with one (`source.Key`), and that is the ceiling of the host the key goes to.

These defaults exist so as not to burn your institution's IP. Raising them is your responsibility and is recorded in `config_hash`.

HTTP: `Accept-Encoding: identity` for already compressed files; connection reuse via `MaxIdleConnsPerHost`; 1MB `io.CopyBuffer`. File content is never in memory.

Local read concurrency adjusted to the storage: several files at the same time on SSD and network filesystems; one at a time on a rotational disk, where concurrent reads turn into random seeks. Conservative default of 2; `--jobs` changes it. Today the default is 2 on any storage: detection of a rotational disk does not exist yet.

### Performance

Order of cost, from largest to smallest: network, decompression, parser, hash, database. The database and the `modernc` driver are never the bottleneck.

**Physical floor.** Validating plain gzip and FASTQ requires decompressing everything. The floor of a full `check` is pure-Go decompression (`klauspost/compress/gzip`) of the same file. Goal: a full `check` of a `.fastq.gz` costs at most 10% above that floor on the same machine — this measures what is ours: single read, hashes and parser. `zcat file | wc -l` is still measured and reported; the distance to it is that of Go's inflate against C's zlib, and closing it requires cgo or speculative decompression (`BACKLOG.md`), which do not enter at the expense of reliability. Measured in the benchmark of `TESTING.md` §7.1.

**Decompression.**

- `github.com/klauspost/compress/gzip` in place of `compress/gzip`, conditioned on a benchmark showing a gain on the reference machine.
- BGZF, and a BAM is one: its blocks are independent, so one goroutine for each processor, 8 at most, inflates one block at a time, and the extractor receives the content in the order of the file (session 7.5, `inflateBlocks` in `internal/facts`). At most 16 blocks are in memory. A block is taken only when the reader of plain gzip takes it alone, to its last byte. From the first one that it does not take, the rest of the file goes through that reader, one block at a time, so that a damaged file has the same facts as before: the reason, the byte and what was read until there (`DESIGN.md`).
- Plain gzip has no trivial parallelism. Speculative parallel decompression, like rapidgzip's, is in `BACKLOG.md`.

**Allocation-free FASTQ parser.** No line-by-line `bufio.Scanner`. Line counting by `bytes.IndexByte` over the buffer itself; sum of the length of the sequence lines; check that quality and sequence have the same length; a record split between two buffers handled by a remainder of at most one line. A record that is whole in the buffer, with nothing out of the ordinary, is taken at once (session 7.6). Any other one goes line by line from its first byte, so the reading by lines alone says what is wrong with a file, and a file read in pieces of any size has the same facts (`TestAFastqReadInPiecesOfAnySizeHasTheSameFacts`). Zero allocations per record, verified by `testing.AllocsPerRun`.

**Not doing.** Facts indexed by root make a rerun over unchanged files one `stat` per file. The second run is measured and has its own goal.

**Multi-connection download.** With `--connections N` (`[download] connections`), one file arrives over up to N connections (`downloader.WithConnections`). The default is 1. Each connection asks for slices of whole 8 MiB groups, and each group keeps its own CV:

- **Who may share.** A file is shared only when a mix of two versions would show: its source declares a checksum, or a validator (`ETag`, `Last-Modified`) is already known. Any other file arrives over one connection until its first answer gives a validator.
- **The first group comes alone.** While nothing is verified, one connection asks for the first group and no other opens. Its answer tells the size, the validator and whether the server serves ranges, and its first bytes are checked (§5, step 8). A server that ignores `Range` sends the whole file over that connection.
- **Slices are taken in order.** A connection takes the first groups nobody has: 1 at first, twice as many after a slice that took less than 5 s, half as many after one that took more than 10 s, 8 at most.
- **One limit per domain.** Every request takes its own `Lease`, so `--connections` and `--jobs` share the limit of the domain, which starts at 1 (AIMD, below). Several connections show on a file that takes longer than a few windows of 5 s, while fewer files than the limit are on their way.
- **A connection that is cut goes on from its byte.** It keeps its slice, waits 1 s and asks for the rest from the exact byte where it stopped, under the same `If-Range`. The hash of the group goes on in memory, over bytes this session received and wrote, so nothing is trusted from the disk and no group has to begin again. That is not a new attempt (§5).
- **A connection that brings nothing asks again while another is at work.** Nothing is less than 64 KiB in one request. The wait doubles each time, up to 300 s. When no connection brings anything, the attempt has failed. So a server that takes fewer connections than N slows the file down and never stops it, and one that is gone ends the attempt once every connection has seen it.
- **An attempt ends for all of them.** What is wrong with the file (gone, replaced, of another size) or with this machine (disk, journal) stops every connection, and the failure is recorded only after the last one stopped writing (`RELIABILITY.md` M20, rule 15).
- **The facts come from a final read.** The file only advances to `verifying` when all groups are `verified`; MD5, SHA-256 and the extractors, which are sequential, run over the `.part`, as after a resume. A file of one group, and one a single connection brought whole, do not need it.
- **A resume trusts only the contiguous prefix** (§5, step 2): a group verified after a gap goes back to `pending` and is fetched again. This costs at most the groups past the first gap, which the order and the size of the slices keep few, and it keeps one safe offset per file instead of a set of ranges.

With one connection, the default, a cut still ends the attempt, and the next one starts from the safe offset.

**Verification overlapped with the download.** The downloader does not write and then re-read: each buffer that arrives from the network goes, at the same time, to the `.part` and to the consumers of the single read (§7). When the last byte arrives, the facts are ready. The only re-read is that of the resume case (§5, step 9). Goal: `get` with full verification ≤ 105% of the time of plain `curl` for the same file and server.

**Adaptive concurrency per domain (AIMD).**

- Starts with 1 connection per domain.
- At each 5 s window, if the domain's aggregate throughput grew by more than 5% since the previous window, add 1 connection (additive increase), up to the ceiling.
- A 429 or 503 response, timeout, connection reset, or throughput drop above 20% between windows: divide the number of connections by 2, minimum 1 (multiplicative decrease). `Retry-After` is honoured above everything.
- The ceiling is the per-domain limit of this section, configurable. The defaults stop being a fixed value and become a ceiling.
- Each decision is recorded in a `debug` log with the observed throughput.

`downloader.AIMD` implements these rules for the download pool. One `AIMD` is shared by every download of a run (`downloader.WithAIMD`). Each data request takes a `Lease` of its domain (`transport.Client.Domain`) before it is sent and returns it when the body ends. A request that ends in a reset, a timeout or a cut body halves the domain when the lease is returned. The bytes of the body count toward the window. The client's 429, 503, timeout and reset signals reach `AIMD.Observe` through `transport.WithObserver` and halve the domain too. A `Retry-After` holds back every new connection to the domain until it passes, and a shorter `Retry-After` never shortens a longer one. Above the 300 s cap of §11 nothing waits for it: `Acquire` returns the same `RetryAfterError` the request that received it got, so every file of the domain ends with the message, resumable, instead of standing still for hours. Each `Retry-After` is a warning, shown without `--debug` (§16). After a decrease the throughput baseline starts over, so the smaller window that follows does not count as another drop. A window with no connection and no bytes decides nothing. The ceilings default to the per-domain limits above, and to 2 for any other domain (`WithCeiling`, `WithDefaultCeiling`). The summary in `tool_runs` comes with the store (session 3.6).

**Honest quick mode.** `check --quick` reads only magic bytes, the end of the file (for BGZF the last 64 KiB: the EOF block, or else whether the last block is whole, which separates the advisory `bgzf_eof_missing` from a cut; in plain text, whether the last byte is a line break and, in a FASTQ without one, whether the last quality line is as long as its sequence) and a sample of the start. For plain gzip there is nothing to check at the end without decompressing everything: CRC and ISIZE only match against the content. It takes seconds. The result is `quick`, never `verified`, and the exit code is 5 when nothing is found (`RELIABILITY.md` §1): the report says the content was not read in full, and no custody state is updated from it.

---

## 13. Manifest and attestation

`colligo manifest export --out m.json` writes what a study holds, for who receives a copy of its files. It is JSON with:

- `schema_version` (`manifest.SchemaVersion`, 1), `study_id`, `classification`, `redacted`, `created_at`
- `tool`: version, git SHA
- `files[]`: `id`, `name`, `source`, `experiment`, `sample`, `url`, `size`, `format`, `group_size`, `blake3_root`, `outboard`, `md5`, `sha256`, `reads`, `bases`, `custody_state`, `verified_fraction` (how many of its groups of 8 MiB the last read found as they were verified, from 0 to 1: 0.5 for a file that is half downloaded, and 0 for one that has none), `source_checksum` (what the source published to compare a `verified` file with, when it was neither an MD5 nor a SHA-256: `weak`, a sum of 16 bits, or `none`), `signals[]` (`signal`, `source`; what was observed of the content after the pipeline, §14.1), `last_verified_at`
- `derived[]`: `file_id`, `classification`, `builder`, `builder_version`, `params_hash`, `built_at`, `parents[]` (`file_id`, `blake3_root`); how each file that was made from others of the study was made (§6). A parent that its source replaced later is not in `files[]`, and its root says which it was. In a restricted study `params_hash` is absent, and the program and its version are hidden: who adopted the file typed them
- `references[]`: `file_id`, `asset_kind`, `assembly`, `release`, `release_confidence`; `chromosome_naming` (`ucsc`, `ensembl` or `mixed`) when the names of the file say it, and `seqcol_digest` and `coord_digest` for a FASTA
- `left_out[]`: `experiment`, `run` or `file`, `reason`; what the configuration leaves out of the study (§14), of which `files[]` has nothing
- `incomplete[]`: `experiment`, `reason`; the experiments that were not complete when the manifest was written, so that `files[]` is not all there is, with the reason `status` gives (§16)

It never contains: salt, credential, URL of a restricted study, real name of a restricted study.

**What it says of a file.** `name` is relative to one folder, the folder of the study or the one of `--root`, with `/` between its parts. The content is what the last read of the file found, taken from the facts and the groups the study keeps: `manifest export` reads no file again, and refuses to write groups that do not lead to the root of the file. A file no longer trusted keeps its content, and `custody_state` (§16, "`status`") says how far the study trusted it at `created_at`. A file the study never read has only its names and its custody. A superseded file is left out: the one in its place is there. A name that is not UTF-8 cannot be in a JSON document, and is an error that names it.

**The outboard.** A file of more than one group has `outboard`: the name, relative to the manifest, of a file with the inner nodes of its BLAKE3 tree in the Bao format, down to groups of 8 MiB (§7). They are in the folder `<manifest>.outboard`, each named after its root (`<root>.obao13`), 64 bytes for each group but one: 8 kB for a file of 1 GB. They are written before the manifest, and those of an earlier export stay. A file of one group has none, since its root is the group.

**The attestation.** `colligo attest --manifest m.json --root dir` compares the files of a folder with the manifest. A file that has the size the manifest gives is read once, for its root and its groups alone. Its `state` is:

| State            | When                                                                                                     |
| ---------------- | -------------------------------------------------------------------------------------------------------- |
| `conforming`     | its bytes lead to the root of the manifest                                                               |
| `diverging`      | they do not; `diverging_groups` holds the index of each 8 MiB group that differs, counted from 0         |
| `size_divergent` | it has another size, and was not read                                                                    |
| `missing`        | no file has its name                                                                                     |
| `unreadable`     | it cannot be read, is not a regular file, or changed during the read                                     |
| `not_attestable` | the study never read it, so the manifest has no root for it                                              |

Whoever attests needs to trust nothing of the manifest but the roots. The nodes of an outboard are checked against the root before they are used, so a damaged or a forged outboard never points at the wrong group: the file is `diverging`, without its groups, and the reason says why. Exit code 0 if every file conforms, 3 if one does not or if the manifest lists none. Files of the folder that the manifest does not list are not looked for, and the report says so.

A reader of the manifest ignores a field it does not know. It refuses the whole document, before it reads any file, when the version is another, when a name is absolute, leads outside the folder or is there twice, when a root, a size or a group size is not one it can use, or when the document is larger than 256 MiB, about 300 thousand files (`manifest.FormatError`, exit 1). `manifest export` does not write one larger than that.

**A redacted manifest**, of a restricted study, has opaque ids in place of names and no address (`CONFIDENTIALITY.md` §5.7). Hashes are not sensitive, so it is attested in the same way, with `--names`: the list of the file that each id stands for, which `manifest export --names` writes. Without the list, with one that lacks a file, or with one for a manifest that is not redacted, `attest` reads nothing and exits 1.

### Certificate

`colligo check --certificate` writes `<file>.colligo-cert.json` with: schema version, tool version, size, `blake3_root`, `group_size`, MD5, SHA-256, facts by `kind` with `extractor_version`, and each assertion evaluated with declared, observed and result. Like a `colligo.lock`, it takes the place of an older one whole or not at all.

The repository keeps a reference verifier in `tools/verify_cert.py`: Python with the standard library plus the `blake3` package, importing nothing from Colligo. It recomputes size, hashes and the `records` facts for FASTQ, checks them against the certificate and also checks the assertions: `checksum_mismatch`, `size_mismatch`, `count_mismatch` and `structure_invalid` must agree with what it recomputes, including `passed`. The BLAKE3 root of a file with more than one group is checked in full; the outboard is not checked because the certificate does not carry it. A divergence between verifier and certificate is a bug in one of the two implementations and fails the suite. Exit codes of the verifier: 0 agrees, 1 disagrees, 2 cannot judge (usage, unreadable input, unknown `schema_version`, missing required field or unknown field) — "I don't know" never becomes "I disagree" nor "I agree". On agreeing, the verifier then prints a line `UNCHECKED fact <kind> (<extractor version>)` or `UNCHECKED assertion <id>` for each fact and assertion it did not recompute, so that `AGREE` is not read as more than it is. Adding a field to the certificate requires bumping `schema_version`: the verifier exits 2 on an unknown field, so a new field without a new version would make every existing verifier refuse the certificate.

It also recomputes `read_ends`, `read_order`, `barcode`, the bytes allowed in a sequence and a quality line, and `final_newline_missing`.

The certificate of a restricted file holds no name of its content: `read_ends` and `seq_names` stay out, and an assertion says `[REDACTED]` where it would quote one (`CONFIDENTIALITY.md` §5.7). The verifier judges it as any other, with the facts it has.

### Lockfile

`colligo lock` writes `colligo.lock`: the manifest reduced to what an analysis needs to pin, in text, sorted and stable, made to be versioned in the analysis repository — the `go.sum` of data.

One logical line per entry: relative name, `blake3_root`, size, format, and the confirmed identities (`release`, `seqcol_digest`, `coord_digest`, `reads`, `bases`). No timestamps, so that the diff between two commits shows only what actually changed.

The format, written by `lockfile.Write` for `colligo lock` and for `get`, and read by `lockfile.Read`:

```
colligo-lock 1
SRR0000001_1.fastq.gz blake3=<64 hex> size=1843 format=fastq/gzip reads=30 bases=1500
"a name with spaces.gtf" blake3=<64 hex> size=512 format=gtf release=gencode-44 coord=<digest>
```

The first line is `colligo-lock` and the version (`lockfile.SchemaVersion`, 1). Then one line per file, sorted by name (byte order): the name relative to the folder of the lock, or to the one of `--root`, then `blake3=` and `size=`, always, then `format=` (`<content>/<container>`, the content alone for a plain file, the container alone when the content is unknown), `reads=`, `bases=`, `release=`, `seqcol=` and `coord=`, in that order and each only when known. A name that holds a space, a quote, a backslash, `=` or a control character is written quoted, as Go's `strconv.Quote` does; a field value that would need quoting is refused, as are a name that appears twice and an entry without a 64-character root. `verifier.LockEntry` takes an entry from a file that was read in full. `release=` enters only when an official checksum confirms it (`gencode-44`), never because a header says so. `seqcol=` and `coord=` are the two digests of a FASTA (`seqcol` fact, §7). A file that is `invalid` never enters a lock.

**Reading a lock** is strict: a line that is not understood may pin a file nobody would check, so nothing of the lock is used and the command is a usage error with the number of the line (`lockfile.FormatError`). That holds for another version, a field this colligo does not know, a name that is absolute, leads outside its folder or is there twice, a line without `blake3=` or `size=`, a merge conflict left in the file, and a last line without its line break, which is how a file that was cut ends.

**Writing over a lock.** The new lock takes the place of the old one whole or not at all, and is not written when nothing changed. Colligo says how many lines were added, changed or are no longer there. A file there that does not start as a lock is not replaced, and is a usage error; a lock that is broken after its first line is replaced, since writing it again is how it is mended.

`colligo check --lock colligo.lock` at the start of the pipeline checks the local collection against the lock and fails closed. It does not require a database: it is the light door. The diff of the lock between two versions of the analysis shows exactly which entry changed — a release from 44 to 45, a replaced file.

---

## 14. Configuration

Precedence: defaults < TOML < env < flags.

```toml
[study]
name = "my_study"
db   = "study.db"
mode = "strict"

[sources.ena]
classification = "public"
rate_limit     = 4

[sources.gencode]
classification = "public"

[download]
workers     = 8
connections = 1
retry_max   = 5
resume      = true

[verify]
workers      = 2
scrub_window = "90d"
scrub_io_cap = "20GB"

[upstream]
recheck_window = "30d"

[reference]
release  = "44"
assembly = "GRCh38"
assets   = ["gtf", "fasta"]

[results]
table  = "rnaseq_qc"
fields = ["Mapped_Reads", "Alignment_Rate", "Assigned_Reads"]

[experiments.PRJEB12345]
type     = "rnaseq"
left_out = ["ERR0000002: suppressed by the archive"]

[experiments.GSE12345]
type      = "singlecell"
chemistry = "SC3Pv3"
```

- `[study] mode = "permissive"` is `--permissive` of `fetch`, `adopt`, `verify`, `recheck`, `lock --config` and `manifest export`; the flag prevails over it.
- `[download] workers` is how many files `fetch` downloads at the same time, and `connections` how many connections each one may arrive over; both stay inside the limit of the domain (§12).
- `[download] retry_max` is how many times in a row a download is tried again without verifying a new group before it is `abandoned` (§5).
- `[verify] workers` is how many files `verify` and `adopt` read at the same time, and `scrub_io_cap` how many bytes one `verify --scrub` reads (§7). A size counts in thousands: `1KB` is 1,000 bytes (`config.Size`).
- `[reference] release` and `assembly` are the reference the study is made with. `fetch` and `recheck` hold a release of GENCODE or of Ensembl to them before any file is asked for: another release, or another assembly in the list of its files, is `fetch.ReferenceError`, `fatal`, exit 2, and nothing of it is downloaded. The release takes the spellings of §15 (`Ensembl 116` names no species), and the assembly is compared whole, in any letter case (`GRCh38`, not `GRCh38.p14` or `hg38`). A study that changes them after the first files is stopped (`RELIABILITY.md` M8). They say nothing about a source that is not a reference, nor about a release of Dfam, which is of no genome.
- `[upstream] recheck_window` is how long ago the source of an experiment may have answered before `status` says that it is time for a `recheck` (§16, "`status`").
- `credential_file` or `credential_env` of a source says where its API key is (`CONFIDENTIALITY.md` §5.4). `fetch` refuses them for a source that takes no key, which today is every one.
- `rate_limit` of `[sources.ena]`, `[sources.encode]` and `[sources.pdb]` is the ceiling of metadata requests per second (§12). For another source it is refused, since only these three have a service of metadata.

- `[experiments.<accession>]` holds for its experiment in any letter case, as an accession does on the command line, so `[experiments.gse12345]` is the section of `GSE12345`. Two sections that differ only in that are refused, with the line of the second (`config.Config.Experiment`).
- `[experiments.<accession>] type` is what the experiment is made of: `rnaseq`, `singlecell`, `chipseq`, `tabular`, `reference`, `structure`, or `generic`, which fits anything (`DESIGN.md` §4). `fetch` and `recheck` compare it with the library that the source declares for each run (§16, "The type of an experiment").
- `[experiments.<accession>] chemistry` is the kit of 10x that made the experiment, by the name that Cell Ranger gives it: `SC3Pv2`, `SC5P-PE` or `SC5P-R2`, whose UMI has 10 bases, or `SC3Pv3`, `SC3Pv4`, `SC5P-PE-v3`, `SC5P-R2-v3` or `ARC-v1`, whose UMI has 12. `fetch` and `recheck` compare it with the reads of each run (§16, "The chemistry of an experiment").
- `[experiments.<accession>] left_out` is what the study goes without, and why: each entry is a run or the name of a file, a colon, a space and the reason. A run has the number that a public archive gives (`SRR…`, `ENCFF…`), or, for a source of another module, the id that its adapter gives. A reference is left out by its own number, in any form that the command line takes (`GENCODE 44`, `v44`, `4HHB`). `fetch` applies it (§16, "What the study goes without").

**A key that no command uses is refused**, naming the line: accepted, it would promise what does not happen. These arrive with what reads them: `credential_in_query` and `email` of a source with the first one that needs them; `[cache]` with metadata kept between commands (`BACKLOG.md`); `[experiments.<id>] source` with a source whose accessions do not say which one it is, as those of the ENA and of ENCODE do.

`[results]` is optional: it names the table that Scribo writes and the fields of it that every sample must have, which takes the completeness of `status` up to "processed" (§14.1). It needs both.

`classification` is mandatory per source. Absence → error naming the source.

A credential in TOML → error naming the key and the line. See `CONFIDENTIALITY.md` §5.4.

Env: `COLLIGO_DB_PATH` and `COLLIGO_LOG_LEVEL`.

As a lib, secrets via options; the lib has no opinion on the origin of the secret.

What `config` reads (session 3.6). `config.Load` reads the file named by `--config` (at most 1 MiB) and `config.Parse` its bytes, with the standard library alone: a strict subset of TOML. Sections `[name]` and `[name.id]` with bare names, `key = value` with bare keys, an accession in quotes when it has a dot (`[experiments."4.0"]`), basic and literal strings on one line (the escapes of TOML), decimal integers without a leading zero or `_`, `true` and `false`, and arrays of strings, which may span lines and end with a comma; comments, a byte order mark and CRLF are accepted. Anything else (a float, a date, an inline table, an array of tables, a dotted or quoted key, a multi-line string, a repeated key or section, a key outside a section) is `config.SyntaxError` with its line. The sections and keys are the ones of the block above; an unknown section or key, a value of the wrong type, a count below 1, a `mode` other than `strict` or `permissive`, a `type` other than the seven above, a `chemistry` other than the eight, a duration other than a number and `s`, `m`, `h` or `d`, or a size other than a number and `B`, `KB`, `MB`, `GB` or `TB` is `config.KeyError` with its line. A key that matches the credential pattern of `CONFIDENTIALITY.md` §5.4, other than the `credential_*` keys above, is `config.CredentialError`, naming the key and the line and never the value, in any section. A source without `classification`, or with one other than `public` or `restricted`, is `config.ClassificationError`, naming the source and its line. No message shows a value, nor the text of a line that is not `key = value`: it may be a credential pasted in the wrong place. `db` is relative to the directory of the configuration; without `db` the database is `study.db` there, and without `--config` in the working directory. `[download] resume = false` is read, and `fetch` refuses it until a download from byte 0 every time exists. `[reference] assets` is an array of `gtf`, `fasta` and `transcripts`, each at most once (§15). A `[results]` without a `table` or without a field is `config.KeyError` with the line of the section. An entry of `left_out` is cut at its first `: `; what comes before is a run (`SRR`, `ERR` or `DRR` and digits) or else the name of a file, with a dot in it, and an entry without a reason, or that names what an earlier one names, is `config.KeyError` with its position in the array.

Then the environment (`Config.ApplyEnv`: `COLLIGO_DB_PATH`, relative to the working directory; `COLLIGO_LOG_LEVEL`, one of `debug`, `info`, `warn`, `error`), then the flags (`Config.ApplyFlags`: `--db`, `--permissive`, `--journal-mode`, `--jobs`, which sets `[download] workers`, `--connections`, `--quiet` and `--debug`, which set the log level). `Config.Hash` is the `config_hash` of `tool_runs` (RELIABILITY M8): the BLAKE3 of the canonical JSON of the effective configuration, with map keys sorted, so the order of sections and keys does not change it. It holds what changes how data is acquired and verified, the journal mode included, and leaves out what changes no data: the database path, the log level and `[upstream] recheck_window`. `FuzzParse` runs in the fuzz job of CI and of the weekly workflow.

---

## 14.1 Integration with Scribo

Per `CONTRACT.md`. Colligo owns `samples`, `files` and `facts`, which Scribo reads. Colligo reads, and never writes, `result_inputs` and `input_signals`.

**Signals in custody** (session 5.11). `custody.Status` gives each file the signals of `input_signals` with its root, each one an assertion on its content that no read can make:

| Signal               | Assertion                              | What it does                                                                                                                                                                                 |
| -------------------- | -------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `suspect`            | the results are coherent: failed       | `advisory`: the file keeps its custody, `status` lists it with the source and the detail, and its verdict counts it                                                                          |
| `identity_confirmed` | the individual is the declared: passed | `status` says how many files have it, and from which sources                                                                                                                                 |
| `identity_mismatch`  | the individual is the declared: failed | `blocking`: the custody of the file is `invalid`, as after any other check that failed, so its study is not complete, no lock pins it and its manifest is not written without `--permissive` |

- Of each source, only its last `suspect` and its last word on the identity are told (`CONTRACT.md` §4). A tool that confirms an identity takes back the `identity_mismatch` that it left before, and the file is what its reads say again; one that another tool left still makes it `invalid`.
- A signal is about a content, so it goes with the root: a file whose `stat` changed, that is damaged or that is gone keeps that reason first, a file the source swapped begins without signals, and one held under two accessions has them on both.
- Nothing is written: `files.status`, the baseline and the last read stay as they were, and Colligo never writes to `input_signals`. `verify`, `fetch` and `recheck` do not look at them: they judge the bytes and the source.
- The manifest has them in `files[].signals[]`, without the detail, which names records of the tables of the user, and `attest` says them to who receives a copy. The certificate of a file comes from the light door, which has no study to ask, so it has none.

**Completeness funnel** (session 5.11). `colligo status` shows declared → downloaded → verified, and → processed when the TOML has `[results]`: every sample has its record in that table, with a value in each of the fields, and none of them is stale.

- The record of a sample is the one whose column `sample` holds its accession, as `scribo upsert --sample` and `scribo ingest multiqc --map-sample colligo` write it. A sample with several records, one per lane for example, needs a value in every one. NULL and an empty text are no value, and 0 is one.
- A field is stale by the graph of `CONTRACT.md` §6 over its current edges (§3). One of its inputs is a content that `files` has as `stale`, `invalid` or `superseded`, that is of an accession its source withdrew or that has an `identity_mismatch`; or it is a result that was written again after it was used, or that is stale itself. A value whose write declared no input is never stale, since nothing says what it came from, and one changed outside Scribo is seen once Scribo has reconciled it. `status` names the fields, and `scribo stale` the path to the cause.
- The names are compared as they are written. Before the pipeline there is no table, and that is no error: `status` says of each sample that it is not processed, and which table or column is missing.
- Nothing is expected of a reference that `fetch` downloaded, nor of a run that the configuration leaves out.
- `complete` and `--require-complete` follow the whole funnel, and what the files lack is said first. `lock` and `manifest export` look at the files alone: they are of the data, and are often made before there is a result.
- `status` only reads the table and the ones of Scribo. An edge that is not written as `CONTRACT.md` §3 says ends it with exit 2.

**`gc` with provenance.** When implemented (`BACKLOG.md`), it classifies each file by `result_inputs`: unused; used and regenerable from inputs under custody; used and irreplaceable.

---

## 15. Source URIs

A file is asked for over `https`. FTP and `drs://` (GA4GH Data Repository Service) were planned and are in `BACKLOG.md`: no source of today needs either.

### `source/gencode`

The adapter of the GENCODE releases (session 3.6). A release is written `GENCODE 44`, `gencode:44`, `44`, `v44`, or `M33` for the mouse; the experiment is the release as GENCODE labels it (`GENCODE 44`, `GENCODE M33`), with one sample, the release itself (`role` `reference`). Its metadata is the official `MD5SUMS` of the release directory (`https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_44/MD5SUMS`, `Gencode_mouse/release_M33` for the mouse), asked for as a file (a data request from byte 0: the server sends it without a media type) and bounded to 64 KiB; a `200`, or a `206` from byte 0 that holds the whole file, is the answer, an HTML body is `not_tabular`, a `404` or an `MD5SUMS` without a line is `NotFoundError`. Each line is an MD5 and a name; a line that is not, a name with a separator or `..`, or a name listed twice with two MD5s is an issue, `blocking`, and never a file. The files the release declares are the assets of `[reference] assets`, by default the comprehensive annotation (`gtf`: `gencode.v44.annotation.gtf.gz`) and the genome of the primary assembly (`fasta`: `GRCh38.primary_assembly.genome.fa.gz`, whose name gives the assembly); `transcripts` (`gencode.v44.transcripts.fa.gz`) can be asked for instead or as well. A requested asset that `MD5SUMS` does not list is `no_usable_runs`. Each file has the MD5 of `MD5SUMS` and no declared size, since GENCODE publishes none: the size is the one the server announces, and the download resumes under its `ETag`. The adapter is a `source.Reference`: `Asset` tells the kind, the assembly and the release of a file, for `reference_assets` and for `[reference]` (§14).

After a file is `done`, `fetch` writes its row of `reference_assets`: the kind, the assembly, the release (`GENCODE 44`) and `release_confidence`, and, from the same read, `chromosome_naming` (empty when the names say none, as in a FASTA of transcripts) and the two digests of a FASTA. A file is only `done` with the MD5 that the `MD5SUMS` of its release gives it, so its release is `confirmed`, but for two cases, which leave it `inferred`. A GTF whose header names another release or assembly is `reference_mismatch`, `fatal`. A file that the embedded table of official checksums (`identity.KnownChecksums`) has under the same name and release with another MD5 is `release_unconfirmed`, `blocking`: GENCODE changed a published release, or serves another file in its place. Until session 7.1 only that table confirmed a release, so each release that it does not have (all but eight) left the study incomplete for ever. The recorded `MD5SUMS` of releases 19, 44 and M33 are in `source/gencode/testdata`, and the weekly drift job compares them with the live files: a published release whose `MD5SUMS` changed is drift.

The headers and the lists of all 85 releases, 5 to 50 and M1 to M39, were read on 2026-12-26 (`VALIDATION.md`). The headers of M1 to M9 leave out the `M` ("the mouse genome (GRCm38), version 9"), which the organism gives back, and that of M8 has `(38)` for the assembly, which says none. Releases before 22 and M5 publish no genome of the primary assembly, only the one with patches (`GRCh37.p13.genome.fa.gz`): its name gives the assembly of the annotation, and `fasta` is refused, since it is another genome. Releases 5 to 16 list no genome at all and are refused before any download.

### `source/ensembl`

The adapter of the releases of Ensembl (session 7.3). A release of one species is written `ensembl:homo_sapiens-116`, with the name of the folder of the species at `ftp.ensembl.org` and the number of the release, in any letter case. The experiment has that accession and one sample, the release itself (`role` `reference`), and `[reference] release` takes it without the species: `Ensembl 116`.

Its metadata is the official `CHECKSUMS` of each folder that has an asset asked for, one request each, asked for like the `MD5SUMS` of GENCODE and bounded to 1 MiB, since the list of a genome has a line per chromosome in the older releases. A line is what the command `sum` prints: a sum of 16 bits, the count of blocks of 1 KiB, and the name. The sum is the only checksum that Ensembl publishes, and `fetch` says how little it is (§16). The files are the assets of `[reference] assets`, by default the first two:

| Asset         | Folder                  | File                                                                                                                                                                                      |
| ------------- | ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `gtf`         | `gtf/<species>/`        | `Homo_sapiens.GRCh38.116.gtf.gz`; never the one of the chromosomes alone (`.chr`), the one with the patches (`.chr_patch_hapl_scaff`) nor the predictions (`.abinitio`)                     |
| `fasta`       | `fasta/<species>/dna/`  | `Homo_sapiens.GRCh38.dna.primary_assembly.fa.gz`, or, for a species without one, `Drosophila_melanogaster.BDGP6.54.dna.toplevel.fa.gz`; never a masked one (`dna_rm`, `dna_sm`)              |
| `transcripts` | `fasta/<species>/cdna/` | `Homo_sapiens.GRCh38.cdna.all.fa.gz`                                                                                                                                                      |

A list with none of them, or with two, is `no_usable_runs`: nothing is chosen in silence. The assembly comes from the name of the file. Up to release 75 a sequence file also has the release in its name (`Homo_sapiens.GRCh37.75.dna.primary_assembly.fa.gz`), which is taken off. The number in the name of an annotation is not read: it is 63 for the fly, the worm and the yeast of release 116, as Ensembl Genomes counts.

`ftp.ensembl.org` ends at release 116, and publishes no list for an annotation before release 72: both are `NotFoundError`, and the message says it. The header of an annotation has the assembly and no release, so nothing in the file contradicts the release that it was downloaded as. The new platform of Ensembl is in `BACKLOG.md`.

### `source/dfam`

The adapter of the releases of Dfam, the families of transposable elements that RepeatMasker looks for (session 7.3). Only the curated families are taken: the 189 GB with every family of release 4.0 are not. A release is written `dfam:4.0`, and a form of it after a `-`; each form is an experiment of its own (`Dfam 4.0-hmm`), so a study asks for what it uses:

| Accession           | File                                                                                          | Since | What Colligo checks                    |
| ------------------- | --------------------------------------------------------------------------------------------- | ----- | -------------------------------------- |
| `dfam:4.0`          | `Dfam-RepeatMasker.lib.gz`, the library of RepeatMasker                                        | 3.8   | the bytes, and the content as a FASTA  |
| `dfam:4.0-peptides` | `RepeatPeps.lib.gz`, the peptides of its families                                              | 3.9   | the bytes, and the content as a FASTA  |
| `dfam:4.0-hmm`      | `Dfam-curated_only-1.hmm.gz`, the profiles for HMMER; `Dfam_curatedonly.hmm.gz` until 3.8      | 3.6   | the bytes, and the gzip around them    |
| `dfam:4.0-embl`     | `Dfam-curated_only-1.embl.gz`, the records; `Dfam_curatedonly.embl.gz` until 3.8               | 3.6   | the bytes, and the gzip around them    |

Each file has its MD5 in a small file beside it, which is the metadata: `<file>.md5` since 3.9, `<file>.md5sum` before. It is asked for like the `MD5SUMS` of GENCODE and bounded to 64 KiB. Since 3.9 the families come in numbered parts, of which there is one today. The parts are asked for one by one until one is not there, so a second one is taken the day it exists, and is never missing in silence.

A release before the column "Since", or one that does not exist, is `NotFoundError`, and the message says since when each file is published. The library gets its row of `reference_assets`, kind `fasta` and an empty `assembly`, since it is of no genome; the other files are of no kind that the table has, and get none. The MD5 of the library and of the peptides is the same in 3.9 and 4.0: they are the same bytes under two releases, and `status` says so when a study holds both (`RELIABILITY.md` M19).

### `source/pdb`

The adapter of the Protein Data Bank (session 7.3). An entry is written `pdb:4HHB` or `pdb:pdb_00004hhb`, in any letter case. The experiment is the entry (`4HHB`), with one sample, the entry itself, and its type is `structure` unless the configuration says another.

An entry has no release: the archive revises it, and says in which revision it is now. `https://data.rcsb.org/rest/v1/core/entry/4HHB` is the metadata, and Colligo reads two things of it, the entry and its revision (`4.3`). The file is the mmCIF of that revision in the versioned archive of the wwPDB, `https://files-versioned.wwpdb.org/pdb_versioned/data/entries/hh/pdb_00004hhb/pdb_00004hhb_xyz_v4-3.cif.gz`. The other addresses give the last revision under a name that never changes. The PDB format is not taken: large entries do not have it, and it does not say its revision.

The archive publishes no checksum, so the verdict says that nothing published tells whether the file arrived whole (§16, "A source without a checksum"). What the file says of itself is there to compare: the adapter is a `source.Structures`, whose `Entry` gives the entry and the revision that a file has to be, and the fact `entry` of its content (§3) is held to it. Another entry, another revision or none is `fetch.ReferenceError`, `fatal`, row `reference_mismatch`.

A revision that comes later is another file, with another name. `recheck` says that the set of files changed, and `fetch` downloads the new one beside the old one, which stays. The study is not complete until `left_out` names the file that it goes on without (`RELIABILITY.md` M2).

An entry that is not there may have been taken out of the archive, so `https://data.rcsb.org/rest/v1/holdings/status/1HHB` is asked what became of it: `obsolete, replaced by 4HHB`, `obsolete`, or `transferred to another archive`, for a model. Only the status `REMOVED` counts, since the service answers `CURRENT` also of a number that no entry has. An entry that was deposited and is not released yet is only `NotFoundError`, and the message says that it may be one.

### `source/encode`

The adapter of the ENCODE portal, for the FASTQ files of an experiment (session 5.13). It takes the number of the experiment, such as `ENCSR000AEM`. The portal numbers a functional characterization experiment and a single-cell unit, the sample of a pooled experiment that has the files, in the same way. The number of a file (`ENCFF…`) is `invalid_accession`, and the message says to ask for its experiment.

**Request.** One `search` lists the files whose format is `fastq` and whose `dataset` is that number in any of the three collections, with the 15 fields that the adapter reads (`searchFor`). The answer has the files of every status that the public may see. For a number without any the portal answers 404, `NotFoundError`. A body that is not the JSON of a search, or that has more or fewer files than it says (`total`), is `not_tabular`.

**Runs.** The portal numbers files, not runs. A run is two files that name each other in `paired_with`, one of them read 1 and the other read 2, or one file without a mate. Its accession is the number of its read 1, or of its only file. The files of `index reads` go with the run that they index (`index_of`). The two files of a pair have the names that `CONTRACT.md` §3 asks for, `ENCFF001RED_1.fastq.gz` and `ENCFF001RED_2.fastq.gz`, and any other file has its number, `ENCFF122FQE.fastq.gz`. The names are made from the numbers, never from the address, which ends in the name that the portal gives the file. `ReadCount` is the sum of `read_count` over the files of the run, those of index reads included, and `nil` when one has none. The portal declares no bases, so `BaseCount` is `nil`.

**Status.** What a run is at the portal decides whether it is taken:

| Files of the run                                                         | Run                                            | `SourceStatus`                              |
| ------------------------------------------------------------------------ | ---------------------------------------------- | ------------------------------------------- |
| `reads` and their `index reads`, all `released`                          | taken                                          | `public`                                    |
| one with any other status than `released` and `archived`, as `revoked`   | set aside                                      | that status                                 |
| another output type, as `rejected reads`, `filtered reads` or `subreads`, or `index reads` of no run listed | set aside   | that output type                            |
| all `archived`, and the experiment has a run with a file that is not     | set aside                                      | `public`, or `archived` when the portal has no file to give |
| all `archived`, in an experiment without such a run, or only some        | taken                                          | `public`                                    |

`ReplacedBy` of an archived run set aside is the run of the experiment with a file that `superseded_by` names, or the one of the same library with the same count of reads, and is empty when there is none. `Artifact.SourceStatus` is `public` for a released file, `archived` or `archived, superseded by ENCFF…` for an archived one, and the word of the portal for any other. `alternate_accessions`, the older numbers of a file, are not read: the portal gave the last one in 2022.

**Library.** An assay that ends in `scRNA-seq` or `snRNA-seq` is `RNA-Seq` of `TRANSCRIPTOMIC SINGLE CELL`, one that ends in ` RNA-seq` is `RNA-Seq` of `TRANSCRIPTOMIC`, and one that ends in `ChIP-seq` is `ChIP-Seq` of `GENOMIC`: the words of the ENA, which `type` is compared with (§14). Any other assay keeps the name that the portal gives it, without a material.

**Issues.** A run with a file that the portal lists and does not have (`no_file_available`, as for data under controlled access) is kept without files, `no_file`, `advisory`, and an empty `run_type` or `read_count` is `empty_field`, `advisory`. The others are `blocking`, and leave the run out under its own accession, with the file in the message: a record of another shape, a number that is not of a file, a file listed twice, an empty `status` or `output_type`, one read of a pair without the other (`no_mate`), and an address, an MD5, a size or a count that cannot be one.

**Download.** The address of a file leads to a signed one of `encode-public.s3.amazonaws.com`, or of `encode-private.s3.amazonaws.com` for a revoked file, and both are in `Hosts()`. The signature expires, and only `transport` sees it: each request of a download begins again at the address of the portal. The portal gives an address also for a file that it does not have, one that answers 403, and the adapter never uses it.

---

## 16. CLI

Every command and flag of the two tables exists, except where its row says otherwise. The "Slice" column says when each one arrived (`ROADMAP.md`). `colligo <command> -h` lists the flags of a command.

`--recursive` descends into subdirectories (without it, only the given directory; names that start with `.` are ignored, and a symbolic link to a directory is never followed). `--format` declares the format (`fastq`, `fasta`, `gtf`, `cif`, `pdb`, `gzip` or `bgzf`). `--jobs` is the number of files read at the same time.

**Light door** — no database, no TOML, no state. It does not import `store`.

| Command                 | Slice | Function                                                                                                                         |
| ----------------------- | ----- | -------------------------------------------------------------------------------------------------------------------------------- |
| `check`                 | 1     | facts + assertions of loose files; `--json`                                                                                      |
| `validate`              | 1     | format structure only                                                                                                            |
| `check .`               | 1     | discovers formats by content and pairs by name; zero configuration                                                               |
| `check --quick`         | 1     | only magic bytes, end of file and sample of the start; never `verified`; exits 5                                                 |
| `check --certificate`   | 1     | emits a certificate verifiable by third parties (§13)                                                                            |
| `check --source`        | 2     | compares against the source, ENA or ENCODE: reads, bases, status, MD5 and size (implemented, see below)                          |
| `check --files-from`    | 2     | reads the paths to check from a list, one per line, or from standard input (implemented, see "Input")                           |
| `check --samplesheet`   | 2     | checks an nf-core pipeline samplesheet against the content: files exist, R1 and R2 match, counts match, samples are not repeated (implemented, see below) |
| `identify`              | 2     | identity by content: seqcol (FASTA), GENCODE GTF header, hash against official checksums (implemented, see below)                |
| `identify --files-from` | 3     | reads the paths to identify from a list, as `check --files-from` (implemented, see "Input")                                      |
| `--debug`               | 3     | logs each metadata request to stderr; never a response body (implemented, see "Debug log")                                       |
| `explain`               | 2     | the long explanation of a diagnosis of the `internal/diagnoses/` catalogue, offline (see "Text output")                                   |
| `get`                   | 3     | accession → download with overlapped verification → `samplesheet.csv` + `colligo.lock`; no database (implemented, see below)     |
| `lock`                  | 4     | pins loose files, or those of a study, in a `colligo.lock` (implemented, see "`lock`" below)                                     |
| `check --lock`          | 4     | checks the files a `colligo.lock` pins and fails closed (implemented, see "`lock`" below)                                        |
| `check --md5sum`        | 5     | compares files with the MD5 list that came with them, as the `md5sum.txt` of the GSA (implemented, see "Input")                  |
| `attest`                | 4     | compares the files of a folder with the manifest that came with them (implemented, see "`attest`" below)                         |
| `compat`                | 6     | compares coordinate systems between FASTA, `.fai`, BAM, VCF, GTF, BED (implemented, see "`compat`" below)                         |
| `verify` (no database)  | —     | standalone with `--expected` or a checksums file; today `check --expected`, `check --md5sum` and `check --cross-check` cover the use; `verify` without a study database exits 1 and says so |

`check --samplesheet <file.csv>` takes the samplesheet as the flag value and no other path; `--quick`, `--expected`, `--format` and `--recursive` do not apply and are usage errors. `--json`, `--permissive`, `--jobs`, `--cross-check` and `--certificate` work as in `check`, over the files the samplesheet lists: `colligo.sha256` and `colligo.b3` are written in the working directory with each path as resolved, so `sha256sum -c` runs from there whichever directories the files are in; certificates go next to each file; a remote entry is in neither.

- **Formats.** Two, checked against the schema of nf-core/rnaseq 3.27.0 (`assets/schema_input.json`). The nf-core/rnaseq format has the columns `sample`, `fastq_1`, `strandedness` (`forward`, `reverse`, `unstranded` or `auto`) and optionally `fastq_2`, `seq_platform`, `seq_center`, `genome_bam`, `transcriptome_bam`, `percent_mapped`; the BAM columns are not checked. The generic format is exactly `sample,fastq_1,fastq_2` in any order. Any other header, a repeated column, a malformed CSV, a sample name that is empty or has spaces, an empty `fastq_1`, a bad `strandedness` or a sheet without samples is a usage error (exit 1) naming the line; nothing was read. A UTF-8 byte order mark is accepted. Blank lines are skipped and lines are counted as an editor shows them, the header being line 1.
- **Paths.** Each path becomes a `secret.Name` when the line is read. A relative path is resolved against the directory that holds the samplesheet, not against the working directory. A value with a scheme (`s3://`, `https://`, `ftp://`...) becomes a `secret.Endpoint`, is never fetched and is reported as `sheet_remote_path`, `blocking`: nothing about that entry was verified, so the run cannot exit 0 (`--permissive` lowers it to 0, as for any `blocking`).
- **Reading.** Each distinct path is read once, however many lines name it, by the single read of §7. Mates are the ones the samplesheet declares in `fastq_1` and `fastq_2`, not the ones the names suggest, and the comparison is the same as for `check .` (`pair_count`, `pair_ids`, `pair_order`); the failed assertion names the column and the line. `sheet_mates_swapped` uses the same three facts, so two lines whose mates differ only in the order of the reads are found swapped too. A row without `fastq_2` is single-end and is not a missing mate.
- **Repetition.** Several lines with the same `sample` are lanes and are legitimate when their files differ. `sheet_duplicate_row` (`blocking`) is the same sample with the same file content in the same columns. `sheet_shared_file` (`blocking`) is the same content in two lines of different samples, in two lines of one sample that are not otherwise identical, or as `fastq_1` and `fastq_2` of one line. The comparison is by BLAKE3 root, so a copy under another name counts. `sheet_mates_swapped` (`blocking`) fires when two lines fail the pair check and each line's `fastq_1` fits the other line's `fastq_2`; it names both lines.
- **Missing file.** `read_failed`, `fatal` (exit 2), with the line where the file is listed; the other files are still checked.
- **Output.** The `--json` document is the one of `check`, with one entry per distinct file (and one per remote location); the samplesheet adds no field of its own.

`check --source ena:<accession> <path>...` reads the files as `check` does and compares them with what the ENA Portal API declares for the accession, which may be a run, an experiment, a sample or a study, or a series or sample of GEO: every run it returns is compared. `--source encode:<experiment>` does the same with what the portal of ENCODE lists for the experiment (§15, session 5.13). The source is queried once, after the paths are resolved and before any file is read in full, and its archive only about the runs of the files that the answer does not list ("Withdrawn runs", below). `--quick` and `--expected` do not apply (the counts need every file read in full, and the source declares the values) and are usage errors, like a source other than `ena` and `encode`. An accession that is not of the form of its source is a usage error (exit 1) that says why: for the number of a file of ENCODE, that the one to ask for is that of its experiment. The comparison lives in `verifier` (`CheckAgainstSource`), which receives the runs as `model.Sample` values and never imports `source/*`; the CLI only builds the adapter over the real `transport.Client`. `CheckComputedAgainstSource` makes the same comparison over facts already computed (`verifier.Computed`: a name and the `facts.Result` of the single read that brought the file to disk), opening no file: it is how `get` reports on what it downloaded without reading it again. Each file is held to the declared MD5 and size, its pairs are compared and its run is judged exactly as `CheckAgainstSource` does after reading it.

- **Which local file is which.** The link is made in two steps, the name first. A local file stands for the declared file whose name it has, or whose name it has once `.gz` is removed: `DRR021374_1.fastq.gz` and `DRR021374_1.fastq` both stand for `DRR021374_1.fastq.gz`. So does the name that the source itself gives the file, when it is another than the one Colligo gives it (§15): `ENCFF001RDZ.fastq.gz` stands for `ENCFF001RED_2.fastq.gz`, and pairs as it. The name comes first because the case M15 exists for is a locally extracted FASTQ, whose bytes never matched the published MD5. Only a file with the exact declared name is held to the published `fastq_md5` and `fastq_bytes` (`checksum_mismatch`, `size_mismatch`, `fatal`), because a decompressed copy has other bytes by design. When an exact name and a decompressed copy both claim one declared file, the exact name stands for it and the copy gets `source_file_unlisted`. Two claims of the same kind (the same name in two directories) make every claimant `source_file_ambiguous` (`blocking`), and the run is not compared.
- **Renamed files.** After every file was read, a declared file that no name reached is linked to the unclaimed local file whose computed MD5 and size both equal the published ones (`linked_by: "md5"`). Equal MD5 and size are the integrity check of that file, so it is not held to anything further, and it enters the comparison of the run, the pair (by the declared name, never the local one) and the layout like any other file. A name always wins: when a file with the right name and a renamed copy of the same content both exist, the right name stands for the declared file and the copy gets `source_file_unlisted`. Two unclaimed files with the content of one declared file, or one file with the content of two declared files, are `source_file_ambiguous` (`blocking`): Colligo never picks one in silence. The text report says so on a line of its own (`amostra1_R1.fastq.gz stands for SRR10663037_1.fastq.gz (same MD5 and size, not the same name)`). The limit that remains: a file that is both renamed and decompressed has neither a name nor an MD5 that matches, and stays `source_file_missing` for the declared file and `source_file_unlisted` for the local one (M15).
- **Missing and unlisted.** A declared file with no local file, by name or by content, is `source_file_missing` (`blocking`, M6): the run is incomplete. A local file that no run lists is `source_file_unlisted` (`advisory`, M1): it does not make the run wrong. A renamed copy whose content changed (a shortened read 2) matches nothing, so it is `source_file_missing` and never `verified` as the run's file.
- **Status.** A run whose status is not `public` is `source_status`, `blocking` (M16): the archive condemned the data, and nothing on disk changes when it does. It is evaluated for every run, including one that lists no files. A run whose files the source archived is still public, and gets `source_archived`, `advisory`. When the report has the run that the source lists in its place too, it gets `source_run_replaced`, `blocking` (M19), instead.
- **Runs set aside.** A source may list runs that a new study does not take, such as the ones that ENCODE revoked (§9, §15). One whose file is among the files checked is judged with the others. The rest are one `source_runs_set_aside`, `advisory`, with how many there are for each reason and the first three of each.
- **Withdrawn runs.** The ENA lists a run no more once it is withdrawn, so its status is not there to be read (`DESIGN.md` §3). When the accession has no row, or a file name carries a run (`SRR`, `ERR` or `DRR` and its digits, before a dot, a hyphen or an underscore) that the answer does not list, the archives are asked about it (§9). A withdrawn run enters the report with the word of the archive as its status, no layout and no files, and fails `source_status`. `source_accession_unlisted`, `advisory`, names what has no row and no word: the accession itself, or the runs that the archives could not be asked about. A run that is public under another study leaves its files `source_file_unlisted` and nothing else. So the run numbers in the file names reach the ENA, and a `DRR` one the DDBJ, while the NCBI is asked only for ranges of its list; the name of a restricted file shows no run, and nothing of it is asked.
- **Bases.** The bases summed over every file of the run against `base_count` is `count_mismatch`, `blocking` (M15). It runs once per run, only when every declared file has a local file that passed its own checks; otherwise it is skipped, naming what blocked it (`source_file_missing`, `source_file_ambiguous`, or the failed assertion of the file). For a run with reads declared and no bases, the reads stand in for them: it fails when no reading of the next rule explains the reads and the MD5 of a file is not the published one.
- **Reads.** `read_count` is matched against three readings: every file has `read_count` reads, the files add up to it, or the confirmed pairs (counted once) plus the unpaired files add up to it. A pair is two declared files with mate suffixes that pass `pair_count`, `pair_ids` and `pair_order`. A match passes and `observed` names the reading. No match is `read_count_unexplained`, `advisory`, since the bases, or the MD5 of every file, agree with the source. When `count_mismatch` fails, `read_count` is skipped.
- **Layout.** A run labelled `SINGLE` whose files form a confirmed pair is `layout_mismatch`, `advisory`. A run labelled `PAIRED` with a pair passes; `PAIRED` without a confirmed pair is not judged, because Colligo does not check for interleaved files: `layout_mismatch` is recorded with `skipped_by: "no_pair"`, and the text report lists it under "Not checked" and says the verdict has gaps.
- **Nearly empty mate.** Without a comparison of the bases, a read 2 cut to one base per read passes the structure and pair checks. So a confirmed pair whose shorter mate averages fewer than 4 bases per read and less than 5% of the other mate's gets `mate_collapsed`, `advisory` and never `blocking`, with or without `--source`; the thresholds and the measurement on real pairs (the shortest legitimate mate seen was 17 bases) are in `RELIABILITY.md` M15. When `--source` compares the bases of the run, that exact comparison replaces the heuristic and `mate_collapsed` is dropped: either `count_mismatch` already blocks, or the source declares the short mate and it is not a mistake.
- **Not declared.** A count or status the source left empty is not zero: the comparison is recorded with `skipped: true`, `skipped_by: "not_declared"` and `declared: "not declared"`. A run that lists no files has its content comparisons skipped with `skipped_by: "no_files_listed"`. The `advisory` and `blocking` validation issues of the response become `source_field_empty` (or `source_accession_unlisted` and `source_runs_set_aside`, above) and `source_row_rejected` (the row was dropped, so the run could not be compared).
- **Files of a failed run.** When `count_mismatch` fails or the status is not `public`, each local file of the run gets `source_run_failed`, `blocking`, so no file of a failed run reads `verified`. When the status is what fails, that is also every other file whose name carries the run: a second copy, or the files of a run that lists none, which are then not `source_file_unlisted`. It is a separate assertion and not a copy of the run's: the count observed for the run is not the count of the file, and a certificate must not claim it is.
- **Failure of the source.** A network error, an HTTP error, an HTML page, a response that is not a table or an accession with no run, unless the archive withdrew it or a run of the files, is fatal (exit 2), with the message of the typed error, which never carries the query string, and no report: nothing was compared, so nothing is verified. Cancellation is exit 4.
- **With a samplesheet.** `check --samplesheet <file.csv> --source ena[:<accession>]` takes the files and their pairs from the samplesheet and what is declared from the source. The accession is deduced from the local files the samplesheet lists, as from path arguments; a remote entry takes no part in the link. Each listed file is linked to a declared file by name or by MD5 exactly as above, and every samplesheet check (`pair_*`, `sheet_*`, `read_failed`) runs as without `--source`. The run is compared only when its files passed those checks, so a swapped line skips the bases of both runs, naming the pair assertion that failed, and the verdict names the samplesheet when no run's own comparison failed. A file the samplesheet lists and the source does not is `source_file_unlisted`; a declared file the samplesheet leaves out is `source_file_missing`. No assertion of its own was added: a line that joins the files of two runs already fails `pair_count`, `pair_ids` or `pair_order`, because every header form measured carries the run accession or the instrument coordinates (`VALIDATION.md`, "Mate IDs"); only IDs renumbered by a tool (`seqtk rename`, `rename.sh`) would pass, and then nothing in the content tells the runs apart: each run still has all its files, so its bases match.
- **Exit code.** The worst severity over the files, the runs and the response, as for `check`.

The `--json` output of `check` and `validate` is an object with `schema_version` (today 2), `files[]` (`path`, `status`, `container`, `content`, `size`, `reads`, `bases`, `blake3_root`, `md5`, `sha256`, `assertions[]`), `skipped`, `skipped_directory_links`, `source` and `exit_code`. Each assertion carries `id` (from the `internal/diagnoses/` catalogue), `mode`, `severity`, `passed`, `skipped`, `skipped_by`, `declared` and `observed`, and, when it failed, `observation`, `probable_cause` and `suggested_action`. `--lock` adds no field: what it found is in the assertions `lock_mismatch` and `lock_field_mismatch` of each file. Nor does `--md5sum`: what it found is in `checksum_mismatch`, which a file without a line in the list has as skipped by `not_listed`. `source` is present only with `--source`: `id`, `accession`, `accession_from` (`link`, `deduced` or `normalized`, absent when the accession was typed as it is used; see "Input"), `assertions[]` (the issues of the response) and `runs[]`, each with `accession`, `layout`, `status`, `declared` (`read_count`, `base_count`, `null` when not declared), `files[]` (`name` as the source lists it, `local` the file that stands for it or `null`, `linked_by` `"name"` or `"md5"` when `local` is set, `md5`, `size`) and `assertions[]`. A new field requires bumping `schema_version`; version 2 added `source`, and `linked_by`, `accession_from`, and the `reads` and `bases` of each file, added before version 2 was released, are part of it. `reads` and `bases` are what the single read counted in a FASTQ, plain or compressed, that was read whole and is structurally valid; they are absent, never 0, for `--quick`, for FASTA and GTF, for a file that is unreadable, invalid or that changed during the read.

### `get`

`colligo get [flags] <accession>` downloads the FASTQ files that the ENA declares for an accession (a run, an experiment, a sample or a study, or a series or sample of GEO), or that ENCODE lists for an experiment, verifies each one as it arrives, and writes `samplesheet.csv` and `colligo.lock` next to them. The accession is written `PRJEB12345`, `GSE12345`, `ENCSR000AEM`, `ena:SRR1234567` or as the address of its page, as `--source` takes; one without a source is of ENCODE when it begins with `ENC`, and of the ENA otherwise. It is the light door: no database and no configuration. The progress of each file lives in its state file (§5), so a new run of the same command resumes where the last one stopped. The orchestration is the `acquire` package, which imports neither `store` nor `source/*`: the CLI fetches the declaration through the adapter, as `check --source` does, and hands it over.

- **Flags.** `--dir` (default `.`, created when missing; the samplesheet names the files by absolute path), `--jobs` (files downloaded at the same time, default 4), `--connections` (connections one file arrives over, default 1, §12), `--permissive`, `--json`, `--quiet`, `--verbose`, `--color` and `--debug`.
- **Files.** Each file that the source declares becomes a `downloader.Request`: the `https://` address of the file, the declared MD5 and size, and the format the name implies. It is downloaded to `<dir>/<name>.part` with its state file `<dir>/<name>.colligo.json`, under the name that the adapter gives it (§15). A name that is empty, `.` or `..`, holds a separator or a NUL byte, is longer than 255 bytes, is not UTF-8, is `samplesheet.csv`, `colligo.lock` or one of the hidden files of Colligo (`.colligo-mutex`, `.colligo-outputs.json`), or ends as a file of the tool's own progress (`.part`, `.colligo.json`, `.tmp`) is `acquire.NameError`, `blocking`, and is never downloaded; so is a name that two declared files share (§17).
- **Concurrency.** One `errgroup` with `SetLimit(--jobs)`, one `downloader.Downloader` and one `downloader.AIMD` shared by every file (§12); each file has its own state file. The transport feeds the AIMD through `WithObserver`.
- **A new run.** A file `done` in its journal is read again before it enters the samplesheet; a file gone from the final name is downloaded again under a new journal; an `abandoned` file is resumed with a fresh budget; an `invalid` file is read again from its `.part`, so the report names the check it fails in every run; a `validating` journal with neither the `.part` nor the final name is `StateError`, `fatal`, and `get` says to remove the state file to start over (§5).
- **The way out.** Each file that is not `done` is listed with its state, its error and what to do: a server that does not resume (remove the `.part` and the state file to start over), a source that replaced the file (`superseded`: the old `.part` is kept and nothing is deleted; remove it and the state file to download the new file), a file the source serves that fails its checks (`invalid`: its bytes are kept in the `.part`; remove it and the state file to download it again), a file changed on disk since it was downloaded (`RecheckError`), a journal that does not match the disk (`StateError`), a full disk, or an abandoned file (run `get` again). The closing line says to run `get` again only when some file would move by it; when none would (every one is `done`, `invalid`, `superseded`, or ended with an error that a new run repeats), it says so.
- **The report.** The comparison with the source is `verifier.CheckComputedAgainstSource` over the facts of the single read of each download, never a second read: the same assertions as `check --source`, and a declared file that did not arrive is `source_file_missing`. An `invalid` file did arrive: its facts enter the report, which shows the check it fails. The text report is a block of the downloads followed by the report of `check`; `--json` writes one document (below).
- **Fail closed.** `samplesheet.csv` and `colligo.lock` are written only when every declared file is `done` and the comparison found nothing `blocking` or `fatal`. Otherwise neither is written, a samplesheet or lock that an earlier `get` wrote in the directory is removed (it would describe a study that no longer holds), and the exit code is not 0. With `--permissive` both are written with what is usable, the exit code is 0 unless something is `fatal`, and the report says the study is incomplete. Both files are written to `<name>.tmp`, synced, renamed over the final name and the directory synced. A run the source declares without any file to download (an ENA run without `fastq_ftp`) is `blocking` (`RELIABILITY.md` M6): the study is never complete while it is there, the downloads block names it with `the source lists no FASTQ file to download` and promises it no resume, and it is left out of the samplesheet and the lock with that reason in `excluded[]`; with `--permissive` the samplesheet holds the runs that have files. A run that its archive withdrew, asked for by its own number, is such a run, and fails `source_status` too; asked for by its study, it is not in the answer and `get` cannot know of it.
- **Only what `get` wrote is replaced or removed.** `.colligo-outputs.json`, in the directory, holds the BLAKE3 of what `get` wrote in each output: before an output is replaced, the record is synced with the hash of the new content and that of the one there, so a crash in between never makes Colligo's own file look like someone else's. A `samplesheet.csv` or `colligo.lock` with any other content is one the user wrote or edited, and is left as it is (`kept[]`). When it is an edit of the very file `get` would write now, such as another `strandedness`, nothing is missing and the exit code does not change. Otherwise the output of this run was not written, which is `blocking`, because a pipeline would read a samplesheet of something else: the message says to move the file away or to choose another `--dir`. A record that cannot be read counts as none.
- **Samplesheet.** The nf-core/rnaseq format (`samplesheet.WriteRnaseq`): `sample,fastq_1,fastq_2,strandedness`, one line per run, `strandedness` always `auto`. `sample` is the run accession, or the `GSM` of the run when the accession asked for is a series or a sample of GEO: the runs of one `GSM` are then lines of one sample, one after the other, and nf-core/rnaseq joins their reads (`DESIGN.md` §3). A run enters only when every one of its files is `done`, passed its own checks, and the run passed the comparison with the source. A run of one file is single-end. A run with one pair (by mate suffix) is paired-end; a file beyond the pair (the unpaired reads ENA publishes next to `_1` and `_2`) is left out of the samplesheet with a note and kept in the lock. A run whose files form no single pair is left out with a note. The note of a run left out while another run of its `GSM` has a line says that the sample is incomplete without it.
- **Lock.** `colligo.lock` (§13) lists every downloaded file that was read without becoming `invalid`, by its name relative to the directory.
- **Free space.** Checked before the first request and during the download (§5, `RELIABILITY.md` M10). Too little room before the start is exit 2 with nothing requested.
- **Progress.** A bar on stderr (`downloading`, bytes written against what the run had still to write), only on a terminal and never with `--quiet` or `--json`.
- **Exit codes.** `RELIABILITY.md` §1, over the files and the comparison: 0 when the study is complete and nothing was found; 1 for a usage error (no accession, more than one, an accession that is not of the form of its source, `--jobs` or `--connections` below 1), with nothing requested, and for a directory another colligo process is writing in (§5), with nothing downloaded; 2 when anything is `fatal` (a file changed on disk, a checksum that does not match, a journal that does not match the disk, a failure of the source or of the disk before the start, too little free space); 3 when anything is `blocking` (a file not `done`, a run that does not match the source, a run for which the source lists no file, a samplesheet or lock that could not be written over a file of the user); 4 when interrupted, with every file keeping its verified bytes. `--permissive` turns 3 into 0 and never touches 2.

The `--json` document of `get` (`internal/render/json.GetSchemaVersion`, 1) is an object with `schema_version`, `accession`, `complete`, `downloads[]` (`run`, `name`, `status`, `error`, `action`), `samplesheet` and `lock` (the paths written, absent when not written), `removed[]`, `kept[]` (`name`, `edited`), `excluded[]` (`run`, `reason`), `files[]` and `source` as in `check`, and `exit_code`.

### `lock`

`colligo lock [flags] <path>...` pins files in a `colligo.lock` (§13), and `colligo check --lock` checks them later. With `--config` or `--db` it pins the files of a study: that is the heavy door, and `main.go` sends it there.

**Loose files.** Each file is read once and goes through what `check` does to it; the ones that pass enter the lock, with the release that an official checksum confirms (`identity`). An argument may be a file of a format colligo does not read (a BAM, a VCF, an SRA archive, or an HTML page whose name ends in `.html`): it is pinned by its bytes, and the report says that its content was not checked. In a folder the files are the ones `check` takes. The lock itself is never one of them.

- **Flags.** `--out` (default `colligo.lock`), `--root` (the folder the names are relative to, by default the one of the lock), `--recursive`, `--files-from`, `--jobs`, `--permissive`, `--json`, `--quiet`, `--verbose`, `--color` and `--debug`.
- **Before the read.** Without a path, with a file outside the root, or with another file under the name of the lock, it is a usage error and nothing is read.
- **Output.** The report of `check`, then one line with what became of the lock: `wrote colligo.lock: 4 files (0 added, 1 changed, 0 no longer there)`, or `already pins 4 files: nothing changed`. `--json` is the document of `check`, and the line goes to stderr. With a file that does not pass, the lock is not written; `--permissive` pins the others.
- **Exit codes** are those of `check`.

**The files of a study.** `colligo lock --config colligo.toml` takes what the last read of each file found and reads none again; `--db`, `--journal-mode` and `COLLIGO_DB_PATH` are as for `fetch`. The lock is, byte for byte, the one of the same files given as paths, but for `release=`, which here comes from the study (`reference_assets`, `confirmed` only). A file can be pinned while nothing tells it from the content of its last read: it is under custody, at its path, with the `stat` of its baseline and with no failed check open (`status`, `invalid`). A read older than the window still counts, with a line that says how many are. With a file that cannot be pinned the lock is not written, and the file is named with its custody and the reason; `--permissive` pins the others. What the configuration leaves out of the study has no line in the lock: the output names it with its reason, and the verdict counts it. The run is a row of `tool_runs` with `step` `lock`. `--json` writes `{schema_version: 1, lock, files, stale, changes: {new, added, removed, changed}, left_out[]: {path, custody, reason}, study_left_out[]: {experiment, run or file, reason}, exit_code}`; `left_out` is what cannot be pinned, `study_left_out` what the configuration leaves out, and `changes` is `null` when the lock was not written. A restricted study is refused, exit 1 (`CONFIDENTIALITY.md` §5.7).

| Exit | When                                                                                                                       |
| ---- | -------------------------------------------------------------------------------------------------------------------------- |
| 0    | the lock pins every file of the study                                                                                      |
| 1    | usage or configuration, no study database, or another colligo process working on the study (§5)                             |
| 2    | fatal: a file is gone or no longer matches what was verified, even when `--permissive` pins the others; the database failed |
| 3    | blocking: a file cannot be pinned, the study holds none, or the clock is behind the last event of the study (M13)           |
| 4    | interrupted                                                                                                                |

**`check --lock <file>`** reads each file the lock pins once, in the folder of the lock or in `--root`, and checks it as `check` does and against its line:

- Other bytes are `lock_mismatch`, `fatal` (`RELIABILITY.md` M1): the file is not the pinned one. A file that is not there is `read_failed`, `fatal`.
- The bytes are the pinned ones and the lock says of them what the content does not (`reads=21` where there are 20, another release than the one an official checksum confirms): `lock_field_mismatch`, `blocking`. Something the lock says and this colligo cannot tell from the content (a `reads=` of a FASTA, a `release=` that its table does not have) is the same assertion with `skipped: true` and `skipped_by: "not_derived"`: it is listed under "Not checked", and the verdict says it has gaps.
- `--permissive`, `--quick`, `--expected`, `--format`, `--samplesheet`, `--files-from`, `--source`, `--recursive` and paths do not go with it and are usage errors: a file that is not the pinned one always fails, and the lock says which files to read. `--json`, `--jobs`, `--cross-check` and `--certificate` work as in `check`.
- A file of the folder that the lock does not list is not looked for, and the report says so.

### `attest`

`colligo attest --manifest <manifest.json> [--root <dir>]` compares the files of a folder with the manifest that came with them (§13): no database, no configuration and no network. The library is `manifest.Attest`.

- **Flags.** `--root` (the folder of the manifest by default), `--names` (the list that goes with a redacted manifest, §13), `--jobs`, `--json`, `--quiet`, `--verbose` and `--color`. A path argument is a usage error: the manifest says which files to read.
- **Output.** A verdict (`✓ CONFORMS  3 files of the study demo are what its manifest lists  exit 0`, `✗ DOES NOT CONFORM`, `✗ NOTHING ATTESTED` for a manifest without files), a line per file that does not conform with its state and the reason (`✗ aligned.bam  diverging: groups 0 and 2 of 4 differ`), the ones that do with `--verbose`, checked and not checked, and a footer with the count of each state, the bytes read and the date of the manifest. Under "Not checked" are the files the manifest does not list, what the study goes without with the reason, the experiments that were not complete with the reason (`the rest of the study, which was not complete when it wrote the manifest: PRJEB0001 (not every declared file is downloaded)`) and, when there are such, how many files that conform the study itself did not hold as `verified` when it wrote the manifest, how many came from a source that published no checksum for them, or only a sum of 16 bits, and the signals it had on them (§14.1). `--json` writes `{schema_version: 1, manifest, root, study_id, created_at, files[]: {id, name, state, diverging_groups, reason, custody_state, source_checksum, signals[]: {signal, source}}, left_out[]: {experiment, run or file, reason}, incomplete[]: {experiment, reason}, exit_code}`. An entry of `incomplete[]` changes no exit code: the files that were sent are what the manifest lists, and the verdict is about them.

| Exit | When                                                                                            |
| ---- | ----------------------------------------------------------------------------------------------- |
| 0    | every file the manifest lists conforms                                                          |
| 1    | usage, a manifest that is not there or cannot be used, or a `--root` that is not a folder       |
| 2    | fatal: colligo itself failed (`RELIABILITY.md` M9)                                              |
| 3    | a file is `diverging`, `size_divergent`, `missing`, `unreadable` or `not_attestable`, or there is none |
| 4    | interrupted                                                                                     |

### `identify`

`colligo identify [--json] [--files-from <file>] <path>...` reads each file once and names it by its content. No database, no TOML; it does not import `store`. Three signals can name a file, from the weakest to the strongest: what the file says of itself, in the header of a GENCODE GTF or as the entry of a structure (`declared`), the digest of a sequence collection and the checksum its source published (`identified`).

**Status.**

| `status`         | Meaning                                                                                                                                  | Exit |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | ---- |
| `identified`     | the content matches something official: an entry of the checksum table or of the table of sequence collections                          | 0    |
| `declared`       | the file says what it is, in a GENCODE header or as an entry of an archive, and nothing in the content contradicts it. A file can be edited: this is not a proof | 0    |
| `conflict`       | the header says GENCODE and the content says otherwise                                                                                   | 3    |
| `not_identified` | no signal names the file, or it is a format that has no identity to derive. Not an error                                                 | 0    |
| `invalid`        | the file, or its gzip or BGZF container, has a structural problem: a truncated or broken file must not look like an answer               | 3    |
| `unreadable`     | missing, unreadable, or changed during the read                                                                                          | 2    |

An unreadable file outranks 3; 1 is a usage error; 4 is an interruption. `invalid` is decided first: a file that is not valid is never identified, whatever its header or checksum.

**Checksum.** The MD5 of the bytes of the file, as stored (a `.gz` is hashed compressed), taken from the same read, is looked up in the embedded table of official checksums (`identity.KnownChecksums`). The name of the file never takes part. The table is `internal/identity/checksums.json`; every entry has the `name` of the release, the `file` as the source names it, the `md5`, the `origin` (the address of the checksum file it was read from) and the day it was `retrieved`. `identity.ParseChecksums` rejects an entry with no origin or no date, a malformed MD5 or an MD5 that appears twice, and `identity.Verify` runs it on the embedded table, so a bad table stops `identify` before anything is claimed. The table is built by `tools/gen_checksums.py` from the copies of the official `MD5SUMS` files kept in `tools/checksums/` (listed with their origin and date in `sources.tsv`), and a test rebuilds it and compares it byte for byte; the output is sorted and does not depend on the order of the sources. Today it holds the GTF, GFF3 and FASTA files of GENCODE human 44, 48, 49 and 50 and mouse M33, M37, M38 and M39: the three latest releases of each organism on 2026-10-31, plus the ones checked on real files. GENCODE compresses every release anew, so even a genome FASTA whose sequences did not change has a different MD5 in each release, and no MD5 repeats across them: the checksum names the exact file of one release, while the sequence collection digest (the same for every release of one assembly) names its content. A match is `identified` for any format and is reported in `checksum`.

**GENCODE GTF.** The extractor keeps the leading comment lines of the GTF, up to 1,024 lines or 1 MiB (whichever comes first, counted on the real length of each line) and 1 KiB per value, and the first occurrence of `##description`, `##provider`, `##format` and `##date`. A header that outgrows the limit is flagged (`header_truncated`) and the read goes on: the memory does not depend on the size of the header, and what was read before the limit still counts. The result is the `gtf_header` fact (`gtf-header-1`), which only exists with `identify` and only when the GTF is structurally valid.

The `##description` line of GENCODE (`evidence-based annotation of the human genome (GRCh38), version 44 (Ensembl 110)`) gives `gencode`: `label` (`GENCODE 44`), `release` (`44`, or `M33` for the mouse), `organism`, `assembly` (absent when the line does not carry one), `ensembl` and the `date` of the header. A file with this line is `declared`, and the text says that a header can be edited. The header is then checked against the content, and any of these makes it `conflict`, with the reason naming each one:

- the sequence names follow the Ensembl convention (`1`, `X`, `MT`), or mix it with `chr`. GENCODE names start with `chr`;
- a `gene` line carries the attribute `gene_biotype`, which Ensembl writes and GENCODE writes as `gene_type`. Only `gene` lines are scanned, whole keys only: reading the attributes of every exon would nearly double the time of `identify`.

A GTF without the line is `not_identified`: that includes an Ensembl GTF (`#!genome-build`), whose release is not in the header, a header with `##provider: GENCODE` but no release, a header whose description comes after the limit and a description that comes after the first feature. No table names an Ensembl GTF either (§17, "Resolved in Slice 7").

**CIF and PDB.** The file of a structure says which entry of an archive it is, and the validator keeps it in the `entry` fact: of a CIF, `_entry.id` and the last row of `_pdbx_audit_revision_history` whose content is the `Structure model`, with its revision (`4.3`) and its date; of a PDB file, the four characters of `HEADER` and the date of the first `REVDAT`, since the format has no number for the revision. Such a file is `declared`, as a GENCODE header is, and one without an entry is `not_identified`: a model of a program, a crystal of a small molecule, a dictionary. The archive publishes no checksum, so no table names the exact file.

**FASTA.** For a FASTA, plain or inside gzip or BGZF, the same read that validates the structure produces the **Sequence Collection digest** of GA4GH Refget Sequence Collections v1.0.0, level 0:

- `names`: the first word of each header, in file order.
- `sequences`: `SQ.` followed by the refget `sha512t24u` of each sequence, after dropping every character that is not a letter and upper-casing the rest. Line width, case, line endings and the text after the name do not change it.
- `lengths`: the length of each normalised sequence. It is reported but, as the specification says, it does not enter the collection digest.
- Each attribute is digested as its canonical JSON array (RFC 8785) with `sha512t24u`; the collection digest is the `sha512t24u` of the canonical object `{"names": ..., "sequences": ...}`.

- `coord_digest` is the digest of the attribute `sorted_name_length_pairs`: each sequence is the canonical object `{"length":…,"name":…}`, each object is digested, the digests are sorted, and their array is digested. It names the coordinates whatever the order of the sequences and whatever their bases, and does not enter the collection digest. The test holds it to the values that the reference implementation publishes for its own FASTA files.

The result is the `seqcol` fact (`seqcol-2`), which only exists when the FASTA is structurally valid. A name that is not UTF-8, a name longer than 64 KiB, names that add up to more than 64 MiB or more than 1,048,576 sequences make the collection impossible to digest; the fact then carries only a `reason`. The caps bound the memory a hostile file can claim.

The digest is compared with the embedded table of known references (`identity.Known`). A digest enters that table only after it was checked against an official seqcol or refget server, and each entry records its source. The table holds one entry today, the GENCODE human 50 primary assembly (`GRCh38.primary_assembly.genome.fa.gz`), whose source says that Colligo computed the digest from the file after its MD5 matched the official `MD5SUMS`, and that the reference server `seqcolapi.databio.org` serves the same digest with the same names, lengths and sequences attributes. The official server does not label its collections with names and no official list pairs a name with a digest, so every further entry is added by hand the same way. A FASTA that matches no collection and no checksum is `not_identified`, with the digest when there is one; that is not an error. The seqcol digest is always reported, also when the checksum is what identified the file.

Before any digest is trusted, `identity.Verify` checks the `sha512t24u` known vectors, like `checksum.Verify` does for the hashes, and the embedded checksum table. A file that changes during the read is `unreadable`, never identified.

`--json` writes its own document, with its own `schema_version` (today 1, since `identify` is not released yet and these fields were added before it was), independent of the one of `check`: `files[]` (`path`, `status`, `content`, `size`, `seqcol` with `digest`, `names_digest`, `lengths_digest`, `sequences_digest`, `coord_digest` and `sequences`, `reference` with `name`, `digest` and `source`, `checksum` with `name`, `file`, `md5`, `origin` and `retrieved`, `gencode` with `label`, `release`, `organism`, `assembly`, `ensembl` and `date`, `entry` with `id`, `revision` and `date`, `reason`) and `exit_code`. `status` is `identified`, `declared`, `conflict`, `not_identified`, `invalid` or `unreadable`. `identify` raises no assertion, so the `internal/diagnoses/` catalogue has no entry for it: its `reason` is the sentence.

### `compat`

`colligo compat [--json] [--verbose] <path> <path>...` says whether files share their coordinates. No database, no TOML; `internal/compat` compares, `verifier.Compat` reads. Fewer than two different files are a usage error.

**What is read of each file**, once, plain or in gzip or BGZF. The content says the format. A FASTA index and a BED are lines of numbers that do not tell one from the other, so those two are told by the name, `.fai` and `.bed`, `.bed.gz` or `.bed.bgz`.

| Format     | Sequences                                                                                      | Lengths |
| ---------- | ---------------------------------------------------------------------------------------------- | ------- |
| FASTA      | each header, normalised as for `seqcol`; the whole file                                        | yes     |
| `.fai`     | each line                                                                                      | yes     |
| BAM        | the binary list of the header; no record is read                                               | yes     |
| VCF        | each `##contig`; no record is read. Without any, the first column of every record              | where `##contig` has `length` |
| GTF, GFF3  | the first column of every feature                                                              | no      |
| BED        | the first column of every line                                                                 | no      |

A file that is cut short, that names a sequence twice, whose name is not UTF-8, that names none, or that is of another format is `invalid`, with the reason: it is never compatible. The limits are the ones of `seqcol`: 1,048,576 sequences, 64 KiB for a name, 64 MiB for all.

**What is compared.** Every file with one reference: the first FASTA or `.fai` given, or else the first file. A name in both with two lengths is another assembly, always incompatible. Names decide the rest (`relation`: `same`, `subset`, `superset`, `overlap` or `disjoint`). A file may name fewer sequences than the reference. It may name more only when both are references (a FASTA or a `.fai`), or neither is: a genome with patches holds the one without, while data on a sequence that the genome lacks has no coordinates there. When the names would match under the other convention (`chr1` and `1`, `chrM` and `MT`), with no length against it, the report says how many. Colligo never renames (`RELIABILITY.md` M11). Another order of the same sequences is a note, since some tools refuse it.

**What it does not say.** Equal coordinates are not equal bases, a file without lengths may be of another assembly with the same names, and of a BAM only the header was read. The report lists each of these under "Not checked".

| Exit | When                                                                    |
| ---- | ----------------------------------------------------------------------- |
| 0    | every file fits the reference                                           |
| 1    | usage error: nothing was read                                           |
| 2    | a file could not be read, or changed while it was read                  |
| 3    | a file is incompatible, or `invalid`                                    |
| 4    | interrupted                                                             |

`--json` writes `schema_version` (1), `files[]` (`path`, `status`: `reference`, `compatible`, `incompatible`, `invalid` or `unreadable`; `format`, `sequences`, `chromosome_naming`, `coord_digest` when every length is known, `header_only`, `reason`, and `comparison` with `compatible`, `relation`, `common`, `unmeasured`, `length_conflicts`, `only_in_file`, `only_in_reference`, `renamed` and `order_differs`) and `exit_code`. The text names the first 5 sequences of a difference, and all of them with `--verbose`.

### Input

Implemented in Slice 2. The same rule as the output: Colligo may help to read what the user typed, but it never guesses in silence.

**One request.** Every form of input resolves into one request (`request.Request`): the files to read, each a `secret.Name` with where it came from (an argument, a folder, a line of a list or of a samplesheet), and the source to compare with, if any. The checks receive only the request and never know which form produced it: `verifier.Check` is their one entry. Each form is a small resolver in `internal/request/` (the samplesheet reader of `internal/samplesheet/` is one of them), so a new form — a guided mode or a Galaxy form later — is added without touching the checks or the other forms. A samplesheet is the one request that also carries the pairs it declares (`Request.Sheet`), because names cannot say which file is the mate of which.

**Rules.**

- Every interpretation is shown in the report: `accession DRR021374, taken from the link` or `deduced from the file names`.
- An ambiguity is a usage error (exit 1) that lists the options; Colligo never picks one.
- The network is queried only when the user asked for a source, and only after the value of `--source` was understood: every mistake in it is a usage error before any query.
- There is no implicit path. `colligo check` with no path is a usage error that suggests `colligo check .`: a script whose variable came out empty (`colligo check $DIR`) must not check another folder in silence and exit 0. A list that names no file is the same mistake and gets the same exit.
- A path given as an argument is relative to the working directory; a path written inside a list or a samplesheet is relative to the directory of that file. A `file://` address, as file managers paste it, is read as a path (an address for another computer, or with a query or fragment, is a usage error). In a samplesheet a value with a scheme stays a remote location (`sheet_remote_path`), `file://` included: the samplesheet reader does not change.

**Forms.**

1. **Paths and folders**, as before: a folder is read whole, `--recursive` descends into subfolders. A path named more than once, by two arguments, by a folder and an argument or by a list, is one file, checked once, with every place that named it (`request.Merge`): read twice, it would compete with itself for its mate (`RELIABILITY.md` M5). Two paths are the same when their absolute forms are, whatever `.` and `..` they hold; two links to one file are two paths. In a folder, a file is checked when its content is one of the formats Colligo names, or when its name says it should be one: `.fastq`, `.fa`, `.gtf`, `.cif`, `.pdb` and the like, with or without `.gz`, a compressed name over content that is not compressed, and any of these followed by `.part`. Every other file is skipped, counted in the footer and listed by `--verbose`: a README, a VCF, a table, a compressed file whose content is none of the formats. A pipe, a socket or a device is skipped without being opened. The files colligo writes are not counted. An argument that does not exist is `read_failed` (exit 2) and the others are still checked; when none of them exists, nothing is read and the exit code is 1.
2. **`--files-from <file>`**: one path per line; blank lines and lines starting with `#` are skipped, a UTF-8 byte order mark and Windows line endings are accepted, and surrounding spaces are removed (a file whose name starts with `#` is written `./#name`). A relative path is relative to the folder of the list; `-` reads the list from standard input (`find … | colligo check --files-from -`), with paths relative to the working directory. A path listed twice is read once and keeps every line. A line whose file does not exist is `read_failed` (exit 2) with `list line N` in the report, and the other files are still checked, as with a samplesheet. Lines are counted as an editor shows them.
   - Usage errors (exit 1), nothing read: a list that does not exist; a line that names a folder (whether to descend is the guess Colligo does not make: list the files or give the folder as an argument); a line with binary content or longer than 1 MiB (a data file given as a list); a list that names no file.
   - `identify --files-from` follows the same rules: the files are the arguments followed by the list, a path listed twice is identified once, and a line whose file does not exist is `unreadable` (exit 2) with `list line N` in the reason. The list is resolved by the same `internal/request/` resolver.
   - Combinations. With path arguments, the files are the arguments followed by the list. With `--samplesheet` it is a usage error: each says which files to read. With `--expected` it is a usage error (`--expected` is for one file, given as an argument). `--recursive` with no folder argument is a usage error, since a list names files; with a folder argument it applies to that folder. `--files-from` given twice is a usage error. `--quick`, `--format`, `--source`, `--jobs` and the rest work as in `check`.
3. **`--samplesheet <file>`**, as before (above). A spreadsheet (`.xlsx`, `.xls`, `.ods`: detected by its first bytes, not by the extension) is a usage error that says to save it as CSV.
4. **`--source`**:
   - `ena:<accession>` accepts any case for `ena` and for the accession and surrounding spaces; the accession is upper-cased. When the case changed, the report says `upper-cased from what was typed` (`accession_from: "normalized"`).
   - An ENA address copied from the browser or the portal (`https://www.ebi.ac.uk/ena/browser/view/DRR021374`, with or without the scheme, `www.` or a trailing `&display=…`) is accepted: the host must be `ebi.ac.uk` and the path must start with `/ena/`, and the one accession found in the path is used (`accession_from: "link"`). A host that is neither of the ENA nor of ENCODE, an EBI page that is not the ENA's, an address with no accession and one with several are usage errors.
   - `encode:<experiment>` takes the number of an experiment of ENCODE (`ENCSR000AEM`) in the same way, and so does the address of its page at `www.encodeproject.org` (session 5.13). `--source encode` alone is a usage error: the name of a file of ENCODE (`ENCFF001RED.fastq.gz`) does not say which experiment it is of.
   - `--source ena` with no accession deduces it from the file names, only when every file starts with the accession of one run (`ERR`, `SRR` or `DRR` plus digits, followed by `_`, `.`, `-` or the end of the base name): `accession_from: "deduced"`. Several runs are a usage error that lists them and says to give one run or the study. A file with no run accession in its name (a study accession, a lowercase name, an unrelated name) is a usage error naming it. A study is never deduced.
5. **Inputs that are a common mistake**, recognised by their first bytes and not by the extension, keep the severity they had (`blocking`, exit 3 for an explicit file; never `verified`) but have their own diagnosis, with a long text for `colligo explain`, instead of the generic `format_unknown`: `input_sra` (`NCBI.sra` at the start: convert it with `fasterq-dump`, then check the result with `--source`), `input_alignment` (a BGZF whose content starts with `BAM\1`, `CRAM`, or a SAM header: not checked yet) and `input_archive` (`PK` ZIP signatures: extract it first). A name that ends in `.part` is `input_partial` whatever the content: the download did not finish, and the advice is to run the same `get` or `fetch` again. They are separate ids, and not details of `format_unknown`, because the likely cause and the action are different for each, `explain` needs a text per cause, and a machine reader (a pipeline, Galaxy) can branch on the id. `format_unknown` stays for content that is none of these. In a folder, an SRA archive and a CRAM file are held to the check like a BAM already was, whatever their name: an SRA where reads are expected is data left unconverted, and it must not pass as a folder with nothing to check. A ZIP file in a folder is still skipped (counted in the footer, listed by `--verbose`), because FastQC writes a `*_fastqc.zip` beside every FASTQ and treating it as a mistake would fail ordinary folders; a ZIP given by name, by a list or through a samplesheet keeps `input_archive`.

6. **`--md5sum <list>`** (session 5.12): the MD5 list that came with the files, as `md5sum` writes it and as the GSA and many sequencing centers publish it. A line is an MD5, spaces or a tab, a `*` or nothing, and a name; blank lines, lines that start with `#`, a UTF-8 byte order mark and Windows line endings are accepted. Without a path, the files are the ones of the list, and one that is not there is `read_failed` (exit 2) with `list line N`: that is how a download with 47 of 50 files shows. With paths, a folder or `--files-from`, the files are those, each held to its line, and the report counts the files of the list that were not given: in some studies the GSA lists an `.sra` of each run beside its two FASTQ, and a download has one form or the other. A file that the list does not name goes through what `check` does without a list, its `checksum_mismatch` is skipped by `not_listed`, and the verdict says that it has gaps.
   - **The file that a line names.** A relative name is in the folder of the list, or in the one of `--root`. A name that begins with `/` is the file there, when there is one. When there is none, the path is of the server that wrote the list (`/CRA021161/CRR1415354/CRR1415354_r1.fq.gz`), and the file is the one at the longest end of that path in the folder: with the folders of the archive, with some of them or with none.
   - **What is compared.** The MD5 (`fatal`), and all that `check` looks at, in the same read: a FASTQ that lost reads before it was submitted has the MD5 of its list, and does not have the reads of its mate. A file of a format colligo does not read (an `.sra`, a BAM, a PDF, an HTML page whose name ends in `.html`) is held by its MD5, as by a lock.
   - Usage errors (exit 1), nothing read: a list that does not exist, that names no file or that has a line of another form (the file of a line that is not understood would be checked by nobody); one file with two MD5; a list that names none of the files given; `--quick` and `--expected`; `--lock`, `--samplesheet` and `--source`, each a comparison of its own; `--recursive` without a folder. The other flags work as in `check`.
   - `adopt --md5sum` takes the MD5 of the files from the same list (see "`adopt`").

**Flags.** An unknown flag is a usage error that names the closest known flag (`unknown flag --sorce; did you mean --source?`) instead of printing every flag; when nothing is close it says to run `-h`. `-h` prints what the command does, a few examples, the exit codes and the flags.

### Text output

Implemented in Slice 2. Text is for people and `--json` is for machines: the styling below never changes the `--json` document, which golden files hold byte for byte.

**Layers.** `verifier` (and `identify`) produce a report value with no presentation in it. `internal/render/` turns it into output: `internal/render/json` writes the `--json` document described above, `internal/render/text` writes this section's report, and later renderers (an HTML report, a Galaxy wrapper) read the same value. `internal/render/theme` holds the symbols and colours in one value, so a colourless, an ASCII or a high-contrast style is another theme and not another layout. `internal/render/format` holds numbers, sizes, durations, tables and the terminal width. `internal/render/progress` draws the bar of a long read on stderr. The CLI only picks a renderer and a theme; it contains no presentation logic either. What the renderers need and the checks do not decide (the elapsed time, the totals counted per run, whether the report came from a samplesheet) travels in fields of `Report` that are tagged out of the JSON.

**Blocks.** The text report is built from blocks, each a function of the report: the verdict, the summary table, the issue (problem, likely cause, what to do), checked and not checked, what to do, and the footer. Whether a block is shown as a table or as lines of text is a choice of the renderer, not part of the report. A block can move from lines to a table, be reordered, added or dropped without touching the checks or the other blocks.

**Default layout of `check`.**

1. **Verdict**, the first line: symbol, word, subject and exit code. `✗ FAILED  DRR021374 does not match ENA: do not use these files  exit 3`; `✓ VERIFIED  DRR021374 matches ENA  exit 0`, with the number of files, the size and the time in the footer; `✓ VERIFIED … with gaps: see Not checked` when a comparison could not be made because the source declares no value or lists no file for a run. A run the source lists with no file is never said to match: the subject counts only the runs that list files (`2 of 3 runs of PRJEB8672 match ENA; 1 lists no file`, `ENA lists no file for ERR1713485`). The word is `VERIFIED`, `ADVISORY`, `FAILED`, `QUICK`, `NOTHING CHECKED` (no data file was found) or, for `identify`, `IDENTIFIED`, `NOT CONFIRMED` and `NOTHING IDENTIFIED`. `NOTHING CHECKED` and `NOTHING IDENTIFIED` are failures, with `✗` and exit 3 (0 under `--permissive`): the user asked for a check, nothing was verified, and `colligo check $DIR && pipeline` must not pass on a wrong or unconverted folder. Without `--source` the subject is the files and says only what was run (`2 files pass every check run`), never a comparison that was not made. Under `--permissive` a failure keeps its verdict and the exit reads `exit 0 (--permissive)`. When an input was interpreted, one dim line follows the verdict: `Input: accession DRR021374, taken from the link`, `deduced from the file names` or `upper-cased from what was typed`; an accession typed as it is used gets none, and `--quiet` keeps the line, because an interpretation is never hidden. When the report found nothing wrong and `get` still does not exit 0 (a file not brought, a samplesheet of the user in the way), the line says where to look: `exit 3 (for what is marked ✗ above)`.
2. **Summary table**, for more than one run: one row per run with layout, files present over listed, bases observed over declared with the difference in percent, and the result (`✓ matches`, `! advisory`, `✗ fails`, or `– no file listed` for a run that passes but whose source lists no file). Details follow only for the runs that failed or carry an advisory, failures first.
3. **Issue**, once each: *Problem* (observed against declared, with the numbers), *Likely* (the probable cause of the `internal/diagnoses/` entry, marked as a hypothesis) and *Do* (the suggested action). It is never repeated for every file: the files of a failed run point to the issue of the run.
4. **Files of a run**, as a table: reads, bases, bases per read and status, so that a shortened mate shows in measured numbers and is not guessed.
5. **Checked and not checked**, two lists in one block: which comparisons ran (a ✗ marks one that did not pass), and which did not and why (a decompressed file cannot match the published MD5; the source declares no `read_count`; a quick check reads only part). Without `--source`, the source comparison is listed as not checked, and when the names look like ENA run accessions (`ERR`, `SRR` or `DRR` followed by digits) the line suggests `--source ena:<accession>`. Colligo never queries the network unless asked.
6. **What to do**: the actions of every issue as one numbered list, without repetition.
7. **Footer**: counts by result (runs that fail, carry a note, match, or have no file listed), number of files, total size and elapsed time.

Colligo's own outputs (`*.colligo-cert.json`, `colligo.sha256`, `colligo.b3`) are not listed or counted. The other skipped files and the directory links that were not followed are counted in the footer, so nothing is skipped in silence. `--verbose` lists all of them and every assertion that passed; `--quiet` prints only the verdict line and, when an input was interpreted, the `Input` line. `identify` and `check --samplesheet` use the same blocks that apply to them: the verdict, the problem, checked and not checked, and the footer.

**Style.**

- A symbol and a word always go together; colour is never the only signal.
- Green for ✓ verified, red for ✗ blocking with the verdict in bold, yellow for ! advisory, dim for secondary information such as sizes, times and the diagnosis id.
- Colour only when the output is a terminal; `NO_COLOR` turns it off; `--color=auto|always|never` overrides.
- Numbers right-aligned with thousands separators, sizes in human units (decimal: kB, MB, GB), prose wrapped to the terminal width. When the output is not a terminal its width is unknown and nothing is wrapped; tables never wrap.
- Text that came with a name, a file or an answer of a server never acts on the terminal: a character that does not print as itself is shown as an escape (`\x1b`, `\n`). `text.Write`, which writes every line of a report, does it for the report, and formatting a `secret.Name` does it for messages. `Name.String`, the JSON and the files Colligo writes stay exact.
- The progress of a long read goes to stderr, only when stderr is a terminal and not with `--quiet`, and never into the report. A read shorter than 100 ms draws nothing.
- Friendlier never means softer: a failure is stated as a failure, with its exit code, in the first line.

**Debug log.** `--debug`, off by default, is taken by `check`, `validate`, `get` and `identify`, after the command or before it (`colligo --debug check …`). It writes to stderr through `logf.Logger`, a `log/slog` text handler, one line per event; stdout is unchanged, so with `--json` it holds only the document. The fields are the typed ones of `logf` (§9): a path, a URL or a credential can only be logged as `secret.Name`, `secret.Endpoint` or `secret.Secret`, and the analyzer `noleak` covers the logger and its callers. For each request it records the request (`http request`: `url` without query, user or fragment, `range`, which is `none` for metadata, `attempt` and `attempts`), the response (`status`, `elapsed`, `content_type`, `content_length`, `retry_after`), a network error, and a retry with its delay; then, once the adapter has the body, its `size`, `content_type` and BLAKE3, each row issue (`code`, `severity`, `subject`), and either the number of runs parsed or the parse error. It never records a response body or a response header, at any level (`CONFIDENTIALITY.md` §5.5). Without `--debug` the same logger writes only what is a warning: a request or a download that will be retried and its delay, a `Retry-After`, a refused access, a disk above 95% (`RELIABILITY.md` M10), a file that is gone or was removed and is downloaded again, a filesystem without locks. A warning written while the progress bar is there takes its place, and the bar is drawn again below it. `--quiet` leaves only errors. `fetch` takes the level from `COLLIGO_LOG_LEVEL` (§14); its `--quiet` and `--debug` are the levels `error` and `debug`, and a flag wins over the variable. `identify` and `validate` make no request today, so they log nothing. `get` also logs each step of each download through the same logger: each state committed, each retry with its delay and its failure, an attempt that moved the safe offset, a revived file, the free space checked against what is still to write, the end of each file, and each decision of the AIMD with the observed throughput (§12).

**`colligo explain <id>`** prints the long explanation of a diagnosis: what it means, why it happens, what to do and how to confirm. It reads the `internal/diagnoses/` catalogue, which has a long text for every entry (a test fails when one has none), and needs no network. An unknown id is a usage error (exit 1) that lists the similar ids. The report ends with the command for each failed assertion.

**Tests.** Golden files: each case (verified, blocking, advisory, not declared, not checked, unreadable, a samplesheet with swapped mates, and `identify` of a FASTA, of a GTF and of the entry of a structure) has its expected text recorded, with colour off and on, so any change of the text shows in the diff of the pull request; the elapsed time is normalised to `<time>`. The input cases (a link accepted, an accession deduced, a list with a missing line for `check` and for `identify`, an SRA archive, a samplesheet with `--source` verified and with swapped lines, mates whose reads are reordered in the middle) have text and `--json` goldens, and the usage errors (two runs to deduce from, a study file name, a link that is not the ENA's or has no accession, an unknown flag, no path, a spreadsheet as samplesheet, a list with a samplesheet, an `identify` list that does not exist or names no file) have goldens of stderr and exit code. `--json` has a golden test of its own, which the styling must never change, and a test checks that the colour output is the plain output with escapes added. The summary table of several runs is covered by unit tests of `internal/render/text`, which build the report by hand.

**Heavy door** — study with a database.

| Command         | Slice | Function                                                                                                                |
| --------------- | ----- | ----------------------------------------------------------------------------------------------------------------------- |
| `fetch`         | 3     | main flow: metadata, download, verification (implemented, see "`fetch`" below)                                         |
| `verify`        | 3, 4  | with a database: funnel of §7 and `--scrub` (implemented, see "`verify`" below)                                       |
| `status`        | 3     | state of the study (implemented, see "`status`" below); `--require-complete` exits 3 if incomplete                       |
| `adopt`         | 4     | takes files already on disk under custody (implemented, see "`adopt`" below)                                          |
| `manifest`      | 4     | `manifest export` writes the portable manifest of a study (implemented, see "`manifest export`" below)                  |
| `export`        | 7     | writes a table with a row for each file and its custody, in TSV, CSV or JSON (implemented, see "`export`" below)        |
| `recheck`       | 5     | `--upstream`: asks the sources again and compares with what the study holds (implemented, see "`recheck`" below)        |
| `doctor`        | 7     | examines the environment of a study (implemented, see "`doctor`" below)                                                |
| `redact-report` | 7     | report of a problem that is safe to publish (implemented, see "`redact-report`" below)                                  |

**The CLI contains no logic.** It reads flags, resolves config, calls the library, translates an error into an exit code. Behaviour that exists only in the CLI is a bug.

### `fetch`

`colligo fetch [flags] <source>:<accession>...` downloads what a source declares for each accession into the study, with the study database (§2, §3) keeping the source, the experiment, its samples and files, every response read (`raw_responses`, zstd), the progress journal of each download (§5) and the facts of each file (§7). The sources are `ena:<accession>` (a run, an experiment, a sample or a study, or a series or sample of GEO), `encode:<experiment>`, `gencode:<release>` (`44`, `M33`, `GENCODE 44`), `ensembl:<species>-<release>`, `dfam:<release>` and `pdb:<entry>` (§15). An accession without a source, or the address of its page, is read as `get` reads it. The library is the `fetch` package; the command is `cmd/colligo/internal/heavy`, which only `cmd/colligo/heavy.go` imports, and only `run` in `main.go` calls (`internal/archtest`). The light commands of `cmd/colligo` never reach `store`.

- **Configuration.** `--config <file>` (SPEC §14), `COLLIGO_DB_PATH`, `COLLIGO_LOG_LEVEL`, then the flags `--db`, `--journal-mode`, `--jobs`, `--connections` and `--debug`, in that precedence. Without `--config` the database is `study.db` in the working directory; a study without `[study] name` is named after its database file. Every source named on the command line needs its `[sources.<id>] classification`; one without it is refused (exit 1) naming the section to add, before any request and before the database is created. One `restricted` source in the configuration makes the whole study restricted, whether or not the command asks it: then `[study] name` is required, `--debug` is refused, and a folder that others may use or that is copied to a cloud is refused, exit 1, unless `--allow-insecure-permissions` or `--allow-synced-path` is given, which the run records (`CONFIDENTIALITY.md` §5). Every command of a study takes the two flags. `[download] resume = false` is refused: fetch always resumes from the bytes already verified. `[download] workers` is the number of files downloaded at the same time and `connections` the connections of each (§12); `[experiments.<accession>] type` the type of the experiment (`unknown` by default, `reference` for GENCODE, Ensembl and Dfam), which its runs are held to (below). `[reference] assets` chooses the files of a release of the first two (§15).
- **Layout.** The study root is the directory of the database. Each experiment has the directory `<source>/<experiment>` under it, with spaces turned into `_` (`ena/PRJEB12345`, `gencode/GENCODE_44`); `files.path` is relative to the root (§17). An experiment that cannot name a directory (empty, `.`, `..`, a separator, NUL, over 255 bytes) is refused.
- **The run.** Each invocation is one row of `tool_runs` (`step` `fetch`, `argv_shape` with the flag names and `<value>`/`<accession>` in place of every value, `config_hash` of the effective configuration, §14) whose `exit_code` is written when it ends, Durable. The accessions are fetched one after another; within one, the files are downloaded by `acquire.Download`, the same code as `get`: the same parallelism, AIMD (§12), retries, space guard, resume with reconciliation against the disk (§5) and fail-closed judgement against the declaration (`CheckComputedAgainstSource`). Only the journal differs: `store.Journal` in place of the state file.
- **A source that changes its declaration** (`RELIABILITY.md` M2). A file already recorded keeps its row and its journal; `Run.SaveFile` compares the size, MD5 and SHA-256 the source declares now with the recorded ones. A file not yet `done` takes the new declaration, which is what its download is judged against, and each changed value is an `advisory` row of `discrepancies` (`redeclared_size`, `redeclared_md5`, `redeclared_sha256`, with the new value as `declared` and the recorded one as `observed`). A `done` file is never written: it is read again against the declaration it was downloaded against, so bytes changed on disk are still `RecheckError`, `fatal`, whatever the source declares now. When they pass, each value the source declares now and the bytes do not have is a `blocking` row (`swapped_md5` and the like, with the bytes' value as `observed`), open once until a run that judged the file finds otherwise (`store.Run.SaveSwaps`), and the file reports `fetch.SwappedError`, `blocking`; a value that is new but matches the bytes is no swap.
- **A swapped file is superseded** (session 3.7). After the swap is found, the same run, in one durable transaction (`store.Run.Supersede`), takes the old row `done → superseded` with an event of the run (its reason names the new values and the new id) and records a new row, `pending`: `supersedes` points at the old row, its id is `FileIDFor(sample, URL, <old id>)` (§18), its declaration is the one the source makes now, and its path is `<experiment dir>/<first 8 hex digits of the new id>/<name>`. Then the new file is downloaded by `acquire.Download`, with its own journal, in the same run; a run killed in the middle leaves it as any file, and the next `fetch` resumes it from its verified groups in its directory. The old file is never moved, renamed or deleted. The run that finds the swap is `blocking` even when the new file ends `done`: its message names the old path, the new one, and that every result that used the old file is stale and must run again (`CONTRACT.md` §6). Every row open on the old file, those of the swap (`swapped_*`) and of the checks it had failed, is resolved when the new file becomes `done` (`store.Run.MarkVerified`), so the next run can be complete. The judgement of the run is made again over the files the source declares now, the new one instead of the old (`acquire.Judge`), and a new file pairs with its mates under the name it would have beside them (`acquire.File.PairAs`), so a swapped R1 in its own directory is still checked with its R2. A later swap supersedes the row that superseded the first, in its own directory. `acquire.Options.Place` is what puts a file in a directory other than the experiment's. A file the source replaced before its download ended is `superseded` too, without a new row yet: the run reports `fetch.ReplacedError`, `blocking`, and does not download the new file, since the declaration it read may be that of the old one. The next `fetch` finds that no row superseded it, records the new file in its place with what the source declares then, in a directory of its own (`store.File.InPlaceOf`), and downloads it. What had arrived of the old file stays in its `.part`. A `stale` file is not `done`, so it takes the new declaration like any file not yet `done`, and a `fetch` over it stops at `StaleError` while it is on disk (§5).
- **The set of files** (`RELIABILITY.md` M6, session 3.6b). Before it saves the files, `fetch` records for the experiment the number of files the source declares (`expected_file_count`) and the hash of the sorted set of their identities (`expected_set_hash`, `store.SetHash`: BLAKE3 of the file identities, each ended by a newline, in hex; a file's identity is its sample and URL, `store.IdentityFor`, the id its first row has, so every row of a chain of superseding rows is the same member; the study's side is its rows that are not `superseded`). The first fetch only records it. Every later one compares the files the source declares with the ones the study holds, and keeps one `blocking` row of `discrepancies` open for each difference while it lasts (`store.Run.SaveSourceSet`): a `source_set_added` per file that the source did not declare before (`declared` is `<run>/<file name>`), until the study holds it; a `source_set_removed` per file the study holds that the source does not declare (with its `file_id`, `observed` its path), until the source declares it again; and, when the set hashes otherwise and neither explains it (a file declared again after it was dropped), one `source_set_changed` with both hashes, until a fetch of the same set. A fetch that finds the set changed is `blocking` (`fetch.SourceSetError`: "the source set changed since the last fetch or recheck", with the files added and removed since then), and the experiment is not complete in that run. The new hash is recorded, so the next fetch of the same set is not a change. It is still `blocking` while a run of the study is not listed (below), or while a run that is listed does not declare a file that the study holds (`fetch.Result.Undeclared`; not for GENCODE, where `[reference] assets` is what asks for fewer files). A file the source dropped keeps its row, and `status` counts it (§16, "`status`"): the study stays incomplete while it holds more files than the source declares.
- **A run the source no longer lists** (`RELIABILITY.md` M16, session 5.11). The ENA takes a withdrawn run out of its answers and says nothing. So `fetch` looks in every answer for each run that an earlier `fetch` recorded in the experiment, and asks the archives what became of the ones that are missing (§9, `internal/upstream`), at each fetch while they are. `store.Run.SaveUnlistedRuns` keeps one open `blocking` row `source_accession_unlisted` per run (`declared` is the run, `observed` what is known of it), and writes in `samples.source_status` the word of the archive that withdrew it, or NULL when no archive says so (`CONTRACT.md` §3). Every `done` or `adopted` file of a run whose `source_status` is a word other than `public` has one open `blocking` row `source_status`, so its custody is `invalid` and `lock` does not pin it. When the archive cannot be asked, nothing new is known: the word and the row of an earlier fetch stay as they are, and a first row says why. The files stay where they are, and every fetch is `blocking` until the source lists the run again, which closes the rows. An accession with no record is a failure of the source (exit 2) that says what the archive knows of it; when the study holds runs of it, it is a source that now lists none of them, and the same applies. A reference is looked for in the same way (session 7.3): a release whose list is gone, or an entry that was taken out of the PDB, is one that the study holds and the source no longer lists. Its number is not always the id of its experiment (`44` is `GENCODE 44`), so the study is asked again by the id that the adapter gives.
- **A run the source sets aside** (`RELIABILITY.md` M16 and M19, session 5.13). ENCODE goes on listing the files that it archived or revoked (§15). `fetch` takes none that the study does not have (`fetch.Result.SetAside`), and judges a run that the study has by what the source says of it now. A revoked one has a word other than `public` in `samples.source_status`, with the rows above. An archived one stays in the study, which can be complete with it: nothing is wrong with it, so it leaves no row. When the source lists another run in its place, the two together count every read twice. The experiment is then held back as by a wrong type (below), with one open `blocking` row `source_run_replaced` (`declared` is the archived run, `observed` names the other), until one of the two is in `left_out`. A run of ENCODE that is in the answer no more has no archive to be asked about, and its row says only that the source no longer lists it.
- **What the study goes without** (`RELIABILITY.md` M6, session 5.11). `[experiments.<accession>] left_out` (§14) is the way out of an incompleteness that no `fetch` can end: a run that was withdrawn, that has no file, or whose record cannot be used, and a file that its run no longer declares. A run that is left out is no part of what the source declares, whether the source lists it or not: no archive is asked about it, none of its files is downloaded, `expected_file_count` and `expected_set_hash` do not count it, and its open rows of the set, of a missing file and of a missing run are closed. A file is left out only when the source does not declare it: a run is judged with all its files, so a name that the source declares is `fetch.LeftOutError`, exit 1, before anything is recorded or downloaded, and the whole run can be left out instead. Each entry is an open `advisory` row of `discrepancies`, `run_left_out` or `file_left_out`, with the run or the name in `declared` and the reason in `observed`, until a `fetch` whose configuration does not have it (`store.Run.SaveSourceSet`). What `fetch` had downloaded of it stays on disk and in the study, outside custody: `verify` does not read it, `status` counts it nowhere, `lock` and `manifest export` do not have it, and what was open on it does not count. An adopted file is never left out, so whoever keeps a withdrawn run adopts a copy of it at another path. An experiment whose every run is left out is complete, and a study without any file is not. A change of `left_out` is a decision of the study and never a change of the source: `fetch.SourceSetError` is not given for it, and what comes back is judged as before. Which entry is a run depends on the source (session 7.1). For one of colligo, an entry that is no file and no number of a run, such as `PRJEB1` or an entry written the other way round, is exit 1 before any request, and the message gives its place in the list. Of a reference it is its own number, in any form that the command line takes, or the name of a file. A source of another module may give its runs any id: without a dot or a `/` it is a run, and with a dot it reads as a file until the answer of the source, or the study, has a run of that id.
- **The type of an experiment** (`RELIABILITY.md` M17, session 5.12). A series of GEO often holds more than one kind of library. When `[experiments.<accession>] type` (§14) says what the experiment is made of, `fetch` compares it with the library strategy and the library source that the source declares for each run, before any file is requested (`internal/library`). A strategy that is `OTHER`, or that the source does not declare, names no method, and then only the material tells:

| Type                                | What contradicts it                                                                                             |
| ----------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| `rnaseq`                            | a strategy other than `RNA-Seq` and `ssRNA-seq`; a material of single cells; `GENOMIC` when no strategy is named |
| `singlecell`                        | a strategy other than `RNA-Seq`, `ssRNA-seq` and `snRNA-seq`; a genomic material when no strategy is named      |
| `chipseq`                           | a strategy other than `ChIP-Seq`; a transcriptomic material when no strategy is named                           |
| `tabular`, `reference`, `structure` | any strategy and any material: a library is none of the three                                                   |
| `generic`, or no type               | nothing                                                                                                         |

  When a run contradicts the type, no file of the experiment is downloaded, not even of the runs that fit, since a type that is wrong is as likely as a run that is. The files are recorded, `pending`, and the exit is 3. Each such run has one open `blocking` row `library_mismatch` (`declared` is the run, `observed` what the source calls it and the type) until a `fetch` or a `recheck` finds it no more (`store.Run.SaveMisdeclaredRuns`). The way out is to correct the type, to leave the run out, or to declare `generic` when it is the label at the source that is wrong. `--permissive` downloads the experiment and says the same, and the study stays incomplete. No file is condemned for it: the files are the ones the source published, so their custody is the one of their bytes. A type that is declared after the first `fetch` or `adopt`, or changed, takes the place of the recorded one in `experiments.type`, and a configuration without one leaves it. Nothing is compared for a GENCODE release, which declares no library, nor for adopted files, which no source declared.
- **The chemistry of an experiment** (`RELIABILITY.md` M17, session 5.12). When `[experiments.<accession>] chemistry` (§14) names a kit of 10x, `fetch` holds each run to it, first by what the source lists and then by the content (`internal/verifier/chemistry.go`):

| Check                  | When it fails                                                                                                                     |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| `barcode_read_missing` | the files that the source lists for the run do not have both a read 1, with the cell barcodes, and a read 2, with the transcript |
| `chemistry_mismatch`   | most reads of read 1 are shorter than the 16 bases of the barcode and the UMI of the kit; or read 1 shows the UMI of another kit |

  The UMI comes from the facts of read 1 (§7). It has 10 bases when most reads end before base 28, or when at least a fifth of the others have T at bases 27 and 28. Else it has 12 when most reads end before base 31, or when at least a fifth of the others have T at bases 29 to 31, and not at both 27 and 28. Else the reads do not show it, which is no failure: in long reads the T are often missing after the UMI, so that they are not there proves nothing. The run then has the line `? SRR1  the chemistry SC3Pv3 is not confirmed: its read 1 does not show how long the UMI is`. Only the length of the UMI is told, so two kits with the same one pass for each other, such as `SC3Pv3` and `SC3Pv4`.

  The first check is made before any file is requested. The second one is made when the reads arrive, and again by every later `fetch` before it requests anything, from the facts that the study kept. A run that fails either holds the experiment back as a wrong type does: exit 3, nothing more is downloaded without `--permissive`, no file is condemned, and one `blocking` row stays open, with the run in `declared`, until a `fetch` or a `recheck` finds it no more. The way out is to correct `chemistry`, to leave the run out, or to take `chemistry` away, and then nothing is compared. A study that joins two kits is fetched by the numbers of its samples or runs, each with a section of its own. A read 1 that the source declares anew is judged after it is read again, so the content that the source took away holds nothing back. An adopted file is not held to the chemistry.
- **Facts.** The facts of each file that reached its final name are recorded by `(root, kind, extractor version)` and never recomputed (§7); a second fetch of a study already done makes no file request and records no fact again. Each file is recorded as soon as it ends, by the goroutine that downloaded it (`acquire.Options.Finished`), so a fetch interrupted later leaves the files already done verified. `files.blake3_root` is set for every file done, with `last_verified_at` and the baseline of §3, the `stat` of the descriptor at the end of the read that verified the bytes, never one taken later by path: the single read of the download, or the read of a `done` file again, is the funnel of §7, so a file that becomes `done` in `fetch` is verified, and so is a `done` file whose read again passes.
- **A check that fails** (session 4.9). A file can be `done`, with the bytes the source published, and still not be what the study needs. Each `blocking` or `fatal` check that a file, its pair or its run failed is a row of `discrepancies` for every file it condemns, with what was declared and what was observed: `count_mismatch` (`RELIABILITY.md` M15) and `source_status` (M16) for the files of the run, and `pair_*` (M5) for both mates. The files stay `done` and their custody is `invalid` (`status`, below). `release_unconfirmed` is kept in the same way and says nothing against the content, so it leaves the custody as it is. `store.Run.SaveChecks` writes them in one transaction when the experiment was judged, in place of the ones an earlier `fetch` or `recheck` left open on the same files: a second `fetch` repeats none, and one that the files pass closes them. A record of the source that cannot be used (a count that is not a number, a run listed twice) takes its run out of the declaration, so the experiment keeps an open `blocking` row `source_row_rejected` per defect, with the accession in `declared` and the reason in `observed`, until a `fetch` whose answer does not have it (`store.Run.SaveRejectedRecords`, M6).
- **A file that changed on disk** (session 4.10). Only `done` says that the root of a file stands for the bytes at its path (`CONTRACT.md` §3), so a `done` file whose size or groups are not the ones verified becomes `stale` in the `fetch` that read it: `store.Run.MarkStale`, the transaction of `verify` (§7), with the groups that diverge and a `fatal` row `groups_diverged` that names them. The file reports `fetch.ChangedError`, exit 2, also with `--permissive`. It is recorded even when the run is interrupted before its end. `status`, `verify` and `lock` then say what they say of a damage that `verify` found, and removing the file lets the next `fetch` download it again, which closes the row. A file with the content verified that fails a check now, under a newer extractor, did not change: it stays `done`, with the check open as above.
- **References.** For GENCODE, Ensembl and the library of Dfam each file done gets its `reference_assets` row (kind, assembly, release). The release is `confirmed` by the checksum of the official list of that release, which the file has to match to be `done` (§15). Two things leave it `inferred`, each with its row in `discrepancies`: a GTF whose GENCODE header names another release or assembly, `fetch.ReferenceError`, `fatal`, row `reference_mismatch`; and a file that the identity table knows with another MD5 under the same name and release, `fetch.UnconfirmedError`, `blocking`, row `release_unconfirmed`. A row that an older colligo left open for a release that its table did not have is closed by the next `fetch`. A file of the PDB is held to its entry and revision in the same way, and has no row, since `reference_assets` has no kind for a structure.
- **A source without a checksum** (session 7.1). A file whose source declares neither MD5 nor SHA-256 is `done` and `verified` like the others: its size is the one announced, its structure holds, and its groups are the ones that came. But nothing that the source published says that it arrived whole, and the verdict does not hide it: `every file is done and verified; the source publishes no checksum for 2 of them`, with a line under the experiment. `status`, `manifest export` and `attest` say the same, and their JSON has `source_checksum: "none"` on each such file. An adopted file is `adopted`, and not `verified`, for the same reason.
- **A source with a sum of 16 bits** (session 7.3). Ensembl publishes only what the command `sum` gives: 16 bits and the count of blocks of 1 KiB (`Artifact.BSDSum`, `49151 137815`). The file is held to it like to an MD5: the sum is taken in the read of the download, as the fact `bsd_sum`, and another one is `checksum_mismatch`. A file cut short has another count of blocks, but 1 damaged file in 65,536 of the same length has the same sum, so the verdict says how little it is (`the source publishes only a sum of 16 bits for 2 of them`, `source_checksum: "weak"`). No column of the study holds the declared sum: a file is only `done` with it, so what the source declared is the fact kept for its root, and a source that later declares another one has swapped the file (M2).
- **A format that Colligo does not read** (session 7.3). A source may list a file of a format without an extractor, as the profiles of Dfam are (`hmm`, `embl`), or a BAM of a private source (`Artifact.Format`). It is held to its size, its checksum and the gzip around it, and it is `done` and `verified` like the others. Its content was not looked at, and `fetch` and `status` say it, as `adopt` does: `! 1 file is in a format colligo does not read (hmm): only the hashes are kept, and the content was not checked`. In the JSON of `fetch` such a file has `content_checked: false`. The counts that the source declares of its run are not compared (`count_mismatch` is skipped by `no_extractor`), since nothing counted its reads. What a source says of a format that Colligo does read counts for nothing: the name and the content tell.
- **Interrupted run.** On opening, when the last `fetch` or `verify` never wrote its end or ended interrupted with files outside done (`RELIABILITY.md` M7), stderr says so with the exact command that resumes it: `to resume: colligo fetch --config colligo.toml ena:PRJEB12345 gencode:44`.
- **Output.** A text line per accession (`colligo fetch ena:PRJEB1 (PRJEB1): 3 of 4 files done`), a line for a source set that changed, one per check that a run, or a file that is done, failed (`✗ ERR1  count_mismatch: The content has 2000 bases over the 2 file(s) of run ERR1, but 2400 were expected.`), one per record of the source that could not be used, one per run of the study that the source no longer lists (`✗ ERR2  the source no longer lists it: the archive withdrew it (suppressed); colligo status lists it`), one per file that its run no longer declares, the files that are not done with their failure, what the configuration leaves out with its reason (`– ERR2  left out by the configuration: suppressed by the archive`), the assets with their confidence (`gencode.v44.annotation.gtf.gz: gtf, GRCh38, release GENCODE 44, inferred`), and a verdict line. Before what is left out come the runs of the study that the source archived (`· ENCFF003AAA  the source marks its files as archived, superseded by ENCFF777REF; nothing is wrong with them, and they stay in the study`) and how many it lists that a study does not take (`· the source lists runs that a study does not take: 1 archived (ENCFF005AAA), 1 revoked (ENCFF004AAA)`). The first line of an experiment that a run holds back, by its type, its chemistry or the run that took its place, ends with `, and nothing was downloaded`, and the files that wait are not listed. The first line names what is left out (`2 of 2 files done, without ERR2`), and a verdict that passes counts it (`every file is done and verified; the configuration leaves out 1 run`). `--quiet` keeps the first and the last lines, and the ones of a source set that changed, of a check that failed with the file done, of a record that could not be used, and of a run or a file that the source no longer lists. A `superseded` file is listed with its swap and is not counted among the files of the first line. An accession whose source lists no file (an ENA run without `fastq_ftp`) has the line `colligo fetch ena:ERR1 (ERR1): the source lists no FASTQ file to download`, exit 3. A run without any file inside an experiment that has others is `blocking` too (`RELIABILITY.md` M6): the experiment is never complete, exit 3 (0 with `--permissive`), and a line under the first one names it, `✗ ERR1  the source lists no FASTQ file to download; colligo status lists it`, also with `--quiet`. `fetch` keeps one open `blocking` discrepancy `run_without_files` per such run, with the run in `declared`, and resolves it on the first `fetch` whose source lists a file for the run (that file is then new to the set, so that `fetch` is `blocking` for the set and the next one can be complete); a run the source stops declaring keeps it open. When every incomplete experiment has every file done and is incomplete only for such runs, for what the source no longer lists, for a release that is not confirmed or for a check that failed, the verdict says that running `fetch` again will not change that instead of promising a resume, and points at `left_out` when that is the way out; for a run that does not fit what the study declares it says to correct `type` or `chemistry`, or to name the run in `left_out`, and for one beside the run that took its place, to name one of the two there. `--json` writes `{schema_version: 1, experiments[]: {source, accession, experiment, complete, error, files[]: {name, status, error, failed[]: {id, severity, declared, observed}, source_checksum, content_checked}, failed[]: {run, id, severity, declared, observed}, runs_without_files[], records_rejected[]: {subject, reason}, runs_not_listed[]: {run, source_status, reason}, files_not_declared[], chemistry_not_confirmed[]: {run, chemistry, reason}, runs_archived[]: {run, reason}, runs_set_aside[]: {run, reason}, left_out[]: {experiment, run or file, reason}, assets[]: {name, kind, assembly, release, confidence}, source_set_changed: {added, removed, message}}, exit_code}`; `source_set_changed` is present only when the set changed, `runs_without_files` only when the source declares a run without any file, and `failed`, `records_rejected`, `runs_not_listed`, `files_not_declared`, `chemistry_not_confirmed`, `runs_archived` and `runs_set_aside` only when there is one. `--debug` logs every request and every step of every download as `get` does. `--permissive` lowers `blocking` to exit 0, and downloads an experiment that a run holds back; the study is still incomplete, and the last line still says so.
- **Exit codes** (`RELIABILITY.md` §1), the worst over every accession, interrupted first:

| Exit | When                                                                                                                         |
| ---- | ---------------------------------------------------------------------------------------------------------------------------- |
| 0    | every file of every accession is done and nothing `blocking` is pending                                                      |
| 1    | usage or configuration: an unknown flag or source, no accession, a missing classification, `resume = false`, a file in `left_out` that the source declares, another colligo process working on the study or its directory (§5), or a path that holds an adopted file (§6); nothing downloaded |
| 2    | fatal: the source could not be read, a file is corrupt, the disk or the database failed, the contract or a PRAGMA diverged    |
| 3    | blocking: a file is not done, a check failed, the source no longer lists part of the study (M16), a record of the source could not be used, a run does not fit the type or the chemistry declared (M17), or is there beside the one that took its place (M19), a release is not confirmed, the source swapped a file (M2), or the clock is behind the last event of the study (M13) |
| 4    | interrupted (SIGINT, SIGTERM): every file keeps the bytes already verified in the store, and the next `fetch` resumes from them |


### `adopt`

`colligo adopt --source <id> --experiment <id> --sample <name> [--format <format>] [--md5 <hex>] <file>...` takes the files given, all of one sample, under the custody of the study (§6); `colligo adopt --source <id> --experiment <id> --manifest <list.csv>` takes the files of a list. `--md5sum <list>`, with both, takes the MD5 of each file from the list that came with them. `--derived-from <file>`, once for each parent, with `--builder <program>`, `--builder-version <version>` and `--params <text>`, says that every file given was made from those (§6). The library is the `adopt` package; the command is `cmd/colligo/internal/heavy`, as for `fetch`.

- **Configuration.** `--config`, `--db`, `--journal-mode`, `COLLIGO_DB_PATH` and `COLLIGO_LOG_LEVEL` as for `fetch`; `--jobs` sets `[verify] workers`, since adopting is reading. The source is any name with its `[sources.<id>] classification`, `public` or `restricted`; it needs no adapter, and nothing is asked of it. `[experiments.<id>] type` is the type of a new experiment, `unknown` by default; `chemistry` is not compared with an adopted file. The study is created when it does not exist.
- **Usage.** `--source` and `--experiment` are required. A list goes with no file, `--sample`, `--format` nor `--md5`, and `--md5` with one file only. `--md5sum` reads the list as `check` does ("Input"), in the folder of the list and with no `--root`, and does not go with `--md5`. A file that it does not name, or that `--manifest` gives with another MD5, is a problem of the request: nothing is adopted without a comparison that was asked for. The four flags of a derived file go together, and `--params ""` is for a program that takes no parameter.
- **All or nothing before the read.** A request with a problem (§6, steps 1 and 2) is exit 1: every problem with its line of the list, up to 20 and the count of the others, and nothing recorded.
- **Output.** A summary line (`colligo adopt ega:EGAD1: 24 files, 81002931 bytes read: 20 done, 4 adopted`), what made the files and from which ones, when they are derived, a line per file that failed or has a note, how many files are in a format whose content was not checked, how many have no MD5 to compare with, the content held under two samples (`RELIABILITY.md` M19), and a verdict: `✓ UNDER CUSTODY`, `✗ FAILED`, which tells a file or a check that failed from a run that the study could not record (`RELIABILITY.md` M10), or `! INTERRUPTED`. `--quiet` keeps the verdict. `--json` writes `{schema_version: 1, source, experiment, counts: {done, adopted, unchanged, invalid, failed, stale, unreadable}, derivation: {builder, builder_version, params_hash, classification, parents[]: {path}}, files[]: {path, sample, outcome, severity, reason, format, content_checked, pair_not_compared, blake3_root, diverging_groups, failed[]: {id, severity, declared, observed}, notes[], bytes_read}, duplicates[]: {blake3_root, files[]: {path, experiment, sample}}, exit_code}`.
- **Exit codes** (`RELIABILITY.md` §1):

| Exit | When                                                                                                             |
| ---- | ---------------------------------------------------------------------------------------------------------------- |
| 0    | every file is under custody                                                                                      |
| 1    | usage or configuration, a request with a problem, or another colligo process working on the study (§5): nothing adopted |
| 2    | fatal: a file does not have its MD5, cannot be read, or is not the content the study took; the parents of a derived file name the chromosomes in different ways (M11); the database failed |
| 3    | blocking: a check of a file or of a pair failed, a file changed during its read, the study does not answer for a parent of a derived file (M12), or the clock is behind the last event of the study (M13) |
| 4    | interrupted: the files read are under custody, and the same command reads the others                             |

`--permissive` lowers 3 to 0, begins with a clock that is behind, and never touches 2. A derived file refused by its parents ends as it did: nothing was adopted.

### `verify`

`colligo verify [flags]` runs the funnel of §7 over the files of the study under custody, `done` or `adopted`, and reports the `stale` ones again (session 3.6b). The library is `custody.Verify`; the command is `cmd/colligo/internal/heavy`, as for `fetch`.

- **Configuration.** `--config`, `--db`, `--journal-mode`, `COLLIGO_DB_PATH` and `COLLIGO_LOG_LEVEL` as for `fetch`; `--jobs` sets `[verify] workers`. `--deep`, `--scrub` and `--trust-mtime` choose the mode of §7 and exclude each other. A path argument is a usage error: `verify` reads the study.
- **No database.** When the database does not exist, `verify` creates none: it exits 1, names the path it looked for, and points at `colligo check --expected <md5> <file>` for loose files. The `verify` without a database of the light door has no slice yet.
- **The run.** One row of `tool_runs` with `step` `verify`, the argv shape and the config hash; the known vectors of the hashes run first (`RELIABILITY.md` M9). An interrupted `fetch`, `adopt` or `verify` found on opening is reported on stderr with the command that resumes it (M7): for a `verify`, the files under custody it did not verify and `to resume: colligo verify --config …`.
- **Output.** A summary line (`colligo verify (gated): 24 files under custody, 0 bytes read: 24 unchanged`), a line per file that is not `verified` or `unchanged` with its outcome and reason (the groups named for a stale file), those an earlier run found included, a line that says aloud how many files were not read because their `stat` is unchanged and that a `stat` is not a verification (under `--scrub`, how many wait for the next one and the date of the oldest read among them), the count of files not under custody, and a verdict: `✓ VERIFIED` only when every file under custody was read and passed; `✓ NOTHING FOUND … N not read (stat unchanged)` when some were not read; `QUICK` under `--trust-mtime`; `✗ FAILED`, as in `adopt`; `✗ NOTHING VERIFIED` for a study without a file under custody; `! INTERRUPTED`. `--quiet` keeps the verdict. `--json` writes `{schema_version: 1, mode, scrub_io_cap, counts: {verified, unchanged, changed, stale, invalid, unreadable}, not_done, oldest_read, files[]: {path, outcome, severity, reason, diverging_groups, failed[]: {id, severity, declared, observed}, bytes_read, facts_extracted}, exit_code}`.
- **Exit codes** (`RELIABILITY.md` §1):

| Exit | When                                                                                                             |
| ---- | ---------------------------------------------------------------------------------------------------------------- |
| 0    | nothing failed in what was read, nothing an earlier run found is left to repair, and some file is under custody (files with an unchanged `stat` were not read) |
| 1    | usage or configuration, no study database, or another colligo process working on the study (§5)                  |
| 2    | fatal: a file is gone or unreadable, its groups, size or root diverge (`stale`, now or since an earlier run), a check failed fatally, the database failed |
| 3    | blocking: a check failed, a file changed during its read, a `stat` changed and the file was not read (`--trust-mtime`, or `--scrub` without room), no file is under custody, or the clock is behind the last event of the study (M13) |
| 4    | interrupted: the files not reached keep the custody of their last read                                           |
| 5    | `--trust-mtime` with no `stat` changed: no content was read                                                      |

`--permissive` lowers 3 to 0, or to 5 under `--trust-mtime`, and never touches 2.

### `recheck`

`colligo recheck --upstream [flags] [<source>:<accession>...]` asks the source of each experiment again what it declares, and compares that with what the study holds (`RELIABILITY.md` M2, M6, M16, session 5.11). It is the part of `fetch` that asks, records and compares, by the same code (`fetch.Recheck`), without the part that downloads: it requests, reads, moves and supersedes no file, and makes no directory, so it costs little to run every week. `verify` is what reads the files again, and `--upstream` is required so that nobody takes one for the other.

- **Which experiments.** Without an accession, every one that a `fetch` recorded (`experiments.fetched_at`). One that only `adopt` recorded is not asked, and the output says so: the study has nothing that its source declared, so there is nothing to compare. An accession that no `fetch` recorded in the study is exit 1, and nothing is asked. Every source asked needs its classification, and `left_out` applies, as in `fetch`.
- **What it records.** What a `fetch` that got the same answer would: the responses, the set of files, the runs without files, the records that cannot be used, the runs that are not listed any more with the word of the archive, the status of the others, the runs that do not fit the type or the chemistry declared now or that the source replaced, and the new declaration of a file that is not `done`. A file that is new to the study gets its row, `pending`, for the next `fetch` to download. `status`, `lock` and Scribo then say of a withdrawn run what they say after a `fetch`.
- **A file that the source swapped.** A `done` file is not read. The size, the MD5 and the SHA-256 that its source declares now are compared with the ones the study kept of its last read (§7), and each one that differs is the `blocking` row `swapped_*` of "`fetch`". The file keeps its status and its custody, since it is still what its source declared when it was downloaded, and its experiment is not complete until a `fetch` downloads the new one beside it, or until the source declares again what the file has. A `fetch` that cannot read the file does not close the row. When the study kept no digest of the content, nothing says whether it was swapped: exit 2, and the message sends to `fetch`, which reads it.
- **The chemistry.** Read 1 of a run is held to it by the facts that the study kept, and not by reading the file. A study that an older version downloaded has no `barcode` fact, so nothing is judged, and the output says that a `fetch` reads the file again.
- **What it does not judge.** The counts of a run, its pairs and the release of a reference are checks of the content, by `fetch` and `verify`. What they left open stays open, and does not make a `recheck` fail.
- **The run.** One row of `tool_runs` with `step` `recheck`, and the lock of the study (§5), without the one of any directory. The experiments are asked one after another, and one whose source fails does not stop the others. A `recheck` that stopped halfway leaves nothing to resume, so it is not reported on the next opening (M7): the experiments it did not reach are as they were, and `status` says which were asked too long ago.
- **Output.** A line per experiment (`colligo recheck ena:PRJEB1 (PRJEB1): 3 of 4 files as the source declares them now`), then the lines of `fetch` for what the source no longer lists, a set that changed, a run without files and a record that could not be used, a line per file that is not as the source declares it, with what to do, what the source archived, what a study does not take, what the configuration leaves out, a line per experiment that was not asked, and a verdict: `✓ NOTHING CHANGED`, `✗ CHANGED` (what is gone can be named in `left_out`, as one of two runs with the same reads has to be, and `fetch` downloads what is new), `✗ NOT AS DECLARED` for a run that does not fit the type or the chemistry, `✗ INCOMPLETE` when the source declares what the study does not hold, `✗ FAILED` when an experiment could not be compared or the study could not record the run, `✗ NOTHING ASKED` or `! INTERRUPTED`. `--quiet` prints only the experiments that are not as they were, and the verdict. `--json` writes the document of `fetch` and `not_asked[]`, the experiments that were not asked.
- **Exit codes**, the worst over every experiment, interrupted first:

| Exit | When                                                                                                             |
| ---- | ---------------------------------------------------------------------------------------------------------------- |
| 0    | every source asked still declares what the study holds                                                           |
| 1    | usage or configuration, no study database, an accession that no `fetch` recorded, a file in `left_out` that the source declares, or another colligo process working on the study (§5) |
| 2    | fatal: a source could not be read, the study kept no digest of a file declared anew, or the database failed      |
| 3    | blocking: a run or a reference is not listed any more or is not public (M16), a run does not fit the type or the chemistry declared (M17), or is there beside the one that took its place (M19), the set of files changed (M6), a file was swapped (M2), a file or a run that the source declares is not in the study, a record of the source could not be used, nothing could be asked, or the clock is behind the last event of the study (M13) |
| 4    | interrupted: what the sources already asked said is recorded                                                     |

`--permissive` lowers 3 to 0; what was found stays open.

### `status`

`colligo status [flags]` shows where the study stands (session 3.6b). The library is `custody.Status`; the command is `cmd/colligo/internal/heavy`. It reads the database and takes the `stat` of each file under custody; it reads no content.

- **Configuration.** `--config`, `--db`, `--journal-mode`, `COLLIGO_DB_PATH` as for `fetch`. The window is `[verify] scrub_window` (`90d` by default; `config.Window` takes a whole number of `s`, `m`, `h` or `d` above 0), and the one of the sources is `[upstream] recheck_window` (`30d`). No argument.
- **No database.** `status` never creates one: it exits 1 and names the path it looked for.
- **The run.** One row of `tool_runs` with `step` `status`: `CONTRACT.md` §3 asks for one row per execution of each tool. A `status` run never hides an interrupted `fetch`, `adopt` or `verify` (`RELIABILITY.md` M7), and it runs with a clock that is behind, saying so on stderr (M13).
- **Custody** (`RELIABILITY.md` §3), derived for every file each time and never stored. A `superseded` file has none and counts nowhere. In this order:

| Custody      | When                                                                                                         |
| ------------ | ------------------------------------------------------------------------------------------------------------ |
| `invalid`    | status `stale` (its groups or root diverged) or `invalid` (its download failed a check), or a `blocking` or `fatal` row of `discrepancies` is open for it that a `verify` or an `adopt` wrote, or that a `fetch` or a `recheck` wrote for a check of its content, its pair or its run (not `release_unconfirmed` nor `swapped_*`); or, when it is none of these nor of the two below for its path or its `stat`, an `identity_mismatch` signal is on its content (§14.1) |
| `unverified` | neither `done` nor `adopted`, or so with no `last_verified_at` or baseline                                   |
| `stale`      | under custody, and gone from its path, or its `stat` differs from its baseline, or its last read is older than the window or dated after now |
| `adopted`    | status `adopted`, its `stat` equal to its baseline, and its last read within the window: nothing says that it arrived whole, or it was made from others of the study |
| `verified`   | the same, with status `done`                                                                                 |

`suspect` is said beside any of them, and never in place of one (§14.1).
- **The funnel.** For each experiment and each sample recorded, the files declared (every row that is not `superseded`), downloaded or adopted (`done` or `adopted`) and verified (custody `verified`); a sample the source declared without any file has the line `0 → 0 → 0`, and one whose only rows are `superseded` is not without a file: the source declared one. What the configuration leaves out ("`fetch`") is in none of these counts.
- **Complete** (`RELIABILITY.md` M6). An experiment is complete when none of this holds, and its `reason` is the first that does:

| Reason                                                     | When                                                                                                          |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `a run of the study does not fit the type or the chemistry that its experiment declares` | a `library_mismatch`, a `barcode_read_missing` or a `chemistry_mismatch` row is open (M17) |
| `the study has a run and the one that the source put in its place, with the same reads` | a `source_run_replaced` row is open (M19)                      |
| `not every declared file is downloaded`                    | a file that `fetch` recorded is not `done`, or they are fewer than `expected_file_count`, the count the source declared at the last `fetch` or `recheck` |
| `a sample has no file the source lists to download`        | a sample is `0 → 0 → 0`                                                                                       |
| `the source no longer lists part of the study`             | a `source_accession_unlisted` row is open (M16)                                                               |
| `the source has withdrawn part of the study`               | a `source_status` row is open (M16)                                                                           |
| `the source returned a record that could not be used`      | a `source_row_rejected` row is open                                                                           |
| `the source has swapped a file of the study, and colligo fetch downloads the new one beside it` | a `swapped_*` row is open (M2)                                           |
| `the study holds a file that the source does not declare`  | the files that `fetch` recorded are more than `expected_file_count`                                           |
| `not every adopted file is under custody`                  | an adopted file is neither `done` nor `adopted`                                                               |
| `a file is gone from its path`                             | the same as the `stale` one above, which is also `fatal`                                                      |
| `a file failed a check`                                    | the custody of a file is `invalid`                                                                            |
| `a file may have changed since its last read, and colligo verify reads it` | its `stat` is not the one of its baseline, or nothing ever read it                            |
| `the source has changed the set of its files, and colligo recheck --upstream confirms that the study holds them` | a `source_set_*` row is open: the `fetch` that found the change ended with exit 3, and the next answer closes it |
| `nothing confirms the release of a reference`              | a `release_unconfirmed` row is open                                                                           |
| `a blocking finding is open`                               | any other `blocking` or `fatal` row is                                                                        |
| `no source has declared how many files the experiment has` | only `adopt` made it, and not only of derived files, so it is never complete; `colligo verify` is what fails when one of its files changes |
| `a sample does not have its results in <table>`            | `[results]` names the table, and a sample of the experiment is not processed (§14.1)                          |

An adopted file never stands for one the source declared. An experiment whose every run is left out is complete without a file. The study is complete when it holds a file and every experiment is complete, and gives the reason of the first that is not. A read older than the window makes no study incomplete: the file is `stale`, and that is said.
- **A derived file** (§6). When a parent was replaced by its source, was left out of the study, or is itself out of date, a line says so, and what to do: `! made/index  out of date: it was made from <parent>, and its source replaced it; make it again, under another name`. It changes neither the custody, nor what is complete, nor the exit code: the file is still the one that was made. JSON: `derivation` of the file, as in `adopt`, with `built_at`, and `outdated` in each parent.
- **Output.** A line per experiment (`ena:PRJEB0001  complete: 24 files (24 declared by the source) → 24 downloaded → 23 verified`), which ends with `; 1 sample without any file the source lists to download: ERR1` when there are such samples, with `; 1 record of the source that could not be used: ERR2` when there are such records, with `; 1 run the source no longer lists: ERR3` when there are such runs (`1 release` or `1 entry` of a reference) and with `; 1 file the source has swapped: <path>` when there are such files, and one per sample; with `[results]`, the first goes on with ` → 23 of 24 samples processed`, and the one of a sample with ` → processed` or with why it is not (` → not processed: its record in rnaseq_qc has no value for mapped`); what the configuration leaves out, named beside the count of the source (`24 declared by the source, without ERR4`) and with its reason under the samples (`– ERR4  left out by the configuration: suppressed by the archive`), and how many files of it stay as they are, outside custody; a line under an experiment that a `fetch` recorded when its source last answered, a `fetch` or a `recheck`, longer ago than the window, or after now (`! the last answer of its source was 45d ago, beyond the window of 30d; colligo recheck --upstream asks it again`), which changes neither the verdict nor the exit code; the count of each custody state; a line per file that is `invalid`, `stale` or `unverified`, in this order, with its reason; a line per signal that a file is suspect (`? <path>  verified, and suspect after the pipeline (outlier:mapped_rate): {"z":7}`), and one with how many files had their identity confirmed; one line for the files that are in a format that Colligo does not read, and one for the files that are `adopted`; a line per content that files of two or more samples share (`RELIABILITY.md` M19), references left out; a line per `superseded` file with the path of the file that superseded it (session 3.7); the open rows of `discrepancies` by severity, each `fatal` and `blocking` one with its field, file and what was observed, or declared when nothing was; the interruption of M7 with the command that resumes it; and a verdict: `✓ COMPLETE AND VERIFIED`, `COMPLETE` with how many files are verified and how many adopted, `INCOMPLETE` with the reason, `✗ FATAL`, or `✗ FAILED` when the study could not record the run (`RELIABILITY.md` M10). A verdict that says complete ends with how many files are suspect (`; 1 file is suspect`) and with what is left out (`; the configuration leaves out 1 run`). `--json` writes `{schema_version: 1, at, window, complete, experiments[]: {experiment, source, id, expected_files, adopted, declared, downloaded, verified, processed, complete, reason, samples[]: {accession, declared, downloaded, verified, processed, reason}, samples_without_files[], records_rejected[], runs_not_listed[], files_swapped[], left_out[]: {experiment, run or file, reason}, files_left_out[], last_asked_at, recheck_due}, custody: {verified, adopted, stale, unverified, invalid}, files[]: {path, experiment, sample, origin, status, custody, source_checksum, reason, signals[]: {signal, source, detail, at}, last_verified_at}, superseded[]: {path, experiment, sample, superseded_by}, duplicates[]: {blake3_root, files[]: {path, experiment, sample}}, open_discrepancies: {fatal, blocking, advisory}, discrepancies[]: {severity, field, step, experiment, path, declared, observed}, interrupted: {step, started_at, cancelled, running, not_done, not_adopted, not_verified, stale} or null, exit_code}`. `processed` is how many samples of the experiment are, and of a sample whether it is, `null` where nothing is expected. `running` is true when that run has not ended and still holds the lock of the study (§5): the text then says it is still running, and gives no command to resume it. `not_done` counts the files a `fetch` moves, `not_adopted` the ones an `adopt` did not read, and `stale` the files no command repairs, which the message says to remove so that `fetch` downloads them again, unless they were adopted (`RELIABILITY.md` M7).
- **Exit codes.** 0 unless something is fatal; 1 for usage, configuration or no database; 2 for an open `fatal` row of `discrepancies`, a file under custody gone from its path or a database that failed; 4 interrupted. An incomplete study is 0 as well, and its verdict ends with `exit 0 (3 with --require-complete)`: under that flag it is 3, whatever `[study] mode` says. It is the line for the top of an analysis script, `colligo status --config colligo.toml --require-complete || exit`.

### `manifest export`

`colligo manifest export --out <manifest.json> [flags]` writes the manifest of the study and its outboards (§13). The library is `custody.Export`; the command is `cmd/colligo/internal/heavy`. It takes the `stat` of each file under custody and reads no content.

- **Configuration.** `--config`, `--db`, `--journal-mode` and `COLLIGO_DB_PATH` as for `fetch`. `--out` is required. `--root` is the folder the names are relative to, by default the folder of the study. `--names`, of a restricted study alone, writes the list of the file that each opaque id stands for (§13). No argument.
- **A restricted study.** `--out` or `--names` outside the folder of the study is a warning on stderr, and in a folder that is copied to a cloud exit 1, with nothing written (`CONFIDENTIALITY.md` §5.8).
- **Before it starts.** A file under the name of `--out` that is not a manifest of colligo is not replaced, and is a usage error.
- **The run.** One row of `tool_runs` with `step` `manifest`, and the lock of the study (§5), so the manifest is of one state of the study.
- **A study that is not complete** (`RELIABILITY.md` M6, session 5.11) is not exported, by the meaning of complete that `status` has: nothing is written, and a manifest an earlier export left there is as it was. `--permissive`, or `[study] mode`, writes it, and `incomplete[]` says of each experiment why it was not complete. An experiment that only `adopt` made is never complete, because no source counted its files, and nothing is known to be missing from it: it does not keep the study from being exported, and it is in `incomplete[]` as well.
- **Output.** `colligo manifest export: 3 files of the study demo: 2 verified, 1 adopted`, a line per file that is `invalid`, `stale` or `unverified` with its reason, one with how many came without a checksum of their source, one per entry of `left_out[]`, one per experiment that is not complete (`! ena:PRJEB0001  not complete: not every declared file is downloaded`), and a verdict: `✓ WRITTEN`, `! WRITTEN  <manifest.json>, of a study that is not complete` or `✗ NOT WRITTEN`. The first two name the folder of the outboards when there is one and count what is left out. `--quiet` keeps the verdict. There is no `--json`: the manifest is the document.

| Exit | When                                                                                                                                   |
| ---- | -------------------------------------------------------------------------------------------------------------------------------------- |
| 0    | the manifest was written: the study is complete, or lacks only the count of what was adopted, or `--permissive` was given              |
| 1    | usage or configuration, no study database, a file outside `--root`, or another colligo process working on the study (§5)                |
| 2    | fatal: a file is gone or no longer matches what was verified, even when `--permissive` wrote the manifest; the disk or the database failed; what the study kept of a file does not lead to its root |
| 3    | blocking: the study is not complete or holds no file, or the clock is behind the last event of the study (M13)                         |
| 4    | interrupted                                                                                                                            |

### `export`

`colligo export --out <files.tsv|files.csv|files.json> [flags]` writes a table with a row for each file of the study (session 7.4), for who joins the files with a sheet of samples or with results and never opens the database. The library is `custody.Describe`, which makes the manifest of §13 in memory, and `manifest.Manifest.WriteTable`; the command is `cmd/colligo/internal/heavy`. It takes the `stat` of each file under custody and reads no content.

- **Configuration.** `--config`, `--db`, `--journal-mode` and `COLLIGO_DB_PATH` as for `fetch`. `--out` is required, and its end, in any case, says the format. The names are relative to the folder of the study. No argument.
- **The columns**, the same ones in this order in the three formats, and as the manifest has them: `experiment`, `sample`, `name`, `format`, `size`, `reads`, `bases`, `custody_state`, `last_verified_at`, `verified_fraction`, `source_checksum`, `signals` (`<signal>:<source>`), `incomplete` (why the experiment of the file was not complete), `source`, `url`, `md5`, `sha256`, `blake3_root`, `assembly`, `release`, `release_confidence`, `chromosome_naming`, `derived_from` (the names of the files it was made from, or `blake3:<root>` for one that the table does not have, as when its source replaced it), `builder`, `builder_version`. What is not known is empty, and a number is `null` in JSON. `signals` and `derived_from` are lists in JSON, and joined by `;` in the others. The JSON has `schema_version`, `study_id` and `files[]`.
- **The sidecar.** `<out>.custody.json` says what the rows cannot: `schema_version`, `study_id`, `classification`, `redacted`, `created_at`, `tool`, `table` (`name`, `rows`, `sha256`), `custody` (how many files are in each state), `complete`, `incomplete[]` and `left_out[]`, as in the manifest. A table is not left without it: when it cannot be written, neither is the table.
- **What is there.** A file already at `--out` is replaced only when the sidecar beside it has its SHA-256. A sheet that someone made, or a table that someone edited, is a usage error, and stays as it is.
- **A restricted study** has in the table the opaque ids of its manifest, and no address (`CONFIDENTIALITY.md` §5.8). `--out` outside the folder of the study, or in one that is copied to a cloud, is as in `manifest export`, which also writes the list of what the ids stand for.
- **The run**, **a study that is not complete**, **the output** and the **exit codes** are those of `manifest export`, with `step` `export`: a study known to lack something is not exported, exit 3, and `--permissive` writes a table whose `incomplete` says so beside each file.

### `doctor`

`colligo doctor [flags]` examines where a study runs (`RELIABILITY.md` §4, session 7.2). It begins no run, so `tool_runs` has no row of it, and it makes no file and no folder; a study that an older version made gets its new tables when it is opened, as by any command. It takes no accession and no path.

- **Flags.** `--config`, `--db`, `--journal-mode`, `--allow-insecure-permissions` and `--allow-synced-path` as in `status`, `--offline`, which asks nothing of any source, and `--json`.
- **A check** has an `id`, a `state` (`ok`, `not_checked`, `advisory`, `blocking` or `fatal`) and a `detail`. One that fails stops no other. The JSON has `schema_version`, `colligo` (`version`, `commit`, `go`, `system`), `checks` and `exit_code`.
- **What it names.** Nothing of the study: a `detail` is made of fixed texts and numbers. The text of an error is never in it, since it may quote a path: what is shown is the word of the system (`permission denied`), the code of SQLite or a kind of `redact-report`. The sources of colligo have their ids and their public hosts; one of another module is `other_1`, by the order of the configuration, and it is not asked.

| `id` | What it examines | When it is not `ok` |
| --- | --- | --- |
| `known_hashes` | the test vectors of BLAKE3, MD5, SHA-256 and sha512t24u | `fatal` |
| `synced_folder` | whether the study is in a folder that is copied to a cloud (`CONFIDENTIALITY.md` §5.3) | `advisory`; `blocking` for a restricted study |
| `permissions` | who may use the folder, the database and what SQLite keeps beside it; only of a restricted study | `blocking` |
| `folder` | whether a file can be made, written, made durable, given its final name in one step and removed there | `fatal` |
| `disk_space` | what is free against what the study has still to download, less the groups already verified, with a margin of 5% | `blocking`; `advisory` with less than 5% of the disk free |
| `database` | the version of SQLite, the filesystem, and the PRAGMAs of §2, read back | `fatal` or `blocking`, as the error of §10 that refused it; `advisory` on a filesystem not known to be local |
| `clock` | this clock against the last event of the study (M13) | `blocking` |
| `canary` | the file of known content (M20); it is made by the first command that records a run, and never by this one | `fatal` |
| `earlier_run` | the last run, when it did not end (M7) | `advisory` |
| `source_<id>` | one per source of the configuration: whether its key is there and can be read, whether each of its hosts answers, and the limits of requests and connections | `blocking` |

A host answers when it says anything but an error of its own server: a 403 or a 404 is an answer. Each one is asked once, for at most 10 seconds, over https and without any key.

| Exit | When |
| --- | --- |
| 0 | nothing stops a run; what is only worth a look is `advisory` |
| 1 | usage or configuration: nothing was examined |
| 2 | a check is `fatal` |
| 3 | a check is `blocking` |
| 4 | interrupted |

**Before a transfer.** What would make hours of download useless, `get` and `fetch` find by themselves before the first request: the free space (§17) and the folder, with the same `fsaccess.Probe`. A filesystem that takes no name in one step, a read-only one and one without room for a file end in `DiskError`, exit 2. It is not tried when nothing is left to download, so that a study on a full disk can still be read again. A public study in a folder that is copied to a cloud is opened with a warning; a restricted one is not opened. Tests: `TestDoctorSaysWhatIsWrongInAStudy`, `TestADiskThatIsFullOrRefusesAFileIsSaid`, `TestAFolderThatRefusesAFileStopsBeforeAnyRequest`.

### `redact-report`

`colligo redact-report [flags]` writes on stdout a report of a problem that is safe to publish (`CONFIDENTIALITY.md` §5.12, session 7.2). It takes the flags of `doctor` but `--offline` and `--json`, asks nothing of any source and records no run. The first line is `colligo redact-report, format 1`; after it each line is `name: value`, always in the same order, and one with nothing to say is there too, so that `diff` compares two machines.

- `version`, `commit`, `go` and `system` of colligo.
- `study`, its class, and `configuration`, its hash (§14). For a restricted study the hash is `withheld`: whoever guesses its accessions could confirm them with it.
- `source <id>`, the class of each source, by the ids of `doctor`.
- `sqlite`, `filesystem` and `pragma <name>`, read back, when the study opened.
- `files <status>`, how many files are in each status of §4, zeros included.
- `failure <n>`, the last 20, the newest first: the step, what failed (`file_failed`, the id of a diagnosis, `run_exit_2`), its severity when it has one, and the kind of its error.
- `check <id>`, the state of each check of `doctor`, without the detail.

**The kind of an error** (`doctor.Kind`) comes from its message, since the study keeps only that of a failure. Fixed pieces of the messages of `transport` and `downloader` give each word, from the outer error to its cause: `abandoned, gave_up, status_503`. A message with none is `other`. A test makes an error of every type of the two packages and fails when one has no word of its own, and what is shown never comes from the message. Tests: `TestWhatIsPastedInPublicNamesNothingOfTheStudy`, `TestEveryFailureOfADownloadIsNamedWithoutItsText`.

---

## 17. Cross-cutting requirements

- Paths stored relative to the study root, never absolute.
- Sanitise a name coming from the source: reject traversal, NUL, separators, name > 255 bytes, and normalise unicode before comparing.
- `.part` and final on the same filesystem (atomic rename): `get` and `fetch` try it in the folder before they download, and `doctor` when it is asked (`fsaccess.Probe`).
- Pre-check space with a 5% margin; re-check every 1 GiB.
- Phase 1 validation (local, zero I/O) before any network call.
- Every timestamp in UTC, RFC 3339 format.
- `context.Context` is the first parameter of every I/O operation.
- `-race` on every concurrency test.
- No network access to a non-configured host. See `CONFIDENTIALITY.md` §5.11.
- Each file is read once per operation; every derivation from content goes through the single read of §7.
- Development and test platform: Linux or WSL. Native Windows supports only the light door until a Windows CI exists.

---

## 18. Decisions formerly open, now resolved

| Question                                  | Decision                                                                                                                                                                   |
| ----------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Retention of `raw_responses`              | zstd, kept for as long as the study: they are small, and they are what the source said; restricted stores only the hash                                                      |
| `.part` when attempts are exhausted       | never deleted automatically                                                                                                                                                |
| `experiments` ↔ reference                 | `experiment_references` table, not an FK; an experiment admits two builds                                                                                                  |
| Generation of `files.id`                  | `fetched`: `hex(BLAKE3(sample_id \|\| url \|\| supersedes))[:32]`. `adopted`: `hex(BLAKE3(sample_id \|\| path))[:32]`. Re-fetch and re-adoption idempotent by construction |
| Integrity structure                       | BLAKE3 tree with Bao outboard; CVs at the 8 MiB level in `file_groups`; grid of independent hashes discarded                                                               |
| CVs and outboard after final verification | all of them, forever; they enable reverification and attestation by slice                                                                                                  |
| Group size                                | fixed 8 MiB, power of 2 of 1 KiB chunks; not configurable in v1                                                                                                            |
| Structural revalidation                   | only when the extractor version changes; same hash implies same structure                                                                                                  |
| `stat` gate                               | decides what to read; never produces `verified`                                                                                                                            |
| Writer batch                              | 100 events or 50ms; `fatal` without batch                                                                                                                                  |
| Speculative prefetch                      | out of v1                                                                                                                                                                  |

In the ids, `||` is one NUL byte between the parts, so two different tuples never hash the same bytes; the URL is the one stored, without query, user information or fragment, so a signed URL and its plain form are one file; `supersedes` is empty for a file that supersedes none, so the first row of a URL has the id that is also the identity of the file in the set of `RELIABILITY.md` M6 (`store.IdentityFor`). `samples.id` is `hex(BLAKE3(experiment_id || accession))[:32]`, so a run listed by two experiments is two samples (`store.SampleIDFor`, `store.FileIDFor`).

### Resolved in Slice 1

`lukechampine.com/blake3` exposes what the per-group tree needs: the `lukechampine.com/blake3/guts` subpackage offers `CompressBuffer`, `ParentNode` and `ChainingValue`, enough to compute the CV of each 8 MiB group during streaming and combine them up to the root. The outboard assembled by `facts` matches that of the `bao` package byte for byte (`TestOutboardMatchesBao`), so the alternative of per-group BLAKE3 as an independent hash was not needed.

### Resolved in Slice 7

`identify` was to name a file of Ensembl by its official checksum, as it does for GENCODE. Ensembl publishes only a sum of 16 bits, which has 65,536 values, and release 116 alone has files of 359 species: many share a sum, so none names a file. `identify` goes on without a table for them, and the release of an Ensembl file is known only when `fetch` took it from its folder.

---

## 19. Tests

See `TESTING.md`. Summary of the requirements that the SPEC imposes:

- Fake HTTP server per source, versioned fixtures, offline and deterministic.
- Fault injection: Range ignored, wrong Content-Length, truncated body, reset, 429 with Retry-After, 412, ENOSPC, failing fsync.
- Resume property test: kill at a random offset N times, the final checksum always matches.
- Tree property test: groups tile the file with no gap or overlap, and the root derived from the CVs is equal to the BLAKE3 of the whole file.
- Single-read test: bytes-read counter equal to the file size in `check` and in an uninterrupted download.
- Mutant suite (`TESTING.md` §7): every mutation of every class declared detectable is detected.
- State machine property test: only transitions of §4 persist.
- Fuzzing of each source's parsers.
- `sourcetest` conformance suite mandatory for every adapter.
- Leak sentinel in every artifact produced.
