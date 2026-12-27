#!/usr/bin/env bash
set -euo pipefail

# Read a complete git diff --name-only --no-renames -z stream on stdin.
# Failure tells the workflow to run every suite.
declare -A needed=()
require() {
  local suite
  for suite; do needed[$suite]=1; done
}

seen=
while IFS= read -r -d '' path; do
  [[ -n $path ]] || exit 1
  seen=1
  case "$path" in
    docs/*|*.md|.github/dependabot.yml|.env.example|compose.yaml|dev/air.toml)
      ;;
    .github/scripts/changed-paths.test.sh|.github/scripts/test-classify-changes.sh|dev/entrypoint.sh)
      require shell
      ;;
    dev/setup-vps.sh)
      require shell installer
      ;;
    dev/Dockerfile)
      require installer
      ;;
    deploy/installtest/*)
      require go installer
      ;;
    deploy/release.sh)
      require go shell installer
      ;;
    deploy/install.sh)
      # Also embedded in the binary for Node setup and upgrades.
      require build go installer shell smoke
      ;;
    cmd/*_test.go|internal/*_test.go|deploy/*_test.go|web/*_test.go|internal/*/testdata/*)
      require go
      ;;
    cmd/*|internal/*|deploy/*.go|web/embed.go|web/dist/*|go.mod|go.sum)
      require api build go installer smoke
      ;;
    tygo.yaml)
      require api
      ;;
    web/app/src/api/generated/*)
      require api dashboard smoke
      ;;
    web/app/src/*.test.ts|web/app/src/*.test.tsx|web/app/src/test/*|\
    web/app/.prettierignore|web/app/.prettierrc.json|web/app/components.json|web/app/eslint.config.js)
      require dashboard
      ;;
    web/app/src/*.ts|web/app/src/*.tsx|web/app/src/*.css|web/app/src/*.svg|web/app/src/*.txt|web/app/src/*.woff2|web/app/e2e/*|\
    web/app/.nvmrc|web/app/index.html|web/app/package-lock.json|web/app/package.json|web/app/playwright.config.ts|web/app/tsconfig.json|web/app/vite.config.ts)
      require dashboard smoke
      ;;
    *)
      exit 1
      ;;
  esac
done

# The last read leaves a partial path on truncated input.
[[ $seen && ! $path ]] || exit 1
suites=
for suite in api build dashboard go installer shell smoke; do
  if [[ ${needed[$suite]:-} ]]; then suites+="\"$suite\","; fi
done
printf '[%s]\n' "${suites%,}"
