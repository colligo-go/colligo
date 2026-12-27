# Contributing to Colligo

---

## The contract

To add a source: implement `Source`, record synthetic fixtures, and call `sourcetest.Run`.

If it passes, we accept it without auditing your parsing logic line by line. **What guarantees the user is not our review — it is the suite.** If you find a way to pass the suite and still deliver wrong data, that is a bug in the suite and we want to know.

An adapter imports only the public packages: `model`, `secret`, `logf`, `transport`, `source` and, in its test, `sourcetest`. So it can live in a repository of its own.

Adapters are pure: they do not receive a `Store`, do not receive a disk path, do not open files. The worst possible bug in an adapter is returning wrong metadata, which the validator catches. An adapter cannot corrupt the collection, by construction.

### Running `sourcetest`

`sourcetest.Run(t, sourcetest.Case{...})` goes in a test of your adapter's package. `Case.New` builds the adapter over the transport the suite gives, `Found` and `FoundBody` are an accession and a recorded answer that lists at least one file, `NotFound` and `NotFoundBody` an accession and an answer without any row, or a nil body when your source answers 404 for what it does not have, and `ContentType` the media type your source answers with. When `FoundBody` has the name of no file, because the adapter makes it, `MadeFrom` is the value that it makes it from, such as the number of an entry. The test cannot be a parallel one, since the suite changes the environment of the process while it runs. `source/ena/ena_test.go` and `source/gencode/gencode_test.go` are the examples:

```go
func TestTheAdapterPassesTheConformanceSuite(t *testing.T) {
	sourcetest.Run(t, sourcetest.Case{
		New:          func(tr transport.Transport) source.Source { return mysource.New(mysource.WithTransport(tr)) },
		Found:        "ACC1",
		FoundBody:    recorded(t, "ACC1.tsv"),
		NotFound:     "ACC0",
		NotFoundBody: recorded(t, "ACC0-not-found.tsv"),
		ContentType:  "text/plain",
	})
}
```

Then `go test -race -run Conformance ./source/<your-source>`. The suite checks every row of `TESTING.md` §1. The ones that adapters break most:

- The adapter reaches the source through the transport alone, and its requests and the files it lists are on the hosts it declares (`Hosts`: Colligo contacts no other, not even when a server redirects to one).
- `Fetch` is a function of what the transport answers: four concurrent calls and a second adapter give the same result (`-race` catches shared state), and nothing is left on disk or running.
- An accession that the source does not have is `model.NotFoundError`, and a failed transport is a `model.SourceError` that keeps the error of the transport inside, so a refused key is still told from a busy server.
- An HTML page in place of the metadata is an error, with that page in `Raw`.
- A strange file name in the answer does not make the adapter panic, and the name it gives leads to no other folder.
- No URL with its query appears in what it returns, printed with `%v`, `%+v`, `%#v` or `%s`, since a query may carry a credential (a `secret.Endpoint` prints a URL without it).

If the source takes an API key, give the adapter a `Key() source.Key` too: the host and the header the key goes in, and how many requests a second the source allows with it. The adapter never sees the key: the configuration says where it is (`CONFIDENTIALITY.md` §5.4), and `transport` sends it.

---

## Flow of a PR

1. Branch from an up-to-date `main`, named `<type>/<description>`: `feat/ena-source`, `fix/12-bgzf-bsize`.
2. Commits in Conventional Commits: `fix(format): reject a leading UTF-8 BOM`, with a body explaining the why in `feat` and `fix`.
3. Push the branch and `gh pr create`, with a title in the same format. CI runs on the PR, not on the branch push: without an open PR there is no CI. It checks the branch name, title and commits, and runs the whole suite.
4. Merge only with green CI and after review. Nothing enters `main` any other way.

The complete rules are in `docs/CONVENTIONS.md`, Git section.

## Before opening a PR

```
COLLIGO_PYTHON=<python with blake3> COLLIGO_REQUIRE_PYTHON=1 make check
go test -run '^$' -fuzz=Fuzz -fuzztime=60s ./source/<your-source>
```

`make check` runs the checks of the code that CI runs, from the same `Makefile`: `gofmt`, `go vet` for your system, macOS and Windows, `staticcheck` in the version CI uses, `noleak`, and the whole suite twice with `-race`. `make help` lists the other commands.

Fuzzing finds cases by chance. When it finds one, in your run, in the PR `fuzz` job or in the weekly job, the input goes into `<package>/testdata/fuzz/<Target>/`, inside the package that owns the target (for example `internal/format/testdata/fuzz/FuzzValidateFastq/`; never in a `testdata/fuzz/` at the repository root, where `go test` does not look), committed together with the fix. `go test`, and so the required `test` check, replays it on every run.

The independent verifier needs a Python with the `blake3` package; without `COLLIGO_REQUIRE_PYTHON=1` its test is skipped, and CI does not accept that.

A decision changes code and document in the same commit.

No comments in the code. GoDoc only on an exported identifier, and only when it says what the name and the signature do not. Details in `docs/CONVENTIONS.md`.

---

## Adapter for a private source

An institutional source works. The architecture does not distinguish origin: if you can describe where the files are and what is known about them, it fits in an adapter.

### First: confirm that you need one

A good part of institutional data does not arrive through an API. It arrives as a mounted directory, or an export with a spreadsheet describing the files. In that case **do not write an adapter**: use `colligo adopt --manifest list.csv`. Nothing institution-specific comes to exist in any code, and you get full custody with perpetual reverification.

Write an adapter only if the source really requires a programmatic call.

### The mandatory separation

Three things that must be kept separate:

| What          | Where it lives   | Publishable |
| ------------- | ---------------- | ----------- |
| Code          | repository       | yes         |
| Configuration | local TOML, env  | no          |
| Real fixtures | `testdata/real/` | no          |

**If it is institution-specific, it is configuration, not code.** Applied with discipline, what is left is an adapter that describes a *format*, not an institution — and that is publishable without embarrassment.

Leaks through code, even without a fixture:

- An internal host name written directly in the code
- A field name that reveals what the institution collects (`medical_record`, `birth_date`)
- A project or controlled-study identifier
- A forgotten credential

A leaked credential cannot be un-leaked: Git history is forever. CI runs `gitleaks` over the whole history of every pull request, but by then the commit is public. Install the hook that searches each commit before it exists:

```
cp -i .github/pre-commit "$(git rev-parse --git-path hooks)"
```

It refuses the commit when `gitleaks` finds a key or is not installed, and then says how to install it. It is a copy, and not `core.hooksPath`, because that setting runs the hooks of whatever branch you check out. `gitleaks` knows a key by its prefix, by the name next to it, or by the address it is in (`.gitleaks.toml`). A key alone in a file has none of the three and goes through: keep that file outside the repository.

What to do when a key leaks is in `SECURITY.md`.

### Where the private adapter lives

It does not need to be inside the Colligo repository. It is a separate module that imports Colligo — it can live in an internal repository or just in a folder on your machine.

This works because an adapter is a value handed to the code that uses it, not something discovered automatically. The core does not need to know that your adapter exists.

Your module has a `main` of a few lines, which runs the commands of a study with your adapter beside those of Colligo:

```go
func main() {
	os.Exit(study.Run(os.Args[1:], os.Stdout, os.Stderr, Clinic(os.Getenv("CLINIC_HOST"))))
}
```

```
clinic fetch --config colligo.toml clinic:C0001
clinic verify --config colligo.toml
```

`examples/clinic` is that module whole, with an invented service: copy it. It has the adapter, its key (`source.Keyed`, so that the adapter never sees it), the host as configuration, the conformance suite and a restricted study from `fetch` to `manifest export`, in a test. `study.Run` is of `cmd/colligo/study`. The commands of loose files (`check`, `get`) take no adapter from outside.

### Testing a private adapter

A private adapter has no community review. Nobody but you reads that code. **The conformance suite stops being a convenience and becomes the only reviewer that exists.** Run `sourcetest` just like the public ones, without exception, and give it a `Sentinel`: a value of the answer that a study has no use for, such as the name of a patient, which the suite then looks for in all that the adapter returns.

A synthetic fixture solves the public test: a fake record with the same shape as the real one, invented values. Understand the limitation — a synthetic fixture tests whether the parser is right, **not** whether reality is still the same. If the server starts returning a new field, your test stays green and you break in practice.

So the work is double:

- **Public:** conformance against a synthetic fixture. Runs for anyone, always.
- **Local:** a test against real fixtures, behind the `restricted` tag, plus the weekly drift job that re-records against the real API. It never leaves your machine or the institution's infrastructure.

The second is where change detection really lives.

### Classification

A restricted source declares `classification = "restricted"` in the configuration. This turns on the whole regime of `CONFIDENTIALITY.md`: response body not persisted, opaque names in every output and in the export, permission of the folder and of the database enforced, `debug` forbidden. One restricted source makes the whole study restricted.

The declaration is mandatory and has no default. A source without a classification causes a load error.

### A non-technical warning

Publishing the adapter may be restricted by the data use agreement, not only by common sense. Some terms forbid describing the internal structure or the endpoint, even without any data.

Before uploading an adapter that describes an institutional API, ask whoever handles data governance. It is five minutes of conversation against a problem that cannot be undone.

---

## Adding a format validator

Implement `FormatValidator` with a magic prefix and an end-of-file check. Do not do full parsing — the question is "does the file end where it should end?", not "does the content make sense?".

Every validator needs a test with: a valid file, a file truncated at 10 random offsets, a file with 1 byte corrupted in the middle, an empty file, and an HTML error page renamed with the format's extension.

---

## Reporting a bug

Paste what `colligo redact-report --config colligo.toml` writes: the version, the system, the state of the study and the kind of its last failures, with no name, path, accession or address. Read it before you publish it. Without a study, `colligo doctor` does the same for the machine.

Add the command with every path and accession taken out, the exit code and the names of the diagnoses in the report (`count_mismatch`, for example). Say the format and the size of the file, not its name.

Do not paste a raw log, do not paste a stack trace, do not paste a file path.

A vulnerability is reported in private: `SECURITY.md`.
