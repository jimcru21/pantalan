#!/usr/bin/env bash
set -euo pipefail

script=$(cd "$(dirname "$0")" && pwd)/changed-paths.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

export GIT_AUTHOR_NAME=CI GIT_AUTHOR_EMAIL=ci@example.com
export GIT_COMMITTER_NAME=$GIT_AUTHOR_NAME GIT_COMMITTER_EMAIL=$GIT_AUTHOR_EMAIL

git init -q -b main "$work/origin"
cd "$work/origin"
touch moved.go deleted.go
git add .
git commit -qm before
before=$(git rev-parse HEAD)
git switch -qc topic
printf 'docs\n' > pr.md
git add .
git commit -qm topic
git switch -q main
mkdir -p docs
git mv moved.go docs/moved.md
git rm -q deleted.go
git commit -qm 'rename and delete'
odd=$'docs/line\nbreak.md'
touch "$odd"
git add .
git commit -qm 'second pushed commit'
main=$(git rev-parse HEAD)
git switch -qc pr
git merge -q --no-ff -m 'synthetic PR merge' topic

git clone -q --depth=2 --branch pr "file://$work/origin" "$work/pr"
cd "$work/pr"
printf '%s\0' pr.md > "$work/expected"
bash "$script" pull_request refs/pull/1/merge "$main" > "$work/actual"
cmp "$work/expected" "$work/actual"

# An event base that cannot be verified against the shallow merge is uncertain.
if bash "$script" pull_request refs/pull/1/merge "$before" > "$work/actual"; then
  echo 'accepted an unverified PR base' >&2
  exit 1
fi
test ! -s "$work/actual"

git clone -q --depth=1 --branch main "file://$work/origin" "$work/push"
cd "$work/push"
printf '%s\0' deleted.go "$odd" docs/moved.md moved.go > "$work/expected"
bash "$script" push refs/heads/main "$before" > "$work/actual"
cmp "$work/expected" "$work/actual"

for base in '' 0000000000000000000000000000000000000000 ffffffffffffffffffffffffffffffffffffffff; do
  if bash "$script" push refs/heads/main "$base" > "$work/actual"; then
    echo "accepted an unavailable push base: $base" >&2
    exit 1
  fi
  test ! -s "$work/actual"
done

# A reused Release workflow sees the original tag-push event, not workflow_call.
if bash "$script" push refs/tags/v1.2.3 "$before" > "$work/actual"; then
  echo 'compared a Release tag' >&2
  exit 1
fi
test ! -s "$work/actual"
