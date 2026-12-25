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

mkdir "$work/links"
cd "$work/links"
sqlite3 links.db "CREATE TABLE rnaseq_qc (sample TEXT, mapped INTEGER, assigned INTEGER, UNIQUE(sample));
CREATE TABLE study_qc (study TEXT, mapped INTEGER, UNIQUE(study))"
printf '[[rule]]\ntable = "rnaseq_qc"\ncheck = "mapped in [0, 100]"\n' > scribo.rules.toml
echo one > one.txt
echo two > two.txt
cat > write.sh <<'WRITE'
set -eu
hostname contract-fixture
write() { ../scribo upsert --db links.db --table "$@"; }
write rnaseq_qc --key sample=S1 --input one.txt mapped=80 assigned=40
write rnaseq_qc --key sample=S1 --input two.txt mapped=90
write rnaseq_qc --key sample=S2 --input one.txt --input two.txt mapped=70
write study_qc --key study=demo --input-result rnaseq_qc:sample=S1 mapped=90
code=0
write rnaseq_qc --key sample=S2 --input one.txt mapped=101 || code=$?
test "$code" -eq 3
WRITE
unshare -r -u sh write.sh
sqlite3 links.db ".dump tool_runs result_inputs input_signals rnaseq_qc% study_qc%" > "$here/scribo_links.sql"
