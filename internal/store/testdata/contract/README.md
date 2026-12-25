# Contract fixtures

`scribo_tool_runs.sql` is a `tool_runs` table created by Scribo's own code, with one row Scribo wrote, dumped as SQL because `*.db` is ignored by git. `internal/store/contract_test.go` loads it into a fresh database and checks that Colligo opens it, keeps Scribo's row and adds its own (`CONTRACT.md` §1, the Slice 3 criterion "a `tool_runs` created by Scribo is accepted"). The refused variants are derived from this dump in the test, one change each.

`scribo_links.sql` is what Scribo leaves in a study for Colligo to read (`CONTRACT.md` §3): the edges of `result_inputs`, the signals of `input_signals`, and two data tables with their history. `S1` of `rnaseq_qc` was made from `one.txt` and its `mapped` made again from `two.txt`, `S2` from both, and `demo` of `study_qc` from the record of `S1`. A last write, refused by a rule, left `one.txt` suspect. The two files hold `one` and `two`, so a test can tell their roots.

To regenerate them, from the root of this repository, with a Scribo checkout, `sqlite3` and `unshare` (util-linux) on the PATH:

```
sh internal/store/testdata/contract/regenerate.sh ../Scribo
```

The script builds Scribo, creates two empty databases with tables of their own (Scribo never creates a database or a data table), runs `scribo upsert` once on the first, which creates `tool_runs` with Scribo's DDL and writes its run, and five times on the second, and dumps both. It runs Scribo in a user and UTS namespace whose hostname is `contract-fixture`, so the `host` column holds no real machine name.

Regenerate them when Scribo changes how it creates or writes a table of the contract, and whenever `CONTRACT.md` changes version.

Last regenerated on 2026-12-25 from Scribo commit `2c3feaa`.
