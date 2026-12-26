#!/bin/bash
# docs-paths.sh <base> <head>: classify the change from the merge-base of
# <base> and <head> to <head> by documentation paths: anything under docs/
# (designs, specs, images, the orchestrator's books) and markdown files at the
# repository root (README.md, AGENTS.md, ...). Nothing in the test suite reads
# or embeds these, so CI skips the suite when a pull request touches only them.
# Images or markdown elsewhere (dashboard assets, sample prompts) are code.
# The orchestrator workflow export under docs/state/orchestrator/arbitron-export/
# is code: the samples are generated from it and the drift test reads it.
# Prints one word:
#   only    every changed path is documentation
#   mixed   some are, some are not
#   none    no changed path is documentation
#   empty   nothing changed
# No rename detection (a move counts both of its paths) and NUL-delimited
# names (none is quoted or split). Any git error exits 2 and prints no verdict,
# so a caller can fail closed.
set -euo pipefail
[ $# -eq 2 ] || { echo "usage: docs-paths.sh <base> <head>" >&2; exit 2; }
mb="$(git merge-base "$1" "$2" 2>/dev/null)" || { echo "docs-paths: no merge base" >&2; exit 2; }
names="$(mktemp)"
trap 'rm -f "$names"' EXIT
git -c core.quotePath=false diff --no-renames --name-only -z "$mb" "$2" > "$names" \
  || { echo "docs-paths: git diff failed" >&2; exit 2; }
docs=0 other=0
while IFS= read -r -d '' p; do
  [ -n "$p" ] || continue
  case "$p" in
    docs/state/orchestrator/arbitron-export/*) other=$((other + 1)) ;;
    docs/*) docs=$((docs + 1)) ;;
    */*) other=$((other + 1)) ;;
    *.md) docs=$((docs + 1)) ;;
    *) other=$((other + 1)) ;;
  esac
done < "$names"
if [ $((docs + other)) -eq 0 ]; then echo empty
elif [ "$other" -eq 0 ]; then echo only
elif [ "$docs" -eq 0 ]; then echo none
else echo mixed
fi
