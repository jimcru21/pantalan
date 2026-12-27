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

expect '[]' docs/logo.svg README.md .github/pull_request_template.md
expect '[]' compose.yaml .env.example .github/dependabot.yml
expect '["shell"]' dev/entrypoint.sh
expect '["installer","shell"]' dev/setup-vps.sh
expect '["go","installer"]' deploy/installtest/install_test.go
expect '["go","installer","shell"]' deploy/release.sh
expect '["build","go","installer","shell","smoke"]' deploy/install.sh
expect '["go"]' internal/dashboard/dashboard_test.go internal/httpapi/testdata/catalog.json
expect '["api","build","go","installer","smoke"]' internal/store/sqlite/migrations/new.sql web/embed.go
expect '["api"]' tygo.yaml
expect '["dashboard"]' web/app/src/nodes.test.tsx web/app/src/test/render.tsx
expect '["dashboard","smoke"]' web/app/e2e/auth.spec.ts docs/logo.svg web/app/package-lock.json
expect '["api","dashboard","smoke"]' web/app/src/api/generated/types.ts
expect '["api","build","dashboard","go","installer","shell","smoke"]' \
  README.md web/app/src/overview/NodeHealth.tsx internal/dashboard/dashboard.go dev/entrypoint.sh

# An unknown path, empty diff or incomplete record cannot prove a skip.
reject() {
  if bash "$classifier"; then
    echo 'Expected classifier failure' >&2
    exit 1
  fi
}
for path in .github/workflows/ci.yml web/app/unknown.conf web/app/src/unknown.go $'unknown\nREADME.md\nother'; do
  printf '%s\0' README.md "$path" | reject
done
reject </dev/null
printf 'README.md\0web/app/package.json' | reject
