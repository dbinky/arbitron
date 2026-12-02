#!/bin/sh
# halt-check.sh: finds a doer's halt markers in its reply, so a workflow stops
# instead of verifying a pass the doer said it could not finish. preamble.md:
# a line that BEGINS with `GAP:` or `DECISION:` halts the slice until a human
# answers.
#
#   halt-check.sh --from <node-key>
#
# stdin: the variable snapshot; the doer node's output is {"response": text}.
# stdout: {halt, gaps: [text], decisions: [text], reply, truncated}
#   Exactly as preamble.md says: the line starts with `GAP:` or `DECISION:`,
#   after at most one optional `- ` bullet. Anything else first (spaces, a
#   quote, another bullet, bold) is not the start of a line. Fences do not
#   hide a marker: the preamble forbids writing one at the start of a line,
#   quoted or not, unless it is meant, so a quoted marker halts (a human looks)
#   rather than a real one ever being missed. LF, CRLF and a lone CR all end
#   a line.
#   Output stays far below the script runner's 1 MiB stdout cap: each text is
#   cut to 500 characters and each list to its first 20 (truncated: true),
#   at most ~120 KB even when every character is JSON-escaped;
#   halt is decided before any cut.
#   reply is false when the node has no text reply: absent, blank, or an
#   object the engine parsed. The engine parses a reply that begins with a fenced JSON
#   block and DROPS any text after the closing fence, a GAP: line included,
#   so that fails closed: halt, with one gap saying why. Doer prompts never
#   ask for JSON.
#
# Uses no jq builtin newer than jq 1.6 (only tested on 1.8.1). Exit 2: bad input (nothing printed).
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
  # Strip spaces and tabs at both ends, in one linear scan each way.
  def strip: explode as $e | ($e | length) as $n
    | ([range(0; $n) | select($e[.] != 32 and $e[.] != 9)] | first // $n) as $a
    | ([range($n - 1; $a - 1; -1) | select($e[.] != 32 and $e[.] != 9)] | first // ($a - 1)) as $b
    | $e[$a:$b + 1] | implode;
  def marker: (if startswith("- ") then .[2:] else . end)
    | if startswith("GAP:") then {k: "GAP", t: (.[4:] | strip)}
      elif startswith("DECISION:") then {k: "DECISION", t: (.[9:] | strip)}
      else empty end;
  .[$from] as $n
  | if ($n | type) != "object" or ($n.response | type) != "string"
       or ($n.response | explode | all(. == 32 or . == 9 or . == 10 or . == 13))
    then {halt: true, gaps: ["the doer node has no text reply to check for GAP: or DECISION: lines"],
          decisions: [], reply: false, truncated: false}
    else
      [$n.response | split("\r\n") | join("\n") | split("\r") | join("\n") | split("\n")[] | marker] as $m
      | [$m[] | select(.k == "GAP") | .t] as $g
      | [$m[] | select(.k == "DECISION") | .t] as $d
      | {halt: (($m | length) > 0),
         gaps: [$g[:20][] | .[:500]],
         decisions: [$d[:20][] | .[:500]],
         reply: true,
         truncated: (($g + $d | length) > 0 and (($g | length) > 20 or ($d | length) > 20
                     or ([$g[], $d[] | length > 500] | any)))}
    end'
