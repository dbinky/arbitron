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
#   A marker begins its line, after optional spaces and one list bullet
#   (-, *, +), quote (>) or number (1. / 1)), optionally in bold (**GAP:**).
#   Upper case and the colon are required. Lines inside a CLOSED ``` or ~~~
#   fence are quotes and never halt; an unclosed fence hides nothing. CRLF is
#   accepted. reply is false when the node has no text reply (absent, or an
#   object the engine parsed): nothing to read, so no halt; the gates still
#   judge the commit.
#
# Exit 2: bad input (nothing printed).
set -eu
die() { echo "halt-check: $*" >&2; exit 2; }
FROM=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) [ $# -ge 2 ] || die "--from needs a node key"; FROM="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
printf '%s\n' "$FROM" | grep -qE '^[A-Za-z0-9_-]+$' || die "--from must be a node key ([A-Za-z0-9_-]+)"
IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"

# shellcheck disable=SC2016 # jq variables, not shell ones
printf '%s' "$IN" | jq -c --arg from "$FROM" '
  def marker: capture("^\\s*(?:(?:[-*+]|>|[0-9]+[.)])\\s*)?(?:\\*\\*)?(?<k>GAP|DECISION):(?:\\*\\*)?\\s*(?<t>.*?)\\s*$");
  def fence: capture("^\\s*(?<f>```|~~~)") | .f;
  .[$from] as $n
  | if ($n | type) != "object" or ($n.response | type) != "string"
    then {halt: false, gaps: [], decisions: [], reply: false}
    else
      reduce ($n.response | split("\n")[] | sub("\r$"; "")) as $l
        ({open: null, held: [], out: []};
         ($l | [fence][0]) as $f
         | if .open == null then
             if $f != null then .open = $f | .held = []
             else .out += [$l | [marker][0] // empty] end
           elif $f == .open then .open = null | .held = []
           else .held += [$l | [marker][0] // empty] end)
      | (.out + (if .open != null then .held else [] end)) as $m
      | {halt: (($m | length) > 0),
         gaps: [$m[] | select(.k == "GAP") | .t],
         decisions: [$m[] | select(.k == "DECISION") | .t],
         reply: true}
    end'
