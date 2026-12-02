#!/bin/sh
# verdict-file.sh: carries a judge agent's verdict into the workflow. Agent
# nodes do not enforce an output schema, so a judge writes its verdict to a
# file and this script reads it back, strictly, as a script node's output.
#
#   verdict-file.sh prepare --name <name>
#   verdict-file.sh read --name <name> --kind review|tamper
#
# stdin: the variable snapshot; only workspace (absolute) is read.
# The file is <workspace>/arb/verdicts/<name>.json; name is [a-z0-9-]+.
#
# PREPARE runs right before the judge, after every doer of the pass has
# finished: it removes whatever is at the path (a doer shares the workspace
# and could have planted a verdict, a directory or a symlink there) and
# prints {path}. The judge's prompt names that path.
#
# READ prints the verdict, rebuilt from known fields only:
#   review  {verdict: approve|changes|invalid, must_fix_count, must_fix:
#           [{title, file, detail}]}. must_fix must be an array (an absent
#           or non-array value is invalid); approve needs it empty;
#           changes needs at least one item; every item needs a title.
#   tamper  {verdict: ruled|invalid, rulings: [{id, legitimate}]}, the input
#           gates.sh --record-judge takes (--judge-key this node). Ids are
#           unique: two rulings on one finding are invalid.
# A missing file, a symlink, more than 1 MiB, invalid JSON or any shape
# violation reads as {verdict: "invalid"} (exit 0), so a workflow routes it
# like a failed judge and never like an approval.
#
# Exit 2: bad input (nothing printed).
set -eu
die() { echo "verdict-file: $*" >&2; exit 2; }
MODE="" NAME="" KIND=""
while [ $# -gt 0 ]; do
  case "$1" in
    prepare|read) [ -z "$MODE" ] || die "one mode only"; MODE="$1" ;;
    --name) [ $# -ge 2 ] || die "--name needs a value"; NAME="$2"; shift ;;
    --kind) [ $# -ge 2 ] || die "--kind needs a value"; KIND="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$MODE" ] || die "mode prepare or read required"
printf '%s\n' "$NAME" | grep -qE '^[a-z0-9][a-z0-9-]{0,63}$' || die "--name must match [a-z0-9-]+"
if [ "$MODE" = read ]; then
  case "$KIND" in review|tamper) ;; *) die "--kind must be review or tamper" ;; esac
fi
WS="$(jq -r '.workspace // "" | tostring' 2>/dev/null)" || die "stdin is not JSON"
case "$WS" in /?*) ;; *) die "workspace must be an absolute path" ;; esac
WS="${WS%/}"
DIR="$WS/arb/verdicts"
F="$DIR/$NAME.json"

if [ "$MODE" = prepare ]; then
  mkdir -p "$WS/arb"
  { [ ! -L "$WS/arb" ] && [ ! -L "$DIR" ]; } || die "a symlink stands in the verdict path"
  mkdir -p "$DIR"
  rm -rf -- "$F"
  [ ! -e "$F" ] && [ ! -L "$F" ] || die "cannot clear $F"
  jq -n --arg p "$F" '{path: $p}'
  exit 0
fi

invalid() {
  if [ "$KIND" = review ]; then jq -n '{verdict: "invalid", must_fix_count: 0, must_fix: []}'
  else jq -n '{verdict: "invalid", rulings: []}'; fi
  exit 0
}
{ [ ! -L "$WS/arb" ] && [ ! -L "$DIR" ] && [ ! -L "$F" ] && [ -f "$F" ]; } || invalid
[ "$(wc -c < "$F")" -le 1048576 ] || invalid

# shellcheck disable=SC2016 # jq variables, not shell ones
if [ "$KIND" = review ]; then
  FILTER='
    if type != "object" or (.must_fix | type) != "array" then error("shape") else . end
    | .must_fix as $m
    | [ $m[] | if type == "object" and (.title | type) == "string" and (.title | length) > 0
               then {title, file: ((.file // "") | tostring), detail: ((.detail // "") | tostring)}
               else error("item") end ] as $items
    | if .verdict == "approve" and ($items | length) == 0 then {verdict: "approve", must_fix_count: 0, must_fix: []}
      elif .verdict == "changes" and ($items | length) > 0 then {verdict: "changes", must_fix_count: ($items | length), must_fix: $items}
      else error("verdict") end'
else
  FILTER='
    if type != "object" or (.rulings | type) != "array" then error("shape") else . end
    | {verdict: "ruled", rulings: [ .rulings[]
        | if type == "object" and (.id | type) == "string" and (.id | length) > 0 and (.legitimate | type) == "boolean"
          then {id, legitimate} else error("ruling") end ]}
    | if (.rulings | map(.id) | unique | length) != (.rulings | length) then error("duplicate") else . end'
fi
jq -e "$FILTER" "$F" 2>/dev/null || invalid
