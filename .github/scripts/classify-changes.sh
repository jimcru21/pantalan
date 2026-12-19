#!/usr/bin/env bash
set -euo pipefail

# Read a complete git diff --name-only --no-renames -z stream on stdin.
class=
while IFS= read -r -d '' path; do
  case "$path" in
    docs/*|*.md)
      class=${class:-docs}
      ;;
    web/app/src/*.ts|web/app/src/*.tsx|web/app/src/*.css|web/app/src/*.svg|web/app/src/*.txt|web/app/src/*.woff2|web/app/e2e/*.ts|\
    web/app/.nvmrc|web/app/.prettierignore|web/app/.prettierrc.json|web/app/components.json|web/app/eslint.config.js|\
    web/app/index.html|web/app/package-lock.json|web/app/package.json|web/app/playwright.config.ts|web/app/tsconfig.json|web/app/vite.config.ts)
      class=dashboard
      ;;
    *)
      echo full
      exit 0
      ;;
  esac
done

# The last read leaves a partial path on truncated input.
if [[ -n $path ]]; then
  class=full
fi
printf '%s\n' "${class:-full}"
