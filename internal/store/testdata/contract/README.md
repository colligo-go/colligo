# Contract fixture

`scribo_tool_runs.sql` is a `tool_runs` table created by Scribo's own code, with one row Scribo wrote, dumped as SQL because `*.db` is ignored by git. `internal/store/contract_test.go` loads it into a fresh database and checks that Colligo opens it, keeps Scribo's row and adds its own (`CONTRACT.md` §1, the Slice 3 criterion "a `tool_runs` created by Scribo is accepted"). The refused variants are derived from this dump in the test, one change each.

To regenerate it, from the root of this repository, with a Scribo checkout, `sqlite3` and `unshare` (util-linux) on the PATH:

```
internal/store/testdata/contract/regenerate.sh ../Scribo
```

The script builds Scribo, creates an empty database with a table of its own (Scribo never creates a database or a data table), runs `scribo upsert` once, which creates `tool_runs` with Scribo's DDL and writes its run, and dumps `tool_runs`. It runs Scribo in a user and UTS namespace whose hostname is `contract-fixture`, so the `host` column holds no real machine name.

Regenerate it when Scribo changes how it creates or writes `tool_runs`, and whenever `CONTRACT.md` changes version.

Last regenerated on 2026-12-06 from Scribo commit `7349b77`.
