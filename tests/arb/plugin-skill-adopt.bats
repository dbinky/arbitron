#!/usr/bin/env bats
# The plugin's adopt skill and the two files it ships.

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.."
}

@test "the adopt skill file loads and names the seven setup steps the template and the redaction check" {
  [ -f plugin/skills/adopt/SKILL.md ]
  f=plugin/skills/adopt/SKILL.md
  [ "$(skill_front_matter "$f" name)" = "adopt" ]
  description="$(skill_front_matter "$f" description)"
  [[ "$description" == *"Arbitron Method"* ]]
  [[ "$description" == *"repository"* ]]
  assert_links "$f" docs/method/extensions.md docs/method/ledger.md
  assert_sections_in_order "$f" "Check the server" "Methodology doc" Ledger "Project lib" "Starter workflows" "Connections and profiles" "Redaction check"
  assert_has "$f" methodology-template.md
  assert_has "$f" redaction-check.sh
  assert_has "$f" "arb workflow list"
  assert_has "$f" "arb connection list"
  assert_has "$f" "arb profile list"
  assert_no_mcp_tool "$f"
}

@test "the adopt template has one section for each section of the extensions page" {
  want="$(grep '^## ' docs/method/extensions.md)"
  [ -n "$want" ]
  got="$(grep '^## ' plugin/skills/adopt/methodology-template.md)"
  [ "$got" = "$want" ]
  assert_links plugin/skills/adopt/methodology-template.md docs/method/extensions.md
}

@test "the adopt skill ships the redaction check unchanged" {
  if ! cmp plugin/skills/adopt/redaction-check.sh scripts/ops/redaction-check.sh; then
    echo "re-copy scripts/ops/redaction-check.sh into the plugin: plugin/skills/adopt/"
    return 1
  fi
  [ -x plugin/skills/adopt/redaction-check.sh ]
}

# fenced_commands <prefix>: the skill's shell commands that start with <prefix>.
fenced_commands() {
  awk -v p="$1" '/^```/ { in_sh = ($0 == "```sh"); next } in_sh && index($0, p) == 1' \
    plugin/skills/adopt/SKILL.md
}

# The server is down: a command the client accepts gets as far as the
# connection. Exit 2 means the command as written could never have run.
@test "every arb command the adopt skill shows is complete when the server is down" {
  arb="$BATS_TEST_TMPDIR/arb"
  go build -o "$arb" ./cmd/arb
  export ARB_SERVER=http://127.0.0.1:1 XDG_CONFIG_HOME="$BATS_TEST_TMPDIR/config"
  unset ARB_API_KEY ARB_CA_CERT ARBITRON_TOKEN
  printf 'x\n' > "$BATS_TEST_TMPDIR/local-file"

  commands="$(fenced_commands 'arb ')"
  [ -n "$commands" ]
  bad=0
  while IFS= read -r line; do
    line="${line//<name>/ARB-fix}"
    line="${line//<path>/x.sh}"
    line="${line//<local-file>/$BATS_TEST_TMPDIR/local-file}"
    line="${line//<provider>/openrouter}"
    line="${line//<url>/https://example.com/v1}"
    line="${line//<manifest-file>/samples/ARB-fix/workflow.json}"
    read -r -a words <<< "$line"
    run "$arb" "${words[@]:1}" <<< "placeholder"
    if [ "$status" -eq 2 ]; then
      printf 'usage error: %s\n%s\n' "$line" "$output"
      bad=1
    fi
  done <<< "$commands"
  [ "$bad" -eq 0 ]
}

# adopted_project: a new git repository holding only what the adopt skill
# copies in; sets $scan to the skill's own ledger scan command.
adopted_project() {
  scan="$(awk '/^git ls-files /, /xargs /' plugin/skills/adopt/SKILL.md)"
  [ -n "$scan" ]
  project="$BATS_TEST_TMPDIR/project"
  mkdir -p "$project/scripts/ops" "$project/docs/state/orchestrator/journal" \
    "$project/docs/decision-requests" "$project/docs/decisions"
  cp -p plugin/skills/adopt/redaction-check.sh "$project/scripts/ops/"
  cd "$project"
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
  export HOME="$BATS_TEST_TMPDIR/home"
  mkdir -p "$HOME/.arbitron"
  : > "$HOME/.arbitron/redaction-denylist"
}

@test "the adopt ledger scan passes a clean ledger and fails on a private address" {
  adopted_project
  git init -q
  echo "ordinary prose" > "docs/state/orchestrator/journal/a day.md"
  run bash -c "$scan"
  echo "$output"
  [ "$status" -eq 0 ]
  [[ "$output" == *"redaction-check: clean"* ]]

  # Assembled at run time so this file never holds the address.
  printf 'host 10.%s\n' 1.2.3 > docs/decisions/0001.md
  run bash -c "$scan"
  echo "$output"
  [ "$status" -ne 0 ]
  [[ "$output" == *"docs/decisions/0001.md:1: ip"* ]]
}

@test "the adopt ledger scan does not report clean when it has nothing to scan" {
  adopted_project
  # An empty ledger.
  git init -q
  run bash -c "$scan"
  echo "$output"
  [ "$status" -ne 0 ]
  [[ "$output" != *"redaction-check: clean"* ]]

  # git itself fails: not a repository.
  rm -rf .git
  echo "ordinary prose" > docs/decisions/0001.md
  GIT_CEILING_DIRECTORIES="$BATS_TEST_TMPDIR" run bash -c "$scan"
  echo "$output"
  [ "$status" -ne 0 ]
  [[ "$output" != *"redaction-check: clean"* ]]
}

@test "the adopt ledger folders survive a fresh checkout" {
  # The first shell block of the Ledger section, run as written.
  setup_ledger="$(awk '/^## / { s = ($0 == "## Ledger") } s && /^```/ { if (in_sh) exit; in_sh = ($0 == "```sh"); next } in_sh' \
    plugin/skills/adopt/SKILL.md)"
  [ -n "$setup_ledger" ]
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
  project="$BATS_TEST_TMPDIR/project"
  git init -q "$project"
  cd "$project"
  mkdir -p docs/decisions
  echo "kept" > docs/decisions/README.md
  bash -euc "$setup_ledger"
  [ "$(cat docs/decisions/README.md)" = "kept" ]
  git add -A
  git -c user.name=t -c user.email=t@example.com commit -qm ledger
  git clone -q "$project" "$BATS_TEST_TMPDIR/fresh"
  for d in docs/state/orchestrator/journal docs/state/orchestrator/arbitron-export \
    docs/decision-requests docs/decisions; do
    [ -d "$BATS_TEST_TMPDIR/fresh/$d" ]
  done
}

@test "the adopt redaction scans fail when there is no denylist" {
  diff_scan="$(grep -E '^scripts/ops/redaction-check.sh .*--diff ' plugin/skills/adopt/SKILL.md)"
  [ -n "$diff_scan" ]
  adopted_project
  git init -q
  echo "ordinary prose" > docs/decisions/0001.md
  git add -A
  git -c user.name=t -c user.email=t@example.com commit -qm base
  diff_scan="${diff_scan//<base>/HEAD}"
  diff_scan="${diff_scan//<ledger-path>.../docs\/decisions}"

  # No denylist anywhere, including the machine-wide one.
  sed -i "s|/etc/arbitron/redaction-denylist|$BATS_TEST_TMPDIR/none|" scripts/ops/redaction-check.sh
  unset ARB_REDACT_DENYLIST
  export HOME="$BATS_TEST_TMPDIR/nohome"
  for command in "$scan" "$diff_scan"; do
    run bash -c "$command"
    echo "$output"
    [ "$status" -ne 0 ]
    [[ "$output" == *"no denylist found (required)"* ]]
    [[ "$output" != *"redaction-check: clean"* ]]
  done
}

@test "the adopt redaction scans use the denylist the skill has the owner fill" {
  diff_scan="$(grep -E '^scripts/ops/redaction-check.sh .*--diff ' plugin/skills/adopt/SKILL.md)"
  [ -n "$diff_scan" ]
  adopted_project
  git init -q
  git -c user.name=t -c user.email=t@example.com commit -qm base --allow-empty
  # Assembled at run time so this file never holds the listed name.
  name="zebra$(printf 'quartz')"
  printf '%s\n' "$name" > "$HOME/.arbitron/redaction-denylist"
  printf 'about %s\n' "$name" > docs/decisions/0001.md
  git add -A
  git -c user.name=t -c user.email=t@example.com commit -qm change
  diff_scan="${diff_scan//<base>/HEAD~1}"
  diff_scan="${diff_scan//<ledger-path>.../docs\/decisions}"

  # A conflicting default must not take the place of the filled list.
  : > "$BATS_TEST_TMPDIR/other"
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/other"
  for command in "$scan" "$diff_scan"; do
    run bash -c "$command"
    echo "$output"
    [ "$status" -ne 0 ]
    [[ "$output" == *": denylist"* ]]
  done
}

@test "the adopt manifest copy takes the new name and drops the original identity" {
  command="$(fenced_commands 'jq ')"
  [ -n "$command" ]
  command="${command//<new-name>/ARB-demo-fix}"
  command="${command//<name>/ARB-fix}"
  command="${command//<manifest-file>/$BATS_TEST_TMPDIR/manifest.json}"
  bash -euc "$command"
  [ "$(jq -r .name "$BATS_TEST_TMPDIR/manifest.json")" = "ARB-demo-fix" ]
  [ "$(jq 'has("id")' "$BATS_TEST_TMPDIR/manifest.json")" = "false" ]
}

# section <heading>: the text of one "## " section of the skill.
section() {
  awk -v h="## $1" '/^## / { s = ($0 == h) } s' plugin/skills/adopt/SKILL.md
}

@test "the adopt skill applies the customized manifest before it validates" {
  update="$(grep -nxF 'arb workflow update <new-name> --file <manifest-file>' plugin/skills/adopt/SKILL.md | cut -d: -f1)"
  validate="$(grep -nxF 'arb workflow validate <name>' plugin/skills/adopt/SKILL.md | cut -d: -f1)"
  [ -n "$update" ]
  [ -n "$validate" ]
  [ "$update" -lt "$validate" ]
}

@test "the adopt project library stays out of the path the bundled install writes" {
  writes="$(section "Project lib" | grep '^arb workflow files write @lib ')"
  [ "$writes" = "arb workflow files write @lib <project>/<path> --file <local-file>" ]
  [[ "$(section "Starter workflows")" == *'@lib/<project>/'* ]]
}

@test "the adopt skill keeps the ARB prefix on a renamed workflow" {
  text="$(section "Starter workflows")"
  [[ "$text" == *'`ARB-<project>-fix`'* ]]
  [[ "$text" != *'<project>-ARB-'* ]]
}

@test "the adopt skill installs the trusted tools on the execution host" {
  text="$(section "Starter workflows")"
  [[ "$text" == *'execution host'* ]]
  [[ "$text" == *$'\nsh scripts/arb/install-lib.sh --base-url http://127.0.0.1:<port>\n'* ]]
  [[ "$text" == *$'\nls -l "${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}/bin"\n'* ]]
}

@test "the adopt skill validates the workflows before it creates a connection or profile" {
  text="$(section "Connections and profiles")"
  before="${text%%arb workflow validate <name>*}"
  [ "$before" != "$text" ]
  [[ "$before" != *'arb connection create'* ]]
  [[ "$before" != *'arb profile create'* ]]
}
