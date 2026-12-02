#!/bin/sh
# halt-check.sh: finds a doer's halt markers in its reply, so a workflow stops
# instead of verifying a pass the doer said it could not finish. preamble.md:
# a line that BEGINS with `GAP:` or `DECISION:` halts the slice until a human
# answers.
#
#   halt-check.sh --from <node-key>
#
# stdin: the variable snapshot; the doer node's output is {"response": text}.
# stdout: {halt, gaps: [text], decisions: [text], reply}
#   Exactly as preamble.md says: the line starts with `GAP:` or `DECISION:`,
#   after at most one optional `- ` bullet. Anything else first (spaces, a
#   quote, another bullet, bold) is not the start of a line. Fences do not
#   hide a marker: the preamble forbids writing one at the start of a line,
#   quoted or not, unless it is meant, so a quoted marker halts (a human looks)
#   rather than a real one ever being missed. CRLF is accepted.
#   reply is false when the node has no text reply (absent, or an object the
#   engine parsed): nothing to read, so no halt; the gates still judge the
#   commit.
#
# Needs jq 1.7.1+ (trim). Exit 2: bad input (nothing printed).
set -eu
die() { echo "halt-check: $*" >&2; exit 2; }
FROM="" SEEN=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) [ $# -ge 2 ] || die "--from needs a node key"; [ -z "$SEEN" ] || die "--from given twice"
            SEEN=1; FROM="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
case "$FROM" in ""|*[!A-Za-z0-9_-]*) die "--from must be a node key ([A-Za-z0-9_-]+)" ;; esac
# A NUL would be dropped by the command substitution; turned into U+0001, a
# control character JSON never allows raw, it fails the parse below instead.
IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

# shellcheck disable=SC2016 # jq variables, not shell ones
printf '%s' "$IN" | jq -c --arg from "$FROM" '
  # No regular expressions on reply lines: a long run would exhaust the
  # backtracking limit and the workflow would get no verdict. Plain string
  # scans only.
  def marker: (if startswith("- ") then .[2:] else . end)
    | if startswith("GAP:") then {k: "GAP", t: (.[4:] | trim)}
      elif startswith("DECISION:") then {k: "DECISION", t: (.[9:] | trim)}
      else empty end;
  .[$from] as $n
  | if ($n | type) != "object" or ($n.response | type) != "string"
    then {halt: false, gaps: [], decisions: [], reply: false}
    else
      [$n.response | split("\n")[] | rtrimstr("\r") | marker] as $m
      | {halt: (($m | length) > 0),
         gaps: [$m[] | select(.k == "GAP") | .t],
         decisions: [$m[] | select(.k == "DECISION") | .t],
         reply: true}
    end'
