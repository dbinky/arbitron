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
#   quote, another bullet, bold) is not the start of a line. Lines inside a
#   CLOSED fence are quotes and never halt: a fence opens with 3+ backticks or
#   tildes (up to 3 spaces of indent; a backtick opener's info string has no
#   backtick, so inline code is not a fence) and closes only with a line of
#   the same character, at least as long, and nothing else after it; an
#   unclosed fence hides nothing. CRLF is accepted. reply is false when the node has no text reply (absent, or an
#   object the engine parsed): nothing to read, so no halt; the gates still
#   judge the commit.
#
# Exit 2: bad input (nothing printed).
set -eu
die() { echo "halt-check: $*" >&2; exit 2; }
FROM=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) [ $# -ge 2 ] || die "--from needs a node key"; [ -z "$FROM" ] || die "--from given twice"
            FROM="$2"; shift ;;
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
  def marker: capture("^(?:- )?(?<k>GAP|DECISION):\\s*(?<t>.*?)\\s*$");
  # An opening fence: its run of ``` (no backtick after it) or ~~~.
  def opener: capture("^ {0,3}(?<f>`{3,}(?=[^`]*$)|~{3,})") | .f;
  # Closes the fence $o: a bare run of the same character, at least as long.
  # Lengths are compared, never put in a regex (a huge run would overflow it).
  def closes($o): ([capture("^ {0,3}(?<c>`+|~+)[ \\t]*$") | .c][0]) as $c
                  | $c != null and $c[0:1] == $o[0:1] and ($c | length) >= ($o | length);
  .[$from] as $n
  | if ($n | type) != "object" or ($n.response | type) != "string"
    then {halt: false, gaps: [], decisions: [], reply: false}
    else
      reduce ($n.response | split("\n")[] | sub("\r$"; "")) as $l
        ({open: null, held: [], out: []};
         if .open == null then
           ($l | [opener][0]) as $f
           | if $f != null then .open = $f | .held = []
             else .out += [$l | [marker][0] // empty] end
         elif (.open as $o | $l | closes($o)) then .open = null | .held = []
         else .held += [$l | [marker][0] // empty] end)
      | (.out + (if .open != null then .held else [] end)) as $m
      | {halt: (($m | length) > 0),
         gaps: [$m[] | select(.k == "GAP") | .t],
         decisions: [$m[] | select(.k == "DECISION") | .t],
         reply: true}
    end'
