#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# ARB-slice's start binding (docs/designs/2026-12-03-arb-epic.md, "Child
# inputs"): right after init, before any doer runs, the child checks that it
# started fresh, on a base holding every required merge, with the plan the
# epic approved.
setup() {
  arb_setup
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  export ARB_TRUSTED_ROOT="$T/trusted"
  git init -q -b main "$WORK"
  printf 'module example.com/m\n\ngo 1.25\n' > "$WORK/go.mod"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m root
  ROOT="$(git -C "$WORK" rev-parse HEAD)"
  PLAN="$WORK/docs/slices/S01.md"
  mkdir -p "$(dirname "$PLAN")"
  printf -- '---\nslice: S01\n---\n\n## Task 1: x\n\n- [ ] a\n' > "$PLAN"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m plans
  MERGE="$(git -C "$WORK" rev-parse HEAD)"
  BASE="$MERGE"
  REL=docs/slices/S01.md
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  # A commit that is not on the base's history.
  git -C "$WORK" checkout -q -b side "$ROOT"
  printf 'x\n' > "$WORK/side.txt"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m side
  SIDE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q main
  RESUMED=false
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg ph "$PH" --argjson r "$RESUMED" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/x", run_id:"run-0001",
             repo_url:"file:///nonexistent.git", resumed:$r},
      slice: {plan_sha256:$ph}}'
}

sc() { run_lib arb-start-check.sh "$(snap)" --init-key init --slice-key slice "$@"; }

# --- success ---------------------------------------------------------------

@test "every expectation met: ok" {
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "$ROOT,$MERGE" --expect-fresh true
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ok ]
  [ "$(j '.mismatches | length')" = 0 ]
  [ "$(j '.checked | join(",")')" = "fresh,ancestors,plan" ]
}

@test "no expectations (a standalone run): ok, nothing checked" {
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ok ]
  [ "$(j '.checked | length')" = 0 ]
}

@test "a resumed branch is fine when freshness is not expected" {
  RESUMED=true
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh false
  [ "$(j .verdict)" = ok ]
}

# --- mismatches (a routed verdict, exit 0) ---------------------------------

@test "a resumed branch when a fresh one is expected: mismatch fresh" {
  RESUMED=true
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh true
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = fresh ]
}

@test "a missing resumed flag is not fresh" {
  RESUMED=null
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh true
  [ "$(j .verdict)" = mismatch ]
}

@test "a required commit not on the base's history: mismatch ancestors, naming it" {
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$MERGE,$SIDE" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = ancestors ]
  [[ "$(j '.mismatches[0].detail')" == *"$SIDE"* ]]
}

@test "a required commit unknown to the repository: mismatch, never an error" {
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$(printf 'a%.0s' $(seq 40))" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
}

@test "a different approved plan: mismatch plan" {
  sc --expect-plan-sha256 "$(printf 'b%.0s' $(seq 64))" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
}

@test "every failing check is reported, in order" {
  RESUMED=true
  sc --expect-plan-sha256 "$(printf 'b%.0s' $(seq 64))" --expect-plan-path "$REL" --expect-ancestors "$SIDE" --expect-fresh true
  [ "$(j '[.mismatches[].check] | join(",")')" = "fresh,ancestors,plan" ]
}

@test "approved bytes that differ from the plan committed at the base: mismatch plan" {
  # The record holds the original bytes, but the base commits other bytes.
  printf 'changed\n' >> "$PLAN"
  git -C "$WORK" commit -q -am "edit plan"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" show "$MERGE:$REL" > "$T/orig.md"
  PH="$(approve_plan "$T/orig.md" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
}

@test "a record for another plan path: mismatch plan" {
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$WORK/docs/slices/S02.md" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
}

@test "the expected plan path missing at the base: mismatch plan" {
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$WORK/docs/slices/S09.md" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path docs/slices/S09.md --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
}

@test "a plan committed as a symlink: mismatch plan" {
  # The approved bytes equal the link's text, so the blob hashes match and
  # only the file-mode check can refuse it.
  mkdir -p "$WORK/real"
  rm "$PLAN"
  printf '%s' ../../real/S01.md > "$WORK/real/S01.md"
  ln -s ../../real/S01.md "$PLAN"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m symlink
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  PH="$(approve_plan "$WORK/real/S01.md" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
}

@test "the plan path is read literally, never as a pathspec" {
  # S*.md holds the approved bytes; S01.md, which the glob would also match,
  # holds others.
  printf 'other\n' >> "$PLAN"
  printf -- '---\nslice: star\n---\n' > "$WORK/docs/slices/S*.md"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m star
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  STAR="$WORK/docs/slices/S*.md"
  PH="$(approve_plan "$STAR" "$BASE" "$(jq -nc --arg p "$STAR" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path 'docs/slices/S*.md' --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ok ]
  # Only the glob's other match holds the approved bytes: a mismatch.
  git -C "$WORK" show "HEAD:docs/slices/S*.md" > "$T/star.md"
  cp "$T/star.md" "$PLAN"
  printf 'differs\n' >> "$WORK/docs/slices/S*.md"
  git -C "$WORK" commit -q -am swap
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  PH="$(approve_plan "$T/star.md" "$BASE" "$(jq -nc --arg p "$STAR" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path 'docs/slices/S*.md' --expect-ancestors "" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
}

# raw_tree <entries>: writes a tree object from "mode name hexid" lines
# exactly as given, unchecked (git mktree would refuse a mismatched type).
raw_tree() {
  printf '%s\n' "$1" | perl -ne 'chomp; my ($m,$n,$h)=split / /; print "$m $n\0", pack("H*",$h)' > "$T/tree.raw"
  git -C "$WORK" hash-object -t tree -w --literally "$T/tree.raw"
}

@test "a regular-file entry naming a tag is never read through the tag" {
  # The tag points at a blob holding the approved bytes, so a read that peels
  # the tag would match. The entry itself does not name a blob.
  cp "$PLAN" "$T/plan-copy.md"
  BLOB="$(git -C "$WORK" hash-object -w "$PLAN")"
  TAGOBJ="$(printf 'object %s\ntype blob\ntag t\ntagger t <t@t> 0 +0000\n\nt\n' "$BLOB" |
    git -C "$WORK" hash-object -t tag -w --stdin)"
  SLICES="$(raw_tree "100644 S01.md $TAGOBJ")"
  DOCS="$(raw_tree "40000 slices $SLICES")"
  GOMOD="$(git -C "$WORK" rev-parse HEAD:go.mod)"
  ROOTT="$(raw_tree "40000 docs $DOCS
100644 go.mod $GOMOD")"
  BASE="$(git -C "$WORK" commit-tree -p "$MERGE" -m tagged "$ROOTT")"
  git -C "$WORK" update-ref refs/heads/main "$BASE"
  git -C "$WORK" reset -q --hard "$BASE" 2>/dev/null || true
  PH="$(approve_plan "$T/plan-copy.md" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  REAL_GIT="$(command -v git)"
  mkdir -p "$T/stubs"
  cat > "$T/stubs/git" <<EOF
#!/bin/sh
for a in "\$@"; do [ "\$a" = blob ] && echo "blob read" >> "$T/stub.log"; done
exec "$REAL_GIT" "\$@"
EOF
  chmod +x "$T/stubs/git"
  PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [[ "$(j '.mismatches[0].detail')" == *"names a tag"* ]]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "a base id that is a tag, not a commit, fails closed" {
  git -C "$WORK" tag -a -m t vb "$MERGE"
  BASE="$(git -C "$WORK" rev-parse vb)"
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$ROOT" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an annotated tag's id is not a commit: mismatch ancestors" {
  git -C "$WORK" tag -a -m t v1 "$ROOT"
  TAG="$(git -C "$WORK" rev-parse v1)"
  [ "$TAG" != "$ROOT" ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$TAG" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = ancestors ]
}

# wrap <tool> <snippet>: <tool> on PATH runs <snippet> (sh, "$@" and stdin
# intact, $REAL the real tool, $T this test's dir) and then the real tool.
wrap() {
  local real; real="$(command -v "$1")"
  mkdir -p "$T/stubs"
  { printf '#!/bin/sh\nREAL=%s\nT=%s\n' "$real" "$T"; printf '%s\n' "$2"; printf 'exec "$REAL" "$@"\n'; } > "$T/stubs/$1"
  chmod +x "$T/stubs/$1"
}

# batch_answer <id> <reply-snippet>: git's --batch-check for exactly <id> runs
# <reply-snippet> (logged); every other lookup gets git's real answer.
batch_answer() {
  wrap git "case \" \$* \" in *\" --batch-check=\"*)
  read -r oid
  if [ \"\$oid\" = $1 ]; then echo \"targeted \$oid\" >> \"\$T/stub.log\"; $2; fi
  printf '%s\n' \"\$oid\" | \"\$REAL\" \"\$@\"; exit \$? ;;
esac"
}

sca() { PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$ROOT" --expect-fresh ""; }
scp2() { PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""; }

@test "a required-object lookup git cannot do fails closed, never a mismatch" {
  batch_answer "$ROOT" 'exit 128'
  sca
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  grep -q "targeted $ROOT" "$T/stub.log"
}

@test "a lookup answer for another object fails closed" {
  batch_answer "$ROOT" "echo '$MERGE commit 180'; exit 0"
  sca
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  grep -q "targeted $ROOT" "$T/stub.log"
}

@test "malformed lookup answers for the right id fail closed" {
  for reply in "echo '$MERGE commit bad'" "echo '$MERGE commit'" "echo '$MERGE commit 180 extra'" \
               "printf '%s\\n%s\\n' '$MERGE commit 180' '$ROOT commit 180'" "echo '$MERGE weird 180'" \
               "printf '%s\\n\\n' '$MERGE commit 180'" "printf '%s' '$MERGE commit 180'" \
               "printf '%s com\\000mit 180\\n' '$MERGE'"; do
    : > "$T/stub.log"
    batch_answer "$MERGE" "$reply; exit 0"
    sca
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    grep -q "targeted $MERGE" "$T/stub.log"
  done
}

@test "a plan entry of an unknown object type fails closed" {
  OIDP="$(git -C "$WORK" rev-parse "$BASE:$REL")"
  batch_answer "$OIDP" "echo '$OIDP weird 10'; exit 0"
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  grep -q "targeted $OIDP" "$T/stub.log"
}

@test "a tree listing with no path field fails closed, and no blob is read" {
  # The header alone, NUL-terminated, with the expected path equal to it.
  OIDP="$(git -C "$WORK" rev-parse "$BASE:$REL")"
  HDR="100644 blob $OIDP"
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$WORK/$HDR" '{plan_file:$p}')")"
  wrap git "for a in \"\$@\"; do
  case \"\$a\" in ls-tree) printf '%s\\000' '$HDR'; exit 0 ;; blob) echo 'blob read' >> \"\$T/stub.log\" ;; esac
done"
  PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "$PH" --expect-plan-path "$HDR" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  ! grep -q 'blob read' "$T/stub.log"
}

# ls_tree_says <printf-format> [args]: git's ls-tree prints exactly that
# (printf, so \000 is a NUL) and succeeds; blob reads are logged.
ls_tree_says() {
  printf '%s\n' "$@" > "$T/lsfmt"
  wrap git 'for a in "$@"; do
  case "$a" in
    ls-tree) fmt="$(head -n 1 "$T/lsfmt")"; tail -n +2 "$T/lsfmt" > "$T/lsargs"
             set --; while IFS= read -r x; do set -- "$@" "$x"; done < "$T/lsargs"
             printf "$fmt" "$@"; exit 0 ;;
    blob) echo "blob read" >> "$T/stub.log" ;;
  esac
done'
}

@test "malformed tree listings fail closed, and no blob is read" {
  OIDP="$(git -C "$WORK" rev-parse "$BASE:$REL")"
  for fmt in '100644 blob %s\tdocs/sli\000ces/S01.md' '100644 blob %s\tdocs/slices/S01.md' \
             '100644 blob %s\tdocs/slices/S01.md\000\000' '100644 blub %s\tdocs/slices/S01.md\000' \
             '100644 blob %s\tdocs/slices/S02.md\000' '100644 blob %.7s\tdocs/slices/S01.md\000' \
             '100644 blob %s\tdocs/slices/S01.md\n\000'; do
    : > "$T/stub.log"
    ls_tree_says "$fmt" "$OIDP"
    scp2
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    ! grep -q 'blob read' "$T/stub.log" || false
  done
}

@test "a well-formed listing of a directory at the plan path is a routed mismatch" {
  TREE="$(git -C "$WORK" rev-parse "$BASE:docs")"
  ls_tree_says '040000 tree %s\tdocs/slices/S01.md\000' "$TREE"
  scp2
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
}

@test "a tree listing git cannot do fails closed, and no blob is read" {
  wrap git 'for a in "$@"; do
  case "$a" in ls-tree) exit 128 ;; blob) echo "blob read" >> "$T/stub.log" ;; esac
done'
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "a blob read git cannot do fails closed" {
  wrap git 'n=0; for a in "$@"; do case "$a" in cat-file) n=1 ;; blob) [ "$n" = 1 ] && exit 128 ;; esac; done'
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a jq error on the freshness predicate fails closed, never a mismatch" {
  wrap jq 'case "$*" in *".resumed == false"*) exit 5 ;; esac'
  PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh true
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a failed init lookup for freshness fails closed, never a mismatch" {
  # arb_load_init's lookup is real; the freshness check's (the second) fails.
  wrap jq 'case "$*" in *getpath*)
  n=$(cat "$T/gp.n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$T/gp.n"
  [ "$n" -eq 2 ] && exit 5 ;;
esac'
  PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh true
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ "$(cat "$T/gp.n")" -ge 2 ]
}

@test "a slice lookup that prints a selector and then fails is never trusted" {
  # arb_load_init's lookup (the first) is real; the slice lookup (the second)
  # prints the real selector, then exits nonzero.
  wrap jq 'case "$*" in *getpath*)
  n=$(cat "$T/gp.n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$T/gp.n"
  if [ "$n" -eq 2 ]; then "$REAL" "$@"; exit 5; fi ;;
esac'
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ "$(cat "$T/gp.n")" -ge 2 ]
}

@test "a jq error reading the approval record fails closed, never a mismatch" {
  wrap jq 'case "$*" in *".plan_file == \$p"*) exit 5 ;; esac'
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a hasher failure on the committed plan fails closed, never a mismatch" {
  # The first hash (arb_load_plan's record check) is real; the second fails.
  for h in sha256sum shasum; do
    command -v "$h" >/dev/null || continue
    wrap "$h" 'n=$(cat "$T/hash.n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$T/hash.n"
[ "$n" -ge 2 ] && exit 1'
  done
  scp2
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ "$(cat "$T/hash.n")" -ge 2 ]
}

@test "a history git cannot read fails closed, never a mismatch" {
  REAL_GIT="$(command -v git)"
  mkdir -p "$T/stubs"
  cat > "$T/stubs/git" <<EOF
#!/bin/sh
for a in "\$@"; do [ "\$a" = --is-ancestor ] && exit 128; done
exec "$REAL_GIT" "\$@"
EOF
  chmod +x "$T/stubs/git"
  PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$ROOT" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a commit on the work tree's HEAD but after the base: mismatch ancestors" {
  printf 'y\n' > "$WORK/later.txt"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m later
  LATER="$(git -C "$WORK" rev-parse HEAD)"
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$LATER" --expect-fresh ""
  [ "$(j .verdict)" = mismatch ]
}

# --- bad input (exit 2) ----------------------------------------------------

@test "each expectation flag is required, so none is ever silently omitted" {
  sc --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "malformed expectations are bad input" {
  sc --expect-plan-sha256 "abc" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$MERGE,,$ROOT" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "HEAD" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$(printf '%s\n%s' "$MERGE" "$ROOT")" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh yes
  [ "$status" -eq 2 ]
}

@test "a repeated flag is bad input, so a later empty value cannot turn a check off" {
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "$SIDE" --expect-fresh "" --expect-ancestors ""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "a repeated lookup key is bad input, so it cannot redirect the trust lookup" {
  run_lib arb-start-check.sh "$(snap | jq -c '. + {other: {resumed: false}}')" --init-key init --slice-key slice \
    --init-key other --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh true
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  run_lib arb-start-check.sh "$(snap)" --init-key init --slice-key slice --slice-key other \
    --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "the plan hash and the plan path come together" {
  sc --expect-plan-sha256 "$PH" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  sc --expect-plan-sha256 "" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
}

@test "a plan path that is not a plain relative path is bad input" {
  for p in /abs/S01.md ../S01.md docs/../S01.md docs//S01.md ./S01.md \
           "$REL
" "docs/slices
S01.md" "$(printf 'docs/slices/S01\tx.md')"; do
    sc --expect-plan-sha256 "$PH" --expect-plan-path "$p" --expect-ancestors "" --expect-fresh ""
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "stdin that is not exactly one JSON object is bad input" {
  run_lib arb-start-check.sh 'not json' --init-key init --slice-key slice --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  run_lib arb-start-check.sh "$(snap)$(snap)" --init-key init --slice-key slice --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "a raw NUL inside resumed:false is bad input, never a fresh start" {
  # run_lib's argument cannot carry a NUL, so the bytes are piped directly.
  snap | sed 's/"resumed":false/"resumed":fa@lse/' | tr '@' '\000' > "$T/nul.json"
  grep -qa 'fa.lse' "$T/nul.json"
  run --separate-stderr sh -c 'sh "$1" --init-key init --slice-key slice --expect-plan-sha256 "" \
    --expect-plan-path "" --expect-ancestors "" --expect-fresh true < "$2"' _ "$LIB/arb-start-check.sh" "$T/nul.json"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "an unknown argument is bad input" {
  sc --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh "" --bogus
  [ "$status" -eq 2 ]
}

# --- trusted state missing (exit 1) ----------------------------------------

@test "a plan expectation needs the approved record of this run" {
  PH="$(printf 'c%.0s' $(seq 64))"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
}

# rec <jq-filter>: rewrites this run's approval record of $PH.
rec() {
  local f="$ARB_TRUSTED_ROOT/evidence/run-0001/plan/$PH.json"
  jq "$1" "$f" > "$f.new" && mv "$f.new" "$f"
}

@test "an approval record that is not a pass fails closed" {
  rec '.verdict = "reject"'
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an approval record of another run fails closed" {
  rec '.run_id = "run-0002"'
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an approval record of another base fails closed" {
  rec ".base_sha = \"$ROOT\""
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an approved copy that no longer hashes to its name fails closed" {
  printf 'tampered\n' >> "$ARB_TRUSTED_ROOT/evidence/run-0001/plan/$PH.md"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

# git_size <behaviour>: a git on PATH whose object lookup (cat-file
# --batch-check) fails ("fail") or reports a blob of size <behaviour>; every
# blob read is logged.
git_size() {
  REAL_GIT="$(command -v git)"
  mkdir -p "$T/stubs"
  cat > "$T/stubs/git" <<EOF
#!/bin/sh
batch=""
for a in "\$@"; do
  case "\$a" in
    --batch-check*) batch=1 ;;
    blob) echo "blob read" >> "$T/stub.log" ;;
  esac
done
if [ -n "\$batch" ]; then
  # Only a real blob's answer is changed; commits and the rest pass through.
  ans="\$("$REAL_GIT" "\$@")" || exit \$?
  case "\$ans" in
    *" blob "*) [ "$1" = fail ] && exit 1; printf '%s blob %s\\n' "\${ans%% *}" '$1' ;;
    *) printf '%s\\n' "\$ans" ;;
  esac
  exit 0
fi
exec "$REAL_GIT" "\$@"
EOF
  chmod +x "$T/stubs/git"
}

scp() { PATH="$T/stubs:$PATH" sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""; }

@test "a blob size git cannot report fails closed, before the blob is read" {
  git_size fail
  scp
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "a size git reports that is not a number fails closed, before the blob is read" {
  git_size abc
  scp
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "a size beyond the shell's integers is over the cap, and the blob is never read" {
  git_size 18446744073709551615
  scp
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "a committed plan just over 2 MiB is a mismatch, and its blob is never read" {
  head -c 2097153 /dev/zero | tr '\0' 'x' > "$PLAN"
  git -C "$WORK" commit -q -am big
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  # A pass-through git that logs blob reads.
  REAL_GIT="$(command -v git)"
  mkdir -p "$T/stubs"
  cat > "$T/stubs/git" <<EOF
#!/bin/sh
for a in "\$@"; do [ "\$a" = blob ] && echo "blob read" >> "$T/stub.log"; done
exec "$REAL_GIT" "\$@"
EOF
  chmod +x "$T/stubs/git"
  scp
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [[ "$(j '.mismatches[0].detail')" == *"over 2 MiB"* ]]
  ! grep -q 'blob read' "$T/stub.log"
}

@test "the plan is read at the base, never at the work tree's HEAD" {
  # The approved bytes are at HEAD only; the base holds others at the path.
  BASE_OLD="$MERGE"
  printf 'later edit\n' >> "$PLAN"
  git -C "$WORK" commit -q -am "plan at HEAD"
  BASE="$BASE_OLD"
  PH="$(approve_plan "$PLAN" "$BASE" "$(jq -nc --arg p "$PLAN" '{plan_file:$p}')")"
  sc --expect-plan-sha256 "$PH" --expect-plan-path "$REL" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = mismatch ]
  [ "$(j '.mismatches[0].check')" = plan ]
}

@test "a missing init output fails" {
  run_lib arb-start-check.sh '{}' --init-key init --slice-key slice --expect-plan-sha256 "" --expect-plan-path "" --expect-ancestors "" --expect-fresh ""
  [ "$status" -eq 1 ]
}
