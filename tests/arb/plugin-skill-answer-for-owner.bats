#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the answer-for-owner skill file loads and names the six steps and the interactive commands" {
  [ -f plugin/skills/answer-for-owner/SKILL.md ]

  local f=plugin/skills/answer-for-owner/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "answer-for-owner" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "interactive .*step"

  assert_links "$f" docs/method/cycle.md docs/method/roles.md \
    docs/method/decision-requests.md
  assert_has "$f" 'arb interactive history'
  assert_has "$f" 'arb interactive send'
  assert_has "$f" 'arb instance get'
  assert_has "$f" '`decision-request` skill'
  assert_sections_in_order "$f" "Read the step" "Find the record" Answer "Mark provisional" Escalate Journal
  assert_has "$f" 'cites the record'
  assert_has "$f" 'provisional'
  assert_has "$f" 'becomes a decision request'
  assert_no_mcp_tool "$f"
}

SKILL_FILE=plugin/skills/answer-for-owner/SKILL.md

# section <heading>: the body of one "## <heading>" section as a single line,
# so a rule is matched in the section it belongs to and across line wraps. An
# empty heading is the text before the first section.
section() {
  awk -v want="## $1" '
    BEGIN { inside = (want == "## ") }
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

@test "the answer-for-owner skill leaves steps that are not its own to the owner" {
  local scope
  scope="$(section '')"
  says "$scope" 'the owner has not kept it for themself'
  says "$scope" 'Leave any other interactive step to the owner'
  says "$scope" 'stop and hand the step back'
}

@test "the answer-for-owner skill reads the whole step before answering" {
  local read_step
  read_step="$(section 'Read the step')"
  says "$read_step" 'confirm that the step is waiting'
  says "$read_step" 'read the whole conversation'
}

@test "the answer-for-owner skill refuses uncited, invented and unmarked answers" {
  local answer provisional
  answer="$(section Answer)"
  says "$answer" 'Every answer cites the record it rests on'
  says "$answer" 'Never invent a rule, a contract or a product decision'
  provisional="$(section 'Mark provisional')"
  says "$provisional" 'beyond a plain reading of the record is marked provisional'
  says "$provisional" 'in the reply itself'
}

@test "the answer-for-owner skill sends no guess when the record does not settle the step" {
  local escalate
  escalate="$(section Escalate)"
  says "$escalate" 'becomes a decision request, not an answer'
  says "$escalate" 'Do not send a guess: leave the step waiting'
  says "$escalate" 'carry on with work that does not depend on it'
}

@test "the answer-for-owner skill journals what the owner needs to correct an answer" {
  local journal
  journal="$(section Journal)"
  says "$journal" 'for each answer'
  says "$journal" 'the run and step, what was answered, the citation, and whether it was provisional'
}

@test "the answer-for-owner skill links only files that exist and quotes a real rule heading" {
  local base='https://github.com/dbinky/arbitron/blob/main/'
  local url path count=0
  while IFS= read -r url; do
    path="${url#"$base"}"
    [ -f "$path" ] || { printf 'link to a missing file: %s\n' "$path" >&2; return 1; }
    count=$((count + 1))
  done < <(grep -oE "${base}[^) ]+" "$SKILL_FILE")
  [ "$count" -gt 0 ]

  local rule='Interactive design steps are answered from the record'
  says "$(section '')" "(\"$rule\")"
  grep -qF -- "**$rule.**" docs/method/cycle.md
}
