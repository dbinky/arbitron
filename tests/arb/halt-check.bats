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

@test "a fence closes only with a bare line of the same character, at least as long" {
  hc "$(reply '```text
GAP: the plan names no producer
``` is how I tried to close the block')"
  [ "$(j .halt)" = true ]
  hc "$(reply '````md
```
GAP: <one sentence>
```
````
done')"
  [ "$(j .halt)" = false ]
  hc "$(reply '```
~~~
GAP: quoted after a tilde line
```')"
  [ "$(j .halt)" = false ]
  hc "$(reply '~~~~
DECISION: quoted
~~~~~
DECISION: real')"
  [ "$(j .halt)" = true ]
  [ "$(j '.decisions | tojson')" = '["real"]' ]
}

@test "inline code at the start of a line is not a fence (no backtick after a backtick opener)" {
  hc "$(reply '```go``` is the language label.
GAP: no producer
```
example
```')"
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps | tojson')" = '["no producer"]' ]
  hc "$(reply '```go``` is the language label.
```
GAP: quoted example
```')"
  [ "$(j .halt)" = false ]
}

@test "a very long fence run is handled, not a crash" {
  local run; run="$(printf '%*s' 100001 '' | tr ' ' '`')"
  hc "$(reply "$run
GAP: no producer")"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = true ]
  hc "$(reply "\`\`\`
GAP: quoted
$run")"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = false ]
}

@test "long whitespace runs inside a line cannot exhaust the matcher" {
  local sp; sp="$(printf '%*s' 10000 '')"
  hc "$(reply "GAP: x${sp}y")"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = true ]
  [ "$(j '.gaps[0] | length')" = 10002 ]
  local run; run="$(printf '%*s' 100001 '' | tr ' ' '`')"
  hc "$(reply "\`\`\`
GAP: quoted
${run}${sp}y
DECISION: still inside")"
  [ "$status" -eq 0 ]
  [ "$(j .halt)" = true ]
  [ "$(j '.decisions | tojson')" = '["still inside"]' ]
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
