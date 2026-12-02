#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A doer halts its slice with a line that BEGINS with GAP: or DECISION:
# (preamble.md). The reply reaches the script as the agent node's output in the
# variable snapshot: {"response": "<text>"}.
setup() {
  arb_setup
  isolate_path
}

reply() { jq -nc --arg r "$1" '{workspace: "/w", fixer: {response: $r}}'; }
hc() { run_lib halt-check.sh "$1" --from fixer; }

@test "no marker: no halt" {
  hc "$(reply 'Done. Fixed the nil check and ran the tests.')"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = false ]
  [ "$(j '.gaps | length')" = 0 ]
  [ "$(j '.decisions | length')" = 0 ]
  [ "$(j .reply)" = true ]
}

@test "a GAP: line halts, with its text" {
  hc "$(reply 'Partly done.
GAP: the plan names no producer for RunnerLease.')"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0]')" = "the plan names no producer for RunnerLease." ]
}

@test "a DECISION: line halts, with its text" {
  hc "$(reply 'DECISION: lease length? 30s (recommended) or 60s')"
  [ "$(j .halt)" = true ]
  [ "$(j '.decisions[0]')" = "lease length? 30s (recommended) or 60s" ]
}

@test "every marker is collected, in order" {
  hc "$(reply 'GAP: one
text
DECISION: two
GAP: three')"
  [ "$(j '.gaps | tojson')" = '["one","three"]' ]
  [ "$(j '.decisions | tojson')" = '["two"]' ]
}

@test "a marker inside a line does not halt" {
  hc "$(reply 'No GAP: lines were needed. I did not need a DECISION: here.')"
  [ "$(j .halt)" = false ]
}

@test "an optional \"- \" bullet still begins the line (preamble.md)" {
  hc "$(reply 'x
- GAP: a')"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0]')" = a ]
}

@test "anything else before the marker is not the start of a line: quotes, indents, other bullets, bold" {
  for l in '> GAP: example only' '   GAP: a' '* GAP: a' '+ GAP: a' '1. GAP: a' '1.GAP: a' '-GAP: a' '**GAP:** a' '`GAP:` a'; do
    hc "$(reply "x
$l")"
    [ "$(j .halt)" = false ] || { echo "halted on: $l"; return 1; }
  done
}

@test "lowercase or a missing colon is not a marker" {
  for l in 'gap: a' 'Gap: a' 'GAP a' 'GAPS: a' 'DECISIONS: a'; do
    hc "$(reply "$l")"
    [ "$(j .halt)" = false ] || { echo "halted on: $l"; return 1; }
  done
}

@test "a fence does not hide a marker: preamble.md forbids quoting one at the start of a line" {
  hc "$(reply 'The preamble says:
```
GAP: <one sentence>
```
~~~
DECISION: x
~~~')"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps | tojson')" = '["<one sentence>"]' ]
  [ "$(j '.decisions | tojson')" = '["x"]' ]
}

@test "long runs inside a line cannot exhaust the matcher" {
  local sp; sp="$(printf '%*s' 10000 '')"
  hc "$(reply "GAP: x${sp}y")"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0] | length')" = 500 ]
  [ "$(j .truncated)" = true ]
  hc "$(reply "\`\`\`${sp}y
GAP: after a long fence-like line")"
  [ "$status" -eq 0 ]
  [ "$(j '.gaps | tojson')" = '["after a long fence-like line"]' ]
}

@test "an empty marker still halts" {
  hc "$(reply 'GAP:')"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0]')" = "" ]
}

@test "CRLF line endings: the marker halts and its text has no carriage return" {
  hc "$(reply "$(printf 'ok\r\nGAP: crlf\r\n')")"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0]')" = crlf ]
}

@test "a node with no text reply halts (fails closed), and says so" {
  # The engine parses a reply that begins with a fenced JSON block and drops
  # any text after the closing fence, a GAP: line included.
  for s in '{"workspace":"/w"}' '{"workspace":"/w","fixer":{"status":"partial"}}' '{"workspace":"/w","fixer":"GAP: x"}' '{"workspace":"/w","fixer":{"response":7}}' '{"workspace":"/w","fixer":{"response":""}}' '{"workspace":"/w","fixer":{"response":" \t\r\n \n"}}'; do
    hc "$s"
    [ "$status" -eq 0 ]
    [ "$(j .halt)" = true ] || { echo "no halt for: $s"; return 1; }
    [ "$(j .reply)" = false ]
    [ "$(j '.gaps | tojson')" = '["the doer node has no text reply to check for GAP: or DECISION: lines"]' ]
  done
}

@test "output stays small: each text at most 500 characters, at most 20 of each kind" {
  local big; big="$(printf '%*s' 100000 '' | tr ' ' 'x')"
  printf '%s' "$(reply "GAP: $big")" > "$T/big.json"
  for i in $(seq 1 80); do printf 'DECISION: d%s\n' "$i"; done > "$T/many.txt"
  run --separate-stderr bash -c 'sh "$1" --from fixer < "$2"' _ "$LIB/halt-check.sh" "$T/big.json"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0] | length')" = 500 ]
  [ "$(j .truncated)" = true ]
  hc "$(reply "$(cat "$T/many.txt")")"
  [ "$(j '.decisions | length')" = 20 ]
  [ "$(j '.decisions[19]')" = d20 ]
  [ "$(j .truncated)" = true ]
  hc "$(reply 'GAP: small')"
  [ "$(j .truncated)" = false ]
}

@test "worst case: every slot full of text that expands when JSON-escaped stays far below 1 MiB" {
  local esc; esc="$(printf '%*s' 3000 '' | tr ' ' '\033')"
  jq -n --arg e "$esc" '{fixer: {response: ([range(0; 60) | "GAP: \($e)", "DECISION: \($e)"] | join("\n"))}}' > "$T/esc.json"
  run --separate-stderr bash -c 'sh "$1" --from fixer < "$2"' _ "$LIB/halt-check.sh" "$T/esc.json"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = true ]
  [ "$(printf '%s' "$output" | wc -c)" -lt 262144 ]
}

@test "a lone CR ends a line too" {
  hc "$(reply "$(printf 'Partly done.\rGAP: the contract is missing.')")"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0]')" = "the contract is missing." ]
}

@test "marker text is trimmed of spaces and tabs at both ends only" {
  hc "$(reply "$(printf 'GAP: \t a  b \t ')")"
  [ "$(j '.gaps[0]')" = "a  b" ]
  hc "$(reply 'DECISION:x')"
  [ "$(j '.decisions[0]')" = x ]
}

@test "bad input: exit 2, nothing printed" {
  local nl='fixer
bad key'
  bad() { run_lib halt-check.sh "$@"; [ "$status" -eq 2 ] && [ -z "$output" ] || { echo "accepted: $*"; return 1; }; }
  bad '{"fixer":{"response":"x"}}'
  bad '{"fixer":{"response":"x"}}' --from 'a b'
  bad '{"fixer":{"response":"x"}}' --from "$nl"
  bad '{"fixer":{"response":"x"}}' --from ''
  bad 'not json' --from fixer
  bad '[1]' --from fixer
  bad '[] {}' --from fixer
  bad '{"fixer":{"response":"GAP: stop"}} {}' --from fixer
  bad '' --from fixer
  bad '{}' --from fixer --bogus
  bad '{}' --from
  bad '{"fixer":{"response":"GAP: x"}}' --from fixer --from other
  bad '{"fixer":{"response":"GAP: x"}}' --from '' --from other
  printf '{"fixer":{"response":"x"}}\000' > "$T/nul.json"
  run --separate-stderr bash -c 'sh "$1" --from fixer < "$2"' _ "$LIB/halt-check.sh" "$T/nul.json"
  [ "$status" -eq 2 ] && [ -z "$output" ] || { echo "accepted a NUL"; return 1; }
}
