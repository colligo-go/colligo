# Colligo ↔ Scribo Contract

Shared normative document. An identical copy lives in `Colligo/docs/CONTRACT.md` and in `Scribo/docs/CONTRACT.md`. **A divergence between the two copies is a bug.** Scribo's CI compares its copy with the one on Colligo's `main`, so a change to this document lands in Colligo first.

This document defines everything the two tools write or read in common in the same database. Outside it, each one owns its own tables and neither writes to the other's tables.

Contract version: **4**.

No version has changed a table yet, so a database written under an older one needs no migration.

- **Version 2** lists in §3 every column of `files` that Scribo reads (the sample, the status and the verification baseline, besides the root and the path) and says in §6 how a file root maps to the status of the rows that hold it. A tool of version 1 that does not read `files.status` misses the invalidations of §6.
- **Version 3** names the local filesystems of §2 instead of the network ones; lists in §3 every table Colligo creates, the columns Scribo reads to know a suppressed run and to pair FASTQs, and the accession as the name of a sample in a result; and says which edges of `result_inputs` are current and how a result used as an input is written down (§3), so that §6 can say when a result stops being stale and when a change in one result reaches the ones built on it. Nothing had been written to `result_inputs` before this version.
- **Version 4** says in §4 which signals on a content count, so that a tool can take back an `identity_mismatch` that was wrong, and in §3 where Scribo reads whether a study is restricted. A tool of version 3 goes on telling a mismatch that was taken back.

---

## 1. Principle

Integration by contract, not by runtime coupling. A database touched by both tools has a single execution trail, a single sample identity and a single dependency graph — and neither needs to be installed for the other to work.

Rules:

- Every table has an owner. Only the owner writes. The other tool reads.
- The tables in this document are created by whoever arrives first, with the exact DDL given here.
- On opening, each tool checks the effective schema of the contract tables (`PRAGMA table_info`) against the expected one. Divergence → `contract_mismatch` error, writing nothing.
- A change to this document increments the version and requires a migration in both tools in the same release cycle.

---

## 2. Opening the database

Identical in both tools, each implementing it in its own code.

1. `statfs` on the directory of the database file, once symbolic links are followed: the link in a home directory says nothing about the scratch it points to. A local filesystem → journal mode `WAL`. Any other → `DELETE`, with a warning on stderr. An explicit override is recorded in `tool_runs`. Local is what this table lists, and nothing else:

   | System | Told by | Local |
   | --- | --- | --- |
   | Linux | `f_type` | ext2, ext3 and ext4 `0xEF53`, xfs `0x58465342`, btrfs `0x9123683E`, zfs `0x2FC12FC1`, f2fs `0xF2F52010`, bcachefs `0xCA451A4E`, tmpfs `0x01021994`, overlay `0x794C7630` |
   | macOS | `f_fstypename` | `apfs`, `hfs` |

2. PRAGMAs in the DSN, applied to every connection: `foreign_keys(1)`, `journal_mode(<resolved>)`, `synchronous(NORMAL)`, `busy_timeout(<value>)`, and `_txlock=immediate`.
3. Read back on each new connection. Divergence → `pragma_ineffective`.
4. Check of the contract tables (§1).

Neither tool opens a shared database in `WAL` on a filesystem that is not in the table. WAL requires shared memory between processes on the same host; on NFS it is silent corruption. The table names what is local, and not what is a network, because the two mistakes do not cost the same: `DELETE` on a local filesystem is only slower, and no list of network filesystems (NFS, SMB, Lustre, GPFS, CephFS, BeeGFS, most of FUSE, 9P) is ever complete.

A command that only reads has two exceptions, because changing the journal mode writes to the file:

- On a local filesystem it may leave the journal mode as it finds it. Both modes are safe there.
- On any filesystem, a database in `WAL` that the user cannot write to, or whose directory they cannot write to, may be opened with `immutable=1` while it has no `-wal` file or an empty one. A study archived as read-only is then read without locks and gains no file. The size and the modification time of the database are compared before and after, and an answer read from a file that changed is refused.

---

## 3. Contract tables

### Names

Besides `tool_runs`, Colligo creates these tables and no other. Scribo never writes to one, and never takes one of these names for a data table, in any letter case:

```
chipseq_samples derived_files derived_parents discrepancies experiment_references
experiments facts file_events file_groups files raw_responses reference_assets
rnaseq_samples samples schema_migrations singlecell_samples sources study_meta
tabular_samples
```

Scribo creates `result_inputs`, `input_signals` and one `{table}_history` for each data table, and Colligo never gives a table one of those names. The data tables belong to the user: neither tool creates one, and Colligo never writes to one.

### `tool_runs` — owner: both, one row per execution of each tool

```sql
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
```

Each tool writes only its own rows. `argv_shape` stores the shape of the command, never values. Timestamps in UTC, RFC 3339 with millisecond precision.

### `samples` — owner: Colligo

Colligo's `samples` table is the source of sample identity. Scribo reads: `id`, `accession`, `experiment_id`, `role`, `replicate`, `source_status`. Resolving `--sample X` means finding the row whose `accession` or `id` is `X`.

- What a result carries is the `accession`, never the `id`: the `id` is a hash that only Colligo uses, while the accession is the name the samplesheet gives the sample, and so the one the pipeline and MultiQC give back. The same accession in two experiments is one sample.
- `source_status` is the status of the accession at its source, as the source writes it, from the last time Colligo asked. NULL means that the source gives none. Any other value than `public`, in any letter case, means that the source withdrew the data (§6).

### `study_meta` — owner: Colligo

Scribo reads the row whose `key` is `classification`: its `value`, a BLOB, holds the text `public` or `restricted`. A study is public only when it says `public`; one that says nothing is taken for restricted.

### `files` and `facts` — owner: Colligo

Scribo reads, from `files`, `blake3_root`, `path`, `sample_id`, `format`, `pair_id`, `status` and the verification baseline (`verified_size`, `verified_mtime`, `verified_inode`), and the facts of `facts` indexed by root. This is how a result is linked to a verified input and how the input × result invariants (§5) obtain, for example, the input's read count.

- `path` is relative to the directory that holds the database, with `/` as the separator. When a symbolic link leads to the database, that is the directory of the link, where the files stay; only §2 looks at the directory of the real file.
- `format` is `fastq` for a FASTQ. The two FASTQs of a pair have the same `pair_id`, and the name of each, which is the last element of its `path`, ends in `_1` or `_2` before the extension: that tells read 1 from read 2, and the rest of the path does not, because a file that replaces another sits in a directory of its own. A superseded file keeps its `pair_id`. A FASTQ with a NULL `pair_id` stands alone.
- `status` is one of the statuses of Colligo's file state machine. `done` is the only status whose root stands for the bytes at `path`; `stale`, `invalid` and `superseded` invalidate the root (§6).
- The baseline is the `stat` taken with the last read of the file that passed every check, written together with `last_verified_at` and never by a `stat` alone: the size in bytes, the modification time in UTC to the nanosecond (`2006-01-02T15:04:05.000000000Z`, a `stat` and not an event, so not the millisecond timestamps of `tool_runs`), and the inode, 0 where the system has none. The three are NULL for a file no read has verified.
- A row's `blake3_root` stands for the file at its `path` only while its `status` is `done` and the `stat` of the file equals its baseline. Otherwise the root is computed from the bytes, in a single read, and the input is not under custody.
- `facts.value` is JSON text in a BLOB. The `records` fact of a FASTQ, whose `extractor_version` starts with `fastq-`, holds `records`, its number of reads, and `bases`. A root may have that fact from more than one version of the extractor: the one with the latest `extracted_at` counts, and they are never added.

### `result_inputs` — owner: Scribo

Provenance edges: each result value points to the inputs it depends on.

```sql
CREATE TABLE IF NOT EXISTS result_inputs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id       INTEGER NOT NULL REFERENCES tool_runs(id),
    result_table TEXT NOT NULL,
    record_key   TEXT NOT NULL,
    field        TEXT,
    input_root   TEXT NOT NULL,
    input_kind   TEXT NOT NULL CHECK (input_kind IN ('file','result')),
    recorded_at  TEXT NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS idx_result_inputs_root   ON result_inputs(input_root);
CREATE INDEX IF NOT EXISTS idx_result_inputs_record ON result_inputs(result_table, record_key);
```

`input_kind = 'file'` points to a file's BLAKE3 root. `input_kind = 'result'` points to another result as it was when it was used, which allows dependency chains between results: `input_root` is then the JSON array, without spaces, of its table, its `record_key` and the `id` of the last row it had in its `{table}_history`, 0 when it had none, as in `["rnaseq_qc",[["sample","S1"]],42]`. Ids grow in the order of the commits, whatever the clocks of the machines say.

A write that declares inputs adds, in its own transaction, one row per input for each field it names. A field whose value did not change gets them too, since the same number made again from other bytes depends on the other bytes; only a field whose current edges already are those same inputs gets none. The **current** edges of a field are the rows of the run that added the last of them (the row with the highest `id`). The older ones are history, and say nothing about the value of today. A NULL `field` stands for the whole record; no tool writes one.

### `input_signals` — owner: Scribo; read by Colligo

Signals that Scribo observes after the pipeline and that say something about the inputs.

```sql
CREATE TABLE IF NOT EXISTS input_signals (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    input_root  TEXT NOT NULL,
    signal      TEXT NOT NULL CHECK (signal IN ('suspect','identity_confirmed','identity_mismatch')),
    source      TEXT NOT NULL,
    detail      TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS idx_input_signals_root ON input_signals(input_root);
```

`source` says where the signal came from: `outlier:<field>`, `somalier`, `ngscheckmate`, `invariant:<rule>`. `detail` is canonical JSON with the numbers that justify the signal. Colligo consumes these signals in custody (§4); Scribo never changes Colligo's state directly.

---

## 4. What each signal means for Colligo

| Signal               | Effect on Colligo's custody                                                                          |
| -------------------- | ---------------------------------------------------------------------------------------------------- |
| `suspect`            | Derived state `suspect` added to the custody state; `advisory`, listed in `status` with the `source` |
| `identity_confirmed` | `identity` assertion passed; appears in the certificate                                              |
| `identity_mismatch`  | `identity` assertion failed; `blocking`                                                              |

The original custody state is never overwritten. A signal is one more assertion, with a declared source, in the same logic of declared against observed.

Of what each `source` said of a content, two signals count, by the highest `id`: its last `suspect`, and its last word on the identity, `identity_confirmed` or `identity_mismatch`. A tool that compares the samples again and finds them right leaves an `identity_confirmed`, and its own `identity_mismatch` of before no longer counts. It takes back nothing that another source said: while the last word of any source is `identity_mismatch`, the assertion fails. No signal takes back a `suspect`.

---

## 5. Input × result invariants

Scribo evaluates rules that link a result value to the facts of the inputs. Minimum vocabulary of v1:

| Rule               | Meaning                                                        |
| ------------------ | -------------------------------------------------------------- |
| `F <= input.reads` | field F does not exceed the total reads of the declared inputs |
| `F <= input.bases` | the same for bases                                             |
| `F <= G`           | field F does not exceed field G of the same record             |
| `F in [a, b]`      | field F in the closed interval                                 |

`input.reads` and `input.bases` are the sums of `records` and `bases` over the FASTQs among the `file` inputs the write declares, each root once, read from the `records` facts of Colligo (§3). With no FASTQ among them, or with one that has no such fact, `input.*` rules are not evaluated and this is reported, never assumed to have passed: part of the sum would refuse a right number.

---

## 6. Dependency graph and invalidation

Nodes: file roots, result records and accessions. Edges: the current edges of `result_inputs` (result → input, §3) and Colligo's file → sample → accession relation.

A result is **stale** if any node reachable from it is invalidated: a `stale`, `invalid` or `superseded` file; an accession the source withdrew (`source_status`, §3); an `identity_mismatch` signal that counts (§4); a result that changed after it was used, which is one whose record has a row in its `{table}_history` with an `id` greater than the one in the edge; or a result that is itself stale. Staleness is reachability in the graph, computed on demand, never stored as a column.

Edges belong to a field, so a field is stale by its own edges and a record is stale when one of its fields is. A field stops being stale when it is written again from inputs that are not invalidated: the edges of that write become the current ones, and the old inputs are no longer reachable.

A file root is invalidated when **any** row of `files` with that root has status `stale`, `invalid` or `superseded`, even if another row with the same root is `done`: when one copy of the bytes is in doubt, the results that used that root are stale until it is cleared. A root that no row of `files` holds is never invalidated by a file status. When Colligo replaces a file the source changed, the old row becomes `superseded` and keeps its root, and the new row is another file with another root and another `path`, so the results that used the old bytes become stale and the ones that use the new bytes do not.

---

## 7. End-to-end completeness

`colligo status` shows the funnel: declared → downloaded → verified → processed. "Processed" means that every sample of the study has, in the results table declared in `[results]` of Colligo's TOML, the expected fields filled in and not stale. Without a declared results table, the funnel ends at "verified".

---

## 8. Real use feeding both

- **Scrub priority.** Colligo orders the scrub by number of dependent results (distinct records in `result_inputs`), then by `last_verified_at`.
- **Garbage collection.** Colligo's `gc` (postponed, see Colligo's `BACKLOG.md`) uses `result_inputs` to tell an unused file, a regenerable file and an irreplaceable file apart.
- **Failure corpus.** `reconciled` rows, invariant violations and `suspect` signals can be exported (`scribo export-signals`, postponed, see Scribo's `BACKLOG.md`) as cases for Colligo's `FAILURES.md` (planned; the file does not exist yet).
