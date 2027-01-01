#!/usr/bin/env bats
# shellcheck disable=SC2016  # backticks in single quotes are literal markdown

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "claude loads the orchestrator agent and it names the cycle the rules and the skills it drives" {
  [ -f plugin/agents/orchestrator.md ]

  local f=plugin/agents/orchestrator.md
  local h
  h="$(mktemp -d "$BATS_TEST_TMPDIR/home.XXXXXX")" || return 1
  run env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin
  [ "$status" -eq 0 ]
  printf '%s' "$output" | jq -e '.success == true and (.provides.agents | index("arbitron:orchestrator") != null)' || return 1

  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "orchestrator" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qiw goal || return 1
  printf '%s' "$description" | grep -qiw ledger || return 1

  assert_links "$f" docs/method/roles.md docs/method/cycle.md docs/method/rules.md \
    docs/method/shared-server.md docs/method/decision-requests.md docs/method/ledger.md

  local skill
  for skill in goal catch-me-up decision-request answer-for-owner pause; do
    assert_has "$f" "$skill" || return 1
    [ -d "plugin/skills/$skill" ] || return 1
  done

  local literal
  for literal in 'does not do the work' \
    'never restarts the server outside the maintenance hold' \
    'pauses runs as its hold requires' \
    "a peer session's guess is never the owner's answer" \
    'arb instance list'; do
    assert_has "$f" "$literal" || return 1
  done

  assert_no_mcp_tool "$f"
}

agent=plugin/agents/orchestrator.md

# folded <file>: the file on one line, so a rule that wraps still matches.
folded() {
  [ -r "$1" ] || {
    printf '%s: cannot read file\n' "$1" >&2
    return 1
  }
  tr -s '[:space:]' ' ' < "$1"
}

# fixture <text>: a scratch markdown file holding <text>.
fixture() {
  printf '%s\n' "$1" > "$BATS_TEST_TMPDIR/agent.md"
  printf '%s\n' "$BATS_TEST_TMPDIR/agent.md"
}

# assert_loads_clean <plugin dir>: claude loads the agent with no error and no
# warning. Validation succeeds for an agent with no front matter and only warns.
assert_loads_clean() {
  local h out
  h="$(mktemp -d "$BATS_TEST_TMPDIR/home.XXXXXX")" || return 1
  out="$(env -i PATH="$PATH" HOME="$h" claude plugin validate --json "$1")" || return 1
  if ! jq -e '(.provides.agents | index("arbitron:orchestrator") != null)
      and ([.contents[] | select(.file | endswith("/agents/orchestrator.md"))
        | .errors[], .warnings[]] == [])' <<<"$out" >/dev/null; then
    printf '%s: the orchestrator agent does not load cleanly\n' "$1" >&2
    return 1
  fi
}

# assert_repo_links <file>: every link is a page of this repository that exists.
assert_repo_links() {
  local text target path found=0
  local base=https://github.com/dbinky/arbitron/blob/main/
  text="$(folded "$1")" || return 1
  while IFS= read -r target; do
    found=1
    path="${target#"$base"}"
    path="${path%%#*}"
    if [[ "$target" != "$base"* ]] || [ ! -f "$path" ]; then
      printf '%s: not a page of this repository: %s\n' "$1" "$target" >&2
      return 1
    fi
  done < <(grep -oE '\]\([^)]*\)' <<<"$text" | sed -E 's/^\]\(//; s/\)$//')
  [ "$found" -eq 1 ] || {
    printf '%s: no links\n' "$1" >&2
    return 1
  }
}

# assert_arb_commands <file> <catalog>: every `arb ...` span names a command and
# flags that the catalog from `arb commands --json` lists.
assert_arb_commands() {
  local text span words found=0 word
  text="$(folded "$1")" || return 1
  jq -e 'length > 0' "$2" >/dev/null 2>&1 || {
    printf '%s: no command catalog\n' "$2" >&2
    return 1
  }
  while IFS= read -r span; do
    found=1
    read -ra words <<<"$span"
    local path="${words[1]:-} ${words[2]:-}"
    jq -e --arg p "$path" 'any(.[]; .path == $p)' "$2" >/dev/null || {
      printf '%s: no such command: %s\n' "$1" "$span" >&2
      return 1
    }
    for word in "${words[@]:3}"; do
      [[ "$word" == --* ]] || continue
      jq -e --arg p "$path" --arg f "${word#--}" \
        'any(.[]; .path == $p and any(.flags[]; .name == $f))' "$2" >/dev/null || {
        printf '%s: no such flag: %s\n' "$1" "$span" >&2
        return 1
      }
    done
  done < <(grep -oE '`arb [^`]*`' <<<"$text" | tr -d '`')
  [ "$found" -eq 1 ] || {
    printf '%s: no arb command\n' "$1" >&2
    return 1
  }
}

# assert_skills_exist <file>: every "`name` skill" is a plugin skill of that name.
assert_skills_exist() {
  local text name found=0
  text="$(folded "$1")" || return 1
  while IFS= read -r name; do
    found=1
    if [ "$(skill_front_matter "plugin/skills/$name/SKILL.md" name)" != "$name" ]; then
      printf '%s: no such plugin skill: %s\n' "$1" "$name" >&2
      return 1
    fi
  done < <(grep -oE '`[^` ]+` skill' <<<"$text" | cut -d'`' -f2)
  [ "$found" -eq 1 ] || {
    printf '%s: names no skill\n' "$1" >&2
    return 1
  }
}

@test "the orchestrator agent loads with no error or warning" {
  assert_loads_clean plugin
}

@test "the load check rejects an agent that lost its front matter" {
  local copy="$BATS_TEST_TMPDIR/copy"
  cp -r plugin "$copy"
  printf '# Orchestrator\n' > "$copy/agents/orchestrator.md"
  run assert_loads_clean "$copy"
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not load cleanly"* ]]
  rm "$copy/agents/orchestrator.md"
  run assert_loads_clean "$copy"
  [ "$status" -eq 1 ]
}

@test "every orchestrator agent link is an existing page of this repository" {
  assert_repo_links "$agent"
}

@test "the link check rejects a missing page a foreign host and no links" {
  local base=https://github.com/dbinky/arbitron/blob/main
  run assert_repo_links "$(fixture "[a]($base/docs/method/absent.md)")"
  [ "$status" -eq 1 ]
  run assert_repo_links "$(fixture '[a](https://example.com/docs/method/cycle.md)')"
  [ "$status" -eq 1 ]
  run assert_repo_links "$(fixture 'docs/method/cycle.md')"
  [ "$status" -eq 1 ]
  run assert_repo_links "$(fixture "[a]($base/docs/method/cycle.md#capacity)")"
  [ "$status" -eq 0 ]
}

@test "every arb command and flag in the orchestrator agent exists" {
  local catalog="$BATS_TEST_TMPDIR/commands.json"
  go run ./cmd/arb commands --json > "$catalog"
  assert_arb_commands "$agent" "$catalog"
}

@test "the command check rejects unknown commands and flags and a missing catalog" {
  local catalog="$BATS_TEST_TMPDIR/commands.json"
  printf '[{"path":"instance list","flags":[{"name":"state"}]}]\n' > "$catalog"
  run assert_arb_commands "$(fixture 'Use `arb instance frobnicate`.')" "$catalog"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no such command"* ]]
  run assert_arb_commands "$(fixture 'Use `arb instance list --nope`.')" "$catalog"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no such flag"* ]]
  run assert_arb_commands "$(fixture 'No commands.')" "$catalog"
  [ "$status" -eq 1 ]
  : > "$catalog"
  run assert_arb_commands "$(fixture 'Use `arb instance list`.')" "$catalog"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no command catalog"* ]]
}

@test "every skill the orchestrator agent names is a plugin skill" {
  assert_skills_exist "$agent"
}

@test "the skill check rejects an unknown skill and a file naming none" {
  run assert_skills_exist "$(fixture 'Use the `absent` skill.')"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no such plugin skill"* ]]
  run assert_skills_exist "$(fixture 'Use no skill.')"
  [ "$status" -eq 1 ]
}

@test "the orchestrator agent keeps the limits of the hold and the owner answer rules" {
  local text literal
  text="$(folded "$agent")"
  for literal in \
    'you start, retry, pause, resume and cancel nothing' \
    'a session holding its own flag' \
    'with its hold key, exactly the runs it paused before it removes the flag' \
    'only when it comes from the owner, relayed with where and when' \
    'a reversible request that is not about money, prod outside promotion or another person' \
    'unanswered 24 hours after it is published' \
    'nothing while a hold flag exists'; do
    grep -qF -- "$literal" <<<"$text" || {
      printf 'missing rule: %s\n' "$literal" >&2
      return 1
    }
  done
}
