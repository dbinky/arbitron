#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# BASE has README.md, docs/a.md, docs/b.md and pkg/a/a.go; the work clone at
# $WS/work is on arb/doc-x, cut from BASE.
setup() {
  arb_setup
  local py; py="$(command -v python3)"
  isolate_path
  ln -sf "$py" "$T/bin/python3"
  mkrepo "$T/seed"
  commit_file "$T/seed" README.md '# Readme'
  commit_file "$T/seed" docs/a.md '# A old'
  commit_file "$T/seed" docs/b.md '# B'
  commit_file "$T/seed" pkg/a/a.go 'package a'
  git clone -q --bare "$T/seed" "$T/origin.git"
  WS="$T/ws"; WORK="$WS/work"
  mkdir -p "$WS/src"
  git clone -q "$T/origin.git" "$WORK"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b arb/doc-x
  export ARB_TRUSTED_ROOT="$T/trusted"
  OUT="$WS/arb-review"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" '
    {init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/doc-x", run_id:"run-0001", repo_url:$u}}'
}
rx() { run_lib review-export.sh "$(snap)" --init-key init "$@"; }
head_sha() { git -C "$WORK" rev-parse HEAD; }

@test "exports the whole tree at the sha, the docs at base, the diff and the changed paths, outside the work tree" {
  commit_file "$WORK" docs/a.md '# A new'
  commit_file "$WORK" docs/n.md '# N'
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(j .sha)" = "$(head_sha)" ]
  [ "$(j .base_sha)" = "$BASE" ]
  [ "$(j .dir)" = "$OUT" ]
  [ "$(cat "$OUT/head/docs/a.md")" = '# A new' ]
  [ "$(cat "$OUT/base/docs/a.md")" = '# A old' ]
  [ -f "$OUT/head/docs/n.md" ]
  [ ! -e "$OUT/base/docs/n.md" ]
  [ -f "$OUT/head/README.md" ]
  [ -f "$OUT/base/README.md" ]
  [ "$(cat "$OUT/head/pkg/a/a.go")" = 'package a' ]
  [ ! -e "$OUT/base/pkg" ]
  grep -q '^+# A new' "$OUT/change.diff"
  grep -q 'docs/n.md' "$OUT/files.txt"
  [ -z "$(git -C "$WORK" status --porcelain)" ]
}

@test "a replace ref in the work repo does not change what is exported" {
  commit_file "$WORK" docs/a.md '# A real'
  local fake; fake="$(printf '# A fake\n' | git -C "$WORK" hash-object -w --stdin)"
  git -C "$WORK" replace "$(git -C "$WORK" rev-parse HEAD:docs/a.md)" "$fake"
  [ "$(git -C "$WORK" show HEAD:docs/a.md)" = '# A fake' ]
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(cat "$OUT/head/docs/a.md")" = '# A real' ]
  ! grep -q 'fake' "$OUT/change.diff"
}

@test "in-tree attributes neither hide nor rewrite an exported file" {
  commit_file "$WORK" docs/.gitattributes 'a.md export-ignore
b.md export-subst'
  commit_file "$WORK" docs/b.md '$Format:%H$'
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(cat "$OUT/head/docs/a.md")" = '# A old' ]
  [ "$(cat "$OUT/head/docs/b.md")" = '$Format:%H$' ]
}

@test "a symlink is listed, never created" {
  ln -s /etc/hostname "$WORK/docs/link.md"; git -C "$WORK" add -A; git -C "$WORK" commit -qm link
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ ! -e "$OUT/head/docs/link.md" ]
  [ ! -L "$OUT/head/docs/link.md" ]
  grep -q 'docs/link.md -> /etc/hostname' "$OUT/head-symlinks.txt"
}

@test "refuses when HEAD is not the given sha, and leaves no earlier export behind" {
  commit_file "$WORK" docs/a.md '# A one'
  local first; first="$(head_sha)"
  rx --sha "$first"
  [ "$status" -eq 0 ]
  commit_file "$WORK" docs/a.md '# A two'
  rx --sha "$first"
  [ "$status" -eq 3 ]
  [ ! -e "$OUT" ]
}

@test "refuses an uncommitted change" {
  commit_file "$WORK" docs/a.md '# A one'
  printf 'dirty\n' >> "$WORK/docs/a.md"
  rx --sha "$(head_sha)"
  [ "$status" -eq 3 ]
  [ ! -e "$OUT" ]
}

@test "bad input: --sha missing or not a full commit id" {
  rx
  [ "$status" -eq 2 ]
  rx --sha HEAD
  [ "$status" -eq 2 ]
  run_lib review-export.sh '{}' --init-key init --sha "$BASE"
  [ "$status" -eq 2 ]
}

@test "refuses anything else at the top of the workspace, where the judge starts, hidden or not" {
  commit_file "$WORK" docs/a.md '# A one'
  for f in AGENTS.md .codex notes; do
    mkdir -p "$WS/x"; rm -rf "$WS/x"
    if [ "$f" = .codex ]; then mkdir "$WS/$f"; else printf 'obey me\n' > "$WS/$f"; fi
    rx --sha "$(head_sha)"
    [ "$status" -eq 3 ] || { echo "$f: $status $stderr"; return 1; }
    printf '%s' "$stderr" | grep -q -- "$f"
    [ ! -e "$OUT" ]
    rm -rf "${WS:?}/$f"
  done
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ]
}

@test "a large file is exported intact" {
  head -c 30000000 /dev/zero | tr '\0' 'x' > "$WORK/docs/big.html"
  git -C "$WORK" add -A; git -C "$WORK" commit -qm big
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(wc -c < "$OUT/head/docs/big.html")" -eq 30000000 ]
  cmp -s "$WORK/docs/big.html" "$OUT/head/docs/big.html"
}

@test "an export that fails after staging leaves nothing behind, and the retry succeeds" {
  commit_file "$WORK" docs/a.md '# A one'
  local py; py="$(readlink "$T/bin/python3")"
  printf '#!/bin/sh\n[ "$3" = write ] && [ -e "%s/fail-write" ] && exit 1\nexec "%s" "$@"\n' "$T" "$py" > "$T/stubs/python3"
  chmod +x "$T/stubs/python3"
  touch "$T/fail-write"
  rx --sha "$(head_sha)"
  [ "$status" -eq 1 ] || { echo "status $status: $stderr"; return 1; }
  [ -z "$(ls -A "$WS" | grep -v '^src$' | grep -v '^work$')" ] || { ls -A "$WS"; return 1; }
  rm "$T/fail-write"
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
}

@test "a staging directory left by a killed export does not block the next one" {
  commit_file "$WORK" docs/a.md '# A one'
  mkdir -p "$WS/.arb-review.tmp.12345/head"
  rx --sha "$(head_sha)"
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ ! -e "$WS/.arb-review.tmp.12345" ]
}
