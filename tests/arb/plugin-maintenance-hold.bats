#!/usr/bin/env bats
#
# The plugin's maintenance hook refuses run actions while the hold flag
# $HOME/.arbitron/maintenance exists, except the hold's own keyed resume.
# Every test runs with a fresh temporary HOME, so the flag written here is
# never the real one.

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
  HOME="$(mktemp -d)" || return 1
  export HOME
  mkdir -p "$HOME/.arbitron"
}

teardown() {
  rm -rf "${HOME:?}"
}

# hold_stdin <hook> <stdin>: run the hook on the given stdin and record its
# exit code in hold_status and its stderr in hold_stderr.
hold_stdin() {
  local err="$HOME/hook.stderr"
  hold_status=0
  printf '%s' "$2" | bash "$1" >/dev/null 2>"$err" || hold_status=$?
  hold_stderr="$(cat "$err")"
}

# hold_call <hook> <tool_name> <tool_input_json>
hold_call() {
  local payload
  payload="$(jq -cn --arg name "$2" --argjson input "$3" \
    '{tool_name: $name, tool_input: $input}')" || return 1
  hold_stdin "$1" "$payload"
}

bash_input() {
  jq -cn --arg command "$1" '{command: $command}'
}

# hold_expect <exit code> <label>: check the last call; a refusal must name the
# flag file on stderr.
hold_expect() {
  if [ "$hold_status" -ne "$1" ]; then
    echo "$2: exit $hold_status, want $1; stderr: $hold_stderr"
    return 1
  fi
  if [ "$1" -eq 2 ] && [[ "$hold_stderr" != *".arbitron/maintenance"* ]]; then
    echo "$2: stderr does not name the flag file: $hold_stderr"
    return 1
  fi
}

@test "the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads" {
  local command

  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance trigger demo')"
  hold_expect 0 "no flag: arb instance trigger demo"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x"}'
  hold_expect 0 "no flag: instance_resume"

  printf '%s\n' '{"who": "test", "why": "test", "hold": "k1", "paused": ["11111111-1111-1111-1111-111111111111"]}' \
    > "$HOME/.arbitron/maintenance"

  local blocked=(
    'arb instance trigger demo'
    'arb instance retry x'
    'arb instance rerun x'
    'arb instance cancel x'
    'arb schedule run-now x'
    'echo ok && arb instance retry x'
    'arb instance resume 11111111-1111-1111-1111-111111111111'
    'arb instance resume x --hold k2'
    'arb instance resume x --hold k1 && arb instance retry x'
    'arb --server http://127.0.0.1:9 instance resume x'
    'arb --table instance cancel x'
    'arb instance --server http://127.0.0.1:9 resume x'
    'arb instance --server=http://127.0.0.1:9 trigger demo'
    'ARB_SERVER=x arb instance trigger demo'
    'bash -c "arb instance retry x"'
  )
  for command in "${blocked[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$command")"
    hold_expect 2 "$command"
  done

  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_trigger '{}'
  hold_expect 2 "instance_trigger"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_cancel '{}'
  hold_expect 2 "instance_cancel"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume \
    '{"id": "11111111-1111-1111-1111-111111111111"}'
  hold_expect 2 "instance_resume without a key"
  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__instance_resume \
    '{"id": "11111111-1111-1111-1111-111111111111"}'
  hold_expect 2 "plugin instance_resume without a key"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k2"}'
  hold_expect 2 "instance_resume with another key"
  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__instance_trigger '{}'
  hold_expect 2 "plugin instance_trigger"
  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__schedule_run_now '{}'
  hold_expect 2 "plugin schedule_run_now"

  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__instance_list '{}'
  hold_expect 0 "plugin instance_list"

  local keyed=(
    'arb instance resume x --hold k1'
    'arb instance resume x --hold=k1'
    'arb --server http://127.0.0.1:9 instance resume x --hold k1'
  )
  for command in "${keyed[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$command")"
    hold_expect 0 "$command"
  done
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "k1"}'
  hold_expect 0 "instance_resume with the hold's key"
  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__instance_resume \
    '{"id": "x", "hold": "k1"}'
  hold_expect 0 "plugin instance_resume with the hold's key"

  local reads=(
    'arb instance list'
    'arb instance get x'
    'git status'
    'arb --server http://127.0.0.1:9 instance list'
    'arb instance --table get x'
    'git commit -m "docs: when to arb instance trigger a run"'
  )
  for command in "${reads[@]}"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$command")"
    hold_expect 0 "$command"
  done
}

@test "the maintenance hold hook blocks on a flag that is not JSON and on input it cannot parse" {
  local command

  printf '%s\n' 'held' > "$HOME/.arbitron/maintenance"
  for command in 'arb instance resume x' 'arb instance resume x --hold k1' 'arb instance trigger demo'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$command")"
    hold_expect 2 "flag not JSON: $command"
  done
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance list')"
  hold_expect 0 "flag not JSON: arb instance list"
  hold_stdin plugin/hooks/maintenance-hold.sh 'not json'
  hold_expect 2 "flag not JSON: input not json"

  printf '%s\n' '{"who": "test", "why": "test"}' > "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  hold_expect 2 "flag without hold: keyed resume"
  hold_stdin plugin/hooks/maintenance-hold.sh 'not json'
  hold_expect 2 "flag without hold: input not json"
}

@test "claude loads the maintenance hold hook from the plugin" {
  local h report rc=0
  h="$(mktemp -d)"
  report="$(env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin)" || rc=$?
  rm -rf "${h:?}"
  [ "$rc" -eq 0 ]
  printf '%s' "$report" | jq -e '.success == true'

  printf '%s' "$report" | jq -e '
    [.provides.hooks[] | select(.event == "PreToolUse" and (.command | contains("maintenance-hold.sh")))] as $hooks |
    any($hooks[]; .matcher == "Bash") and
    any($hooks[]; .matcher as $m |
      ("mcp__arbitron__instance_resume" | test($m)) and
      ("mcp__plugin_arbitron_arbitron__instance_resume" | test($m)))
  '
}
