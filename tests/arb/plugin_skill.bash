# Shared checks for plugin skill files (plugin/skills/*/SKILL.md).

# Empties a passed test's directory (a default teardown).
. "${BASH_SOURCE[0]%/*}/clean-tmp.bash"

# skill_front_matter <file> <key>: print the value of <key> from the YAML
# front matter between the first two --- lines. Fails if the front matter or
# the key is missing.
_plugin_skill_front_matter_tool() {
  local repo bin src
  repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
  local dir="${BATS_TEST_TMPDIR:-${BATS_FILE_TMPDIR:-${TMPDIR:-/tmp}}}"
  bin="$dir/plugin-skill-front-matter"
  src="$dir/plugin-skill-front-matter.go"
  if [ ! -x "$bin" ]; then
    cat > "$src" <<'GO'
package main

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func main() {
	if len(os.Args) != 3 {
		os.Exit(1)
	}
	file, key := os.Args[1], os.Args[2]
	data, err := os.ReadFile(file)
	if err != nil {
		fail("%s: cannot read file for front matter", file)
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 || strings.TrimSuffix(lines[0], "\r") != "---" {
		fail("%s: missing YAML front matter", file)
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSuffix(lines[i], "\r") == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		fail("%s: missing or unterminated YAML front matter", file)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &doc); err != nil {
		fail("%s: malformed YAML front matter", file)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		fail("%s: malformed YAML front matter", file)
	}
	mapping := doc.Content[0]
	found := false
	var value *yaml.Node
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Kind != yaml.ScalarNode || mapping.Content[i].Value != key {
			continue
		}
		if found {
			fail("%s: duplicate front matter key: %s", file, key)
		}
		found = true
		value = mapping.Content[i+1]
	}
	if !found {
		fail("%s: missing front matter key: %s", file, key)
	}
	if value.Kind != yaml.ScalarNode {
		fail("%s: front matter value for %s is not a scalar", file, key)
	}
	fmt.Println(value.Value)
}
GO
    if ! (cd "$repo" && go build -o "$bin" "$src") >/dev/null 2>&1; then
      printf '%s: failed to build YAML front matter parser\n' "$dir" >&2
      return 1
    fi
  fi
  printf '%s\n' "$bin"
}

# skill_front_matter <file> <key>: print the value of <key> from the YAML
# front matter between the first two --- lines. Fails if the front matter or
# the key is missing.
skill_front_matter() {
  local file="$1" key="$2"
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for front matter\n' "$file" >&2
    return 1
  fi
  local bin
  bin="$(_plugin_skill_front_matter_tool)" || return 1
  "$bin" "$file" "$key"
}

# assert_sections_in_order <file> <heading>...: each "## <heading>" line is
# present, in the order given.
assert_sections_in_order() {
  local file="$1"
  shift
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for section check\n' "$file" >&2
    return 1
  fi
  local heading last=0 line
  for heading in "$@"; do
    line="$(awk -v start="$last" -v want="## $heading" 'NR > start && $0 == want { print NR; exit }' "$file")"
    if [ -z "$line" ]; then
      printf '%s: missing section "## %s" in order\n' "$file" "$heading" >&2
      return 1
    fi
    last="$line"
  done
}

# assert_has <file> <literal>: a fixed-string match.
assert_has() {
  local file="$1" literal="$2"
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for literal check\n' "$file" >&2
    return 1
  fi
  if ! grep -qF -- "$literal" "$file"; then
    printf '%s: missing literal: %s\n' "$file" "$literal" >&2
    return 1
  fi
}

# assert_links <file> <path>...: a markdown link whose target ends with each
# path.
assert_links() {
  local file="$1"
  shift
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for link check\n' "$file" >&2
    return 1
  fi
  local path
  for path in "$@"; do
    if ! awk -v p="$path" '
      function ends_with(s, suffix) {
        return length(s) >= length(suffix) && substr(s, length(s) - length(suffix) + 1) == suffix
      }
      function is_escaped(s, pos,   k, slashes) {
        slashes = 0
        for (k = pos - 1; k >= 1; k--) {
          if (substr(s, k, 1) != "\\") break
          slashes++
        }
        return slashes % 2 == 1
      }
      function valid_title(t,   n, open, endch, i, c) {
        n = length(t)
        if (n < 2) return 0
        open = substr(t, 1, 1)
        if (open == "\"") endch = "\""
        else if (open == "\047") endch = "\047"
        else if (open == "(") endch = ")"
        else return 0
        if (substr(t, n, 1) != endch) return 0
        for (i = 2; i < n; i++) {
          c = substr(t, i, 1)
          if (c == "\\") { i++; continue }
          if (c == endch) return 0
        }
        return 1
      }
      function parse_target(inner,   n, gt, target, after, i, c, split_at) {
        sub(/^[ \t]+/, "", inner)
        sub(/[ \t]+$/, "", inner)
        if (inner == "") return "\001"
        if (substr(inner, 1, 1) == "<") {
          gt = index(inner, ">")
          if (gt == 0) return "\001"
          target = substr(inner, 2, gt - 2)
          after = substr(inner, gt + 1)
          if (after != "") {
            if (after !~ /^[ \t]+/) return "\001"
            sub(/^[ \t]+/, "", after)
            if (!valid_title(after)) return "\001"
          }
          return target
        }
        n = length(inner)
        split_at = 0
        for (i = 1; i <= n; i++) {
          c = substr(inner, i, 1)
          if (c == " " || c == "\t") {
            split_at = i
            break
          }
        }
        if (split_at == 0) return inner
        target = substr(inner, 1, split_at - 1)
        after = substr(inner, split_at + 1)
        sub(/^[ \t]+/, "", after)
        if (!valid_title(after)) return "\001"
        return target
      }
      function has_link(s,   i, before, k, c, open, depth, rest, n, j, in_quote, in_angle, inner, target) {
        while ((i = index(s, "](")) > 0) {
          if (is_escaped(s, i)) {
            s = substr(s, i + 2)
            continue
          }
          before = substr(s, 1, i - 1)
          open = 0
          depth = 0
          for (k = length(before); k >= 1; k--) {
            c = substr(before, k, 1)
            if (is_escaped(before, k)) continue
            if (c == "]") {
              depth++
            } else if (c == "[") {
              if (depth == 0) {
                open = k
                break
              }
              depth--
            }
          }
          if (open == 0) {
            s = substr(s, i + 2)
            continue
          }
          if (open > 1 && substr(before, open - 1, 1) == "!" && !is_escaped(before, open - 1)) {
            s = substr(s, i + 2)
            continue
          }
          rest = substr(s, i + 2)
          n = length(rest)
          j = 0
          depth = 0
          in_quote = ""
          in_angle = 0
          k = 1
          while (k <= n) {
            c = substr(rest, k, 1)
            if (c == "\\") { k += 2; continue }
            if (in_quote != "") {
              if (c == in_quote) in_quote = ""
            } else if (c == "\"" || c == "\047") {
              in_quote = c
            } else if (c == "<") {
              in_angle = 1
            } else if (c == ">" && in_angle) {
              in_angle = 0
            } else if (!in_angle) {
              if (c == "(") depth++
              else if (c == ")") {
                if (depth > 0) depth--
                else { j = k; break }
              }
            }
            k++
          }
          if (j == 0) return 0
          inner = substr(rest, 1, j - 1)
          target = parse_target(inner)
          if (target != "\001") {
            sub(/#.*$/, "", target)
            if (target == p || ends_with(target, p)) return 1
          }
          s = substr(rest, j + 1)
        }
        return 0
      }
      has_link($0) { found = 1; exit }
      END { exit(found ? 0 : 1) }
    ' "$file"; then
      printf '%s: missing markdown link ending with %s\n' "$file" "$path" >&2
      return 1
    fi
  done
}

# assert_no_mcp_tool <file>: no mcp__ prefix and no MCP tool name matched as a
# whole word.
assert_no_mcp_tool() {
  local file="$1"
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for MCP tool check\n' "$file" >&2
    return 1
  fi
  if grep -qF -- 'mcp__' "$file"; then
    printf '%s: names an MCP tool with the mcp__ prefix\n' "$file" >&2
    return 1
  fi
  local pattern='(^|[^A-Za-z0-9_])(instance|workflow|interactive|profile|connection|schedule|trace|variables|notification|system|token|user|model_catalog|model_identity|provider)_[a-z_]+([^A-Za-z0-9_]|$)'
  local match
  if grep -qE -- "$pattern" "$file"; then
    match="$(grep -m 1 -oE -- "$pattern" "$file")"
    printf '%s: names an MCP tool: %s\n' "$file" "$match" >&2
    return 1
  fi
}
