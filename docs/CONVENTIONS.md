# Colligo — Conventions

House style. Inviolable during implementation. Short on purpose.

---

## Code

**No comments. None.** Not in Go, not in SQL, not in example TOML. Names communicate intent. If a piece of code needs a comment to be understood, it needs to be rewritten, not commented.

**Errors are values and are handled.** No `_` swallowing an error outside genuinely irrelevant cases. Domain errors are typed (SPEC §10) and inspectable via `errors.As`. Every typed error carries `Severity()`; on the light door, the failure of a file is an assertion of the `internal/diagnoses/` catalogue with a severity (SPEC §10).

**Path, URL and credential are never `string`.** Use `secret.Name`, `secret.Endpoint`, `secret.Secret`. This is not a style preference: it is the mechanism that prevents leakage. Code that passes a raw `string` to a log field does not compile, and the analyzer of `CONFIDENTIALITY.md` §3.1 rejects the side doors. Typed errors follow the same rule.

**Concurrency via `errgroup` with `SetLimit`.** Never a loose `go func`. An error cancels the siblings via context; all of them are waited for. All concurrent code is tested with `-race`.

**`context.Context` is the first parameter** of every operation that does I/O or can be cancelled. Cancellation saves partial progress before shutting down.

**Functional options** for public construction. Minimal use has sensible defaults; fine control is optional.

**No `init()` with side effects.** Sources are registered explicitly via an option. No mutable global state, no initialization order mattering.

**File content is never in memory.** Streaming to disk, always. `io.CopyBuffer` with a 1MB buffer.

**One read per file.** Everything derived from the content — hashes, tree, structure, counts — comes out of the same read, distributed in parallel to one goroutine per consumer (SPEC §7). `io.MultiWriter` is forbidden on this path, because it serialises the consumers. An extractor does not open a file or seek. Reading twice is a bug.

**The hot path does not allocate.** Parsers and extractors operate on the buffer they receive. An allocation per record is a performance bug and has a test with `testing.AllocsPerRun`.

**A fact is a pure function of the content.** An extractor does not read name, path, mtime or config. If what it computes changes, bump the version.

**The light door does not import `store`.** Every new feature first asks whether it works without a database. If it does, it is born in the core and the heavy door only persists it.

**Adapters are pure.** They do not receive a `Store`, do not receive a disk path, do not open files. An adapter that needs that is solving the wrong problem.

**Stdlib first.** An external dependency only where the stdlib is genuinely insufficient. The conscious ones of v1: `modernc.org/sqlite`, a BLAKE3 package, `golang.org/x/sync/errgroup`, `golang.org/x/time/rate`, a zstd package, an isolated FTP client. Any addition needs a justification.

---

## Names

**A name says what the value holds, in words of the field.** `BytesRead`, and not `Read` beside a `Reads` that counts sequencing reads. In doubt, write the word in full. `se`, `df`, `cov`, `mut` and `gb` have two meanings each (single-end or standard error, coverage or covariance) and are not used.

**A yes or no that could be taken for the thing itself gets a verb:** `IsDir`, `writeCertificate`, `ComputeMD5`. An adjective or a participle is clear without one: `Unchecked`, `Extracted`.

**A count** is a plural in a type that holds totals (`Reads`, `Bases`) and ends in `Count` on its own (`readCount`).

**A file is one lowercase word:** `gtfheader.go`. An underscore goes only before the system a file is built for (`inode_linux.go`), because Go reads it there, and between the words of a test (`journal_guard_test.go`).

**What other programs read is `snake_case`:** JSON and TOML keys, tables, columns and the names of diagnoses. A moment ends in `_at`, and a checksum has the name of its algorithm. A flag is `--kebab-case`.

**A name that comes from outside stays as it is:** `read_count` of the ENA, `@graph` of the ENCODE portal, the columns of MultiQC, the tables of `CONTRACT.md`. Renaming one can join two things that are different.

`staticcheck` checks the case of initialisms and the name of receivers (`staticcheck.conf`). `internal/archtest` checks the names of files, JSON keys and flags, and the five abbreviations.

Where a rule is broken on purpose:

| Rule                          | Here                                                              | Why                                                                     |
| ----------------------------- | ----------------------------------------------------------------- | ----------------------------------------------------------------------- |
| A word has one meaning        | `run` is a run of the sequencer and also one execution of Colligo | `tool_runs` and `run_id` come from `CONTRACT.md`; no function uses both |
| A path says that it is one    | `Name`, `Root`, `DB` and `Lock`, with no `Path`                   | the type says it: every path is a `secret.Name`                         |
| A name leaves out its package | `format.FormatValidator`                                          | `Validator` is already the ETag or date of an answer, in `transport`    |
| A yes or no gets a verb       | `Mouse` in `gencode.Release`                                      | the package is public, and a new name would break who uses it           |

---

## Database

**Never write to a Scribo table.** `result_inputs` and `input_signals` are read-only for Colligo. `CONTRACT.md` is identical in both repositories. Scribo's CI compares its copy with the one on `main` here, so a change to it is merged here first.

**State transitions never overwrite.** They are new rows in `file_events`, always with `run_id`. The database is the canonical state; TSV and manifest are exports.

**A `done` file is never overwritten.** Different content at the same URL creates a new row with `supersedes`. There is no code path that does a destructive UPDATE on `done`.

**All writes go through the writer goroutine.** Workers do not write directly to SQLite.

**PRAGMAs always, in the DSN, and read back.** No connection opens without `foreign_keys=ON`, journal mode resolved by the filesystem (`WAL` on one known to be local, `DELETE` on any other), `synchronous=NORMAL`, `busy_timeout=5000` and `_txlock=immediate` — and without confirming that they took effect. Opening identical to Scribo's, per `CONTRACT.md` §2. Never `db.Exec("PRAGMA …")` on a `*sql.DB`: it is a pool, and only one connection receives it.

**A migration runs in a transaction**, together with the record in `schema_migrations`. Half an applied migration is a state that nobody knows how to reconstruct.

**`STRICT` tables, timestamps in UTC RFC 3339.**

**The `store` layer decides about restricted data, not the caller.** `SaveRawResponse` consults the classification and writes the body or the hash. There is no parameter to turn it off.

---

## Tests

**Offline and deterministic.** A fake HTTP server with versioned fixtures. No PR test touches the network.

**Explicit fault injection.** Range ignored, truncated body, reset, 429, 412, `ENOSPC`, failing `fsync` — each one has its own test. This is where robustness is proven.

**Every adapter passes `sourcetest`.** Without exception, including private adapters.

**A fixture is recorded, never written by hand.** Two categories: `testdata/synthetic/` versioned, `testdata/real/` never. Details in `TESTING.md`.

**A test that depends on a real fixture fails when it is missing.** It never skips silently.

**A test written together with the code**, not after. Executable examples where they make sense as living documentation.

**The transition table is a variable, and the test reads from it.** The test is the spec, not a copy of it.

---

## Documentation

**GoDoc only where it adds something.** On an exported identifier, and only when it says what the name and the signature do not: an invariant, a usage restriction, a non-obvious why. GoDoc that repeats the name is noise and goes, and one longer than three lines has its reason moved to `docs/`. It is the only form of explanatory text allowed in the code; an unexported identifier takes no comment. `internal/archtest` checks the length and the place of every comment, and that every public package says what it is for.

**An executable example ends with `// Output:`.** `go test` compares what it prints with that comment, so it is the one comment that is not GoDoc. It lives in `example_test.go`, and `internal/archtest` refuses it anywhere else.

**Language.** Docs, code, GoDoc, test names and messages, error messages, diagnostics and CLI output are in English, like the public README. The private `CLAUDE.md` may stay in Portuguese.

**A decision changes code and doc in the same commit.** SPEC and implementation do not drift apart.

**Where each thing lives:** the why in `DESIGN.md`, the what in `SPEC.md`, defence against silent error in `RELIABILITY.md`, protection of restricted data in `CONFIDENTIALITY.md`, how to test in `TESTING.md`, how to contribute in `CONTRIBUTING.md`, what was postponed in `BACKLOG.md`, what already exists outside here in `RELATED.md`, what each tool notices in `BENCHMARK.md`, and the results on real data in `VALIDATION.md`.

---

## Git

**`CLAUDE.md` is private** (`.gitignore`). It does not go into the repository.

**Mandatory `.gitignore`:** `testdata/real/`, `*.local.toml`, `*.db`, `*.db-wal`, `*.db-shm`, `.colligo/`.

**`gitleaks` before each commit.** A leaked credential cannot be un-leaked, and CI, which runs it over the whole history, sees the commit when it is already public. `.github/pre-commit` searches what is about to be committed; `CONTRIBUTING.md` says how to install it.

**Nothing enters `main` without a pull request.** All work happens on a branch, CI runs on every PR (and on `main` after each merge, not on the push of a branch without a PR), and the merge only happens after review.

**Branch name:** `<type>/<description>`, with the type from the list below and the description in English, lowercase, words separated by hyphens, only `a-z`, `0-9` and `-`, up to 50 characters in total. An issue number, when there is one, opens the description: `fix/12-bgzf-bsize`. The branch says what changes; the work session is recorded in the PR.

**Commit message** (Conventional Commits):

```
<type>(<scope>): <summary>

<body: why, not what>

<trailers>
```

- Types: `feat`, `fix`, `test`, `docs`, `refactor`, `perf`, `ci`, `build`, `chore`, `style`, `revert`. There is no `wip`.
- Optional scope: package or area (`format`, `facts`, `verifier`, `cli`, `corpus`, `verify-cert`).
- Summary in English, imperative, no trailing period, up to 72 characters; lowercase, except an acronym or proper name.
- Body mandatory in `feat` and `fix`: it explains the why. The "what" is in the diff.
- Incompatible change: `!` after the type and a `BREAKING CHANGE:` line in the body.
- Trailers: `Co-Authored-By:` when an agent wrote the commit; `Refs: #N` to link an issue or PR.
- The PR title follows the same format. The merge commit generated by GitHub is the only exception.

Small commits, by slice or sub-slice. `.github/check-names.sh` checks the branch name, PR title and each commit of the PR in the PR's CI; a branch or message outside the pattern turns the PR red. The rule applies from the PR that introduced it onwards; the earlier history is not rewritten by it. Dependabot's PRs are the exception: the bot names its branches `dependabot/<ecosystem>/<dependency>`, a form that no setting turns into `<type>/<description>`, so the CI skips the check when the PR author is `dependabot[bot]`, and its titles already follow `build(deps): …`. Its updates arrive once a month, grouped into one PR for the Go modules and one for the GitHub Actions (`.github/dependabot.yml`).

**`main` is protected on GitHub** by the rule versioned in `.github/rulesets/main.json`: no direct push, no `push --force`, no deleting the branch, and merge only by PR with the `test` check (the CI job that waits for all the others that must pass, published by GitHub Actions) green and up to date with `main`. Merge commits only, to preserve the small commits. Nobody has a bypass, not even the org owner. The free plan only applies the rule to a public repository; it enters on the day the repository becomes public:

```
gh api -X POST repos/colligo-go/colligo/rulesets --input .github/rulesets/main.json
```

Once active, the history of `main` is never rewritten again. Any history cleanup happens before. GitHub does not offer, on the free plan, a rule for branch name or commit message; those continue to be checked by CI.

**A release tag never moves.** `.github/rulesets/tags.json` protects `v*`: nobody changes or deletes such a tag, not even the org owner. Releases are immutable too, which is a setting of the repository: the tag and the files of a published one stay as they are, and only its title and notes can be edited. bioconda and nf-core pin the commit and the checksum of a tag, so a mistake in a release is fixed by the next version, never by the same tag again:

```
gh api -X POST repos/colligo-go/colligo/rulesets --input .github/rulesets/tags.json
gh api -X PUT repos/colligo-go/colligo/immutable-releases
```

**Public repository since Slice 0.**
