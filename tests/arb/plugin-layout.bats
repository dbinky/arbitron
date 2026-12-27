#!/usr/bin/env bats
#
# The Arbitron plugin and the repository marketplace use the layout Claude Code
# loads: plugin/.claude-plugin/plugin.json, skills/<name>/SKILL.md and
# plugin/.mcp.json under mcpServers, plus .claude-plugin/marketplace.json at the
# repository root. The real claude CLI validates the manifests with a fresh
# empty HOME and no inherited environment.

bats_require_minimum_version 1.5.0

claude_isolated() {
  local h rc=0
  h="$(mktemp -d)"
  env -i PATH="$PATH" HOME="$h" claude "$@" || rc=$?
  rm -rf "$h"
  return "$rc"
}

skill_front_matter() {
  awk '
    NR == 1 && $0 == "---" { on = 1; next }
    on && $0 == "---" { closed = 1; exit }
    on { print }
    END { if (!closed) exit 1 }
  ' "$1"
}

# Prints the YAML front matter on stdin as JSON, decoded with the repository's
# own YAML library. The program is built once per test file run.
front_matter_json() {
  local bin="$BATS_FILE_TMPDIR/front-matter" src
  if [ ! -x "$bin" ]; then
    src="$BATS_FILE_TMPDIR/front-matter.go"
    cat > "$src" <<'GO'
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

func main() {
	raw, err := io.ReadAll(os.Stdin)
	var doc map[string]any
	if err == nil {
		err = yaml.Unmarshal(raw, &doc)
	}
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(doc)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
GO
    (cd "$BATS_TEST_DIRNAME/../.." && go build -o "$bin" "$src") || return 1
  fi
  "$bin"
}

plugin_manifest_contract() {
  # SemVer 2.0.0, as in scripts/ci/claude-cli-check.sh: no leading zero in a
  # number, no empty identifier.
  jq -e '
    "(0|[1-9][0-9]*)" as $num |
    "(\($num)|[0-9]*[A-Za-z-][0-9A-Za-z-]*)" as $pre |
    "[0-9A-Za-z-]+" as $build |
    ("\\A\($num)[.]\($num)[.]\($num)" +
      "(-\($pre)([.]\($pre))*)?([+]\($build)([.]\($build))*)?\\z") as $semver |
    .name == "arbitron" and
    (.version | type == "string" and test($semver)) and
    (.author | type == "object" and (.name | type == "string" and length > 0))
  ' "$1"
}

marketplace_contract() {
  jq -e '.plugins | length == 1 and .[0].name == "arbitron" and .[0].source == "./plugin"' "$1"
}

plugin_layout_errors() {
  local plugin="$1" problems=0
  local dirs dir fm doc

  dirs="$(find "$plugin/skills" -mindepth 1 -maxdepth 1 -type d -print 2>/dev/null | LC_ALL=C sort)"
  if [ -z "$dirs" ]; then
    echo "no skill directories under $plugin/skills"
    problems=1
  fi

  if [ -n "$(find "$plugin/skills" -mindepth 1 -maxdepth 1 -type f -name '*.md' -print -quit 2>/dev/null)" ]; then
    echo "flat markdown file directly under $plugin/skills"
    problems=1
  fi

  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    if [ ! -f "$dir/SKILL.md" ]; then
      echo "missing SKILL.md: $dir"
      problems=1
      continue
    fi
    if ! fm="$(skill_front_matter "$dir/SKILL.md")"; then
      echo "missing or unterminated front matter: $dir/SKILL.md"
      problems=1
      continue
    fi
    if ! doc="$(printf '%s\n' "$fm" | front_matter_json)"; then
      echo "invalid front matter YAML: $dir/SKILL.md"
      problems=1
      continue
    fi
    if ! jq -e --arg dir "$(basename "$dir")" '.name == $dir' <<< "$doc" >/dev/null; then
      echo "front matter name does not match directory $(basename "$dir"): $dir/SKILL.md"
      problems=1
    fi
    if ! jq -e '.description | type == "string" and length > 0' <<< "$doc" >/dev/null; then
      echo "empty description: $dir/SKILL.md"
      problems=1
    fi
  done <<< "$dirs"

  if ! jq -e '.mcpServers.arbitron.command == "arbitron" and .mcpServers.arbitron.args == ["mcp"]' \
      "$plugin/.mcp.json" >/dev/null 2>&1; then
    echo "invalid MCP configuration: $plugin/.mcp.json"
    problems=1
  fi

  if [ -e "$plugin/plugin.json" ]; then
    echo "legacy manifest present: $plugin/plugin.json"
    problems=1
  fi
  if [ -e "$plugin/mcp" ]; then
    echo "legacy MCP directory present: $plugin/mcp"
    problems=1
  fi

  return "$problems"
}

fresh_plugin_fixture() {
  local repo="$1" dest="$2"
  rm -rf "$dest"
  mkdir -p "$dest"
  cp -R "$repo/plugin" "$dest/plugin"
}

copy_repo_fixture() {
  local repo="$1" dest="$2"
  fresh_plugin_fixture "$repo" "$dest"
  mkdir -p "$dest/.claude-plugin"
  cp "$repo/.claude-plugin/marketplace.json" "$dest/.claude-plugin/marketplace.json"
}

@test "claude loads the arbitron plugin from its manifest with every skill directory" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  plugin_manifest_contract plugin/.claude-plugin/plugin.json

  run claude_isolated plugin validate --json plugin
  [ "$status" -eq 0 ]
  local report="$output"
  printf '%s' "$report" | jq -e '.success == true and (.manifest.errors == [])'

  local expected actual
  expected="$(find plugin/skills -mindepth 1 -maxdepth 1 -type d -printf '%f\n' | LC_ALL=C sort | sed 's/^/arbitron:/')"
  actual="$(printf '%s' "$report" | jq -r '.provides.skills | sort | .[]')"
  [ "$actual" = "$expected" ]
  for skill in arbitron:workflow-authoring arbitron:workflow-running arbitron:workflow-scheduling; do
    printf '%s\n' "$actual" | grep -qxF "$skill"
  done

  printf '%s' "$report" | jq -e '.provides.mcpServers == [
    {"name": "arbitron", "type": "stdio", "target": "arbitron", "args": ["mcp"]}
  ]'
}

@test "claude loads the repository marketplace that lists the plugin" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  run claude_isolated plugin validate --json .
  [ "$status" -eq 0 ]
  printf '%s' "$output" | jq -e '.success == true and .manifest.type == "marketplace"'

  marketplace_contract .claude-plugin/marketplace.json
}

@test "the plugin files use the loadable layout" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  plugin_layout_errors plugin
}

@test "the plugin manifest contract rejects invalid versions and authors" {
  local repo fixture manifest backup version
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/plugin-manifest"
  fresh_plugin_fixture "$repo" "$fixture"
  manifest="$fixture/plugin/.claude-plugin/plugin.json"
  backup="$BATS_TEST_TMPDIR/plugin.json"
  cp "$manifest" "$backup"

  for version in "" latest 1.2 v1.2.3 01.2.3 1.02.3 1.2.03 1.2.3- 1.2.3+ 1.2.3-a..b 1.2.3-01 1.2.3-a.00 $'1.2.3\n'; do
    jq --arg v "$version" '.version = $v' "$backup" > "$manifest"
    run plugin_manifest_contract "$manifest"
    [ "$status" -ne 0 ] || { echo "accepted bad version '$version'"; return 1; }
  done

  for version in 0.0.0 1.2.3-0 1.2.3-0a 1.2.3-rc.1+001; do
    jq --arg v "$version" '.version = $v' "$backup" > "$manifest"
    run plugin_manifest_contract "$manifest"
    [ "$status" -eq 0 ] || { echo "rejected good version '$version'"; return 1; }
  done

  jq '.author = "dbinky"' "$backup" > "$manifest"
  run plugin_manifest_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.author = {}' "$backup" > "$manifest"
  run plugin_manifest_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.author = {"name": ""}' "$backup" > "$manifest"
  run plugin_manifest_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.name = "other"' "$backup" > "$manifest"
  run plugin_manifest_contract "$manifest"
  [ "$status" -ne 0 ]
}

@test "the marketplace contract rejects extra or wrong plugin entries" {
  local repo fixture manifest backup
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/marketplace"
  copy_repo_fixture "$repo" "$fixture"
  manifest="$fixture/.claude-plugin/marketplace.json"
  backup="$BATS_TEST_TMPDIR/marketplace.json"
  cp "$manifest" "$backup"

  jq '.plugins += [{"name": "other", "source": "./other"}]' "$backup" > "$manifest"
  run marketplace_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.plugins[0].name = "other"' "$backup" > "$manifest"
  run marketplace_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.plugins[0].source = "./elsewhere"' "$backup" > "$manifest"
  run marketplace_contract "$manifest"
  [ "$status" -ne 0 ]

  jq '.plugins = []' "$backup" > "$manifest"
  run marketplace_contract "$manifest"
  [ "$status" -ne 0 ]
}

@test "claude rejects plugin manifests that are not loadable" {
  local repo fixture manifest backup
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/bad-plugin-manifest"
  copy_repo_fixture "$repo" "$fixture"
  manifest="$fixture/plugin/.claude-plugin/plugin.json"
  backup="$BATS_TEST_TMPDIR/plugin.json"
  cp "$manifest" "$backup"

  jq '.author = "dbinky"' "$backup" > "$manifest"
  run claude_isolated plugin validate --json "$fixture/plugin"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | jq -e '.success == false'

  jq 'del(.name)' "$backup" > "$manifest"
  run claude_isolated plugin validate --json "$fixture/plugin"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | jq -e '.success == false'

  printf '{not json\n' > "$manifest"
  run claude_isolated plugin validate --json "$fixture/plugin"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | jq -e '.success == false'
}

@test "claude rejects malformed plugin MCP configuration" {
  local repo fixture mcp backup
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/bad-plugin-mcp"
  copy_repo_fixture "$repo" "$fixture"
  mcp="$fixture/plugin/.mcp.json"
  backup="$BATS_TEST_TMPDIR/mcp.json"
  cp "$mcp" "$backup"

  printf '{not json\n' > "$mcp"
  run claude_isolated plugin validate --json "$fixture/plugin"
  [ "$status" -ne 0 ]

  jq 'del(.mcpServers.arbitron.command)' "$backup" > "$mcp"
  run claude_isolated plugin validate --json "$fixture/plugin"
  [ "$status" -ne 0 ]
}

@test "claude rejects a marketplace manifest without its name or plugin source" {
  local repo fixture manifest backup
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/bad-marketplace"
  copy_repo_fixture "$repo" "$fixture"
  manifest="$fixture/.claude-plugin/marketplace.json"
  backup="$BATS_TEST_TMPDIR/marketplace.json"
  cp "$manifest" "$backup"

  jq 'del(.name)' "$backup" > "$manifest"
  run claude_isolated plugin validate --json "$fixture"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | jq -e '.success == false'

  jq 'del(.plugins[0].source)' "$backup" > "$manifest"
  run claude_isolated plugin validate --json "$fixture"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | jq -e '.success == false'
}

@test "the layout check rejects malformed skill directories" {
  local repo fixture
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/bad-layout"

  fresh_plugin_fixture "$repo" "$fixture"
  rm "$fixture/plugin/skills/workflow-running/SKILL.md"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"missing SKILL.md"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  printf '%s\n' '---' 'name: workflow-running' 'description: x' \
    > "$fixture/plugin/skills/workflow-running/SKILL.md"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"unterminated front matter"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  printf '%s\n' 'name: workflow-running' 'description: x' \
    > "$fixture/plugin/skills/workflow-running/SKILL.md"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"unterminated front matter"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  local skill="$fixture/plugin/skills/workflow-running/SKILL.md"
  sed 's/^name: workflow-running$/name: wrong/' "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"does not match directory"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  skill="$fixture/plugin/skills/workflow-running/SKILL.md"
  sed 's/^description: .*/description:/' "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"empty description"* ]]

  local value
  for value in '""' "''" '~' '[x]'; do
    fresh_plugin_fixture "$repo" "$fixture"
    sed "s/^description: .*/description: $value/" "$skill" > "$skill.tmp"
    mv "$skill.tmp" "$skill"
    run plugin_layout_errors "$fixture/plugin"
    [ "$status" -ne 0 ] || { echo "accepted description $value"; return 1; }
    [[ "$output" == *"empty description"* ]]
  done

  fresh_plugin_fixture "$repo" "$fixture"
  sed 's/^description: .*/description: a: b/' "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid front matter YAML"* ]]

  for value in '"workflow-running"' "'workflow-running'" 'workflow-running # comment'; do
    fresh_plugin_fixture "$repo" "$fixture"
    sed "s/^name: .*/name: $value/" "$skill" > "$skill.tmp"
    mv "$skill.tmp" "$skill"
    run plugin_layout_errors "$fixture/plugin"
    [ "$status" -eq 0 ] || { echo "rejected name $value: $output"; return 1; }
  done

  fresh_plugin_fixture "$repo" "$fixture"
  : > "$fixture/plugin/skills/legacy.md"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"flat markdown file"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  rm -rf "${fixture:?}/plugin/skills/"*
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"no skill directories"* ]]
}

@test "the layout check rejects an invalid MCP config or legacy layout" {
  local repo fixture tmp mcp
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/bad-mcp-layout"
  tmp="$BATS_TEST_TMPDIR/mcp.tmp"

  fresh_plugin_fixture "$repo" "$fixture"
  mcp="$fixture/plugin/.mcp.json"
  printf '{not json\n' > "$mcp"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid MCP configuration"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  mcp="$fixture/plugin/.mcp.json"
  jq '.mcpServers.arbitron.command = "other"' "$mcp" > "$tmp"
  mv "$tmp" "$mcp"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid MCP configuration"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  mcp="$fixture/plugin/.mcp.json"
  jq '.mcpServers.arbitron.args = ["serve"]' "$mcp" > "$tmp"
  mv "$tmp" "$mcp"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid MCP configuration"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  mcp="$fixture/plugin/.mcp.json"
  jq '.mcpServers = {}' "$mcp" > "$tmp"
  mv "$tmp" "$mcp"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"invalid MCP configuration"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  printf '%s\n' '{}' > "$fixture/plugin/plugin.json"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"legacy manifest present"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  mkdir -p "$fixture/plugin/mcp"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"legacy MCP directory present"* ]]
}

@test "a failing claude validation fails the helper and removes its temporary home" {
  local repo tmp stub old_path
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  tmp="$BATS_TEST_TMPDIR/tmp"
  mkdir -p "$tmp"
  export TMPDIR="$tmp"

  run claude_isolated plugin validate --json "$repo/plugin"
  [ "$status" -eq 0 ]
  [ -z "$(ls -A "$tmp")" ]

  stub="$BATS_TEST_TMPDIR/stub"
  mkdir -p "$stub"
  cat > "$stub/claude" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' '{"success": false}'
exit 1
STUB
  chmod +x "$stub/claude"
  old_path="$PATH"
  PATH="$stub:$PATH"
  run claude_isolated plugin validate --json "$repo/plugin"
  PATH="$old_path"
  [ "$status" -ne 0 ]
  [ -z "$(ls -A "$tmp")" ]
}

@test "the claude helper fails when claude is not on PATH" {
  local stub old_path tool
  stub="$BATS_TEST_TMPDIR/empty-bin"
  mkdir -p "$stub"
  for tool in env mktemp rm; do
    ln -s "$(command -v "$tool")" "$stub/$tool"
  done
  old_path="$PATH"
  PATH="$stub"
  run -127 claude_isolated --version
  PATH="$old_path"
  [ "$status" -eq 127 ]
}
