# Test data

No file here has reads of a person or of a study.

- `synthetic/`: small files that `internal/corpus` writes, each with a `.meta.json` beside it that says what it is, how many records it has and which checks must fail on it. They are never edited by hand: `go test ./internal/corpus -record` writes them again (`docs/TESTING.md` §2).
- `perf/`: the speeds recorded on one machine, a folder each, that the performance tests compare with (`docs/TESTING.md` §7.1).
- `real/`: never in Git. Answers of a restricted source, on the machine of whoever may hold them.

What the public sources answered is in the `testdata/` of each package, such as `source/ena/testdata/`, with a README that says how to record it again.
