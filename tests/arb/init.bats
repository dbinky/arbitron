#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# origin.git is a bare remote with main (two commits) and an epic branch.
setup() {
  arb_setup
  export ARB_TRUSTED_ROOT="$T/trusted"
  WS="$T/ws"
  mkdir -p "$WS"
  mkrepo "$T/seed"
  commit_file "$T/seed" a.txt one
  git -C "$T/seed" branch epic/runners
  git clone -q --bare "$T/seed" "$T/origin.git"
  URL="file://$T/origin.git"
  MAIN1="$(git -C "$T/seed" rev-parse main)"
}

snap() {
  jq -nc --arg ws "$WS" --arg u "$URL" --arg s "${1:-feat-x}" --arg t "${2:-main}" \
    '{workspace:$ws, repo_url:$u, slug:$s, target:$t}'
}

init() { run_lib init.sh "${1:-$(snap)}"; }

# push_from_seed <ref>: push the seed's ref to origin.
push_from_seed() { git -C "$T/seed" push -q "$T/origin.git" "$@"; }

# --- Happy path

@test "new branch arb/<slug> cut from the target tip" {
  init
  [ "$status" -eq 0 ]
  [ "$(j .branch)" = arb/feat-x ]
  [ "$(j .resumed)" = false ]
  [ "$(j .base_sha)" = "$MAIN1" ]
  [ "$(j .head_sha)" = "$MAIN1" ]
  [ "$(j .work_dir)" = "$WS/work" ]
  [ "$(j .target)" = main ]
  [ "$(git -C "$WS/work" symbolic-ref --short HEAD)" = arb/feat-x ]
}

@test "the target can be an epic branch" {
  commit_file "$T/seed" b.txt epic
  git -C "$T/seed" branch -f epic/runners HEAD
  git -C "$T/seed" reset -q --hard "$MAIN1"
  push_from_seed -f epic/runners
  init "$(snap feat-x epic/runners)"
  [ "$status" -eq 0 ]
  [ "$(j .target)" = epic/runners ]
  [ "$(j .base_sha)" = "$(git -C "$T/origin.git" rev-parse epic/runners)" ]
  [ -f "$WS/work/b.txt" ]
}

@test "resume: an existing remote branch is checked out and base_sha is the merge-base" {
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  init
  [ "$status" -eq 0 ]
  [ "$(j .resumed)" = true ]
  [ "$(j .base_sha)" = "$MAIN1" ]
  [ "$(j .head_sha)" = "$(git -C "$T/origin.git" rev-parse arb/feat-x)" ]
  [ -f "$WS/work/work.txt" ]
  [ ! -f "$WS/work/later.txt" ]
}

@test "resume after merging the target in: base_sha is the merged target commit" {
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" later.txt advanced
  M2="$(git -C "$T/seed" rev-parse main)"
  git -C "$T/seed" checkout -q arb/feat-x
  git -C "$T/seed" merge -q --no-edit main
  push_from_seed main arb/feat-x
  init
  [ "$(j .base_sha)" = "$M2" ]
}

@test "an existing worktree on the branch is reused with its local commits" {
  init
  commit_file "$WS/work" local.txt unpushed
  head="$(git -C "$WS/work" rev-parse HEAD)"
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  [ "$(j .resumed)" = true ]
  [ "$(j .head_sha)" = "$head" ]
  [ "$(j .base_sha)" = "$MAIN1" ]
}

@test "a leftover directory that is not the branch's worktree is replaced" {
  mkdir -p "$WS/work" "$WS/src"
  echo junk > "$WS/work/junk"
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = false ]
  [ ! -e "$WS/work/junk" ]
}

@test "the slug is normalised to lowercase [a-z0-9-]" {
  init "$(snap 'My Feature!!_2')"
  [ "$status" -eq 0 ]
  [ "$(j .branch)" = arb/my-feature-2 ]
  [ "$(j .slug)" = my-feature-2 ]
}

@test "stdout is exactly one JSON object; git chatter goes to stderr" {
  init
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}

# --- Errors

@test "a slug with no usable characters exits 2" {
  init "$(snap '!!!')"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "missing workspace, repo_url, slug or target exits 2" {
  for k in workspace repo_url slug target; do
    run_lib init.sh "$(snap | jq -c --arg k "$k" 'del(.[$k])')"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "a relative workspace exits 2" {
  run_lib init.sh "$(snap | jq -c '.workspace="rel/ws"')"
  [ "$status" -eq 2 ]
}

@test "unsafe repo_url values exit 2" {
  for u in '--upload-pack=touch x' 'ext::sh -c touch% x' '/plain/path' 'http://insecure/x'; do
    run_lib init.sh "$(snap | jq -c --arg u "$u" '.repo_url=$u')"
    [ "$status" -eq 2 ]
  done
}

@test "invalid target names exit 2" {
  for t in '-main' 'a..b' 'has space'; do
    init "$(snap feat-x "$t")"
    [ "$status" -eq 2 ]
  done
}

@test "a target equal to the work branch exits 2" {
  init "$(snap feat-x arb/feat-x)"
  [ "$status" -eq 2 ]
}

@test "a target missing on origin exits 1" {
  init "$(snap feat-x nope)"
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a clone failure exits 1" {
  run_lib init.sh "$(snap | jq -c --arg u "file://$T/missing.git" '.repo_url=$u')"
  [ "$status" -eq 1 ]
}

@test "non-JSON stdin exits 2" {
  init 'nope'
  [ "$status" -eq 2 ]
}

# --- Recovery

@test "a second run after a failed one starts clean" {
  init "$(snap feat-x nope)"
  [ "$status" -eq 1 ]
  init
  [ "$status" -eq 0 ]
  [ "$(j .branch)" = arb/feat-x ]
}

@test "a reused worktree whose target vanished exits 1" {
  init
  git -C "$T/origin.git" update-ref -d refs/heads/main
  git -C "$T/origin.git" symbolic-ref HEAD refs/heads/epic/runners
  init
  [ "$status" -eq 1 ]
}

# --- Trusted run identity (PR #22 review): later nodes trust only this output

@test "the output carries workspace, repo_url and a run_id that is stable per workspace" {
  init
  [ "$status" -eq 0 ]
  [ "$(j .workspace)" = "$WS" ]
  [ "$(j .repo_url)" = "$URL" ]
  id1="$(j .run_id)"
  [[ "$id1" =~ ^[0-9a-f]{40}$ ]]
  init
  [ "$(j .run_id)" = "$id1" ]
  WS="$T/ws2"; mkdir -p "$WS"
  init
  [ "$(j .run_id)" != "$id1" ]
}

@test "a reused worktree's own hooks and fsmonitor are never run" {
  init
  mkdir -p "$T/hooks"
  printf '#!/bin/sh\ntouch "%s/HOOK_RAN"\n' "$T" > "$T/hooks/reference-transaction"
  chmod +x "$T/hooks/reference-transaction"
  git -C "$WS/work" config core.hooksPath "$T/hooks"
  git -C "$WS/work" config core.fsmonitor "touch $T/FSMON_RAN; false"
  rm -f "$T/HOOK_RAN" "$T/FSMON_RAN"
  commit_file "$T/seed" b.txt two
  push_from_seed main
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  [ ! -e "$T/HOOK_RAN" ]
  [ ! -e "$T/FSMON_RAN" ]
}

# --- PR #22 review round 2: a resumed init fetches into the trusted repo

@test "a reused worktree is never fetched in: its remote config cannot run anything" {
  init
  git -C "$WS/work" config remote.origin.uploadpack "touch $T/PWNED; git-upload-pack"
  rm -f "$T/PWNED"
  commit_file "$T/seed" b.txt two
  push_from_seed main
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  [ ! -e "$T/PWNED" ]
}

@test "a reused worktree's base comes from the target fetched into the trusted repo" {
  init
  commit_file "$WS/work" local.txt unpushed
  git -C "$WS/work" update-ref refs/remotes/origin/main HEAD
  init
  [ "$status" -eq 0 ]
  [ "$(j .base_sha)" = "$MAIN1" ]
  [ -d "$T/trusted/repos/$(j .run_id)/.git" ]
}

@test "a reused worktree sees the target's new commits through the trusted fetch" {
  init
  commit_file "$T/seed" b.txt two
  push_from_seed main
  git -C "$WS/work" fetch -q "$T/origin.git" main
  git -C "$WS/work" merge -q --no-edit FETCH_HEAD
  init
  [ "$status" -eq 0 ]
  [ "$(j .base_sha)" = "$(git -C "$T/seed" rev-parse main)" ]
}

@test "a trusted root inside the workspace exits 2 on reuse" {
  init
  ARB_TRUSTED_ROOT="$WS/trusted" init
  [ "$status" -eq 2 ]
}

# --- Commit identity from the trusted root (decision 0194)

@test "the work tree commits with the trusted root git identity" {
  mkdir -p "$ARB_TRUSTED_ROOT"
  printf '%s' '{"name":"arb test","email":"1+arb-test@users.noreply.github.com"}' \
    > "$ARB_TRUSTED_ROOT/git-identity.json"
  unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL
  unset EMAIL GIT_CONFIG_COUNT GIT_CONFIG_PARAMETERS
  want='arb test|1+arb-test@users.noreply.github.com|arb test|1+arb-test@users.noreply.github.com'

  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"
  [ "$status" -eq 0 ]
  [ "$(j .resumed)" = false ]
  work="$(j .work_dir)"
  src="$(j .src_dir)"
  GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
    git -C "$work" -c user.useConfigOnly=true commit -q --allow-empty -m first
  [ "$(git -C "$work" log -1 --format='%an|%ae|%cn|%ce')" = "$want" ]

  git -C "$src" config --local --unset-all user.name
  git -C "$src" config --local --unset-all user.email
  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"
  [ "$status" -eq 0 ]
  [ "$(j .resumed)" = true ]
  [ "$(j .reused_worktree)" = true ]
  GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
    git -C "$work" -c user.useConfigOnly=true commit -q --allow-empty -m second
  [ "$(git -C "$work" log -1 --format='%an|%ae|%cn|%ce')" = "$want" ]
}

@test "without a valid trusted root identity init leaves git identity alone" {
  mkdir -p "$ARB_TRUSTED_ROOT"
  id="$ARB_TRUSTED_ROOT/git-identity.json"
  valid='{"name":"arb test","email":"1+arb-test@users.noreply.github.com"}'
  printf '%s' "$valid" > "$T/valid-identity.json"
  cases=(
    absent
    'not json'
    '{"name":"x"}'
    '{"email":"a@example.com"}'
    '{"name":"","email":"a@example.com"}'
    '{"name":"x","email":""}'
    '{"name":7,"email":"a@example.com"}'
    '{"name":"x","email":7}'
    '{"name":"x","email":"a\n@example.com"}'
    '{"name":"x","email":"a@example.com\n"}'
    '{"name":"x\ny","email":"a@example.com"}'
    '{"name":"x\n","email":"a@example.com"}'
    '{"name":"x\u0000y","email":"a@example.com"}'
    '{"name":"x","email":"a@example.com\u0000"}'
    '{"name":"x","email":"example.com"}'
    '{"name":"x","email":"a@b@example.com"}'
    "$valid $valid"
    "[$valid]"
    directory
    symlink
  )
  n=0
  for c in "${cases[@]}"; do
    n=$((n + 1))
    echo "case $n: $c"
    rm -rf "$id"
    case "$c" in
      absent) ;;
      directory) mkdir "$id" ;;
      symlink) ln -s "$T/valid-identity.json" "$id" ;;
      *) printf '%s' "$c" > "$id" ;;
    esac
    WS="$T/case-$n"
    mkdir -p "$WS"
    init
    [ "$status" -eq 0 ]
    src="$(j .src_dir)"
    for key in user.email user.name; do
      run git -C "$src" config --local "$key"
      [ "$status" -eq 1 ]
      [ -z "$output" ]
    done

    git -C "$src" config --local user.name sentinel
    git -C "$src" config --local user.email sentinel@example.com
    init
    [ "$status" -eq 0 ]
    [ "$(j .reused_worktree)" = true ]
    [ "$(git -C "$src" config --local --get-all user.name)" = sentinel ]
    [ "$(git -C "$src" config --local --get-all user.email)" = sentinel@example.com ]
  done
}

# write_identity <root> [<json>]: the owner's identity record under <root>.
write_identity() {
  local v='{"name":"arb test","email":"1+arb-test@users.noreply.github.com"}'
  mkdir -p "$1"
  printf '%s' "${2:-$v}" > "$1/git-identity.json"
}

# no_identity <src>: neither identity key is set in the clone.
no_identity() {
  run git -C "$1" config --local --get-regexp '^user\.'
  [ "$status" -eq 1 ] && [ -z "$output" ]
}

@test "an unusable trusted root leaves a fresh init without an identity" {
  write_identity "$WS/trusted"
  ARB_TRUSTED_ROOT="$WS/trusted" init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"

  write_identity "$T/outer"
  WS="$T/outer/ws"
  ARB_TRUSTED_ROOT="$T/outer" init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"

  WS="$T/ws-rel"
  ARB_TRUSTED_ROOT=relative/root init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"
}

@test "a FIFO as the identity file is not read and init does not block" {
  mkdir -p "$ARB_TRUSTED_ROOT"
  mkfifo "$ARB_TRUSTED_ROOT/git-identity.json"
  run --separate-stderr timeout 60 bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$LIB/init.sh"
  [ "$status" -eq 0 ]
  no_identity "$(j .src_dir)"
}

@test "jq failing on the identity record does not fail init or set an identity" {
  write_identity "$ARB_TRUSTED_ROOT"
  real="$(command -v jq)"
  stub jq "case \"\$*\" in *git-identity.json*) exit 5 ;; esac; exec \"$real\" \"\$@\""
  PATH="$T/stubs:$PATH" init
  [ "$status" -eq 0 ]
  grep -q 'git-identity.json' "$T/stub.log"
  no_identity "$(j .src_dir)"
}

@test "a failing config write does not fail init or add to its stdout" {
  init
  write_identity "$ARB_TRUSTED_ROOT"
  : > "$WS/src/.git/config.lock"
  init
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
  [ "$(j .reused_worktree)" = true ]
  no_identity "$WS/src"
}

@test "identity values are stored literally, replace duplicates and are never printed" {
  name='-n "Q" $(touch PWNED) `x` ; é \ end '
  email='-o+tag@example.com'
  write_identity "$ARB_TRUSTED_ROOT" "$(jq -nc --arg n "$name" --arg e "$email" '{name:$n, email:$e}')"
  init
  [ "$status" -eq 0 ]
  git -C "$WS/src" config --local --add user.name stale
  git -C "$WS/src" config --local --add user.email stale@example.com
  init
  [ "$status" -eq 0 ]
  [ "$(git -C "$WS/src" config --local --get-all user.name)" = "$name" ]
  [ "$(git -C "$WS/src" config --local --get-all user.email)" = "$email" ]
  [[ "$output$stderr" != *"example.com"* ]]
  [[ "$output$stderr" != *PWNED* ]]
  [ -z "$(find "$T" -name PWNED)" ]
}

@test "a trusted root that aliases into the workspace sets no identity" {
  write_identity "$WS/trusted"
  ln -s "$WS/trusted" "$T/alias"
  ARB_TRUSTED_ROOT="$T/alias" init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"

  mkdir -p "$T/elsewhere"
  WS="$T/ws-dots"
  write_identity "$WS/trusted"
  ARB_TRUSTED_ROOT="$T/elsewhere/../ws-dots/trusted" init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"

  mkdir -p "$T/real-ws"
  ln -s "$T/real-ws" "$T/link-ws"
  write_identity "$T/real-ws/trusted"
  WS="$T/link-ws"
  ARB_TRUSTED_ROOT="$T/real-ws/trusted" init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"
}

@test "resume never writes an identity outside the workspace's own clone" {
  write_identity "$ARB_TRUSTED_ROOT"
  mkrepo "$T/other"
  git clone -q "$URL" "$WS/work"
  git -C "$WS/work" checkout -q -b arb/feat-x

  # src is a symlink to an unrelated repository.
  ln -s "$T/other" "$WS/src"
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  no_identity "$T/other"

  # src is a real clone that the standalone work tree does not share.
  rm "$WS/src"
  git clone -q "$URL" "$WS/src"
  init
  [ "$status" -eq 0 ]
  no_identity "$WS/src"
}

@test "resume never follows a redirected git directory or config out of the clone" {
  init
  write_identity "$ARB_TRUSTED_ROOT"
  mkrepo "$T/other"
  mv "$WS/src/.git/config" "$T/shared-config"
  ln -s "$T/shared-config" "$WS/src/.git/config"
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  run grep -c 'arb test' "$T/shared-config"
  [ "$output" = 0 ]

  rm "$WS/src/.git/config"
  mv "$T/shared-config" "$WS/src/.git/config"
  mv "$WS/src/.git" "$T/moved.git"
  ln -s "$T/moved.git" "$WS/src/.git"
  init
  [ "$status" -eq 0 ]
  run grep -c 'arb test' "$T/moved.git/config"
  [ "$output" = 0 ]
}

@test "resume with a standalone work tree never inspects an unrelated src repository" {
  write_identity "$ARB_TRUSTED_ROOT"
  git clone -q "$URL" "$WS/work"
  git -C "$WS/work" checkout -q -b arb/feat-x
  mkrepo "$WS/src"
  rm "$WS/src/.git/config"
  mkfifo "$WS/src/.git/config"
  run --separate-stderr timeout 60 bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$LIB/init.sh"
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
}
