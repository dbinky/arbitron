# Shared checks for plugin skill files (plugin/skills/*/SKILL.md).

# skill_front_matter <file> <key>: print the value of <key> from the YAML
# front matter between the first two --- lines. Fails if the front matter or
# the key is missing.
skill_front_matter() {
  local file="$1" key="$2"
  if [ ! -r "$file" ]; then
    printf '%s: cannot read file for front matter\n' "$file" >&2
    return 1
  fi
  awk -v file="$file" -v key="$key" '
    function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); return s }
    NR == 1 {
      if ($0 != "---") { bad = 1; exit }
      fm = 1
      next
    }
    fm && $0 == "---" { closed = 1; exit }
    fm { n++; lines[n] = $0 }
    END {
      if (bad) { print file ": missing YAML front matter" > "/dev/stderr"; exit 1 }
      if (!closed) { print file ": missing or unterminated YAML front matter" > "/dev/stderr"; exit 1 }
      for (i = 1; i <= n; i++) {
        line = lines[i]
        if (index(line, key ":") != 1) continue
        value = trim(substr(line, length(key) + 2))
        if (value ~ /^[|>]/) {
          style = substr(value, 1, 1)
          indent = -1
          out = ""
          first = 1
          j = i + 1
          while (j <= n) {
            l = lines[j]
            if (l ~ /^[ \t]*$/) {
              l = ""
            } else if (l !~ /^[ \t]/) {
              break
            }
            if (l != "" && indent < 0) {
              match(l, /^[ \t]*/)
              indent = RLENGTH
            }
            if (l != "" && indent > 0) l = substr(l, indent + 1)
            if (!first) out = out (style == "|" ? "\n" : " ")
            out = out l
            first = 0
            j++
          }
          print out
          exit 0
        }
        if (length(value) >= 2 && substr(value, 1, 1) == "\"" && substr(value, length(value), 1) == "\"") {
          value = substr(value, 2, length(value) - 2)
          gsub(/\\"/, "\"", value)
          gsub(/\\\\/, "\\", value)
          gsub(/\\n/, "\n", value)
          print value
          exit 0
        }
        if (length(value) >= 2 && substr(value, 1, 1) == "\047" && substr(value, length(value), 1) == "\047") {
          value = substr(value, 2, length(value) - 2)
          gsub(/\047\047/, "\047", value)
          print value
          exit 0
        }
        sub(/[ \t]+#.*$/, "", value)
        j = i + 1
        while (j <= n && lines[j] ~ /^[ \t]+[^ \t]/) {
          cont = trim(lines[j])
          if (cont != "") value = value " " cont
          j++
        }
        print value
        exit 0
      }
      print file ": missing front matter key: " key > "/dev/stderr"
      exit 1
    }
  ' "$file"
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
      function has_link(s,   i, rest, j, target) {
        while ((i = index(s, "](")) > 0) {
          rest = substr(s, i + 2)
          j = index(rest, ")")
          if (j == 0) return 0
          target = substr(rest, 1, j - 1)
          sub(/[ \t].*/, "", target)
          if (target ~ /^<.*>$/) target = substr(target, 2, length(target) - 2)
          if (target == p || ends_with(target, p)) return 1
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
  if match="$(grep -oE -- "$pattern" "$file" | head -n 1)" && [ -n "$match" ]; then
    printf '%s: names an MCP tool: %s\n' "$file" "$match" >&2
    return 1
  fi
}
