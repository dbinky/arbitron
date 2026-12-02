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
# The LAST ```json block is the verdict. No block, invalid JSON, a duplicate
# key at any depth, a reply over 1 MiB, no python3 (needed for the duplicate
# check) or any shape violation reads as {verdict: "invalid"} (exit 0), so a
# workflow routes it like a failed judge and never like an approval.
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

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cat > "$TMP/in"
jq -e 'type == "object"' "$TMP/in" >/dev/null 2>&1 || die "stdin is not a JSON object"

invalid() {
  [ -z "${1:-}" ] || echo "judge-verdict: invalid: $1" >&2
  if [ "$KIND" = review ]; then jq -n '{verdict: "invalid", must_fix_count: 0, must_fix: []}'
  else jq -n '{verdict: "invalid", rulings: []}'; fi
  exit 0
}

jq -j --arg k "$FROM" '.[$k] | if type == "object" and (.response | type) == "string" then .response else error("no text reply") end' \
  "$TMP/in" > "$TMP/reply" 2>/dev/null || invalid "node '$FROM' has no text reply"
[ "$(wc -c < "$TMP/reply")" -le 1048576 ] || invalid "the reply is over 1 MiB"
command -v python3 >/dev/null 2>&1 || invalid "python3 is required for the duplicate-key check"

# The last ```json block, parsed with duplicate keys refused, printed as JSON.
# shellcheck disable=SC2016 # a Python program, not shell
python3 -I -c '
import json, re, sys
text = open(sys.argv[1], encoding="utf-8", errors="strict").read()
blocks = re.findall(r"^```json[ \t]*\n(.*?)^```[ \t]*$", text, re.S | re.M)
if not blocks:
    sys.exit("no fenced json block")
def no_dups(pairs):
    keys = [k for k, _ in pairs]
    if len(keys) != len(set(keys)):
        raise ValueError("duplicate key")
    return dict(pairs)
print(json.dumps(json.loads(blocks[-1], object_pairs_hook=no_dups)))
' "$TMP/reply" > "$TMP/block" 2> "$TMP/err" || invalid "$(tail -n 1 "$TMP/err")"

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
jq -e "$FILTER" "$TMP/block" 2>/dev/null || invalid "the verdict does not match the $KIND schema"
