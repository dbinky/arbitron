#!/usr/bin/env bats
#
# The plugin's maintenance hook refuses run actions while the hold flag
# (~/.arbitron/maintenance) exists, except the hold's own keyed resume. Every
# test runs with a fresh temporary HOME; submitted commands are never executed.

bats_require_minimum_version 1.5.0

FLAG_K1='{"who": "test", "why": "test", "hold": "k1", "paused": ["11111111-1111-1111-1111-111111111111"]}'

BLOCKED_COMMANDS=(
  'arb instance trigger demo'
  'arb instance retry x'
  'arb instance rerun x'
  'arb instance cancel x'
  'arb schedule run-now x'
  'echo ok && arb instance retry x'
  'arb instance resume 11111111-1111-1111-1111-111111111111'
  'arb instance resume x --hold k2'
  'arb instance resume x --hold=k2'
  'arb instance resume x --hold k1 extra'
  'arb --table instance resume x --hold k1'
  'arb instance resume x --hold k1;'
  'arb instance resume x --hold "k1"'
  'arb instance  resume x --hold k1'
  'arb instance resume x_y --hold k1'
  'arb instance resume x --hold k1 && arb instance retry x'
  'ARB_SERVER=x arb instance trigger demo'
  'bash -c "arb instance retry x"'
  'echo "retry with arb"'
  'git commit -m "docs: when to retry with arb"'
  '/bin/arb instance trigger demo'
)

# Raw tool_input JSON, for the commands that carry control characters.
BLOCKED_BASH_INPUTS=(
  '{"command":"arb instance\tresume x --hold k1"}'
  '{"command":"arb instance resume x --hold k1\necho ok"}'
  '{"command":"cat <<'\''EOF'\''\narb instance trigger demo\nEOF"}'
)

# "<tool_name> <tool_input_json>"
BLOCKED_MCP=(
  'mcp__arbitron__instance_trigger {}'
  'mcp__arbitron__instance_cancel {}'
  'mcp__arbitron__instance_resume {"id": "11111111-1111-1111-1111-111111111111"}'
  'mcp__plugin_arbitron_arbitron__instance_resume {"id": "11111111-1111-1111-1111-111111111111"}'
  'mcp__arbitron__instance_resume {"id": "x", "hold": "k2"}'
  'mcp__plugin_arbitron_arbitron__instance_trigger {}'
  'mcp__plugin_arbitron_arbitron__schedule_run_now {}'
)

ALLOWED_MCP=(
  'mcp__plugin_arbitron_arbitron__instance_list {}'
  'mcp__arbitron__instance_resume {"id": "x", "hold": "k1"}'
  'mcp__plugin_arbitron_arbitron__instance_resume {"id": "x", "hold": "k1"}'
  'mcp__arbitron__instance_pause {"id": "x"}'
  'mcp__plugin_arbitron_arbitron__instance_pause {"id": "x"}'
)

ALLOWED_COMMANDS=(
  'arb instance resume x --hold k1'
  'arb instance resume x --hold=k1'
  'arb instance list'
  'arb instance get x'
  'arb trace get'
  'arb instance pause x'
  'git status'
  'echo retry'
  'echo arb retrying rerun_extra pre-trigger cancel2 run-nowish'
  'echo myarb arb-extra arb_extra arb2 retry'
  'echo arb RETRY'
)

PADDED_RESUME_INPUT='{"command":" \tarb instance resume x --hold k1\n "}'

ASSIGNMENT_COMMAND='LABEL=${LABEL:-two words} arb instance trigger demo'
DESCRIPTOR_COMMAND='arb instance {fd}>&2 trigger demo'
CONTINUED_INPUT='{"command":"arb instance >\\\n&2 trigger demo"}'
NESTED_COMMAND='bash -c "arb instance resume x --hold=k1 $(echo --hold=k2)"'

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
  HOME="$(mktemp -d)" || return 1
  export HOME
  mkdir -p "$HOME/.arbitron"
}

teardown() {
  rm -rf "${HOME:?}"
}

write_flag() {
  printf '%s' "$1" > "$HOME/.arbitron/maintenance"
}

bash_input() {
  jq -cn --arg c "$1" '{command: $c}'
}

# hold_call <hook> <tool_name> <tool_input_json>: sets hold_status, hold_stderr.
hold_call() {
  hold_status=0
  hold_stderr="$(printf '{"tool_name": "%s", "tool_input": %s}' "$2" "$3" \
    | bash "$1" 2>&1 >/dev/null)" || hold_status=$?
}

expect_allowed() {
  [ "$hold_status" -eq 0 ] || { echo "blocked ($hold_status): $1: $hold_stderr"; return 1; }
}

expect_refused() {
  [ "$hold_status" -eq 2 ] || { echo "not blocked ($hold_status): $1: $hold_stderr"; return 1; }
  [[ "$hold_stderr" == *".arbitron/maintenance"* ]] || { echo "flag not named: $1: $hold_stderr"; return 1; }
}

expect_blocked_k1() {
  expect_refused "$1" || return 1
  [[ "$hold_stderr" == *"arb instance resume <id> --hold k1"* ]] \
    || { echo "allowed form missing: $1: $hold_stderr"; return 1; }
}

expect_no_keyed_resume() {
  expect_refused "$1" || return 1
  [[ "$hold_stderr" == *"no Bash keyed resume is available"* ]] \
    || { echo "missing no-keyed-resume notice: $1: $hold_stderr"; return 1; }
}

@test "the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads" {
  hold_call plugin/hooks/maintenance-hold.sh Bash '{"command": "arb instance trigger demo"}'
  expect_allowed "trigger without flag"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x"}'
  expect_allowed "resume without flag"

  write_flag "$FLAG_K1"

  local c i
  for c in "${BLOCKED_COMMANDS[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$c")"
    expect_blocked_k1 "$c"
  done
  for i in "${BLOCKED_BASH_INPUTS[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$i"
    expect_blocked_k1 "$i"
  done
  for c in "${BLOCKED_MCP[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh "${c%% *}" "${c#* }"
    expect_blocked_k1 "$c"
  done
  for c in "${ALLOWED_MCP[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh "${c%% *}" "${c#* }"
    expect_allowed "$c"
  done
  for c in "${ALLOWED_COMMANDS[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$c")"
    expect_allowed "$c"
  done
  hold_call plugin/hooks/maintenance-hold.sh Bash "$PADDED_RESUME_INPUT"
  expect_allowed "$PADDED_RESUME_INPUT"

  write_flag '{"who": "test", "why": "test", "hold": "k.1_a:b-c"}'
  for c in 'arb instance resume A-1 --hold k.1_a:b-c' 'arb instance resume A-1 --hold=k.1_a:b-c'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$c")"
    expect_allowed "$c"
  done
}

@test "the maintenance hold hook blocks assignment expansions" {
  write_flag "$FLAG_K1"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$ASSIGNMENT_COMMAND")"
  expect_blocked_k1 "$ASSIGNMENT_COMMAND"
}

@test "the maintenance hold hook blocks descriptor redirections" {
  write_flag "$FLAG_K1"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$DESCRIPTOR_COMMAND")"
  expect_blocked_k1 "$DESCRIPTOR_COMMAND"
}

@test "the maintenance hold hook blocks continued redirections" {
  write_flag "$FLAG_K1"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$CONTINUED_INPUT"
  expect_blocked_k1 "$CONTINUED_INPUT"
}

@test "the maintenance hold hook blocks nested substitutions in a quoted resume" {
  write_flag "$FLAG_K1"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$NESTED_COMMAND")"
  expect_blocked_k1 "$NESTED_COMMAND"
}

@test "the maintenance hold hook allows every input without a flag" {
  local c i
  for c in "${BLOCKED_COMMANDS[@]}" "${ALLOWED_COMMANDS[@]}" \
    "$ASSIGNMENT_COMMAND" "$DESCRIPTOR_COMMAND" "$NESTED_COMMAND" \
    'arb instance resume A-1 --hold k.1_a:b-c' 'arb instance resume A-1 --hold=k.1_a:b-c'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$c")"
    expect_allowed "$c"
  done
  for i in "${BLOCKED_BASH_INPUTS[@]}" "$PADDED_RESUME_INPUT" "$CONTINUED_INPUT"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$i"
    expect_allowed "$i"
  done
  for c in "${BLOCKED_MCP[@]}" "${ALLOWED_MCP[@]}" 'mcp__arbitron__instance_resume {"id": "x"}'; do
    hold_call plugin/hooks/maintenance-hold.sh "${c%% *}" "${c#* }"
    expect_allowed "$c"
  done

  run bash plugin/hooks/maintenance-hold.sh <<< 'not json'
  [ "$status" -eq 0 ]
}

@test "the maintenance hold hook blocks on a flag that is not JSON and on input it cannot parse" {
  local c

  write_flag 'held'
  for c in 'arb instance resume x' 'arb instance resume x --hold k1' 'arb instance trigger demo'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$c")"
    expect_no_keyed_resume "$c"
  done
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance list')"
  expect_allowed "list under non-JSON flag"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k1"}'
  expect_no_keyed_resume "MCP resume under non-JSON flag"

  local flag key
  for flag in '{"who": "test", "why": "test"}|k1' '{"hold": 1}|1' '{"hold": "k1\n"}|k1' \
    '{"hold": "k1"} {"hold": "k1"}|k1' '{"hold": ""}|'; do
    write_flag "${flag%|*}"
    key="${flag##*|}"
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "arb instance resume x --hold $key")"
    expect_no_keyed_resume "Bash resume under $flag"
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume "{\"id\": \"x\", \"hold\": \"$key\"}"
    expect_no_keyed_resume "MCP resume under $flag"
  done

  write_flag '{"hold": "k/1"}'
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k/1')"
  expect_no_keyed_resume "key outside the Bash form"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k/1"}'
  expect_allowed "MCP resume with k/1"

  local input
  for flag in 'held' "$FLAG_K1"; do
    write_flag "$flag"
    for input in 'not json' '' '[]' '{"tool_input": {}}' '{"tool_name": "Bash", "tool_input": {}}' \
      '{"tool_name": "Bash", "tool_input": {"command": "git status"}} trailing'; do
      run --separate-stderr bash plugin/hooks/maintenance-hold.sh <<< "$input"
      [ "$status" -eq 2 ] || { echo "not blocked: $input"; return 1; }
      [[ "$stderr" == *".arbitron/maintenance"* ]]
    done
  done
}

@test "claude loads the maintenance hold hook from the plugin" {
  local h
  h="$(mktemp -d)"
  run --separate-stderr env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin
  rm -rf "${h:?}"
  [ "$status" -eq 0 ]
  printf '%s' "$output" | jq -e '
    .success == true
    and any(.provides.hooks[];
      .event == "PreToolUse" and .matcher == "Bash"
      and (.command | contains("maintenance-hold.sh")))
    and any(.provides.hooks[];
      .event == "PreToolUse" and (.command | contains("maintenance-hold.sh"))
      and (.matcher as $m
        | ("mcp__arbitron__instance_resume" | test($m))
        and ("mcp__plugin_arbitron_arbitron__instance_resume" | test($m))))'
  [ -x plugin/hooks/maintenance-hold.sh ]
}

@test "the maintenance hold hook blocks a run action whose tool input is not an object" {
  local input tool
  write_flag "$FLAG_K1"
  for tool in Bash mcp__arbitron__instance_resume mcp__plugin_arbitron_arbitron__instance_resume \
    mcp__arbitron__instance_trigger; do
    for input in '"arb instance trigger demo"' '["k1"]' '1' 'true' 'null'; do
      hold_call plugin/hooks/maintenance-hold.sh "$tool" "$input"
      expect_blocked_k1 "$tool $input"
    done
  done
}

@test "the maintenance hold hook blocks a resume or command of the wrong type" {
  local input
  write_flag '{"hold": "1"}'
  for input in '{"id": "x", "hold": 1}' '{"id": "x", "hold": ["1"]}' '{"id": "x", "hold": null}' \
    '{"id": "x", "hold": "1 "}'; do
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume "$input"
    expect_refused "$input"
  done
  for input in '{}' '{"command": null}' '{"command": 1}' '{"command": ["arb", "instance", "trigger"]}'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$input"
    expect_refused "$input"
  done
}

@test "the maintenance hold hook blocks when jq fails or is missing" {
  local stub input bash_bin cat_bin
  write_flag "$FLAG_K1"
  input="{\"tool_name\": \"Bash\", \"tool_input\": $(bash_input 'arb instance resume x --hold k1')}"
  stub="$HOME/stub"
  mkdir -p "$stub"
  printf '#!/bin/sh\nexit 1\n' > "$stub/jq"
  chmod +x "$stub/jq"

  PATH="$stub:$PATH" run --separate-stderr bash plugin/hooks/maintenance-hold.sh <<< "$input"
  [ "$status" -eq 2 ]
  [[ "$stderr" == *".arbitron/maintenance"* ]]
  [[ "$stderr" == *"no Bash keyed resume is available"* ]]

  bash_bin="$(command -v bash)"
  cat_bin="$(command -v cat)"
  rm "$stub/jq"
  ln -s "$cat_bin" "$stub/cat"
  run --separate-stderr env PATH="$stub" "$bash_bin" plugin/hooks/maintenance-hold.sh <<< "$input"
  [ "$status" -eq 2 ]
  [[ "$stderr" == *".arbitron/maintenance"* ]]
}

@test "the maintenance hold hook blocks under an empty flag or a flag it cannot read as a file" {
  : > "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_no_keyed_resume "empty flag"

  rm "$HOME/.arbitron/maintenance"
  mkdir "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_no_keyed_resume "directory flag"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'git status')"
  expect_allowed "git status under a directory flag"
}

@test "the maintenance hold hook keeps its rule under a very large flag and command" {
  local pad
  pad="$(head -c 200000 /dev/zero | tr '\0' a)"
  printf '{"hold": "k1", "why": "%s"}' "$pad" > "$HOME/.arbitron/maintenance"

  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'git status')"
  expect_allowed "git status under a large flag"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_allowed "keyed resume under a large flag"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k1"}'
  expect_allowed "MCP keyed resume under a large flag"

  write_flag "$FLAG_K1"
  run --separate-stderr bash plugin/hooks/maintenance-hold.sh \
    <<< "{\"tool_name\": \"Bash\", \"tool_input\": {\"command\": \"echo $pad; arb instance trigger demo\"}}"
  [ "$status" -eq 2 ]
  [[ "$stderr" == *"arb instance resume <id> --hold k1"* ]]
}

@test "the maintenance hold hook refuses keyed resumes under a flag with nonstandard JSON" {
  local value flag
  for value in '[01]' '00' '-01' '+1' '1.' '.5' '1.e3' 'nan' 'NaN' 'Infinity' '-Infinity' '["a", 01]'; do
    flag="{\"hold\": \"k1\", \"paused\": $value}"
    write_flag "$flag"
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
    expect_no_keyed_resume "Bash resume under $flag"
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k1"}'
    expect_refused "MCP resume under $flag"
  done

  printf '\357\273\277%s' "$FLAG_K1" > "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_no_keyed_resume "flag with a byte order mark"

  write_flag '{"hold": "k1", "why": "01 +1 nan \"[.5]\" \\ \u0041", "n": [0, -0, 10, -1.5, 2e3, 4E-2, 1.0e+2, true, false, null, {}, []]}'
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_allowed "keyed resume under a valid flag"
}

@test "the maintenance hold hook passes reads under a very large hold value" {
  local pad
  pad="$(head -c 200000 /dev/zero | tr '\0' a)"
  printf '{"hold": "%s"}' "$pad" > "$HOME/.arbitron/maintenance"

  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'git status')"
  expect_allowed "git status under a large hold value"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_list '{}'
  expect_allowed "MCP read under a large hold value"
  hold_call plugin/hooks/maintenance-hold.sh Bash "{\"command\": \"arb instance resume x --hold $pad\"}"
  expect_allowed "keyed resume with the large hold value"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance trigger demo')"
  expect_refused "trigger under a large hold value"
  [[ "$hold_stderr" == *"arb instance resume <id> --hold $pad"* ]]
}

@test "the maintenance hold hook refuses keyed resumes under a flag that is not UTF-8" {
  local bytes
  for bytes in '\377' '\300\257' '\355\240\200' '\342\202' '\000'; do
    printf '{"hold": "k1", "why": "'"$bytes"'"}' > "$HOME/.arbitron/maintenance"
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
    expect_no_keyed_resume "Bash resume under flag bytes $bytes"
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k1"}'
    expect_refused "MCP resume under flag bytes $bytes"
  done

  write_flag '{"hold": "k1", "why": "é € 𝄞 �"}'
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_allowed "keyed resume under a UTF-8 flag"
}

# raw_call <format>: pipes the printf-decoded bytes into the hook unchanged.
raw_call() {
  hold_status=0
  hold_stderr="$(printf "$1" | bash plugin/hooks/maintenance-hold.sh 2>&1 >/dev/null)" || hold_status=$?
}

@test "the maintenance hold hook blocks keyed resumes in hook input that is not JSON" {
  local bash_head mcp_head format
  write_flag "$FLAG_K1"
  bash_head='{"tool_name": "Bash", "tool_input": {"command": "arb instance resume x --hold k1"}'
  mcp_head='{"tool_name": "mcp__arbitron__instance_resume", "tool_input": {"id": "x", "hold": "k1"}'

  for format in "$bash_head}" "$mcp_head}" "$bash_head, \"why\": \"é €\"}\n"; do
    raw_call "$format"
    expect_allowed "$format"
  done

  for format in "$bash_head}\000" "\000$mcp_head}" \
    '{"tool_name": "Bash", "tool_input": {"command": "arb instance resume x --hold k\0001"}}' \
    "$bash_head, \"n\": 01}" "$mcp_head, \"n\": 01}" "$mcp_head, \"n\": +1}" "$mcp_head, \"n\": NaN}" \
    "$bash_head, \"why\": \"\377\"}" "$mcp_head, \"why\": \"\300\257\"}"; do
    raw_call "$format"
    expect_blocked_k1 "$format"
  done
}

@test "the maintenance hold hook refuses keyed resumes over unpaired surrogate escapes" {
  local flag_key call_key
  # jq decodes each lone low surrogate to U+FFFD, so unequal keys would match.
  for flag_key in '\udc00' '\ud800' '�'; do
    write_flag "{\"hold\": \"$flag_key\"}"
    for call_key in '\udc01' '\udfff'; do
      hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume "{\"id\": \"x\", \"hold\": \"$call_key\"}"
      expect_refused "MCP resume with $call_key under $flag_key"
    done
  done

  write_flag '{"hold": "k1", "why": "\udc00"}'
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_no_keyed_resume "flag with an unpaired surrogate"

  write_flag '{"hold": "𝄞", "why": "\\udc00"}'
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "\ud834\udd1e"}'
  expect_allowed "MCP resume with a paired surrogate escape"
}
