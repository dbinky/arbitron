#!/bin/bash
# books-paths.sh <base> <head>: classify the change from the merge-base of
# <base> and <head> to <head> by the orchestrator's books (docs/state,
# docs/decision-requests, docs/decisions). Prints one word:
#   only    every changed path is in the books
#   mixed   some are, some are not
#   none    no changed path is in the books
#   empty   nothing changed
# No rename detection (a move counts both of its paths) and NUL-delimited
# names (none is quoted or split). Any git error exits 2 and prints no verdict,
# so a caller can fail closed.
#
# --commits: classify every path any commit in the range touched (a merge
# against each of its parents), not only the net diff, so a book change a
# later commit undoes still counts. CI uses this for fork pull requests.
set -euo pipefail
commits=0
if [ "${1:-}" = --commits ]; then commits=1; shift; fi
[ $# -eq 2 ] || { echo "usage: books-paths.sh [--commits] <base> <head>" >&2; exit 2; }
mb="$(git merge-base "$1" "$2" 2>/dev/null)" || { echo "books-paths: no merge base" >&2; exit 2; }
names="$(mktemp)"
trap 'rm -f "$names"' EXIT
if [ "$commits" = 1 ]; then
  git -c core.quotePath=false log -m --no-renames --name-only -z --format= "$mb..$2" > "$names" \
    || { echo "books-paths: git log failed" >&2; exit 2; }
else
  git -c core.quotePath=false diff --no-renames --name-only -z "$mb" "$2" > "$names" \
    || { echo "books-paths: git diff failed" >&2; exit 2; }
fi
books=0 other=0
while IFS= read -r -d '' p; do
  [ -n "$p" ] || continue   # git log -z separates commits with empty entries
  case "$p" in
    docs/state|docs/state/*|docs/decision-requests|docs/decision-requests/*|docs/decisions|docs/decisions/*) books=$((books + 1)) ;;
    *) other=$((other + 1)) ;;
  esac
done < "$names"
if [ $((books + other)) -eq 0 ]; then echo empty
elif [ "$other" -eq 0 ]; then echo only
elif [ "$books" -eq 0 ]; then echo none
else echo mixed
fi
