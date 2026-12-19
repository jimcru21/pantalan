#!/usr/bin/env bash
# On success, stdout is the complete NUL-separated list. Any failure means full CI.
set -euo pipefail

base=$3
[[ $base =~ ^[0-9a-f]{40}$ && $base != 0000000000000000000000000000000000000000 ]] || exit 1

case "$1:$2" in
  pull_request:refs/pull/*/merge)
    # The event base is the synthetic merge's first parent, hence its merge base.
    # A shallow checkout can't prove another merge base is complete.
    [[ $(git rev-parse --verify HEAD^1) == "$base" ]] || exit 1
    ;;
  push:refs/heads/main)
    # Compare the event endpoints, not HEAD's parent: a push can span commits.
    if ! git cat-file -e "$base^{commit}" 2>/dev/null; then
      timeout 20s git fetch --no-tags --no-recurse-submodules --depth=1 origin "$base" >&2
    fi
    ;;
  *) exit 1 ;;
esac

# Treat moves as deletion plus addition so both paths reach the classifier.
git diff --no-renames --name-only -z "$base" HEAD --
