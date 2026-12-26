#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cd "$repo"
git init -q
mkdir -p "$(git rev-parse --git-path hooks)"
cp "$root/.github/pre-commit" "$(git rev-parse --git-path hooks)"
cp "$root/.gitleaks.toml" .

record() { git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false commit -q "$@" 2>&1; }
fail() {
  echo "self-test: $1"
  exit 1
}

decoy=$(echo decoy | git hash-object --stdin)

grep -q "$(grep -o 'gitleaks/v8@v[0-9.]*' "$root/.github/pre-commit")" "$root/.github/workflows/ci.yml" ||
  fail "the hook and the CI name different versions of gitleaks"

echo 'credential_env = "NCBI_API_KEY"' >colligo.toml
echo '"accession": "homo_sapiens-116", "Homo_sapiens.GRCh38.116.gtf.gz"' >release.json
git add .
record -m clean >/dev/null || fail "a commit without a key is refused"

for leak in "token = \"ghp_${decoy:0:36}\"" "\"accession\": \"$decoy\"" "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/esearch.fcgi?api_key=$decoy&db=gds"; do
  echo "$leak" >notes.txt
  git add notes.txt
  if out=$(record -m key); then fail "a commit with a key goes through: $leak"; fi
  [[ $out == *notes.txt* ]] || fail "the refusal does not name the file: $out"
  [[ $out != *"${decoy:0:36}"* ]] || fail "the refusal shows the key"
done

git rm -q --cached notes.txt
echo 'rate_limit = 3' >>colligo.toml
record -a -m unstaged >/dev/null || fail "a key in a file outside the commit refuses it"

if out=$(PATH=/usr/bin:/bin GOPATH=$repo GOTOOLCHAIN=local record --allow-empty -m missing); then fail "a commit goes through without gitleaks"; fi
[[ $out == *"go install"* ]] || fail "the refusal does not say how to install gitleaks: $out"

echo "self-test: ok"
