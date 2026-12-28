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
  if ! h="$(mktemp -d)"; then
    return 1
  fi
  [ -n "$h" ] || return 1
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

front_matter_value() {
  local key="$1"
  python3 -I -c '
import re
import sys

key = sys.argv[1]
text = sys.stdin.read()


def parse_scalar(raw):
    s = raw.strip()
    if s == "" or s.startswith("#"):
        return ""
    if s[0] == "\u0027":
        out = []
        i = 1
        n = len(s)
        closed = False
        while i < n:
            c = s[i]
            if c == "\u0027":
                if i + 1 < n and s[i + 1] == "\u0027":
                    out.append("\u0027")
                    i += 2
                    continue
                closed = True
                i += 1
                break
            out.append(c)
            i += 1
        if not closed:
            raise ValueError("unterminated single-quoted scalar")
        rest = s[i:].strip()
        if rest and not rest.startswith("#"):
            raise ValueError("trailing text after scalar")
        return "".join(out)
    if s[0] == "\"":
        out = []
        i = 1
        n = len(s)
        closed = False
        escapes = {
            "0": "\0", "a": "\a", "b": "\b", "t": "\t",
            "n": "\n", "v": "\v", "f": "\f", "r": "\r",
            "e": "\x1b", " ": " ", "\"": "\"", "/": "/",
            "\\": "\\", "N": "\u0085", "_": "\u00a0",
            "L": "\u2028", "P": "\u2029",
        }
        while i < n:
            c = s[i]
            if c == "\"":
                closed = True
                i += 1
                break
            if c == "\\":
                i += 1
                if i >= n:
                    raise ValueError("unterminated escape")
                e = s[i]
                if e in escapes:
                    out.append(escapes[e])
                    i += 1
                elif e in ("x", "u", "U"):
                    width = {"x": 2, "u": 4, "U": 8}[e]
                    h = s[i + 1:i + 1 + width]
                    if len(h) != width or any(ch not in "0123456789abcdefABCDEF" for ch in h):
                        raise ValueError("bad hex escape")
                    out.append(chr(int(h, 16)))
                    i += 1 + width
                else:
                    raise ValueError("unknown escape")
            else:
                out.append(c)
                i += 1
        if not closed:
            raise ValueError("unterminated double-quoted scalar")
        rest = s[i:].strip()
        if rest and not rest.startswith("#"):
            raise ValueError("trailing text after scalar")
        return "".join(out)
    if s[0] in "|>":
        raise ValueError("unsupported block scalar")
    m = re.search(r"[ \t]#", s)
    if m:
        s = s[:m.start()].rstrip()
    if s in ("~", "null", "Null", "NULL"):
        return ""
    return s


found = False
value = ""
for line in text.splitlines():
    if line[:1] in (" ", "\t") or not line.strip() or line.lstrip().startswith("#"):
        continue
    m = re.match(r"^([A-Za-z0-9_-]+):(?:[ \t]*(.*))?$", line)
    if not m or m.group(1) != key:
        continue
    if found:
        sys.exit(1)
    found = True
    try:
        value = parse_scalar(m.group(2) or "")
    except ValueError:
        sys.exit(1)
if not found:
    sys.exit(1)
sys.stdout.write(value)
' "$key"
}

plugin_manifest_contract() {
  jq -e '
    .name == "arbitron" and
    (.version | type == "string" and test("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*)|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\\.((0|[1-9][0-9]*)|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?(\\+[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?$")) and
    (.author | type == "object" and (.name | type == "string" and length > 0))
  ' "$1"
}

marketplace_contract() {
  jq -e '.plugins | length == 1 and .[0].name == "arbitron" and .[0].source == "./plugin"' "$1"
}

plugin_layout_errors() {
  local plugin="$1" problems=0
  local dirs dir name desc fm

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
    if ! name="$(printf '%s\n' "$fm" | front_matter_value name)"; then
      echo "invalid front matter name: $dir/SKILL.md"
      problems=1
      continue
    fi
    if ! desc="$(printf '%s\n' "$fm" | front_matter_value description)"; then
      echo "invalid front matter description: $dir/SKILL.md"
      problems=1
      continue
    fi
    if [ "$name" != "$(basename "$dir")" ]; then
      echo "front matter name '$name' does not match directory $(basename "$dir"): $dir/SKILL.md"
      problems=1
    fi
    if [ -z "$desc" ]; then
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

  for version in "" latest 1.2 v1.2.3 01.2.3 1.02.3 1.2.03 1.2.3- 1.2.3+ 1.2.3-a..b \
    1.2.3-01 1.2.3-1.02 1.2.3-alpha.01; do
    jq --arg v "$version" '.version = $v' "$backup" > "$manifest"
    run plugin_manifest_contract "$manifest"
    [ "$status" -ne 0 ] || { echo "accepted bad version '$version'"; return 1; }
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

@test "the layout check parses quoted skill front matter values" {
  local repo fixture skill
  repo="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  fixture="$BATS_TEST_TMPDIR/quoted-front-matter"
  skill="$fixture/plugin/skills/workflow-running/SKILL.md"

  fresh_plugin_fixture "$repo" "$fixture"
  sed -e 's/^name: workflow-running$/name: "workflow-running"/' \
      -e "s/^description: .*/description: 'Trigger, monitor, and participate in Arbitron workflows'/" \
      "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -eq 0 ]

  fresh_plugin_fixture "$repo" "$fixture"
  sed 's/^description: .*/description: ""/' "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"empty description"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  sed "s/^description: .*/description: ''/" "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"empty description"* ]]

  fresh_plugin_fixture "$repo" "$fixture"
  sed 's/^name: workflow-running$/name: "wrong"/' "$skill" > "$skill.tmp"
  mv "$skill.tmp" "$skill"
  run plugin_layout_errors "$fixture/plugin"
  [ "$status" -ne 0 ]
  [[ "$output" == *"does not match directory"* ]]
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

@test "the claude helper fails closed when no temporary home can be created" {
  local stub old_path sentinel
  stub="$BATS_TEST_TMPDIR/no-mktemp"
  sentinel="$BATS_TEST_TMPDIR/claude-invoked"
  mkdir -p "$stub"
  cat > "$stub/mktemp" <<'STUB'
#!/usr/bin/env bash
exit 1
STUB
  cat > "$stub/claude" <<STUB
#!/usr/bin/env bash
touch "$sentinel"
exit 0
STUB
  chmod +x "$stub/mktemp" "$stub/claude"
  old_path="$PATH"
  PATH="$stub:$old_path"
  run claude_isolated plugin validate --json plugin
  PATH="$old_path"
  [ "$status" -ne 0 ]
  [ ! -e "$sentinel" ]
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
