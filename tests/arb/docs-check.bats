#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A bare origin and a work clone at $WS/work on arb/doc-x, cut from BASE, which
# has README.md, docs/a.md, docs/b.md, docs/c.md (links to b.md), docs/img.png
# and pkg/a/a.go.
setup() {
  arb_setup
  local py; py="$(command -v python3)"
  isolate_path
  ln -sf "$py" "$T/bin/python3"
  mkrepo "$T/seed"
  commit_file "$T/seed" README.md '# Readme'
  commit_file "$T/seed" docs/a.md '# A'
  commit_file "$T/seed" docs/b.md '# B'
  commit_file "$T/seed" docs/c.md 'See [b](b.md).'
  commit_file "$T/seed" docs/img.png 'png'
  commit_file "$T/seed" pkg/a/a.go 'package a'
  git clone -q --bare "$T/seed" "$T/origin.git"
  WS="$T/ws"; WORK="$WS/work"
  mkdir -p "$WS"
  git clone -q "$T/origin.git" "$WORK"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b arb/doc-x
  export ARB_TRUSTED_ROOT="$T/trusted"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" '
    {init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/doc-x", run_id:"run-0001", repo_url:$u}}'
}
dc() { run_lib docs-check.sh "$(snap)" --init-key init; }
rules() { j '[.reasons[].rule] | unique | join(",")'; }

# --- pass

@test "a docs edit whose relative links all resolve passes" {
  commit_file "$WORK" docs/a.md '# A

See [b](b.md), [the readme](../README.md), [docs](./), ![img](img.png "t") and [b again](<b.md>).

[ref]: c.md'
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j '.files | join(",")')" = docs/a.md ]
  [ "$(j '.reasons | length')" = 0 ]
}

@test "a top-level markdown file is in scope" {
  commit_file "$WORK" README.md '# Readme, edited'
  dc
  [ "$(j .verdict)" = pass ]
}

@test "external links, same-file anchors, and links in code are not checked" {
  commit_file "$WORK" docs/a.md '# A

[w](https://example.com/x.md) [m](mailto:a@b) [s](//cdn/x) [h](#a) [f](ftp://x)
Inline `[x](missing.md)` code.

```
[y](missing.md)
```

~~~md
[z](missing.md)
~~~'
  dc
  [ "$(j .verdict)" = pass ]
}

@test "an anchor or query on an existing file passes; the anchor itself is not checked" {
  commit_file "$WORK" docs/a.md '[b](b.md#no-such-heading) [c](c.md?plain=1) [sp](b%2Emd)'
  dc
  [ "$(j .verdict)" = pass ]
}

@test "a root-relative link resolves from the repository root" {
  commit_file "$WORK" docs/a.md '[b](/docs/b.md)'
  dc
  [ "$(j .verdict)" = pass ]
}

# --- fail

@test "a broken relative link fails, with its file and line" {
  commit_file "$WORK" docs/a.md '# A

See [x](missing.md).'
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = broken_link ]
  [ "$(j '.reasons[0].file')" = docs/a.md ]
  [ "$(j '.reasons[0].line')" = 3 ]
  [ "$(j '.reasons[0].detail')" = missing.md ]
}

@test "broken reference-style, image and root-relative links fail" {
  for body in '[r]: ./nope.md' '![i](nope.png)' '[x](/docs/nope.md)' '[x](../../outside.md)'; do
    commit_file "$WORK" docs/a.md "$body"
    dc
    [ "$(j .verdict)" = fail ] || { echo "passed: $body"; return 1; }
    [ "$(rules)" = broken_link ] || { echo "rule for $body: $(rules)"; return 1; }
  done
}

@test "a change outside the docs scope fails" {
  commit_file "$WORK" pkg/a/a.go 'package a // edited'
  dc
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = scope ]
  [ "$(j '.reasons[0].file')" = pkg/a/a.go ]
  for p in Makefile docs/run.sh .github/x.md; do
    git -C "$WORK" reset -q --hard "$BASE"
    commit_file "$WORK" "$p" 'x'
    dc
    case "$p" in
      docs/run.sh) [ "$(j .verdict)" = pass ] || { echo "docs/ non-md should be in scope"; return 1; } ;;
      *) [ "$(rules)" = scope ] || { echo "in scope: $p"; return 1; } ;;
    esac
  done
}

@test "no change fails" {
  dc
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = no_change ]
}

@test "format: a missing final newline, a conflict marker or invalid UTF-8 fails" {
  printf '# A' > "$WORK/docs/a.md"; git -C "$WORK" commit -qam nonl
  dc
  [ "$(rules)" = format ] || { echo "out: $output | err: $stderr"; return 1; }
  git -C "$WORK" reset -q --hard "$BASE"
  commit_file "$WORK" docs/a.md '# A
<<<<<<< HEAD
x
>>>>>>> other'
  dc
  [ "$(rules)" = format ]
  git -C "$WORK" reset -q --hard "$BASE"
  printf '# A \xff\n' > "$WORK/docs/a.md"; git -C "$WORK" commit -qam bad
  dc
  [ "$(rules)" = format ]
}

@test "a setext heading underline of seven = signs is not a conflict marker" {
  commit_file "$WORK" docs/a.md 'Title
======='
  dc
  [ "$(j .verdict)" = pass ]
}

@test "deleting a file another doc still links to fails, naming the linking file" {
  git -C "$WORK" rm -q docs/b.md && git -C "$WORK" commit -qm rm
  dc
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = dangling_link ]
  [ "$(j '.reasons[0].file')" = docs/c.md ]
  [ "$(j '.reasons[0].detail')" = b.md ]
}

@test "output is bounded: at most 50 reasons, truncated set" {
  for i in $(seq 1 60); do printf '[x](missing-%s.md)\n' "$i"; done > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam many
  dc
  [ "$(j '.reasons | length')" = 50 ]
  [ "$(j .truncated)" = true ]
  [ "$(j .reason_count)" = 60 ]
}

# --- review round 1

@test "markdown shapes: nested labels and parenthesised destinations are parsed; blockquoted fences are code" {
  commit_file "$WORK" 'docs/guide(v2).md' '# G'
  commit_file "$WORK" docs/a.md '[x](guide(v2).md)
> ```
> [y](missing.md)
> ```'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output"; return 1; }
  commit_file "$WORK" docs/a.md '[outer [inner]](missing.md)'
  dc
  [ "$(rules)" = broken_link ]
  [ "$(j '.reasons[0].detail')" = missing.md ]
}

@test "bracket runs: 900 parse and pass; 80000 fail closed as format, quickly" {
  { printf '%*s' 900 '' | tr ' ' '['; printf '\n'; printf '%*s\n' 80000 '' | tr ' ' '`'; } > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam b900
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  printf '%*s\n' 80000 '' | tr ' ' '[' > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam b80000
  local t0 t1; t0="$(date +%s)"
  dc
  t1="$(date +%s)"
  [ "$status" -eq 0 ]
  [ "$(rules)" = format ]
  [ $((t1 - t0)) -lt 10 ]
}

@test "non-ASCII paths: a link to an existing café.md passes; a broken one is reported in valid UTF-8" {
  commit_file "$WORK" "docs/café.md" '# C'
  commit_file "$WORK" docs/a.md '[c](café.md) [d](naïve.md)'
  dc
  [ "$(rules)" = broken_link ]
  [ "$(j '.reasons | length')" = 1 ]
  [ "$(j '.reasons[0].detail')" = "naïve.md" ]
}

@test "dangling: deleting the last file under a linked directory fails" {
  commit_file "$WORK" docs/guide/x.md '# X'
  git -C "$WORK" push -q origin arb/doc-x:main
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  commit_file "$WORK" docs/c.md 'See [g](guide/) and [b](b.md).'
  git -C "$WORK" push -q origin arb/doc-x:main
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" rm -q docs/guide/x.md && git -C "$WORK" commit -qm rm
  dc
  [ "$(rules)" = dangling_link ]
  [ "$(j '.reasons[0].detail')" = guide/ ]
}

@test "dangling: replacing a file with a directory of the same name still resolves" {
  git -C "$WORK" rm -q docs/b.md && git -C "$WORK" commit -qm rm
  commit_file "$WORK" docs/b.md/index.md '# B'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output"; return 1; }
}

@test "the whole verdict stays far below 1 MiB with thousands of long changed paths" {
  local long; long="$(printf '%*s' 150 '' | tr ' ' 'n')"
  mkdir -p "$WORK/pkg/$long"
  for i in $(seq 1 3000); do printf 'x\n' > "$WORK/pkg/$long/f$i"; done
  git -C "$WORK" add -A && git -C "$WORK" commit -qm many
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = fail ]
  [ "$(j .file_count)" = 3000 ]
  [ "$(j .reason_count)" = 3000 ]
  [ "$(j .truncated)" = true ]
  [ "$(printf '%s' "$output" | wc -c)" -lt 262144 ]
}

# --- review round 2

@test "a fence inside a blockquote ends with the quote; links after it are checked" {
  commit_file "$WORK" docs/a.md '> ```
> code

[bad](missing.md)'
  dc
  [ "$(rules)" = broken_link ]
}

@test "titles, HTML comments and indented code are not links; escaped reference labels resolve" {
  commit_file "$WORK" docs/a.md '[ok](b.md "see ](missing.md)")

<!-- [c](missing.md) -->

    [i](missing.md)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output"; return 1; }
  commit_file "$WORK" docs/a.md '[x][a\]b]

[a\]b]: missing.md'
  dc
  [ "$(rules)" = broken_link ]
}

@test "entities and backticks in a destination are read as Markdown renders them" {
  commit_file "$WORK" 'docs/a&b.md' '# AB'
  commit_file "$WORK" docs/ac.md '# AC'
  commit_file "$WORK" docs/a.md '[e](a&amp;b.md)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output"; return 1; }
  commit_file "$WORK" docs/a.md '[t](a`b`c.md)'
  dc
  [ "$(rules)" = broken_link ]
}

@test "a link through a symlink counts only if the symlink resolves inside the tree" {
  git -C "$WORK" rm -q docs/b.md
  ln -s nowhere.md "$WORK/docs/b.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm dangling-symlink
  dc
  [ "$(rules)" = dangling_link ] || { echo "$output | $stderr"; return 1; }
  rm "$WORK/docs/b.md"; ln -s a.md "$WORK/docs/b.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm good-symlink
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output"; return 1; }
}

@test "many overlapping link fragments on one line are handled quickly and in bounded output" {
  { printf 'x'; for i in $(seq 1 20000); do printf '](<'; done; printf '>\n'; } > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam frags
  local t0 t1; t0="$(date +%s)"
  dc
  t1="$(date +%s)"
  [ "$status" -eq 0 ]
  [ $((t1 - t0)) -lt 20 ]
  [ "$(printf '%s' "$output" | wc -c)" -lt 262144 ]
}

@test "without the markdown parser the check fails closed (exit 1), never passes" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  printf '#!/bin/sh\necho "ModuleNotFoundError" >&2; exit 1\n' > "$T/stubs/python3"; chmod +x "$T/stubs/python3"
  dc
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

# --- review round 3

@test "a symlink whose target climbs through a missing directory does not resolve" {
  ln -s missing/../b.md "$WORK/docs/s.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm s
  commit_file "$WORK" docs/a.md '[s](s.md)'
  dc
  [ "$(rules)" = broken_link ] || { echo "$output | $stderr"; return 1; }
  git -C "$WORK" reset -q --hard "$BASE"
  git -C "$WORK" rm -q docs/b.md
  ln -s missing/../a.md "$WORK/docs/b.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm retarget
  dc
  [ "$(rules)" = dangling_link ] || { echo "$output | $stderr"; return 1; }
}

@test "a link climbing through a missing directory lexically is fine (URL semantics)" {
  commit_file "$WORK" docs/a.md '[b](nowhere/../b.md)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "too many reference definitions fail as format, quickly" {
  for i in $(seq 1 4000); do printf '[r%s]: b.md\n' "$i"; done > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam refs
  local t0 t1; t0="$(date +%s)"
  dc
  t1="$(date +%s)"
  [ "$(rules)" = format ]
  [ $((t1 - t0)) -lt 20 ]
}

@test "nesting too deep to parse fails as format, never passes" {
  { for i in $(seq 1 3000); do printf '> '; done; printf '[x](missing.md)\n'; } > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam deep
  dc
  [ "$status" -eq 0 ]
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
  { for i in $(seq 1 25); do printf '> '; done; printf '[x](missing.md)\n'; } > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam deep25
  dc
  [ "$(rules)" = broken_link ] || { echo "$output | $stderr"; return 1; }
}

@test "long queries and fragments do not count toward the path length limit" {
  local long; long="$(printf '%*s' 5000 '' | tr ' ' 'q')"
  commit_file "$WORK" docs/a.md "[b](b.md#$long) [c](c.md?$long) [w](https://example.com/?$long)"
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  commit_file "$WORK" docs/a.md "[p]($long.md)"
  dc
  [ "$(rules)" = broken_link ]
}

# --- review round 4

# at_base: push the work branch to origin main and make it the base.
at_base() { git -C "$WORK" push -q origin arb/doc-x:main; BASE="$(git -C "$WORK" rev-parse HEAD)"; }

@test "a trailing slash requires a directory" {
  commit_file "$WORK" docs/a.md '[b](b.md/)'
  dc
  [ "$(rules)" = broken_link ]
  commit_file "$WORK" docs/a.md '[d](../docs/) [r](/docs/)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "retargeting an 8-hop symlink chain to another 8-hop chain resolves within the round budget" {
  local i
  for i in 1 2 3 4 5 6 7; do ln -s "l$((i + 1)).md" "$WORK/docs/l$i.md"; done
  ln -s b.md "$WORK/docs/l8.md"
  printf '[x](l1.md)\n' > "$WORK/docs/u.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm chain
  dc
  [ "$(j .verdict)" = pass ] || { echo "the 8-hop chain does not resolve: $output | $stderr"; return 1; }
  at_base
  for i in 2 3 4 5 6 7; do ln -s "m$((i + 1)).md" "$WORK/docs/m$i.md"; done
  ln -s a.md "$WORK/docs/m8.md"
  rm "$WORK/docs/l1.md"; ln -s m2.md "$WORK/docs/l1.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm retarget
  dc
  [ "$status" -eq 0 ] || { echo "$output | $stderr"; return 1; }
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "reference definitions: fenced examples do not count; slow definitions fail closed on the time limit" {
  { printf '```\n'; for i in $(seq 1 600); do printf '[r%s]: example\n' "$i"; done; printf '```\n'; } > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam fenced
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  for i in $(seq 1 3000); do printf '[r%s\nx]: b.md\n' "$i"; done > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam twoline
  local t0 t1; t0="$(date +%s)"
  ARB_DOCS_PARSE_SECONDS=1 dc
  t1="$(date +%s)"
  [ "$status" -eq 0 ]
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
  [ $((t1 - t0)) -lt 15 ]
}

@test "duplicate reference definitions are checked too" {
  commit_file "$WORK" docs/a.md '[r]: b.md
[r]: missing.md

[r]'
  dc
  [ "$(rules)" = broken_link ]
  [ "$(j '.reasons[0].line')" = 2 ]
}

@test "an oversized markdown file fails as format without being read; an oversized unchanged one too" {
  head -c 3145728 /dev/zero | tr '\0' 'a' > "$WORK/docs/big.md"; printf '\n' >> "$WORK/docs/big.md"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm big
  dc
  [ "$(rules)" = format ]
  [ "$(j '.reasons[0].file')" = docs/big.md ]
  at_base
  commit_file "$WORK" docs/a.md '# A, edited'
  dc
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
  [ "$(j '.reasons[0].file')" = docs/big.md ]
}

# --- review round 5

@test "a terminal dot segment needs a directory; an encoded slash stays inside its segment" {
  for body in '[b](b.md/.)' '[b](b.md/%2e)' '[r](%2FREADME.md)' '[r](..%2FREADME.md)'; do
    commit_file "$WORK" docs/a.md "$body"
    dc
    [ "$(rules)" = broken_link ] || { echo "passed: $body"; return 1; }
  done
  commit_file "$WORK" docs/a.md '[d](sub/..) [e](.) [c](%63.md)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "conflict markers separated by bare CR are found" {
  printf '# A\r<<<<<<< HEAD\rx\r>>>>>>> other\n' > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam cr
  dc
  [ "$(rules)" = format ]
  [ "$(j '[.reasons[] | select(.detail == "conflict marker") | .line] | join(",")')" = 2,4 ]
}

# --- review round 6

@test "URL dot segments are removed before decoding, keeping empty segments" {
  commit_file "$WORK" docs/a.md '[x](guide//../b.md)'
  dc
  [ "$(rules)" = broken_link ]
  commit_file "$WORK" docs/a.md '[x](unused%2Fsegment/../b.md) [y](x/%2e%2E/b.md)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "conflict markers wider than seven fail; markers in fenced or indented code pass" {
  commit_file "$WORK" docs/a.md '# A
<<<<<<<< HEAD
x
========
y
>>>>>>>> topic'
  dc
  [ "$(rules)" = format ]
  commit_file "$WORK" docs/a.md '# Resolving conflicts

```
<<<<<<< HEAD
x
=======
y
>>>>>>> topic
```

    <<<<<<< HEAD
    >>>>>>> topic'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

# --- review round 7

@test "a .git* file anywhere is out of scope (it could change conflict-marker width)" {
  commit_file "$WORK" docs/.gitattributes '*.md conflict-marker-size=3'
  dc
  [ "$(rules)" = scope ]
  [ "$(j '.reasons[0].file')" = docs/.gitattributes ]
}

@test "a leftover diff3 base marker alone fails" {
  commit_file "$WORK" docs/a.md '# A
||||||| base
old'
  dc
  [ "$(rules)" = format ]
}

@test "a bare CR line ending fails as format, even as the last byte" {
  printf '# A\r[b](b.md)\r' > "$WORK/docs/a.md"
  git -C "$WORK" commit -qam cr
  dc
  [ "$(rules)" = format ]
  [ "$(j '[.reasons[].detail] | index("bare CR line ending") != null')" = true ]
}

# --- review round 8

@test "the base's conflict-marker-size is honoured; the default is seven" {
  commit_file "$WORK" docs/a.md '>>> a nested quote, fine at the default width'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  git -C "$WORK" reset -q --hard "$BASE"
  commit_file "$WORK" .gitattributes '*.md conflict-marker-size=3'
  at_base
  commit_file "$WORK" docs/a.md '# A
<<< HEAD
x
>>> topic'
  dc
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
  commit_file "$WORK" .gitattributes '*.md conflict-marker-size=1000'
  at_base
  commit_file "$WORK" docs/a.md '>>>>>>> a seven-level quote, fine at width 1000'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "an empty segment left before a terminal .. is kept" {
  commit_file "$WORK" docs/guide/x.md '# X'
  at_base
  for body in '[x](guide//missing/..)' '[x](guide//)'; do
    commit_file "$WORK" docs/a.md "$body"
    dc
    [ "$(rules)" = broken_link ] || { echo "passed: $body"; return 1; }
  done
  commit_file "$WORK" docs/a.md '[x](guide/missing/..) [y](guide/)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

# --- review round 10

@test "Unicode whitespace in a destination is kept, not trimmed" {
  local nb; nb="$(printf '\302\240')"
  commit_file "$WORK" docs/guide.md '# G'
  commit_file "$WORK" docs/a.md "[g](<${nb}guide.md>)"
  dc
  [ "$(rules)" = broken_link ] || { echo "$output | $stderr"; return 1; }
  commit_file "$WORK" "docs/${nb}guide.md" '# NBSP'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
}

@test "browser URL preprocessing: tabs and newlines dropped, ends trimmed, backslash is a slash" {
  commit_file "$WORK" docs/a.md '[b](b&#9;.md) [c](< c.md >)'
  dc
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  commit_file "$WORK" 'docs/x\y.md' '# literal backslash'
  commit_file "$WORK" docs/a.md '[x](x\\y.md)'
  dc
  [ "$(rules)" = broken_link ] || { echo "$output | $stderr"; return 1; }
}

@test "a marker width padded with 2000 zeros (under git's attribute line limit) is honoured" {
  { printf '*.md conflict-marker-size='; printf '%*s' 2000 '' | tr ' ' 0; printf '3\n'; } > "$WORK/.gitattributes"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm attrs
  at_base
  commit_file "$WORK" docs/a.md '<<< HEAD
>>> topic'
  dc
  [ "$status" -eq 0 ] || { echo "$output | $stderr"; return 1; }
  [ "$(rules)" = format ]
}

@test "signed and zero-padded base marker widths (+3, 00000003) are honoured" {
  local w
  for w in +3 00000003; do
    git -C "$WORK" checkout -q -B arb/doc-x "$BASE"
    commit_file "$WORK" .gitattributes "*.md conflict-marker-size=$w"
    git -C "$WORK" push -q -f origin arb/doc-x:main; local b; b="$(git -C "$WORK" rev-parse HEAD)"
    commit_file "$WORK" docs/a.md '<<< HEAD
>>> topic'
    BASE0="$BASE"; BASE="$b"
    dc
    BASE="$BASE0"
    [ "$(rules)" = format ] || { echo "width $w: $output | $stderr"; return 1; }
  done
}

# --- review round 12

@test "a host's global git attributes never set the marker width" {
  mkdir -p "$T/xdg/git" "$T/home/.config/git"
  printf '*.md conflict-marker-size=1000\n' | tee "$T/xdg/git/attributes" > "$T/home/.config/git/attributes"
  commit_file "$WORK" docs/a.md '<<<<<<< HEAD
>>>>>>> topic'
  XDG_CONFIG_HOME="$T/xdg" HOME="$T/home" dc
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
}

@test "a marker width with leading whitespace parses as strtol does" {
  printf '*.md conflict-marker-size=\v+003\n' > "$WORK/.gitattributes"
  git -C "$WORK" add -A && git -C "$WORK" commit -qm attrs
  at_base
  commit_file "$WORK" docs/a.md '<<< HEAD
>>> topic'
  dc
  [ "$(rules)" = format ] || { echo "$output | $stderr"; return 1; }
}

# --- evidence

@test "each verdict is recorded under the trusted root for exactly that head" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  dc
  local h; h="$(git -C "$WORK" rev-parse HEAD)"
  jq -e --arg h "$h" --arg b "$BASE" '.verdict == "pass" and .head_sha == $h and .base_sha == $b and .run_id == "run-0001"' \
    "$T/trusted/evidence/run-0001/$h/docs.json"
  commit_file "$WORK" docs/a.md '[x](missing.md)'
  dc
  h="$(git -C "$WORK" rev-parse HEAD)"
  jq -e '.verdict == "fail" and .reason_count == 1' "$T/trusted/evidence/run-0001/$h/docs.json"
}

@test "a recheck clears the earlier record for that head first, so an aborted recheck leaves no pass" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  dc
  local h; h="$(git -C "$WORK" rev-parse HEAD)"
  [ -f "$T/trusted/evidence/run-0001/$h/docs.json" ]
  printf '#!/bin/sh\nexit 1\n' > "$T/stubs/python3"; chmod +x "$T/stubs/python3"
  dc
  [ "$status" -eq 1 ]
  [ ! -e "$T/trusted/evidence/run-0001/$h/docs.json" ]
}

@test "while it judges, the check holds the run's evidence lock and the earlier record is gone" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  dc
  local h; h="$(git -C "$WORK" rev-parse HEAD)"
  [ -f "$T/trusted/evidence/run-0001/$h/docs.json" ]
  # The real checker plans; the "check" call reports what a competing
  # finalize would see at that moment.
  local py; py="$(readlink -f "$T/bin/python3")"
  cat > "$T/stubs/python3" <<STUB
#!/bin/sh
case "\$3" in plan) exec "$py" "\$@" ;; esac
if flock -n "$T/trusted/evidence/run-0001/.lock" true; then echo lock-free; else echo lock-held; fi >> "$T/judging.log"
if [ -e "$T/trusted/evidence/run-0001/$h/docs.json" ]; then echo record-present; else echo record-gone; fi >> "$T/judging.log"
echo "\$3" >> "$T/judging.log"
exit 1
STUB
  chmod +x "$T/stubs/python3"
  dc
  [ "$status" -eq 1 ]
  [ "$(sort -u "$T/judging.log" | tr '\n' ' ')" = "check lock-held record-gone " ] || { cat "$T/judging.log"; return 1; }
}

@test "an uncommitted change fails as uncommitted, naming the paths, and is recorded as a fail" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  printf 'dirty\n' >> "$WORK/docs/a.md"
  printf 'new\n' > "$WORK/docs/new.md"
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = uncommitted ]
  [ "$(j '[.reasons[].file] | sort | join(",")')" = "docs/a.md,docs/new.md" ]
  local h; h="$(git -C "$WORK" rev-parse HEAD)"
  jq -e '.verdict == "fail"' "$T/trusted/evidence/run-0001/$h/docs.json"
}

@test "bad input: exit 2, nothing printed" {
  run_lib docs-check.sh "$(snap)"
  [ "$status" -eq 2 ]; [ -z "$output" ]
  run_lib docs-check.sh 'not json' --init-key init
  [ "$status" -eq 2 ]; [ -z "$output" ]
  run_lib docs-check.sh "$(snap)" --init-key init --bogus
  [ "$status" -eq 2 ]; [ -z "$output" ]
}

@test "a path outside scope that an outgoing commit touched and a later one reverted fails scope" {
  commit_file "$WORK" cmd/x.go 'package x'
  git -C "$WORK" rm -q cmd/x.go && git -C "$WORK" commit -qm revert
  commit_file "$WORK" docs/a.md 'fine'
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = scope ]
  [ "$(j '.reasons[0].file')" = cmd/x.go ]
  j '.reasons[0].detail' | grep -q 'outgoing commit'
}

@test "an outgoing commit touching a path with a control character fails scope" {
  commit_file "$WORK" "docs/a
b.md" 'x'
  git -C "$WORK" rm -q "docs/a
b.md" && git -C "$WORK" commit -qm revert
  commit_file "$WORK" docs/a.md 'fine'
  dc
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = scope ]
}

@test "a committed path holding a control character that survives at HEAD fails scope, recorded, not an error" {
  commit_file "$WORK" "docs/a	b.md" 'x'
  dc
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = scope ]
  j '.reasons[0].detail' | grep -q 'control character'
  local h; h="$(git -C "$WORK" rev-parse HEAD)"
  jq -e '.verdict == "fail"' "$T/trusted/evidence/run-0001/$h/docs.json"
}

@test "a top-level file named only .md is out of scope, as finalize-pr judges it" {
  commit_file "$WORK" .md 'x'
  dc
  [ "$(j .verdict)" = fail ]
  [ "$(rules)" = scope ]
}
