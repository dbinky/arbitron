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

@test "leading spaces, a list bullet or a quote marker still begin the line" {
  for l in '   GAP: a' '- GAP: a' '* GAP: a' '> GAP: a' '1. GAP: a' '**GAP:** a'; do
    hc "$(reply "x
$l")"
    [ "$(j .halt)" = true ] || { echo "not a halt: $l"; return 1; }
    [ "$(j '.gaps[0]')" = a ] || { echo "text for $l: $(j '.gaps[0]')"; return 1; }
  done
}

@test "lowercase or a missing colon is not a marker" {
  for l in 'gap: a' 'Gap: a' 'GAP a' 'GAPS: a' 'DECISIONS: a'; do
    hc "$(reply "$l")"
    [ "$(j .halt)" = false ] || { echo "halted on: $l"; return 1; }
  done
}

@test "markers inside a fenced code block are quotes, not halts" {
  hc "$(reply 'The preamble says:
```
GAP: <one sentence>
```
~~~text
DECISION: x
~~~
All done.')"
  [ "$(j .halt)" = false ]
}

@test "an unclosed fence hides nothing: markers after it still halt" {
  hc "$(reply 'see
```
GAP: still a halt')"
  [ "$(j .halt)" = true ]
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

@test "a node with no text reply does not halt, and says so" {
  for s in '{"workspace":"/w"}' '{"workspace":"/w","fixer":{"verdict":"x"}}' '{"workspace":"/w","fixer":"GAP: x"}'; do
    hc "$s"
    [ "$status" -eq 0 ]
    [ "$(j .halt)" = false ]
    [ "$(j .reply)" = false ]
  done
}

@test "bad input: exit 2, nothing printed" {
  run_lib halt-check.sh '{"fixer":{"response":"x"}}'
  [ "$status" -eq 2 ]; [ -z "$output" ]
  run_lib halt-check.sh '{"fixer":{"response":"x"}}' --from 'a b'
  [ "$status" -eq 2 ]
  run_lib halt-check.sh 'not json' --from fixer
  [ "$status" -eq 2 ]
  run_lib halt-check.sh '[1]' --from fixer
  [ "$status" -eq 2 ]
  run_lib halt-check.sh '{}' --from fixer --bogus
  [ "$status" -eq 2 ]
}
