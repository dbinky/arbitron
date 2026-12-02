#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A bare origin and a work clone at $WS/work on arb/doc-x, cut from BASE, which
# has README.md, docs/a.md, docs/b.md, docs/c.md (links to b.md), docs/img.png
# and pkg/a/a.go.
setup() {
  arb_setup
  isolate_path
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

# --- refusals and bad input

@test "an uncommitted change is refused (exit 3), nothing judged" {
  commit_file "$WORK" docs/a.md '[b](b.md)'
  printf 'dirty\n' >> "$WORK/docs/a.md"
  dc
  [ "$status" -eq 3 ]
  [ -z "$output" ]
}

@test "bad input: exit 2, nothing printed" {
  run_lib docs-check.sh "$(snap)"
  [ "$status" -eq 2 ]; [ -z "$output" ]
  run_lib docs-check.sh 'not json' --init-key init
  [ "$status" -eq 2 ]; [ -z "$output" ]
  run_lib docs-check.sh "$(snap)" --init-key init --bogus
  [ "$status" -eq 2 ]; [ -z "$output" ]
}
