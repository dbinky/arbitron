#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the decision-request skill file loads and names the draft publish and close steps" {
  [ -f plugin/skills/decision-request/SKILL.md ]

  local f=plugin/skills/decision-request/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "decision-request" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "decision requests"

  assert_links "$f" docs/method/decision-requests.md docs/method/rules.md \
    docs/decision-requests/_template.html
  assert_sections_in_order "$f" Draft Publish Close
  assert_has "$f" 'DR-<nnn>-<project>-<decision-name>.html'
  assert_has "$f" 'Answers to DR-'
  assert_has "$f" 'scripts/ops/redaction-check.sh'
  assert_has "$f" 'arb instance get'
  assert_has "$f" "only the project's writer numbers, publishes and closes"
  assert_has "$f" 'originate with the owner'
  assert_has "$f" 'default after 24 hours'
  assert_has "$f" 'still waits for the owner'
  assert_no_mcp_tool "$f"
}

SKILL_FILE=plugin/skills/decision-request/SKILL.md

# section <heading>: the body of one "## <heading>" section as a single line,
# so a rule is matched in the section it belongs to and across line wraps.
section() {
  awk -v want="## $1" '
    /^## / { inside = ($0 == want); next }
    inside { print }
  ' "$SKILL_FILE" | tr '\n' ' ' | tr -s ' '
}

# says <text> <literal>: fixed-string match that names what is missing.
says() {
  if ! printf '%s' "$1" | grep -qF -- "$2"; then
    printf 'section is missing: %s\n' "$2" >&2
    return 1
  fi
}

@test "the decision-request skill keeps a non-writer from numbering or editing the books" {
  local draft
  draft="$(section Draft)"
  says "$draft" 'It never picks a number or edits `docs/decision-requests/`'
  says "$draft" 'sends it to the writer'
  says "$draft" '*Other: see note*'
  says "$draft" 'money, prod outside promotion or another person'
}

@test "the decision-request skill limits which requests can default" {
  local publish close
  publish="$(section Publish)"
  says "$publish" 'A request can default only if it is reversible and is about none of money, prod outside promotion or another person'
  says "$publish" 'say that it waits for the owner'
  says "$publish" 'publish nothing until it passes'
  close="$(section Close)"
  says "$close" 'A request that can default and is unanswered 24 hours after publishing'
  says "$close" 'Any other request still waits for the owner'
  says "$close" 'the owner may reverse it'
}

@test "the decision-request skill refuses answers that do not come from the owner" {
  local close
  close="$(section Close)"
  says "$close" 'Writer only'
  says "$close" 'keep where and when the owner gave it'
  says "$close" "A session's own suggestion, or a peer's guess, is never an answer"
}

@test "the decision-request skill holds the close when the redaction check fails" {
  local close
  close="$(section Close)"
  says "$close" 'Run the redaction check again, and publish nothing until it passes'
}

@test "the decision-request skill links only files and headings that exist" {
  local base='https://github.com/dbinky/arbitron/blob/main/'
  local url target path anchor count=0
  while IFS= read -r url; do
    target="${url#"$base"}"
    path="${target%%#*}"
    [ -f "$path" ] || { printf 'link to a missing file: %s\n' "$path" >&2; return 1; }
    if [ "$target" != "$path" ]; then
      anchor="${target#*#}"
      sed -n 's/^##* //p' "$path" | tr '[:upper:]' '[:lower:]' |
        sed 's/[^a-z0-9 -]//g; s/ /-/g' | grep -qxF -- "$anchor" ||
        { printf 'link to a missing heading: %s\n' "$target" >&2; return 1; }
    fi
    count=$((count + 1))
  done < <(grep -oE "${base}[^) ]+" "$SKILL_FILE")
  [ "$count" -gt 0 ]
}

@test "the decision-request skill's redaction command runs and fails closed on bad input" {
  local script=scripts/ops/redaction-check.sh
  local command="\`$script --require-denylist --files <file>...\`"
  says "$(section Publish)" "$command"
  says "$(section Close)" "$command"
  [ -x "$script" ]

  run "$script" --require-denylist --denylist /dev/null --files "$SKILL_FILE"
  [ "$status" -eq 0 ]

  run "$script" --require-denylist --denylist "$BATS_TEST_TMPDIR/no-denylist" --files "$SKILL_FILE"
  [ "$status" -eq 2 ]

  run "$script" --require-denylist --denylist /dev/null --files "$BATS_TEST_TMPDIR/missing.html"
  [ "$status" -eq 2 ]
}
