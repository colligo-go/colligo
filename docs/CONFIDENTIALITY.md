# Colligo — Confidentiality

Normative document. It describes the ends through which restricted data can escape and the mechanism that closes each one.

The single principle of this document: **protection by type, not by discipline.** Every mechanism here is structural — the wrong path does not compile, does not open, or does not run. No mechanism depends on someone remembering to redact something.

**When it enters.** The types of §3 and the analyzer of §3.1 enter in Slice 0, because retrofitting types means rewriting. The rest of the regime — §5.2 to §5.12 and the table of §6 — entered in Slice 6: a study with a restricted source opens, under this regime. `doctor`, `redact-report` (§5.12), the tabular export (§5.8) and derived files (§2) came in Slice 7, each with its part of the regime. Credentials come one slice earlier: §5.4 and the pre-commit hook of §5.9 enter in Slice 5, before the first source that takes an API key. So does what a restricted name settles by itself: no answer depends on what it prints (§3.1), what is created with it is for its owner alone (§5.2), and no message or certificate quotes a name from inside its file (§5.7). Before Slice 6 there is no restricted study to protect, and building the whole regime would delay the first useful delivery without protecting anything. See `DESIGN.md`, "Confidentiality enters through the types".

---

## 1. Threat model

The adversary is not malicious. It is the accident.

Cases this document prevents:

- A study `.db` with patient data synced to a personal cloud.
- A stack trace with a file path containing a medical record number, pasted into a public issue.
- An exported manifest that was thought to contain only hashes, containing hospital file names.
- A real test fixture committed by mistake.
- A dbGaP token in `argv`, visible to any user of the machine via `ps`.
- A credential in a versioned TOML.

Out of scope: an adversary with root access to the machine, an adversary with access to the database and the salt at the same time, and network traffic analysis. Colligo is not an encryption tool.

---

## 2. Classification

Every source has a declared classification. Two classes.

| Class        | Meaning                                                       |
| ------------ | ------------------------------------------------------------- |
| `public`     | Publicly accessible data. No retention or export restriction. |
| `restricted` | Controlled access: dbGaP, institutional data, patient data.   |

**The declaration is mandatory and fails closed.** A source configured without `classification` causes a load error naming the source. There is no default. There is no inference.

```toml
[sources.gencode]
classification = "public"

[sources.dbgap]
classification = "restricted"
```

A study that contains any `restricted` source is a **restricted study**, and restricted mode applies to the whole database — not per row. Reason: correlation. Knowing that patient X is in the same study as patient Y is already information.

The study's classification is written to `study_meta` at creation and is **immutable**. A public study cannot be promoted to restricted, because the data has already been written in the clear; the promotion would be a hack. The error instructs the user to create a new study.

**A derived artifact inherits the strictest classification among its parents.** A GTF merged from GENCODE (`public`) with a `restricted` file is `restricted`. Enforced at the registration of the derivative, not at use: `adopt` records the strictest class among its source and its parents. In a restricted study the program that made it, its version and the hash of its parameters are not shown, since who adopted the file typed them.

---

## 3. Types that do not leak

Three types in the core. No sensitive data travels as a bare `string` at any point of the system.

### `Secret`

Wraps a credential. It implements nothing that prints it.

```go
type Secret struct{ v *string }

func NewSecret(value string) Secret
func (s Secret) Reveal() string

func (Secret) String() string          { return "[REDACTED]" }
func (Secret) GoString() string        { return "[REDACTED]" }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"[REDACTED]"`), nil }
```

`Reveal` is the only door to the value, and only `transport` goes through it (§3.1), at the moment of building the header. `%v`, `%s`, `%+v`, `log`, `json.Marshal` and `spew` all produce `[REDACTED]` by construction. `fmt` calls no method of a value in a field that is not exported and prints what it holds: that is why the value is behind a pointer, which comes out as an address.

### `Name`

Wraps a file name and path.

```go
type Name struct {
    raw        string
    opaque     string
    restricted bool
}

func (n Name) String() string
func (n Name) Raw(fs FSAccess) string
```

The classification travels **inside** the `Name`. A `Name` is built only by the study — which knows the classification and the salt — or by the light door, which has no study and always builds a public `Name`. There is no global state consulted in `String()`.

`String()` returns `raw` if `restricted` is false and `opaque` if it is true.

A name made from another keeps its classification. `Dir`, `Base`, `Join`, `Rel`, `Absolute`, `RealPath`, `WithSuffix` and `WithoutSuffix` give a `Name`, never text, so nothing has to classify the result again. A name joined to a restricted folder that is not restricted itself prints the opaque id of the folder and `[REDACTED]`: a classification that someone forgot shows less, not more.

`Raw()` is the only door to the real value and requires an `FSAccess`: a token whose constructor is unexported and lives in the internal filesystem package. Export, log and manifest cannot obtain an `FSAccess`, therefore cannot call `Raw()` — the error is a compile error, not a runtime one. An earlier version of this section said that `Raw()` "returns an error in an export or log context"; that is not detectable at runtime without an explicit parameter, and was replaced by the token.

### `Endpoint`

Wraps a URL. `String()` in a restricted study returns `scheme://host/[REDACTED]`. The query string **never** appears, in any class, because the query is where a credential hides.

### Consequence

The logger does not accept `string` for path, URL or credential fields. The signature requires the types:

```go
log.Warn("download failed", logf.Name("file", f.Name), logf.Endpoint("url", f.URL))
```

Passing a raw `string` to one of those fields does not compile. This is what makes the mechanism structural.

### 3.1 What the compiler does not catch

The guarantee above only holds if there is no side door. `logf` has no field typed for a path, URL or credential other than the `secret` types, but its generic `Str` field accepts any `string`, and nothing prevents `fmt.Sprintf("%s", raw)` followed by `logf.Str`, nor a `string` with a path crossing code that does not use `logf`. The closure is a custom `go/analysis` analyzer, running in CI:

- It forbids converting `secret.Name`, `secret.Endpoint` and `secret.Secret` to `string` outside `internal/fsaccess`, its test double `internal/fsfake`, and `transport`, each named in full: neither calling the accessor nor keeping it as a value, which could be called later. Handing it to a function of those packages (`fsaccess.Open(name.Raw)`) is how a file is reached.
- It forbids asking `internal/fsaccess` for a path as text (`Reveal`, `Absolute`, `RealPath`, `Rel`) outside `secret`, `internal/store`, which writes it in the database, and `internal/format`, which reads the format and the mate in it, and making a name from what another prints (`secret.NewName(name.String() + ".part")`): either would give a public name to a restricted file. The methods of `Name` do both.
- It forbids deciding by what a name prints: comparing it, looking it up in a map, or handing it to `strings` or `path/filepath`. Two restricted files may print the same text, and the text does not say how the file is called. `fsaccess.KeyOf`, `HasBase`, `HasSuffix` and `CheckFileName` answer from the real path and show nothing of it. `internal/lockfile` alone compares texts: the ones that two locks hold. The analyzer does not follow a text kept in a variable first; the tests of `TESTING.md` §5, "Both classes", find that one.
- It forbids `string` fields and parameters whose name matches `(?i)(path|url|uri|file|name|token|secret|key)` in core packages, except where annotated by type.
- It fails the build, it does not emit a warning.

Type plus analyzer is the guarantee. Type alone is intent.

---

## 4. Opaque identifiers

A restricted study needs stable identifiers for auditing without exposing names.

- At study creation, a 32-byte **salt** is generated from `crypto/rand`, written to `study_meta`.
- `opaque(name) = hex(BLAKE3(salt || name))[:16]`.
- Stable within the study: the same file always has the same opaque id, so manifest diffs work.
- Not correlatable across studies: different salts.
- Not reversible without the salt.

**The salt never leaves the database.** It does not go to a manifest, export, log, bug report or configuration backup. Every export routine has a test that fails if the salt appears in the output.

---

## 5. The ends, one by one

### 5.1 Database

`raw_responses` is the largest surface: it stores API responses in full.

| Class        | Behaviour                                                               |
| ------------ | ----------------------------------------------------------------------- |
| `public`     | Body stored compressed (zstd), for as long as the study.                |
| `restricted` | **The body is not stored.** `body_hash`, size and timestamp are stored. |

Enforced in the `store` layer, consulting the study's classification. The caller has no parameter to turn it off. A malicious or buggy adapter cannot persist a restricted body because the decision is not its own.

The audit survives: hash and size prove that the response was the same between two runs, which is what the audit needs to answer.

### 5.2 File permissions

What Colligo creates with a restricted name is for its owner alone, whatever the umask: `0600` for a file, `0700` for a folder. The functions that create take the whole `secret.Name` and not its path, so the class is never left behind. The database file is created before SQLite opens it, and SQLite gives its mode to the WAL, the SHM and the rollback journal.

On opening a restricted study:

- A POSIX platform is mandatory: Linux, macOS or WSL. A restricted study on native Windows is refused — the permissions below have no direct equivalent, and OneDrive is the system's default synced folder.
- Database file: `0600`. Folder of the database: `0700`. A folder above it is not looked at: a mode there that lets others through opens nothing of this one.
- Looser permission → **error**, not a warning. Explicit override `--allow-insecure-permissions`, which writes an event to `tool_runs`.
- Public study: nothing is checked and nothing is said. Data that anyone can download is not exposed by the mode of its folder, and a warning at every command would be read by no one.

### 5.3 Sync directories

On opening and in `doctor`, the study path is compared, part by part and without regard to letter case, against known cloud-sync patterns (`Dropbox`, `Google Drive`, `OneDrive`, `iCloud Drive`, `Sync`, `Nextcloud`, and the folders of `COLLIGO_SYNC_DIRS`, separated as in `PATH`).

Restricted study inside one of them → **error**. Override `--allow-synced-path`, recorded. A public study is opened, with a warning: nothing leaks, but a copy taken while the database is written may be one that no longer opens.

This is not paranoia: it is the most common vector of accidental leakage of research data.

### 5.4 Credentials

**A credential in TOML is a load error.** The parser rejects any key that matches `(?i)(password|passwd|secret|token|api_?key|credential|bearer)` under `[sources.*]`, naming the key and the line.

The configuration says where the credential of a source is, in one of two ways:

1. `credential_file = "~/.config/colligo/ncbi.key"`: a file with the credential alone, in one line. It must be `0600` or stricter; one that others can use is an error, not a warning (Windows has no such mode to check). `~/` is your home, and any other relative path starts at the folder of the configuration. Keep the file out of the folder of the study.
2. `credential_env = "NCBI_API_KEY"`: the name of an environment variable. It is for CI, which hands its secrets over that way. On your machine prefer the file: a variable you export goes to every program you start.

A password manager needs nothing else: `NCBI_API_KEY="$(pass show ncbi/key)" colligo fetch …`. `credential_command`, which would call it from the configuration, is refused: the configuration travels with the study, and to open the one of somebody else would run a program of theirs.

`fetch` reads the credential of the sources it was asked for, before it opens the study or the network. For a source that takes none, which today is every one of this repository, it refuses both keys. An error names the key of the configuration and says what is wrong, and shows neither what was read nor what the configuration says: the credential may have been written there by mistake.

**Never in `argv`.** Colligo has no flag that accepts a credential. `ps` reveals nothing.

**Only to its host.** `transport.WithKey` takes the key together with the host it goes to, over https alone. Another host of the same source does not receive it, nor does the one a server redirects to. An adapter never sees the key.

**Never in a query string.** The credential goes in a header. If a source only accepts a credential in the query, it is marked `credential_in_query = true`, and in that case the URL is never persisted or logged — the URL is stored with the query removed plus `url_query_stripped = 1`, and the query is reassembled from the config at request time.

### 5.5 Logs

- Path, URL and credential fields require the types of §3. `logf.Logger` writes each field through its own `String` or `Error` method, so a `secret.*` value prints redacted exactly as with `fmt`, and the `noleak` analyzer covers the logger and every caller.
- No log writes a response body or a response header, at any level and in any study. `--debug` records the size of the body, its media type and its BLAKE3 instead: enough to tell an empty answer, an HTML page or a changed answer from the expected one, and to match a body kept elsewhere, without carrying a byte of it. (An earlier text of this section said that debug prints response bodies; it never did, and now it is a rule.)
- An endpoint is logged as `secret.Endpoint` prints it: without query, user or fragment, and reduced to its host in a restricted study.
- Restricted study: the maximum log level is `info`, and `--debug` there is an error. The reason is no longer the body: a debug log still records each endpoint and the rhythm of the requests, which is metadata about a restricted study that `info` does not hold. `COLLIGO_LOG_LEVEL=debug` is refused in the same way.
- What a command prints of a restricted study: the opaque id of each accession, experiment, sample and file, the counts, the sizes, the hashes and the diagnoses. `[REDACTED]` stands for a reason written in the configuration, for a word of the source and for what a message would quote. An error of a source shows its kind alone. The name of the study is shown, so `[study] name` is required: without it the study would be named after its database file. The id of a source is shown as well.
- What a command says before it has read the configuration cannot know the class. So no usage message repeats an argument, and one about the configuration names its file: give that file, and the folder it is in, a name that tells nothing.

### 5.6 Errors and panics

- Typed errors carry `Name` and `Endpoint`, never `string`. A wrapped error prints redacted at any depth of `%w`.
- No message repeats what came from outside: the address of a redirect (its host alone is named), the body of an error answer, a value of the configuration or a line of it that is not `key = value`, where a credential may have been pasted by mistake.
- `recover` at the top of every worker and of every command of a study: converts a panic into a typed error, records the type and location, and **discards the original message**, because a panic message usually contains values. The message is discarded in every study: a worker does not know the class of what it reads. A test of `internal/archtest` refuses a worker that starts in any other way.
- `GOTRACEBACK` is forced to `none` in a restricted study, so as not to dump variable values to the output.

### 5.7 Manifest

The manifest is made to circulate. It is the end of highest risk.

| Field              | `public` | `restricted` |
| ------------------ | -------- | ------------ |
| name / path        | real     | opaque id    |
| source URL         | real     | omitted      |
| size               | yes      | yes          |
| root and outboard  | yes      | yes          |
| source checksum    | yes      | yes          |
| format and custody | yes      | yes          |
| accession          | real     | opaque id    |
| salt               | never    | never        |

A restricted study's manifest carries `"classification": "restricted"` and `"redacted": true` in the header, so that the recipient knows the names are opaque.

A restricted manifest remains **fully functional** for attestation: `colligo attest` compares hashes, and hashes are not sensitive. What it lacks is which file each id stands for. `manifest export --names names.csv` writes that list, `0600`, with the columns `id` and `path`, and `attest --names names.csv` reads it. **The list has the real names: it goes where the files go, over the same channel, and never with the manifest.** Without it `attest` refuses a redacted manifest, and its report shows the ids in both cases.

`colligo lock` refuses a restricted study: a lock is made to be kept in version control, and it names each file by its path.

A read name tells the instrument, the run and the flow cell, and a sequence name may tell a sample. So the certificate of a restricted file (`SPEC.md` §13) keeps the facts made of hashes, counts and fixed texts (`digests`, `structure`, `records`, `read_order`, `barcode`) and leaves out the ones that hold names (`read_ends`, `seq_names`); a new kind of fact stays out until it is added to that list. The database keeps them all, as it keeps the real paths, for its owner alone (§5.2). A message about a restricted file says `[REDACTED]` where it would quote a read or a sequence.

### 5.8 Tabular export

TSV/CSV/JSON of a restricted study uses opaque names under the same rules as the manifest: `colligo export` makes its rows from the manifest, and no code of its own decides what a name shows. The `.custody.json` sidecar follows the same table. Both are `0600`.

Export of a restricted study to a path outside the study root → a warning, without the path, and an error if the destination is a synced directory. `manifest export` does it, for the manifest and for the list of names, and `export` for its table.

### 5.9 Repository

- `.gitignore`: `testdata/real/`, `*.local.toml`, `*.db`, `*.db-wal`, `*.db-shm`, `.colligo/`.
- `gitleaks` searches what is about to be committed (`.github/pre-commit`, installed as `CONTRIBUTING.md` says), and CI runs it over the whole history. `.gitleaks.toml` adds a rule for a key in the query of an address, which its own rules miss.
- CI check: `git ls-files` matched against forbidden patterns; any tracked file under `testdata/real/` **fails the build**.
- Nothing institution-specific in code: host, project, internal field name and controlled-study identifier are configuration. See `CONTRIBUTING.md` §Adapter for a private source.

### 5.10 Tests

Two categories of fixture, never mixed. Detail in `TESTING.md` §2.

- `testdata/synthetic/` — versioned. The same **shape** as the real thing, invented values.
- `testdata/real/` — never versioned.

A test that depends on a real fixture sits behind the `restricted` build tag. Without the tag, it does not compile. With the tag and without the fixture, it **fails** — it does not skip silently, because skipping silently is the silent error this project exists to avoid.

A test failure involving a real fixture prints hash and offset, never content.

### 5.11 Network

Colligo has no telemetry, crash reporting, version check or analytics. This is a guarantee, not an intention, and it has a test:

The transport under the HTTP client that the commands build is instrumented in test to record every host asked. The suite fails if the set of hosts is not a subset of those that the sources of the command declare. No additional host, ever.

Every request, a redirect included, leaves through one point of `transport`, which refuses a host that no source of the command declares (`Source.Hosts`), before anything is asked of it. So a changed answer of a source cannot send Colligo to the network of whoever runs it.

### 5.12 Bug report

`colligo redact-report` produces output that is safe to paste in public:

Includes — tool version, git SHA, Go, OS/arch, config hash, classification per source, effective PRAGMAs, file count per state, error types of the last 20 failures, result of `doctor`.

Excludes — names, paths, URLs, accessions, bodies, salt, credentials, and any value with entropy. The config hash of a restricted study is one: it is `withheld`, since whoever guesses the accessions could confirm them with it. A source of another module is `other_1`, because its id may be the name of a hospital.

Stable format, so that two machines can be diffed (SPEC §16 "`redact-report`").

The text of an error is not in it, nor in what `colligo doctor` writes: an error quotes what it was given. Each one is reduced to words that are written in the code of Colligo, and a message that none of them fits is `other`.

---

## 6. Verifiable invariants

Every line of this table is a test. If any fails, the build fails.

| Invariant                                        | How it is tested                                       |
| ------------------------------------------------ | ------------------------------------------------------ |
| Salt does not appear in any output               | grep on the output of every command and on the manifest |
| Credential does not appear in any output         | high-entropy sentinel credential; global grep          |
| Restricted body does not reach the database      | inspection of `raw_responses` after a restricted fetch |
| `%v` of every domain type is safe                | reflection over the exported types; format and grep    |
| `Raw()` unreachable outside the filesystem       | analyzer §3.1 and a negative compile test              |
| A name made from a restricted one is restricted  | reflection over the methods of `Name`; analyzer §3.1   |
| A restricted name changes the text, not the work | the same files under both classes; analyzer §3.1       |
| No host other than the configured ones           | the transport refuses it; instrumented dialer          |
| What a restricted study creates is `0600`        | stat of a whole study and of WAL, SHM and journal      |
| Its messages and certificates name no read       | canary as the name of every read and sequence          |
| Restricted manifest does not contain a real name | fixture manifest with a sentinel name; grep            |
| Nor does a restricted table, or its sidecar      | the same study exported in each format; grep           |
| `doctor` and `redact-report` name nothing        | sentinel in every name, id and error of a study; grep  |
| A file made from a restricted one is restricted  | class of a file with one restricted parent, or its own |
| `debug` in a restricted study fails              | expected-error test                                    |
| Real fixture never tracked                       | `git ls-files` in CI                                   |

The sentinel technique deserves a note: a unique, improbable value (`COLLIGO_CANARY_7f3a…`) is injected as a file name, credential and response body in the test fixtures, and the suite greps for it in **every** artifact produced — log, export, manifest, report, database. A single leak at any end shows up. `TestNothingThatARestrictedStudyWritesNamesWhatItHolds` runs every command of a study over one and is the global grep; it found two leaks while it was written.

---

## 7. What this document does not solve

Stated clearly so as not to create false confidence:

- **It does not encrypt anything at rest.** If the disk is not encrypted, the data is in the clear. Use the operating system's disk encryption.
- **It does not prevent deliberate exfiltration** by someone with access to the database and the salt.
- **It does not replace access approval.** Colligo does not know whether you have the right to the data.
- **It does not anonymise the content of the files.** A FASTQ is identifiable by nature; no opaque name changes that. Colligo protects metadata and the audit trail, not the primary data.
- **It does not protect against the downstream pipeline.** If your next tool writes paths to a log, the problem comes back.
