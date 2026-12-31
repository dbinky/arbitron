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
