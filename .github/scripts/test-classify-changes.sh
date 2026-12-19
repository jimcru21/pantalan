#!/usr/bin/env bash
set -euo pipefail

classifier=$(dirname "$0")/classify-changes.sh

expect() {
  local expected=$1 actual
  shift
  actual=$(printf '%s\0' "$@" | bash "$classifier")
  if [[ $actual != "$expected" ]]; then
    printf 'Expected %s, got %s for %q\n' "$expected" "$actual" "$*" >&2
    exit 1
  fi
}

expect docs docs/logo.svg README.md
expect dashboard web/app/src/overview/NodeHealth.tsx
expect dashboard web/app/e2e/auth.spec.ts docs/logo.svg web/app/package-lock.json
expect full README.md web/app/src/overview/NodeHealth.tsx internal/dashboard/dashboard.go
expect full web/app/src/overview/NodeHealth.tsx deploy/install.sh
expect full web/app/src/overview/NodeHealth.tsx web/embed.go
expect full web/app/src/overview/NodeHealth.tsx .github/workflows/ci.yml
expect full web/app/src/overview/NodeHealth.tsx web/app/unknown.conf
expect full web/app/src/unknown.go
expect full web/app/src/overview/NodeHealth.tsx $'unknown\nREADME.md\nother'

# An empty diff or incomplete path record cannot prove a skippable change.
[[ $(bash "$classifier" </dev/null) == full ]]
[[ $(printf 'README.md\0web/app/package.json' | bash "$classifier") == full ]]
