#!/bin/sh
# judge-verdict.sh: turns a judge agent's reply into a strict verdict a
# workflow can route on. Agent nodes do not enforce an output schema, so the
# judge ends its reply with one fenced ```json block, and this script reads
# that block from the judge node's OUTPUT in the variable snapshot.
#
#   judge-verdict.sh --from <node-key> --kind review|tamper
#
# WHY THE REPLY AND NOT A FILE. A doer shares the workspace and the user with
# the judge, and a process it leaves behind could rewrite any file after the
# judge wrote it. The node output lives in the engine's variable store, which
# no process can write.
#
# The reply must reach the script as text ({"response": "<text>"}): a reply
# the engine already parsed as pure JSON has lost its raw text (duplicate keys
# would already be resolved last-one-wins), so it is invalid. Prompts ask for
# prose followed by the block.
#
# Output, rebuilt from known fields only:
#   review  {verdict: approve|changes|invalid, must_fix_count, must_fix:
#           [{title, file, detail}]}. must_fix must be an array; approve needs
#           it empty, changes needs at least one item, every item a title.
#   tamper  {verdict: ruled|invalid, rulings: [{id, legitimate}]}, the input
#           gates.sh --record-judge takes (--judge-key this node). Ids are
#           unique.
# The LAST ```json fence is the verdict, and it must be closed (an earlier
# block never stands in for a broken last one). No block, invalid JSON, NaN
# or Infinity, a duplicate key at any depth, a reply over 1 MiB, no python3
# (needed for the duplicate check) or any shape violation reads as
# {verdict: "invalid"} (exit 0), so a workflow routes it like a failed judge
# and never like an approval. Nothing is written to disk.
#
# LIMITS. Only the judge authors its reply. A judge that replies with pure
# JSON shaped like the engine's text wrapper ({"response": ...}) is read as
# text; any ambiguity there is the judge's own, like any other verdict it
# writes. A doer process that outlives its node could equally rewrite the
# trusted root; that is DR-001's accepted residual risk, bounded by the doer
# harnesses' sandboxes, not something one script can close.
#
# Exit 2: bad input (nothing printed).
set -eu
die() { echo "judge-verdict: $*" >&2; exit 2; }
FROM="" KIND=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) [ $# -ge 2 ] || die "--from needs a node key"; FROM="$2"; shift ;;
    --kind) [ $# -ge 2 ] || die "--kind needs a value"; KIND="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
printf '%s\n' "$FROM" | grep -qE '^[A-Za-z0-9_-]+$' || die "--from must be a node key ([A-Za-z0-9_-]+)"
case "$KIND" in review|tamper) ;; *) die "--kind must be review or tamper" ;; esac

# Everything stays in pipes and process memory: no temporary file can be
# swapped between a check and its use.
IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"

invalid() {
  [ -z "${1:-}" ] || echo "judge-verdict: invalid: $1" >&2
  if [ "$KIND" = review ]; then jq -n '{verdict: "invalid", must_fix_count: 0, must_fix: []}'
  else jq -n '{verdict: "invalid", rulings: []}'; fi
  exit 0
}
command -v python3 >/dev/null 2>&1 || invalid "python3 is required for the duplicate-key check"

# The judge's text reply; its LAST ```json fence, which must be closed; parsed
# with duplicate keys and non-JSON constants (NaN, Infinity) refused.
# shellcheck disable=SC2016 # a Python program, not shell
BLOCK="$(printf '%s' "$IN" | python3 -I -c '
import json, re, sys
def fail(msg):
    sys.stderr.write("judge-verdict: invalid: " + msg + "\n")
    sys.exit(3)
node = json.loads(sys.stdin.read()).get(sys.argv[1])
if not isinstance(node, dict) or not isinstance(node.get("response"), str):
    fail("node " + repr(sys.argv[1]) + " has no text reply")
text = node["response"]
if len(text.encode("utf-8", "surrogatepass")) > 1048576:
    fail("the reply is over 1 MiB")
opens = list(re.finditer(r"^```json[ \t]*$", text, re.M))
if not opens:
    fail("no fenced json block")
rest = text[opens[-1].end():]
close = re.search(r"^```[ \t]*$", rest, re.M)
if not close:
    fail("the last json fence is not closed")
def no_dups(pairs):
    keys = [k for k, _ in pairs]
    if len(keys) != len(set(keys)):
        raise ValueError("duplicate key")
    return dict(pairs)
def no_const(c):
    raise ValueError("non-JSON constant " + c)
try:
    v = json.loads(rest[:close.start()], object_pairs_hook=no_dups, parse_constant=no_const)
except ValueError as e:
    fail(str(e))
print(json.dumps(v))
' "$FROM")" || invalid

if [ "$KIND" = review ]; then
  # shellcheck disable=SC2016 # jq variables, not shell ones
  FILTER='
    if type != "object" or (.must_fix | type) != "array" then error("shape") else . end
    | [ .must_fix[] | if type == "object" and (.title | type) == "string" and (.title | length) > 0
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
    | if (.rulings | map(.id) | unique | length) != (.rulings | length) then error("duplicate id") else . end'
fi
OUT="$(printf '%s' "$BLOCK" | jq -e "$FILTER" 2>/dev/null)" || invalid "the verdict does not match the $KIND schema"
printf '%s\n' "$OUT"
