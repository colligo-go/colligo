#!/bin/sh
set -eu
scribo_dir=${1:?usage: regenerate.sh <path to a Scribo checkout>}
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(cd "$scribo_dir" && go build -o "$work/scribo" .)
sqlite3 "$work/scribo.db" "CREATE TABLE contract_fixture (sample TEXT, value INTEGER, UNIQUE(sample))"
unshare -r -u sh -c "hostname contract-fixture && '$work/scribo' upsert --db '$work/scribo.db' --table contract_fixture --key sample=S1 value=1"
sqlite3 "$work/scribo.db" ".dump tool_runs" > "$here/scribo_tool_runs.sql"
