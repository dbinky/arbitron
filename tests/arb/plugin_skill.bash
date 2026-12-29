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
    function parse_double(s,   i, n, c, out, closed, rest) {
      out = ""
      n = length(s)
      for (i = 2; i <= n; i++) {
        c = substr(s, i, 1)
        if (c == "\\") {
          i++
          if (i > n) break
          c = substr(s, i, 1)
          if (c == "\"") out = out "\""
          else if (c == "\\") out = out "\\"
          else if (c == "n") out = out "\n"
          else if (c == "t") out = out "\t"
          else if (c == "r") out = out "\r"
          else out = out "\\" c
        } else if (c == "\"") {
          closed = 1
          break
        } else {
          out = out c
        }
      }
      if (!closed) parse_failed = 1
      else {
        rest = substr(s, i + 1)
        if (rest !~ /^[ \t]*(#.*)?$/) parse_failed = 1
      }
      return out
    }
    function parse_single(s,   i, n, c, out, closed, rest) {
      out = ""
      n = length(s)
      for (i = 2; i <= n; i++) {
        c = substr(s, i, 1)
        if (c == "\047") {
          if (i < n && substr(s, i + 1, 1) == "\047") {
            out = out "\047"
            i++
          } else {
            closed = 1
            break
          }
        } else {
          out = out c
        }
      }
      if (!closed) parse_failed = 1
      else {
        rest = substr(s, i + 1)
        if (rest !~ /^[ \t]*(#.*)?$/) parse_failed = 1
      }
      return out
    }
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
        if (substr(value, 1, 1) == "\"") {
          parse_failed = 0
          out = parse_double(value)
          if (parse_failed) { print file ": malformed front matter value for " key > "/dev/stderr"; exit 1 }
          print out
          exit 0
        }
        if (substr(value, 1, 1) == "\047") {
          parse_failed = 0
          out = parse_single(value)
          if (parse_failed) { print file ": malformed front matter value for " key > "/dev/stderr"; exit 1 }
          print out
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
