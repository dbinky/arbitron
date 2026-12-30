#!/usr/bin/env bats
#
# The plugin's maintenance hook blocks run actions while the hold flag exists,
# except the hold's own keyed resume. HOME is a fresh temporary directory in
# every test, so the flag written here is never the real one.

bats_require_minimum_version 1.5.0

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
  HOME="$(mktemp -d "$BATS_TEST_TMPDIR/home.XXXXXX")" || return 1
  export HOME
  mkdir -p "$HOME/.arbitron"
}

# hold_call <hook> <tool_name> <tool_input_json> sets HOOK_STATUS and HOOK_STDERR.
hold_call() {
  local hook="$1" input
  input="$(jq -cn --arg n "$2" --argjson i "$3" '{tool_name: $n, tool_input: $i}')" || return 1
  HOOK_STATUS=0
  HOOK_STDERR="$(printf '%s' "$input" | bash "$hook" 2>&1 >/dev/null)" || HOOK_STATUS=$?
}

bash_input() {
  jq -cn --arg c "$1" '{command: $c}'
}

expect_status() {
  [ "$HOOK_STATUS" -eq "$1" ] || {
    echo "want exit $1, got $HOOK_STATUS for $2: $HOOK_STDERR"
    return 1
  }
}

expect_blocked() {
  expect_status 2 "$1" || return 1
  [[ "$HOOK_STDERR" == *".arbitron/maintenance"* ]] || {
    echo "stderr does not name the flag for $1: $HOOK_STDERR"
    return 1
  }
}

@test "the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads" {
  local cmd call tool input

  hold_call plugin/hooks/maintenance-hold.sh Bash '{"command": "arb instance trigger demo"}'
  expect_status 0 "no flag: trigger"
  hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x"}'
  expect_status 0 "no flag: mcp resume"

  printf '%s' '{"who": "test", "why": "test", "hold": "k1", "paused": ["11111111-1111-1111-1111-111111111111"]}' \
    > "$HOME/.arbitron/maintenance"

  for cmd in \
    'arb instance trigger demo' \
    'arb instance retry x' \
    'arb instance rerun x' \
    'arb instance cancel x' \
    'arb schedule run-now x' \
    'echo ok && arb instance retry x' \
    'arb instance resume 11111111-1111-1111-1111-111111111111' \
    'arb instance resume x --hold k2' \
    'arb instance resume x --hold k1 && arb instance retry x' \
    'arb --server http://127.0.0.1:9 instance resume x' \
    'arb --table instance cancel x' \
    'arb instance --server http://127.0.0.1:9 resume x' \
    'arb instance --server=http://127.0.0.1:9 trigger demo' \
    'ARB_SERVER=x arb instance trigger demo' \
    'bash -c "arb instance retry x"'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_blocked "$cmd"
  done

  for call in \
    'mcp__arbitron__instance_trigger {}' \
    'mcp__arbitron__instance_cancel {}' \
    'mcp__arbitron__instance_resume {"id": "11111111-1111-1111-1111-111111111111"}' \
    'mcp__plugin_arbitron_arbitron__instance_resume {"id": "11111111-1111-1111-1111-111111111111"}' \
    'mcp__arbitron__instance_resume {"id": "x", "hold": "k2"}' \
    'mcp__plugin_arbitron_arbitron__instance_trigger {}' \
    'mcp__plugin_arbitron_arbitron__schedule_run_now {}'; do
    tool="${call%% *}" input="${call#* }"
    hold_call plugin/hooks/maintenance-hold.sh "$tool" "$input"
    expect_blocked "$call"
  done

  hold_call plugin/hooks/maintenance-hold.sh mcp__plugin_arbitron_arbitron__instance_list '{}'
  expect_status 0 "mcp list"

  for call in \
    'mcp__arbitron__instance_resume {"id": "x", "hold": "k1"}' \
    'mcp__plugin_arbitron_arbitron__instance_resume {"id": "x", "hold": "k1"}'; do
    tool="${call%% *}" input="${call#* }"
    hold_call plugin/hooks/maintenance-hold.sh "$tool" "$input"
    expect_status 0 "$call"
  done

  for cmd in \
    'arb instance resume x --hold k1' \
    'arb instance resume x --hold=k1' \
    'arb --server http://127.0.0.1:9 instance resume x --hold k1' \
    'arb instance list' \
    'arb instance get x' \
    'git status' \
    'arb --server http://127.0.0.1:9 instance list' \
    'arb instance --table get x' \
    'git commit -m "docs: when to arb instance trigger a run"'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_status 0 "$cmd"
  done
}

@test "the maintenance hold hook blocks on a flag that is not JSON and on input it cannot parse" {
  local cmd

  printf 'held' > "$HOME/.arbitron/maintenance"
  for cmd in 'arb instance resume x' 'arb instance resume x --hold k1' 'arb instance trigger demo'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_blocked "$cmd"
  done
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance list')"
  expect_status 0 "list"
  run bash -c 'printf "not json" | bash plugin/hooks/maintenance-hold.sh'
  [ "$status" -eq 2 ]

  printf '%s' '{"who": "test", "why": "test"}' > "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold k1')"
  expect_blocked "flag without hold"
  run bash -c 'printf "not json" | bash plugin/hooks/maintenance-hold.sh'
  [ "$status" -eq 2 ]
}

@test "the maintenance hold hook takes an MCP hold argument only when it equals the flag's string exactly" {
  local input

  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"
  for input in \
    '{"id": "x", "hold": "k1\n"}' \
    '{"id": "x", "hold": "k\u00001"}' \
    '{"id": "x", "hold": "k1 "}' \
    '{"id": "x", "hold": ""}' \
    '{"id": "x", "hold": null}' \
    '{"id": "x", "hold": ["k1"]}' \
    '{"id": "x", "hold": {"hold": "k1"}}'; do
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume "$input"
    expect_blocked "$input"
  done
}

@test "the maintenance hold hook grants no resume on a flag without one usable hold string" {
  local content

  for content in \
    '' \
    '{"hold": ""}' \
    '{"hold": 1}' \
    '{"hold": ["1"]}' \
    '["1"]' \
    '"1"' \
    '{"hold": "1"} {"hold": "1"}' \
    '{"hold": "1"} trailing' \
    '{"hold": "1"'; do
    printf '%s' "$content" > "$HOME/.arbitron/maintenance"
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold 1')"
    expect_blocked "bash, flag $content"
    hold_call plugin/hooks/maintenance-hold.sh mcp__arbitron__instance_resume '{"id": "x", "hold": "1"}'
    expect_blocked "mcp, flag $content"
  done

  rm "$HOME/.arbitron/maintenance"
  mkdir "$HOME/.arbitron/maintenance"
  hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input 'arb instance resume x --hold 1')"
  expect_blocked "flag is a directory"
}

@test "the maintenance hold hook blocks a keyed resume whose key is missing or overridden" {
  local cmd

  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"
  for cmd in \
    'arb instance resume x --hold' \
    'arb instance resume x --hold=' \
    'arb instance resume x --hold ""' \
    'arb instance resume x --hold k1 --hold k2' \
    'arb instance resume x -- --hold k1' \
    'arb instance resume x # --hold k1' \
    'arb instance resume x > --hold=k1' \
    'arb instance resume x; echo --hold k1'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_blocked "$cmd"
  done
}

@test "the maintenance hold hook fails closed on hook input of the wrong shape" {
  local input

  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"
  for input in \
    '' \
    '[]' \
    '{}' \
    '{"tool_name": 1, "tool_input": {}}' \
    '{"tool_name": "Bash"}' \
    '{"tool_name": "Bash", "tool_input": "arb instance list"}' \
    '{"tool_name": "Bash", "tool_input": {}}' \
    '{"tool_name": "Bash", "tool_input": {"command": ["arb"]}}' \
    '{"tool_name": "Bash", "tool_input": {"command": "ls"}} {}'; do
    run bash -c 'printf "%s" "$1" | bash plugin/hooks/maintenance-hold.sh' _ "$input"
    [ "$status" -eq 2 ] || {
      echo "want exit 2, got $status for $input: $output"
      return 1
    }
  done
}

@test "the maintenance hold hook blocks run actions when jq fails" {
  local bin="$BATS_TEST_TMPDIR/bin"

  mkdir "$bin"
  printf '#!/bin/sh\nexit 127\n' > "$bin/jq"
  chmod +x "$bin/jq"
  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"

  run env PATH="$bin:$PATH" bash -c \
    'printf "%s" "$1" | bash plugin/hooks/maintenance-hold.sh' _ \
    '{"tool_name": "Bash", "tool_input": {"command": "arb instance resume x --hold k1"}}'
  [ "$status" -eq 2 ]
  [[ "$output" == *".arbitron/maintenance"* ]]
}

@test "the maintenance hold hook still finds a run action after broken or long shell text" {
  local cmd long

  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"
  long="$(printf '%20000s' '' | tr ' ' a)"
  for cmd in \
    'echo ) && arb instance retry x' \
    '(arb instance retry x' \
    'cat <<EOF
arb instance retry x' \
    "echo $long && arb instance retry x" \
    "echo \"$long\"; arb instance retry x"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_blocked "${cmd:0:80}"
  done
}

@test "the maintenance hold hook sees through quoted assignments, process substitutions and escaped backslashes" {
  local cmd

  printf '%s' '{"hold": "k1"}' > "$HOME/.arbitron/maintenance"
  for cmd in \
    "bash -c 'LABEL=\"two words\" arb instance trigger demo'" \
    "bash -c \"LABEL='two words' arb instance trigger demo\"" \
    'bash -c "LABEL=\"two words\" arb instance trigger demo"' \
    "bash -c 'LABEL=two\\ words arb instance trigger demo'" \
    "bash -c 'LABEL=\$(echo two words) arb instance trigger demo'" \
    'arb instance > >(cat) trigger demo' \
    'arb instance < <(cat) trigger demo' \
    'arb instance &> out trigger demo' \
    'arb instance resume x --hold k1 > >(cat) --hold k2' \
    'cat >(arb instance retry x)' \
    $'cat <<EOF\n\\\\$(arb instance retry x)\nEOF'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_blocked "$cmd"
  done
  for cmd in \
    'arb instance resume x --hold k1 > >(cat)' \
    'arb instance resume x > >(cat) --hold k1' \
    $'cat <<EOF\n\\$(arb instance retry x)\nEOF' \
    $'cat <<EOF\n\\\\\\$(arb instance retry x)\nEOF'; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(bash_input "$cmd")"
    expect_status 0 "$cmd"
  done
}

@test "claude loads the maintenance hold hook from the plugin" {
  local h report
  h="$(mktemp -d "$BATS_TEST_TMPDIR/claude.XXXXXX")" || return 1

  run env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin
  [ "$status" -eq 0 ]
  report="$output"
  printf '%s' "$report" | jq -e '.success == true'
  printf '%s' "$report" | jq -e '
    [.provides.hooks[] | select(.event == "PreToolUse" and (.command | contains("maintenance-hold.sh")))] as $h
    | any($h[]; .matcher == "Bash")
      and any($h[]; .matcher as $m
        | all(("mcp__arbitron__instance_resume", "mcp__plugin_arbitron_arbitron__instance_resume");
              test("^(?:" + $m + ")$")))'
}

# bash_is <exit code> <command>...: each command gets that code from the hook.
bash_is() {
  local want="$1" c
  shift
  for c in "$@"; do
    hold_call plugin/hooks/maintenance-hold.sh Bash "$(jq -cn --arg c "$c" '{command: $c}')"
    [ "$HOOK_STATUS" -eq "$want" ] || { echo "want $want, got $HOOK_STATUS: $c"; return 1; }
  done
}

@test "the maintenance hold hook follows expansions, redirections and heredocs" {
  echo '{"hold": "k1"}' >"$HOME/.arbitron/maintenance"
  bash_is 2 \
    'LABEL=${LABEL:-two words} arb instance trigger demo' \
    'LABEL=${A:-${B:-two words}} arb instance trigger demo' \
    "bash -c 'LABEL=\$(echo \$(echo bar)) arb instance trigger demo'" \
    "bash -c 'LABEL=\${LABEL:-two words} arb instance trigger demo'" \
    'echo ${X:-$(arb instance trigger demo)}' \
    'arb instance {fd}>&2 trigger demo' \
    "bash -c 'arb>&2 instance trigger demo'" \
    "bash -c '2>&1 arb instance trigger demo'" \
    'unset OPT; arb instance resume x ${OPT:+ --hold k1 }' \
    'arb instance resume x --hold k1 $EXTRA' \
    'arb instance resume x --hold k1 "$EXTRA"' \
    'arb instance resume x --hold k1 $(echo --hold=k2)' \
    'arb instance resume x --hold k1 `echo --hold=k2`' \
    'arb instance resume x --hold k1 {--hold,k2}' \
    'arb instance resume x --hold k1 --hol?=k2' \
    $'cat <<EOF\n$\\\n(arb instance trigger demo)\nEOF' \
    $'echo "$\\\n(arb instance trigger demo)"' \
    $'cat <<EOF\nEO\\\nF\narb instance trigger demo'
  bash_is 0 \
    'LABEL=$(date) arb instance resume x --hold k1' \
    'arb instance resume x --hold k1 {fd}>&2' \
    'echo ${X:-two words}; arb instance list' \
    $'cat <<\'END OF\'\narb instance trigger demo\nEND OF' \
    $'cat <<"END OF"\n$(arb instance trigger demo)\nEND OF' \
    $'cat <<END\\ OF\narb instance trigger demo\nEND OF' \
    $'cat <<EOF\n\\\\\n$x\nEOF'
}
