#!/usr/bin/env bash
set -euo pipefail

jar=$(realpath "${1:?usage: spec/check.sh <path to tla2tools.jar>}")
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

defences=$(grep -o 'On("[A-Za-z]*")' resume.tla | sed 's/On("\(.*\)")/\1/' | sort -u)
mutants=$(find mutants -name '*.cfg' -printf '%f\n' | sed 's/\.cfg$//' | sort)
if [[ $defences != "$mutants" ]]; then
  echo "every defence of resume.tla needs spec/mutants/<Defence>.cfg, and every mutant a defence:"
  diff <(echo "$defences") <(echo "$mutants") || true
  exit 1
fi

tlc() {
  local cfg=$1 out=$2
  java -XX:+UseParallelGC -cp "$jar" tlc2.TLC -workers auto \
    -metadir "$work/$(basename "$cfg" .cfg)" -config "$cfg" resume.tla >"$out" 2>&1
}

distinct() { grep -Eo '[0-9]+ distinct states found' "$1" | tail -1 | cut -d' ' -f1; }
elapsed() { grep -Eo 'Finished in ([0-9]+min )?[0-9]+s' "$1" | tail -1 | sed 's/Finished in //'; }

out="$work/model.out"
status=0
tlc resume.cfg "$out" || status=$?
if [[ $status -ne 0 ]] || ! grep -q 'Model checking completed. No error has been found.' "$out"; then
  cat "$out"
  echo "model: TLC exited $status; the protocol violates a property"
  exit 1
fi
depth=$(grep -Eo 'depth of the complete state graph search is [0-9]+' "$out" | grep -Eo '[0-9]+$')
echo "model: no error, $(distinct "$out") distinct states, depth $depth, $(elapsed "$out")"

for run in "liveness:a cooperative run does not always reach done" \
  "progress:a run whose every cut verified a new group gives up or does not reach done" \
  "failing:a run after a file was abandoned does not reach done"; do
  name=${run%%:*}
  out="$work/$name.out"
  status=0
  tlc "$name.cfg" "$out" || status=$?
  if [[ $status -ne 0 ]] || ! grep -q 'Model checking completed. No error has been found.' "$out"; then
    cat "$out"
    echo "$name: TLC exited $status; ${run#*:}"
    exit 1
  fi
  echo "$name: no error, $(distinct "$out") distinct states, $(elapsed "$out")"
done

failed=0
for defence in $mutants; do
  cfg="mutants/$defence.cfg"
  target=$(awk '$1 == "INVARIANT" || $1 == "PROPERTY" { print $2 }' "$cfg")
  out="$work/$defence.out"
  status=0
  tlc "$cfg" "$out" || status=$?
  if grep -Eq "^Error: (Invariant|Action property) $target is violated\.$" "$out" ||
    grep -Eq '^Error: Temporal properties were violated\.$' "$out"; then
    trace=$(grep -Ec '^State [0-9]+:' "$out")
    echo "mutant $defence: $target violated, trace of $trace states, $(distinct "$out") distinct states, $(elapsed "$out")"
  else
    grep -E '^Error' "$out" || true
    echo "mutant $defence: TLC exited $status without violating $target"
    failed=1
  fi
done
exit $failed
