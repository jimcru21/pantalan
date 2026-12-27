#!/usr/bin/env bash
set -euo pipefail

scripts=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/runner"

# Run the workflow's actual classifier step against shallow local checkouts.
awk '
  /^      - id: diff$/ { step = 1 }
  step && /^        run: \|$/ { body = 1; next }
  body && /^          / { print substr($0, 11); next }
  body && NF { exit }
' "$scripts/../workflows/ci.yml" > "$work/classify"

full='["api","build","dashboard","go","installer","shell","smoke"]'
expect() {
  local expected=$1 event=$2 ref=$3 base=$4 checkout=${5:-success}
  : > "$work/output"
  GITHUB_EVENT_NAME=$event GITHUB_REF=$ref BASE=$base CHECKOUT=$checkout \
    RUNNER_TEMP=$work/runner GITHUB_OUTPUT=$work/output bash -eo pipefail "$work/classify"
  if [[ $(<"$work/output") != "suites=$expected" ]]; then
    printf 'Expected %s for %s %s at %s, got %s\n' \
      "$expected" "$event" "$ref" "$base" "$(<"$work/output")" >&2
    exit 1
  fi
}

export GIT_AUTHOR_NAME=CI GIT_AUTHOR_EMAIL=ci@example.com
export GIT_COMMITTER_NAME=$GIT_AUTHOR_NAME GIT_COMMITTER_EMAIL=$GIT_AUTHOR_EMAIL

git init -q -b main "$work/origin"
cd "$work/origin"
mkdir -p internal
touch internal/moved.go internal/deleted_test.go
mkdir -p .github/scripts
cp "$scripts/classify-changes.sh" .github/scripts/
git add .
git commit -qm before
before=$(git rev-parse HEAD)
git switch -qc topic
printf 'docs\n' > pr.md
git add .
git commit -qm topic
git switch -q main
mkdir -p docs
git mv internal/moved.go docs/moved.md
git rm -q internal/deleted_test.go
git commit -qm 'rename and delete'
odd=$'docs/line\nbreak.md'
touch "$odd"
git add .
git commit -qm 'second pushed commit'
main=$(git rev-parse HEAD)
git switch -qc pr
git merge -q --no-ff -m 'synthetic PR merge' topic

# Changing either helper path forces full CI, even if its new code would
# report docs-only changes. The workflow must not run the changed helper.
for helper in changed-paths classify-changes; do
  git -C "$work/origin" switch -qc "$helper" "$main"
  helper_path=".github/scripts/$helper.sh"
  {
    printf '%s\n' 'touch helper-ran'
    if [[ $helper == changed-paths ]]; then
      printf '%s\n' 'printf "pr.md\0"'
    else
      printf '%s\n' 'echo "[]"'
    fi
  } > "$work/origin/$helper_path"
  git -C "$work/origin" add "$helper_path"
  git -C "$work/origin" commit -qm "change $helper"
  git clone -q --depth=1 --branch "$helper" "file://$work/origin" "$work/$helper"
  cd "$work/$helper"
  expect "$full" push refs/heads/main "$main"
  test ! -e helper-ran
done

git clone -q --depth=2 --branch pr "file://$work/origin" "$work/pr"
cd "$work/pr"
expect '[]' pull_request refs/pull/1/merge "$main"
expect "$full" pull_request refs/pull/1/merge "$before"
expect "$full" pull_request refs/pull/1/merge "$main" failure

# A push spanning two commits must include the earlier rename and deletion.
git clone -q --depth=1 --branch main "file://$work/origin" "$work/push"
cd "$work/push"
expect '["api","build","go","installer","smoke"]' push refs/heads/main "$before"
expect '[]' push refs/heads/main "$(git -C "$work/origin" rev-parse main^)"
expect "$full" push refs/heads/main "$main"
for base in '' 0000000000000000000000000000000000000000 ffffffffffffffffffffffffffffffffffffffff; do
  expect "$full" push refs/heads/main "$base"
done

# A reused Release workflow sees the original tag-push event, not workflow_call.
expect "$full" push refs/tags/v1.2.3 "$(git -C "$work/origin" rev-parse main^)"

# An unchanged classifier still identifies Dashboard-only changes. A
# newline in a path outside the allowlist must not disappear in the scan.
cd "$work/origin"
git switch -qc dashboard "$main"
mkdir -p web/app/src
touch web/app/src/status.ts
git add .
git commit -qm dashboard
expect '["dashboard","smoke"]' push refs/heads/main "$main"
touch $'unknown\nREADME.md\nother'
git add .
git commit -qm 'add a non-Dashboard file'
expect "$full" push refs/heads/main "$main"
