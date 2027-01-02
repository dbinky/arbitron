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
  [ "$(j '.merged_target | type')" = boolean ]
  [ "$(j .merged_target)" = false ]
  [ "$(j '.pre_merge_head | type')" = string ]
  [ "$(j .pre_merge_head)" = "$MAIN1" ]
  [ "$(j .pre_merge_head)" = "$(j .head_sha)" ]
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
  old="$(git -C "$T/origin.git" rev-parse arb/feat-x)"
  tip="$(git -C "$T/origin.git" rev-parse main)"
  write_identity "$ARB_TRUSTED_ROOT"
  init
  [ "$status" -eq 0 ]
  [ "$(j .resumed)" = true ]
  [ "$(j .base_sha)" = "$tip" ]
  head="$(git -C "$WS/work" rev-parse HEAD)"
  [ "$(j .head_sha)" = "$head" ]
  git -C "$WS/work" merge-base --is-ancestor "$old" "$head"
  git -C "$WS/work" merge-base --is-ancestor "$tip" "$head"
  [ -f "$WS/work/work.txt" ]
  [ -f "$WS/work/later.txt" ]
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
  [ "$(j .merged_target)" = false ]
  [ "$(j .head_sha)" = "$(git -C "$T/origin.git" rev-parse arb/feat-x)" ]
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
  [ "$(j .merged_target)" = false ]
  [ "$(j '.pre_merge_head | type')" = string ]
  [ "$(j .pre_merge_head)" = "$head" ]
  [ "$(j .pre_merge_head)" = "$(j .head_sha)" ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$head" ]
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
  write_identity "$ARB_TRUSTED_ROOT"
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
  write_identity "$ARB_TRUSTED_ROOT"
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

# --- A resumed branch merges its target (record 0201)

# init_lib: init.sh run by path, stderr kept apart.
init_lib() { run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "${1:-$(snap)}" "$LIB/init.sh"; }

# drop_identity_env: no identity from the environment; fixture commits in the
# seed still have one, from its own local config.
drop_identity_env() {
  git -C "$T/seed" config user.name seed
  git -C "$T/seed" config user.email seed@example.com
  unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL
  unset EMAIL GIT_CONFIG_COUNT GIT_CONFIG_PARAMETERS
}

IDENTITY='arb test|1+arb-test@users.noreply.github.com|arb test|1+arb-test@users.noreply.github.com'

# guarded_git: a delegating git stub. It logs every call, and for the new local
# commands also GIT_NO_LAZY_FETCH and GIT_ALLOW_PROTOCOL ("1|" when both deny).
guarded_git() {
  local real
  real="$(command -v git)"
  stub git "case \" \$* \" in *' index-pack '*|*' update-ref '*|*' merge-tree '*|*' checkout '*|*' update-index '*|*' merge '*|*' status '*|*' commit-tree '*|*' symbolic-ref HEAD refs/heads/'*)
  printf '%s|%s|%s\n' \"\${GIT_NO_LAZY_FETCH-unset}\" \"\${GIT_ALLOW_PROTOCOL-unset}\" \"\$*\" >> \"$T/env.log\" ;;
esac
exec \"$real\" \"\$@\""
}

# all_guarded <subcommand>...: each was run, and every logged one was denied
# lazy fetch and every transport.
all_guarded() {
  local c
  for c in "$@"; do grep -qE -- " $c( |\$)" "$T/env.log"; done
  [ "$(grep -vc '^1||' "$T/env.log")" = 0 ]
}

# no_real_merge: init ran neither a merge nor an abort in any tree.
no_real_merge() {
  run grep -E ' merge( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
}

# untouched <work> <old head>: the branch, index and tree are as before.
untouched() {
  [ "$(git -C "$1" rev-parse HEAD)" = "$2" ]
  [ "$(git -C "$1" rev-parse refs/heads/arb/feat-x)" = "$2" ]
  run git -C "$1" rev-parse -q --verify MERGE_HEAD
  [ "$status" -ne 0 ]
  [ -z "$(git -C "$1" ls-files -u)" ]
  [ -z "$(git -C "$1" status --porcelain)" ]
}

@test "resume merges the new target commits into the work branch" {
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  old="$(git -C "$T/seed" rev-parse arb/feat-x)"
  tip="$(git -C "$T/seed" rev-parse main)"
  write_identity "$ARB_TRUSTED_ROOT"
  drop_identity_env

  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -s 'length == 1 and (.[0] | type == "object")')" = true ]
  [ "$(j .branch)" = arb/feat-x ]
  [ "$(j .resumed)" = true ]
  [ "$(j .reused_worktree)" = false ]
  [ "$(j '.merged_target | type')" = boolean ]
  [ "$(j .merged_target)" = true ]
  head="$(git -C "$WS/work" rev-parse HEAD)"
  git -C "$WS/work" merge-base --is-ancestor "$old" "$head"
  git -C "$WS/work" merge-base --is-ancestor "$tip" "$head"
  [ "$(git -C "$WS/work" log -1 --format=%P)" = "$old $tip" ]
  [ "$(git -C "$WS/work" rev-list --merges --count "$old..$head")" = 1 ]
  [ "$(cat "$WS/work/work.txt")" = w1 ]
  [ "$(cat "$WS/work/later.txt")" = advanced ]
  [ "$(j .base_sha)" = "$tip" ]
  [ "$(j .head_sha)" = "$head" ]
  [ "$(j '.pre_merge_head | type')" = string ]
  [ "$(j .pre_merge_head)" = "$old" ]
  [ "$(j .pre_merge_head)" != "$head" ]
  [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$IDENTITY" ]
}

@test "resume with nothing new on the target makes no merge commit" {
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  old="$(git -C "$T/seed" rev-parse arb/feat-x)"
  for reused in false true; do
    init
    [ "$status" -eq 0 ]
    [ "$(j .resumed)" = true ]
    [ "$(j .reused_worktree)" = "$reused" ]
    [ "$(j '.merged_target | type')" = boolean ]
    [ "$(j .merged_target)" = false ]
    [ "$(j .head_sha)" = "$old" ]
    [ "$(j '.pre_merge_head | type')" = string ]
    [ "$(j .pre_merge_head)" = "$old" ]
    [ "$(j .pre_merge_head)" = "$(j .head_sha)" ]
    [ "$(j .base_sha)" = "$MAIN1" ]
    [ "$(git -C "$WS/work" rev-parse HEAD)" = "$old" ]
    [ "$(cat "$WS/work/work.txt")" = w1 ]
  done
}

@test "a resume whose merge conflicts exits 1 and leaves the branch at its old head" {
  commit_file "$T/seed" c.txt base
  push_from_seed main
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" a.txt work-a
  commit_file "$T/seed" c.txt work-c
  push_from_seed arb/feat-x
  old="$(git -C "$T/seed" rev-parse arb/feat-x)"
  first="$WS"
  init
  [ "$status" -eq 0 ]
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" a.txt target-a
  commit_file "$T/seed" c.txt target-c
  push_from_seed main
  guarded_git

  for reused in false true; do
    if [ "$reused" = false ]; then
      WS="$T/ws-fresh"; mkdir -p "$WS"
    else
      WS="$first"
      git -C "$WS/work" config branch.arb/feat-x.mergeOptions '-X ours'
    fi
    : > "$T/env.log"
    PATH="$T/stubs:$PATH" init_lib
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [[ "$stderr" == *main* ]]
    [[ "$stderr" == *a.txt* ]]
    [[ "$stderr" == *c.txt* ]]
    all_guarded index-pack merge-tree
    no_real_merge
    untouched "$WS/work" "$old"
    [ "$(cat "$WS/work/a.txt")" = work-a ]
    [ "$(cat "$WS/work/c.txt")" = work-c ]
    [ "$(git -C "$T/origin.git" rev-parse arb/feat-x)" = "$old" ]
  done
}

# advance_epic <file> <content>: a new commit on origin's epic/runners.
advance_epic() {
  git -C "$T/seed" checkout -q epic/runners
  commit_file "$T/seed" "$1" "$2"
  push_from_seed epic/runners
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
}

# new_worktree <name>: a fresh linked worktree in its own workspace, then the
# target advances; the new tip is not in the worktree's object store.
new_worktree() {
  echo "case: $1"
  WS="$T/h-$1"; mkdir -p "$WS"
  init_lib "$(snap feat-x epic/runners)"
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  advance_epic "new-$1.txt" "$1"
  run git -C "$WS/work" cat-file -e "$TIP^{commit}"
  [ "$status" -ne 0 ]
}

# marker <name>: an executable script that records that it ran.
marker() {
  printf '#!/bin/sh\ntouch "%s/RAN_%s"\n' "$T" "$1" > "$T/$1.sh"
  chmod +x "$T/$1.sh"
}

# resume_logged: resumes through the guarded stub with a clean log.
resume_logged() {
  : > "$T/stub.log"
  : > "$T/env.log"
  PATH="$T/stubs:$PATH" init_lib "$(snap feat-x epic/runners)"
}

# fetched_only_in_trusted: every fetch ran in this run's trusted repo.
fetched_only_in_trusted() {
  local trusted
  trusted="$ARB_TRUSTED_ROOT/repos/$(printf '%s' "$WS" | git hash-object --stdin)"
  grep -F -- "git -C $trusted " "$T/stub.log" | grep -q ' fetch .*refs/heads/epic/runners:refs/arb/target'
  [ "$(grep ' fetch ' "$T/stub.log" | grep -vcF -- "git -C $trusted ")" = 0 ]
}

# merged_ok: a real two-parent merge of the new target, reported truthfully.
merged_ok() {
  [ "$status" -eq 0 ]
  [ "$(j .resumed)" = true ]
  [ "$(j .reused_worktree)" = true ]
  [ "$(j '.merged_target | type')" = boolean ]
  [ "$(j .merged_target)" = true ]
  [ "$(j .head_sha)" = "$(git -C "$WS/work" rev-parse HEAD)" ]
  [ "$(j .base_sha)" = "$TIP" ]
  [ "$(git -C "$WS/work" log -1 --format=%P)" = "$OLD $TIP" ]
  [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$IDENTITY" ]
}

# refused_case <kind> <where>: a hostile command definition, which the neutral
# merge never reads: the merge succeeds, runs nothing and leaves the config be.
refused_case() {
  local kind="$1" where="$2" name="$1-$2" key value file
  new_worktree "${name//./-}"
  file="new-${name//./-}.txt"
  case "$kind" in
    merge.driver) key=merge.evil.driver
      commit_file "$WS/work" merged.txt "$(sed "1s/.*/work $name/" "$WS/work/merged.txt")"
      OLD="$(git -C "$WS/work" rev-parse HEAD)"
      advance_epic merged.txt "$(sed "5s/.*/$name/" "$T/seed/merged.txt")" ;;
    core.alternateRefsCommand) key=core.alternateRefsCommand ;;
    *) key="filter.evil.${kind#filter.}"
      advance_epic filtered.txt "$name" ;;
  esac
  marker evil
  value="$T/evil.sh"
  cp "$WS/src/.git/config" "$T/config.bak"
  case "$where" in
    local) git -C "$WS/work" config "$key" "$value" ;;
    include|includeif)
      git config -f "$WS/src/.git/evil.inc" "$key" "$value"
      if [ "$where" = include ]; then
        git -C "$WS/work" config include.path "$WS/src/.git/evil.inc"
      else
        git -C "$WS/work" config includeIf.onbranch:arb/feat-x.path "$WS/src/.git/evil.inc"
      fi ;;
    worktree)
      git -C "$WS/work" config extensions.worktreeConfig true
      git -C "$WS/work" config --worktree "$key" "$value" ;;
  esac
  cp "$WS/src/.git/config" "$T/config.hostile"
  resume_logged
  merged_ok
  [[ "$output$stderr" != *evil.sh* ]]
  [ ! -e "$T/RAN_evil" ]
  cmp "$T/config.hostile" "$WS/src/.git/config"
  cp "$T/config.bak" "$WS/src/.git/config"
  rm -f "$WS/src/.git/worktrees/work/config.worktree"
  case "$kind" in
    merge.driver) [ "$(cat "$WS/work/merged.txt")" = "$(printf 'work %s\n2\n3\n4\n%s' "$name" "$name")" ] ;;
    core.alternateRefsCommand) [ "$(cat "$WS/work/$file")" = "${name//./-}" ] ;;
    *) [ "$(cat "$WS/work/filtered.txt")" = "$name" ] ;;
  esac
  [ -z "$(git -C "$WS/work" status --porcelain)" ]
}

@test "a reused worktree merges the target from the trusted fetch" {
  git -C "$T/seed" checkout -q epic/runners
  printf 'filtered.txt filter=evil\nmerged.txt merge=evil\n' > "$T/seed/.gitattributes"
  commit_file "$T/seed" filtered.txt base
  commit_file "$T/seed" merged.txt "$(printf '1\n2\n3\n4\n5')"
  push_from_seed epic/runners
  write_identity "$ARB_TRUSTED_ROOT"
  init_lib "$(snap feat-x epic/runners)"
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  drop_identity_env
  advance_epic later.txt advanced
  run git -C "$WS/work" cat-file -e "$TIP^{commit}"
  [ "$status" -ne 0 ]
  [ "$(git -C "$WS/work" rev-parse refs/remotes/origin/epic/runners)" = "$OLD" ]
  git -C "$WS/src" config --local --unset-all user.name
  git -C "$WS/src" config --local --unset-all user.email
  guarded_git

  resume_logged
  merged_ok
  [ "$(j '.pre_merge_head | type')" = string ]
  [ "$(j .pre_merge_head)" = "$OLD" ]
  [ "$(j .pre_merge_head)" != "$(j .head_sha)" ]
  fetched_only_in_trusted
  [ "$(cat "$WS/work/later.txt")" = advanced ]
  head="$(git -C "$WS/work" rev-parse HEAD)"
  resume_logged
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = false ]
  [ "$(j .head_sha)" = "$head" ]
  [ "$(j '.pre_merge_head | type')" = string ]
  [ "$(j .pre_merge_head)" = "$head" ]
  [ "$(j .pre_merge_head)" = "$(j .head_sha)" ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$head" ]

  # Settings that must not change the merge or run anything.
  for c in sign verify; do
    new_worktree "$c"
    marker "gpg-$c"
    git -C "$WS/work" config gpg.program "$T/gpg-$c.sh"
    if [ "$c" = sign ]; then
      git -C "$WS/work" config commit.gpgSign true
      git -C "$WS/work" config branch.arb/feat-x.mergeOptions '-s ours'
      git -C "$WS/work" config pull.twohead ours
    else
      git -C "$WS/work" config merge.verifySignatures true
    fi
    resume_logged
    merged_ok
    fetched_only_in_trusted
    [ "$(git -C "$WS/work" show "HEAD:new-$c.txt")" = "$c" ]
    [ "$(cat "$WS/work/new-$c.txt")" = "$c" ]
    [ ! -e "$T/RAN_gpg-$c" ]
  done

  # Command definitions git would run do not reach the neutral merge.
  for where in local include includeif worktree; do
    for kind in filter.smudge filter.clean filter.process merge.driver core.alternateRefsCommand; do
      refused_case "$kind" "$where"
      fetched_only_in_trusted
    done
  done

  # An untracked attributes file must not pick how a file merges.
  new_worktree attributes
  printf '* merge=union\n' > "$WS/src/.git/info/attributes"
  resume_logged
  merged_ok
  [ "$(cat "$WS/src/.git/info/attributes")" = '* merge=union' ]

  # A promisor remote must never be contacted by the local commands.
  new_worktree promisor
  marker transport
  git -C "$WS/work" config core.repositoryformatversion 1
  git -C "$WS/work" config extensions.partialClone evil
  git -C "$WS/work" config remote.evil.url "$URL"
  git -C "$WS/work" config remote.evil.promisor true
  git -C "$WS/work" config remote.evil.uploadpack "$T/transport.sh"
  git -C "$WS/work" config protocol.file.allow always
  resume_logged
  merged_ok
  fetched_only_in_trusted
  all_guarded index-pack update-ref merge-tree checkout update-index status commit-tree symbolic-ref
  no_real_merge
  [ "$(cat "$WS/work/new-promisor.txt")" = promisor ]
  [ ! -e "$T/RAN_transport" ]
}

# --- Unhappy paths of the reused merge

# stale_reuse [<file> <content>]: an initialised worktree (OLD) whose target
# then gains a commit (TIP).
stale_reuse() {
  write_identity "$ARB_TRUSTED_ROOT"
  init_lib
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  commit_file "$T/seed" "${1:-later.txt}" "${2:-advanced}"
  push_from_seed main
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
}

# refused <text>: exit 1, no JSON, <text> on stderr, the branch where it was.
refused() {
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"$1"* ]]
  [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$OLD" ]
}

@test "info/attributes that sets merge is refused even when its pattern holds a #" {
  stale_reuse
  for line in '[!#]* merge=union' 'a#b merge=union' '"#x" -merge' '  * !merge' '[attr]m#x merge=ours'; do
    echo "case: $line"
    printf '%s\n' "$line" > "$WS/src/.git/info/attributes"
    cp "$WS/src/.git/info/attributes" "$T/attributes"
    init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = true ]
    cmp "$T/attributes" "$WS/src/.git/info/attributes"
    [ "$(git -C "$WS/work" log -1 --format=%P)" = "$OLD $TIP" ]
    git -C "$WS/work" reset -q --hard "$OLD"
  done
}

@test "an ignored file named only with newlines fails init and is kept" {
  local name=$'\n\n'
  stale_reuse "$name" theirs
  echo '*' >> "$WS/src/.git/info/exclude"
  echo mine > "$WS/work/$name"
  init_lib
  refused "merging target 'main' failed"
  [ "$(cat "$WS/work/$name")" = mine ]
}

# conflicting_reuse [<.gitattributes>]: an initialised worktree (OLD) with a
# commit that conflicts with the target's next one (TIP); the tracked
# .gitattributes defines a merge macro.
conflicting_reuse() {
  commit_file "$T/seed" .gitattributes "${1:-[attr]appendonly merge=union}"
  commit_file "$T/seed" conflict.txt base
  push_from_seed main
  init_lib
  [ "$status" -eq 0 ]
  commit_file "$WS/work" conflict.txt work
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  commit_file "$T/seed" conflict.txt target
  push_from_seed main
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
}

# state: the index and every file of the work tree, byte for byte.
state() {
  local index
  index="$(git -C "$WS/work" rev-parse --path-format=absolute --git-path index)"
  sha256sum < "$index"
  (cd "$WS/work" && find . -path ./.git -prune -o ! -type d -print0 | LC_ALL=C sort -z | xargs -0 sha256sum -z | tr '\000' '\n')
}

# conflicted <path>...: init stops at Git's own conflict and changes nothing.
conflicted() {
  local before remote p
  before="$(state)"
  remote="$(git -C "$T/origin.git" for-each-ref)"
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"merge conflict with target 'main'"* ]]
  for p in "$@"; do [[ "$stderr" == *"$p"* ]]; done
  [ "$(state)" = "$before" ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
  [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$OLD" ]
  [ "$(git -C "$T/origin.git" for-each-ref)" = "$remote" ]
  run git -C "$WS/work" rev-parse -q --verify MERGE_HEAD
  [ "$status" -ne 0 ]
  [ -z "$(git -C "$WS/work" ls-files -u)" ]
}

@test "info/attributes cannot select a merge driver through a tracked macro" {
  conflicting_reuse
  for line in 'conflict.txt appendonly' '* text appendonly' $'[attr]outer appendonly\nconflict.txt outer'; do
    echo "case: $line"
    printf '%s\n' "$line" > "$WS/src/.git/info/attributes"
    cp "$WS/src/.git/info/attributes" "$T/attributes"
    conflicted conflict.txt
    cmp "$T/attributes" "$WS/src/.git/info/attributes"
  done
}

@test "an uncommitted .gitattributes cannot resolve a conflict" {
  conflicting_reuse
  printf 'conflict.txt merge=union\n' > "$WS/work/.gitattributes"
  init_lib
  refused "is not clean"
  [ "$(cat "$WS/work/conflict.txt")" = work ]
  [ "$(cat "$WS/work/.gitattributes")" = 'conflict.txt merge=union' ]

  # The tracked file, hidden from the dirty check by nothing, is dirty too.
  attribute_case ignored-attributes 'sub.txt text'
  printf 'sub/.gitattributes\n' >> "$WS/src/.git/info/exclude"
  mkdir -p "$WS/work/sub"
  printf '* merge=union\n' > "$WS/work/sub/.gitattributes"
  conflicted conflict.txt
}

@test "info/attributes with comments and other attributes does not stop the merge" {
  stale_reuse
  printf '# merge=union\n  # * merge=union\n*.txt text\n*.md mergetool=x\n' > "$WS/src/.git/info/attributes"
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
}

@test "info/attributes that cannot be read as a file is refused" {
  stale_reuse
  rm -f "$WS/src/.git/info/attributes"
  mkdir -p "$WS/src/.git/info/attributes"
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
  [ -d "$WS/src/.git/info/attributes" ]
}

@test "a hook command in the work tree's config is refused whatever its case" {
  stale_reuse
  git config -f "$WS/src/.git/config" Hook.Evil.Command 'echo secret-value'
  cp "$WS/src/.git/config" "$T/config.hostile"
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
  [[ "$output$stderr" != *secret-value* ]]
  cmp "$T/config.hostile" "$WS/src/.git/config"
}

@test "a merge already in progress is refused and left as it was" {
  stale_reuse
  git -C "$WS/work" rev-parse HEAD > "$(git -C "$WS/work" rev-parse --git-path MERGE_HEAD)"
  init_lib
  refused 'already in progress'
  [ "$(git -C "$WS/work" rev-parse MERGE_HEAD)" = "$OLD" ]
}

@test "local edits the merge would overwrite fail init and are kept" {
  stale_reuse a.txt target-a
  echo mine > "$WS/work/a.txt"
  init_lib
  refused "is not clean"
  [ "$(cat "$WS/work/a.txt")" = mine ]

  # Edits hidden by index flags, and staged changes, related or not.
  local c file
  for c in assume-unchanged skip-worktree staged staged-same staged-unrelated; do
    echo "case: $c"
    git -C "$WS/work" update-index --no-assume-unchanged a.txt
    git -C "$WS/work" update-index --no-skip-worktree a.txt
    git -C "$WS/work" reset -q --hard "$OLD"
    file=a.txt
    case "$c" in
      staged-same) echo target-a > "$WS/work/a.txt" ;;
      staged-unrelated) file=other.txt; echo mine > "$WS/work/other.txt" ;;
      *) echo mine > "$WS/work/a.txt" ;;
    esac
    case "$c" in
      staged*)
        git -C "$WS/work" add "$file"
        # Neutral git refuses the same merge in a control copy.
        rm -rf "$T/control"
        cp -a "$WS" "$T/control"
        git -C "$T/control/work" config core.worktree "$T/control/work"
        git --git-dir="$T/seed/.git" cat-file -e "$TIP"
        run env GIT_DIR="$T/control/src/.git/worktrees/work" GIT_WORK_TREE="$T/control/work" \
          GIT_COMMON_DIR="$T/control/src/.git" bash -c 'git fetch -q "$1" main && git merge --no-ff --no-edit FETCH_HEAD' _ "$T/origin.git"
        [ "$status" -ne 0 ] ;;
      *) git -C "$WS/work" update-index "--$c" a.txt ;;
    esac
    cp "$WS/src/.git/worktrees/work/index" "$T/index.before"
    cp "$WS/work/$file" "$T/file.before"
    init_lib
    refused "is not clean"
    cmp "$T/index.before" "$WS/src/.git/worktrees/work/index"
    cmp "$T/file.before" "$WS/work/$file"
    [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
  done
}

@test "an untracked file the target adds fails init and is kept" {
  stale_reuse
  echo mine > "$WS/work/later.txt"
  init_lib
  refused "is not clean"
  [ "$(cat "$WS/work/later.txt")" = mine ]
}

@test "unrelated local edits survive a successful merge" {
  stale_reuse
  echo mine > "$WS/work/a.txt"
  echo new > "$WS/work/untracked.txt"
  local before
  before="$(state)"
  init_lib
  refused "is not clean"
  [ "$(state)" = "$before" ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
}

@test "a failing pack, import or ref update exits 1 without moving the branch" {
  stale_reuse
  real="$(command -v git)"
  tracking="$(git -C "$WS/work" rev-parse refs/remotes/origin/main)"
  mkdir -p "$T/tmp"
  for c in 'pack-objects|cannot pack' 'index-pack|cannot import' 'checkout|the work tree cannot be updated'; do
    echo "case: $c"
    p="${c%%|*}"
    stub git "case \" \$* \" in *' $p '*) : > \"$T/reached-$p\"; exit 1 ;; esac; exec \"$real\" \"\$@\""
    TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
    [ -e "$T/reached-$p" ]
    refused "${c#*|}"
    untouched "$WS/work" "$OLD"
    [ "$(git -C "$WS/work" symbolic-ref HEAD)" = refs/heads/arb/feat-x ]
    [ "$(git -C "$WS/work" rev-parse refs/remotes/origin/main)" = "$tracking" ]
    [ -z "$(ls -A "$T/tmp")" ]
  done

  # After the checkout, a failure leaves Git's state for the next run.
  local c ws_base="$WS"
  for c in checkout interrupted tracking branch reattach readback; do
    echo "case: $c"
    WS="$T/p-$c"; mkdir -p "$WS"
    stale_reuse "later-$c.txt" "$c"
    tracking="$(git -C "$WS/work" rev-parse refs/remotes/origin/main)"
    case "$c" in
      checkout) body="case \" \$* \" in *' checkout '*) \"$real\" \"\$@\"; : > \"$T/reached-$c\"; exit 1 ;; esac" ;;
      interrupted) body="case \" \$* \" in *' checkout '*) \"$real\" \"\$@\"; : > \"$T/reached-$c\"; kill -TERM \$PPID; exit 0 ;; esac" ;;
      tracking) body="case \" \$* \" in *' update-ref '*' refs/remotes/origin/main '*) : > \"$T/reached-$c\"; exit 1 ;; esac" ;;
      branch) body="case \" \$* \" in *' update-ref '*' refs/heads/arb/feat-x '*) : > \"$T/reached-$c\"; exit 1 ;; esac" ;;
      reattach) body="case \" \$* \" in *' symbolic-ref HEAD refs/heads/arb/feat-x '*) : > \"$T/reached-$c\"; exit 1 ;; esac" ;;
      readback) body="case \" \$* \" in *' fetch '*refs/arb/head*) [ -e \"$WS/work/later-$c.txt\" ] && { : > \"$T/reached-$c\"; exit 1; } ;; esac" ;;
    esac
    stub git "$body; exec \"$real\" \"\$@\""
    TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
    [ -e "$T/reached-$c" ]
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [ -z "$(ls -A "$T/tmp")" ]
    run git -C "$WS/work" symbolic-ref -q HEAD
    [ "$status" -ne 0 ]
    [ "$(git -C "$WS/work" log -1 --format=%P)" = "$OLD $TIP" ]
    [ "$(cat "$WS/work/later-$c.txt")" = "$c" ]
    [ -z "$(git -C "$WS/work" status --porcelain)" ]
    case "$c" in
      reattach|readback)
        [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$(git -C "$WS/work" rev-parse HEAD)" ] ;;
      *) [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$OLD" ] ;;
    esac
    case "$c" in
      checkout|interrupted|tracking) [ "$(git -C "$WS/work" rev-parse refs/remotes/origin/main)" = "$tracking" ] ;;
    esac
    halted "HEAD is detached"
  done
}

@test "a symbolic tracking ref is replaced, never written through" {
  stale_reuse
  git -C "$WS/work" branch victim
  git -C "$WS/work" symbolic-ref refs/remotes/origin/main refs/heads/victim
  init_lib
  [ "$status" -eq 0 ]
  [ "$(git -C "$WS/work" rev-parse victim)" = "$OLD" ]
  [ "$(git -C "$WS/work" rev-parse refs/remotes/origin/main)" = "$TIP" ]
}

@test "rename settings in the work tree's config cannot resolve or hide a conflict" {
  mkdir -p "$T/seed/old"
  commit_file "$T/seed" old/one.txt first
  commit_file "$T/seed" old/two.txt second
  push_from_seed main
  git -C "$T/seed" checkout -q -b arb/feat-x
  git -C "$T/seed" mv old new
  git -C "$T/seed" mv a.txt work-name.txt
  git -C "$T/seed" commit -q -m work-renames
  push_from_seed arb/feat-x
  git -C "$T/seed" checkout -q main
  init
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  commit_file "$T/seed" old/three.txt third
  push_from_seed main
  git -C "$WS/work" config merge.directoryRenames true
  init_lib
  refused 'merge conflict'
  untouched "$WS/work" "$OLD"

  git -C "$T/seed" reset -q --hard HEAD~1
  git -C "$T/seed" mv a.txt target-name.txt
  git -C "$T/seed" commit -q -m target-rename
  push_from_seed -f main
  git -C "$WS/work" config merge.renames false
  git -C "$WS/work" config diff.renames false
  git -C "$WS/work" config merge.renameLimit 1
  init_lib
  refused 'merge conflict'
  untouched "$WS/work" "$OLD"
}

@test "an ignored file the merge would overwrite fails init and is kept" {
  stale_reuse later.txt advanced
  echo later.txt >> "$WS/src/.git/info/exclude"
  echo mine > "$WS/work/later.txt"
  init_lib
  refused later.txt
  untouched "$WS/work" "$OLD"
  [ "$(cat "$WS/work/later.txt")" = mine ]
}

@test "an ignored file where the target needs a directory fails init and is kept" {
  mkdir -p "$T/seed/dir"
  stale_reuse dir/new.txt advanced
  echo dir >> "$WS/src/.git/info/exclude"
  echo mine > "$WS/work/dir"
  init_lib
  refused dir
  untouched "$WS/work" "$OLD"
  [ "$(cat "$WS/work/dir")" = mine ]
}

@test "ignored files under a path the target makes a file fail init and are kept" {
  stale_reuse thing advanced
  echo thing >> "$WS/src/.git/info/exclude"
  mkdir -p "$WS/work/thing"
  echo mine > "$WS/work/thing/keep"
  init_lib
  refused thing
  untouched "$WS/work" "$OLD"
  [ "$(cat "$WS/work/thing/keep")" = mine ]
}

@test "an ignored file the merge does not touch survives it" {
  stale_reuse
  echo cache >> "$WS/src/.git/info/exclude"
  echo mine > "$WS/work/cache"
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
  [ "$(cat "$WS/work/cache")" = mine ]
}

# --- The merge is decided in a neutral repository

# control_conflicts <old> <tip>: with no attributes or settings, the two
# commits conflict.
control_conflicts() {
  rm -rf "$T/ctl"
  git clone -q --no-checkout "$T/seed" "$T/ctl"
  git -C "$T/ctl" fetch -q "$WS/work" "$1"
  git -C "$T/ctl" read-tree --empty
  run git -C "$T/ctl" merge-tree --write-tree "$1" "$2"
  [ "$status" -eq 1 ]
}

# union_selected <path>: git itself would resolve <path> by union.
union_selected() {
  [ "$(git -C "$WS/work" check-attr merge -- "$1")" = "$1: merge: union" ]
}

@test "carriage returns in attributes cannot resolve a conflict" {
  conflicting_reuse
  printf 'conflict.txt\rappendonly\n' > "$WS/src/.git/info/attributes"
  union_selected conflict.txt
  control_conflicts "$OLD" "$TIP"
  cp "$WS/src/.git/info/attributes" "$T/attributes"
  conflicted conflict.txt
  cmp "$T/attributes" "$WS/src/.git/info/attributes"
}

@test "escaped attribute macros cannot resolve a conflict" {
  conflicting_reuse '"[attr]append\157nly" merge=union'
  printf 'conflict.txt appendonly\n' > "$WS/src/.git/info/attributes"
  union_selected conflict.txt
  control_conflicts "$OLD" "$TIP"
  cp "$WS/src/.git/info/attributes" "$T/attributes"
  conflicted conflict.txt
  cmp "$T/attributes" "$WS/src/.git/info/attributes"
}

# new_seed: a fresh seed repo with its own identity.
new_seed() {
  GIT_AUTHOR_NAME=seed GIT_AUTHOR_EMAIL=seed@example.com \
    GIT_COMMITTER_NAME=seed GIT_COMMITTER_EMAIL=seed@example.com mkrepo "$T/seed"
  git -C "$T/seed" config user.name seed
  git -C "$T/seed" config user.email seed@example.com
}

# byte_case <name> <work-tree path> <target path>: a reused worktree holds an
# ignored file at the first path; the target then adds the second.
byte_case() {
  echo "case: $1"
  WS="$T/b-$1"; mkdir -p "$WS"
  rm -rf "$T/seed" "$T/origin.git"
  new_seed
  git clone -q --bare "$T/seed" "$T/origin.git"
  init_lib
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  printf 'name*\n' >> "$WS/src/.git/info/exclude"
  mkdir -p "$(dirname "$WS/work/$2")"
  printf 'mine\n' > "$WS/work/$2"
  commit_file "$T/seed" "$3" theirs
  push_from_seed main
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
}

@test "distinct byte paths do not collide during resume" {
  local one=$'name\200.txt' two=$'name\201.txt' c
  write_identity "$ARB_TRUSTED_ROOT"
  drop_identity_env

  byte_case distinct "$two" "$one"
  init_lib
  merged_ok
  [ "$(git -C "$WS/work" cat-file blob "HEAD:$one")" = theirs ]
  [ "$(cat "$WS/work/$one")" = theirs ]
  [ "$(cat "$WS/work/$two")" = mine ]
  [ "$(git -C "$WS/work" ls-files -z --others -- "$two" | tr '\000' '.')" = "$two." ]

  for c in "same|$one|$one" "under|$one/keep|$one" "over|$one|$one/new"; do
    IFS='|' read -r -d '' name mine theirs < <(printf '%s\0' "$c") || true
    byte_case "$name" "$mine" "$theirs"
    init_lib
    refused "merging target 'main' failed"
    [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
    [ "$(cat "$WS/work/$mine")" = mine ]
  done
}

# plant <where> <key> <value>: a setting in the work tree's effective config.
plant() {
  case "$1" in
    local) git -C "$WS/work" config "$2" "$3" ;;
    include|includeif)
      git config -f "$WS/src/.git/planted.inc" "$2" "$3"
      if [ "$1" = include ]; then
        git -C "$WS/work" config include.path "$WS/src/.git/planted.inc"
      else
        git -C "$WS/work" config includeIf.onbranch:arb/feat-x.path "$WS/src/.git/planted.inc"
      fi ;;
    worktree)
      git -C "$WS/work" config extensions.worktreeConfig true
      git -C "$WS/work" config --worktree "$2" "$3" ;;
  esac
}

# control_merge: git merge of TIP in a disposable copy of the workspace, under
# whatever settings the work tree holds. Sets $status.
control_merge() {
  rm -rf "$T/control"
  git clone -q "$WS/src" "$T/control"
  cp "$WS/src/.git/config" "$T/control/.git/config"
  [ ! -f "$WS/src/.git/worktrees/work/config.worktree" ] ||
    cp "$WS/src/.git/worktrees/work/config.worktree" "$T/control/.git/config.worktree"
  git -C "$T/control" fetch -q "$T/seed" "$TIP"
  git -C "$T/control" fetch -q "$WS/work" "$OLD"
  git -C "$T/control" checkout -q -B arb/feat-x "$OLD"
  run git -C "$T/control" merge --no-ff --no-edit "$TIP"
}

# numbered <prefix>: twenty lines, so an edited rename stays similar.
numbered() { local i; for i in $(seq 20); do echo "$1 line $i"; done; }

# rename_case <shape> <name>: a fresh origin whose work branch and target
# conflict only when renames are followed.
rename_case() {
  local i
  echo "case: $1 $2"
  WS="$T/r-$2"; mkdir -p "$WS"
  rm -rf "$T/seed" "$T/origin.git"
  mkrepo "$T/seed"
  mkdir -p "$T/seed/old"
  for i in 1 2 3; do numbered "f$i" > "$T/seed/old/f$i"; done
  git -C "$T/seed" add -A
  git -C "$T/seed" commit -q -m base
  git clone -q --bare "$T/seed" "$T/origin.git"
  init_lib
  [ "$status" -eq 0 ]
  case "$1" in
    directory)
      git -C "$WS/work" mv old new
      git -C "$WS/work" commit -q -m work
      commit_file "$T/seed" old/f4 fourth ;;
    exact|inexact)
      mkdir -p "$WS/work/w" "$T/seed/t"
      for i in 1 2 3; do
        git -C "$WS/work" mv "old/f$i" "w/w$i"
        git -C "$T/seed" mv "old/f$i" "t/t$i"
        if [ "$1" = inexact ]; then
          sed -i 's/line 3$/work 3/' "$WS/work/w/w$i"
          sed -i 's/line 17$/target 17/' "$T/seed/t/t$i"
        fi
      done
      git -C "$WS/work" commit -q -am work
      git -C "$T/seed" commit -q -am target ;;
  esac
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  push_from_seed main
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
}

@test "rename configuration cannot resolve a directory conflict" {
  local c where shape key value path n=0
  for c in 'directory|merge.directoryRenames|true|f4' 'exact|merge.renames|false|old/f1' \
    'exact|diff.renames|false|old/f1' 'inexact|merge.renameLimit|1|old/f1'; do
    IFS='|' read -r shape key value path <<< "$c"
    for where in local include worktree; do
      n=$((n + 1))
      rename_case "$shape" "$n"
      control_merge
      [ "$status" -ne 0 ]
      plant "$where" "$key" "$value"
      control_merge
      [ "$status" -eq 0 ]
      conflicted "$path"
    done
  done
}

# ignored_case <shape> <rules> <history> <name>: a reused worktree holds an
# ignored file that the target's change would destroy.
ignored_case() {
  local shape="$1" rules="$2" add keep
  echo "case: $*"
  WS="$T/i-$4"; mkdir -p "$WS"
  rm -rf "$T/seed" "$T/origin.git"
  new_seed
  if [ "$shape" = tracked-dir ]; then commit_file "$T/seed" d/child tracked; fi
  git clone -q --bare "$T/seed" "$T/origin.git"
  init_lib
  [ "$status" -eq 0 ]
  if [ "$3" = divergent ]; then commit_file "$WS/work" work-only.txt work; fi
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  case "$shape" in
    file) add=d/new keep=d/new ;;
    top) add=new keep=new ;;
    obstructs) add=d/new keep=d ;;
    directory) add=d keep=d/keep ;;
    tracked-dir) add=d keep=d/keep; git -C "$T/seed" rm -q -r d ;;
  esac
  commit_file "$T/seed" "$add" theirs
  push_from_seed main
  TIP="$(git -C "$T/seed" rev-parse HEAD)"
  mkdir -p "$(dirname "$WS/work/$keep")"
  echo mine > "$WS/work/$keep"
  case "$rules" in
    exclude) echo "/$keep" >> "$WS/src/.git/info/exclude" ;;
    gitignore) printf '/.gitignore\n/%s\n' "$keep" > "$WS/work/.gitignore" ;;
    nested) printf '*\n' > "$WS/work/d/.gitignore" ;;
  esac
  git -C "$WS/work" check-ignore -q "$keep"
  plant local branch.arb/feat-x.mergeOptions --overwrite-ignore
  KEEP="$keep"
}

@test "ignored files cannot be overwritten during resume" {
  local shape rules history n=0 before
  write_identity "$ARB_TRUSTED_ROOT"

  drop_identity_env

  # An ordinary merge does overwrite an ignored file.
  ignored_case top exclude behind control
  cp -a "$WS" "$T/control-ws"
  git -C "$T/control-ws/src" fetch -q origin
  GIT_DIR="$T/control-ws/src/.git/worktrees/work" GIT_COMMON_DIR="$T/control-ws/src/.git" \
    GIT_WORK_TREE="$T/control-ws/work" git -c user.name=c -c user.email=c@example.com merge -q --no-edit "$TIP"
  [ "$(cat "$T/control-ws/work/$KEEP")" = theirs ]

  for c in file:exclude file:gitignore file:nested top:gitignore obstructs:exclude obstructs:gitignore \
    directory:exclude directory:gitignore directory:nested tracked-dir:exclude tracked-dir:gitignore \
    tracked-dir:nested; do
    shape="${c%:*}" rules="${c#*:}"
    for history in divergent behind; do
      n=$((n + 1))
      ignored_case "$shape" "$rules" "$history" "$n"
      before="$(state)"
      init_lib
      refused "merging target 'main' failed"
      [[ "$stderr" == *d* || "$stderr" == *new* ]]
      [ "$(state)" = "$before" ]
      [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
    done
  done

  ignored_case top exclude divergent unrelated
  echo /cache >> "$WS/src/.git/info/exclude"
  echo cached > "$WS/work/cache"
  rm "$WS/work/$KEEP"
  init_lib
  merged_ok
  [ "$(cat "$WS/work/cache")" = cached ]
  [ "$(cat "$WS/work/new")" = theirs ]
}

# attribute_case <name> <tracked .gitattributes>: conflicting_reuse in a fresh
# origin and workspace; the conflict is also pushed for a fresh resume.
attribute_case() {
  echo "case: $1"
  WS="$T/a-$1"; mkdir -p "$WS"
  rm -rf "$T/seed" "$T/origin.git"
  mkrepo "$T/seed"
  git clone -q --bare "$T/seed" "$T/origin.git"
  conflicting_reuse "$2"
}

@test "attribute macros cannot resolve a resume conflict" {
  local macro='[attr]appendonly merge=union' c
  attribute_case none "$macro"
  control_conflicts "$OLD" "$TIP"
  conflicted conflict.txt

  attribute_case info "$macro"
  echo 'conflict.txt merge=union' > "$WS/src/.git/info/attributes"
  union_selected conflict.txt
  conflicted conflict.txt
  [ "$(cat "$WS/src/.git/info/attributes")" = 'conflict.txt merge=union' ]

  attribute_case info-macro "$macro"
  echo 'conflict.txt appendonly' > "$WS/src/.git/info/attributes"
  union_selected conflict.txt
  conflicted conflict.txt

  attribute_case modified "$macro"
  echo 'conflict.txt merge=union' > "$WS/work/.gitattributes"
  union_selected conflict.txt
  init_lib
  refused "is not clean"
  [ "$(cat "$WS/work/.gitattributes")" = 'conflict.txt merge=union' ]

  # A nested, untracked attributes file.
  WS="$T/a-nested"; mkdir -p "$WS"
  rm -rf "$T/seed" "$T/origin.git"
  mkrepo "$T/seed"
  commit_file "$T/seed" sub/conflict.txt base
  git clone -q --bare "$T/seed" "$T/origin.git"
  init_lib
  [ "$status" -eq 0 ]
  commit_file "$WS/work" sub/conflict.txt work
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  commit_file "$T/seed" sub/conflict.txt target
  push_from_seed main
  echo 'conflict.txt merge=union' > "$WS/work/sub/.gitattributes"
  union_selected sub/conflict.txt
  init_lib
  refused "is not clean"
  echo .gitattributes >> "$WS/src/.git/info/exclude"
  conflicted sub/conflict.txt
  [ "$(cat "$WS/work/sub/.gitattributes")" = 'conflict.txt merge=union' ]

  for c in 'direct|conflict.txt merge=union' "through|$macro"$'\n''conflict.txt appendonly'; do
    attribute_case "${c%%|*}" "${c#*|}"
    union_selected conflict.txt
    conflicted conflict.txt
    # The same commits on a fresh resume.
    git -C "$WS/work" push -q "$T/origin.git" arb/feat-x
    WS="$WS-fresh"; mkdir -p "$WS"
    init_lib
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [[ "$stderr" == *"merge conflict with target 'main'"*conflict.txt* ]]
    [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
    [ -z "$(git -C "$WS/work" status --porcelain)" ]
  done
}

@test "configured merge drivers cannot resolve a conflict" {
  local where n=0
  write_identity "$ARB_TRUSTED_ROOT"
  marker driver
  for where in local include includeif worktree; do
    n=$((n + 1))
    attribute_case "driver-$n" 'conflict.txt merge=evil'
    plant "$where" merge.evil.driver "$T/driver.sh"
    [ "$(git -C "$WS/work" check-attr merge -- conflict.txt)" = 'conflict.txt: merge: evil' ]
    control_merge
    [ "$status" -eq 0 ]
    [ -e "$T/RAN_driver" ]
    rm "$T/RAN_driver"
    conflicted conflict.txt
    [ ! -e "$T/RAN_driver" ]

    # The setting alone is not a conflict.
    WS="$T/clean-$n"; mkdir -p "$WS"
    init_lib
    [ "$status" -eq 0 ]
    commit_file "$T/seed" "clean-$n.txt" clean
    push_from_seed main
    plant "$where" merge.evil.driver "$T/driver.sh"
    init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = true ]
    [ "$(cat "$WS/work/clean-$n.txt")" = clean ]
    [ ! -e "$T/RAN_driver" ]
  done
}

@test "a standalone work tree merges the target" {
  write_identity "$ARB_TRUSTED_ROOT"
  git clone -q "$URL" "$WS/work"
  git -C "$WS/work" checkout -q -b arb/feat-x
  git -C "$WS/work" config user.name own
  git -C "$WS/work" config user.email own@example.com
  drop_identity_env
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  [ "$(j .merged_target)" = true ]
  [ "$(cat "$WS/work/later.txt")" = advanced ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$(j .head_sha)" ]
  [ -z "$(git -C "$WS/work" status --porcelain)" ]
}

# --- Refusals and failing dependencies of the neutral merge

@test "a resumed branch with no history in common with the target exits 1" {
  git -C "$T/seed" checkout -q --orphan arb/feat-x
  commit_file "$T/seed" orphan.txt alone
  push_from_seed arb/feat-x
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"no merge-base between arb/feat-x and origin/main"* ]]
}

@test "metadata that would send writes elsewhere refuses the merge" {
  stale_reuse
  local c p
  mkdir -p "$T/elsewhere"
  git -C "$WS/work" pack-refs --all
  for c in packed-refs objects/pack refs/link; do
    echo "case: $c"
    p="$WS/src/.git/$c"
    if [ "$c" = refs/link ]; then
      ln -s "$T/elsewhere" "$p"
    else
      mv "$p" "$T/elsewhere/saved"
      ln -s "$T/elsewhere/saved" "$p"
    fi
    init_lib
    refused "symbolic link"
    [ ! -e "$WS/work/later.txt" ]
    rm "$p"
    [ "$c" = refs/link ] || mv "$T/elsewhere/saved" "$p"
  done

  # A git directory moved out of the workspace.
  mv "$WS/src/.git" "$T/elsewhere/git"
  printf 'gitdir: %s\n' "$T/elsewhere/git/worktrees/work" > "$WS/work/.git"
  git -C "$WS/work" rev-parse HEAD
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"the git directory is outside the workspace"* ]]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
  [ ! -e "$WS/work/later.txt" ]
}

@test "a failing git or scratch directory exits 1 and changes nothing" {
  stale_reuse
  local real c
  real="$(command -v git)"
  mkdir -p "$T/tmp"
  # merge-tree may print a tree and still fail: only exit 0 is a merge.
  for c in "merge-tree|\"$real\" \"\$@\"; exit 2|merging target 'main' failed" \
    "commit-tree|exit 128|no merge commit could be made" \
    "init|exit 128|cannot create the scratch repository" \
    "mktree|exit 128|cannot create the empty tree" \
    "status|exit 128|cannot inspect the work tree" \
    "diff-index|exit 128|cannot inspect the index"; do
    IFS='|' read -r cmd body text <<< "$c"
    echo "case: $cmd"
    stub git "case \" \$* \" in *' $cmd '*' --cached '*|*' $cmd '*) case \"\$*\" in *$T/trusted*) ;; *) : > \"$T/reached-$cmd\"; $body ;; esac ;; esac; exec \"$real\" \"\$@\""
    TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
    [ -e "$T/reached-$cmd" ]
    refused "$text"
    untouched "$WS/work" "$OLD"
    [ -z "$(ls -A "$T/tmp")" ]
  done

  # bats' own run uses mktemp too: fail only init's scratch directory.
  stub mktemp "[ \"\$*\" != -d ] || exit 1; exec \"$(command -v mktemp)\" \"\$@\""
  PATH="$T/stubs:$PATH" init_lib
  refused "cannot create the scratch repository (mktemp)"
  untouched "$WS/work" "$OLD"
}

@test "a resume with no identity to commit with exits 1 and changes nothing" {
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  old="$(git -C "$T/origin.git" rev-parse arb/feat-x)"
  drop_identity_env
  printf '[user]\n\tuseConfigOnly = true\n' > "$T/gitconfig"
  GIT_CONFIG_GLOBAL="$T/gitconfig" init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"no merge commit could be made"* ]]
  untouched "$WS/work" "$old"
}

# --- The merge is decided first, then published by git alone (records 0204, 0205)

# snapshot: everything init must leave alone when it halts.
snapshot() {
  local w="$WS/work" common
  export GIT_OPTIONAL_LOCKS=0
  git -C "$w" symbolic-ref -q HEAD || echo detached
  git -C "$w" rev-parse HEAD
  git -C "$w" for-each-ref
  sha256sum < "$(git -C "$w" rev-parse --path-format=absolute --git-path index)"
  common="$(git -C "$w" rev-parse --path-format=absolute --git-common-dir)"
  sha256sum < "$common/config"
  stat -c %i "$common" "$w"
  (cd "$w" && find . -name .git -prune -o -printf '%y %m %l %p\n' | LC_ALL=C sort &&
    find . -name .git -prune -o -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum)
  git -C "$T/origin.git" for-each-ref
  unset GIT_OPTIONAL_LOCKS
}

# halted <text>: init stops for a decision before doing anything at all.
halted() {
  local before
  before="$(snapshot)"
  guarded_git
  : > "$T/stub.log"
  PATH="$T/stubs:$PATH" init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"$1"* ]]
  [ "$(snapshot)" = "$before" ]
  run grep -E ' (clone|fetch [^"]*refs/arb/target|merge-tree|commit-tree|checkout|update-ref)( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
}

other_identity() {
  write_identity "$ARB_TRUSTED_ROOT" '{"name":"other","email":"other@example.com"}'
}

@test "dirty work tree halts init without changes" {
  local c advance n=0
  for c in unstaged staged untracked nested; do
    for advance in yes no branch; do
      n=$((n + 1))
      echo "case: $c $advance"
      WS="$T/d-$n"; mkdir -p "$WS"
      write_identity "$ARB_TRUSTED_ROOT"
      init_lib
      [ "$status" -eq 0 ]
      if [ "$advance" != no ]; then
        commit_file "$T/seed" "adv-$n.txt" advanced
        push_from_seed main
      fi
      [ "$advance" != branch ] || git -C "$WS/work" checkout -q -b elsewhere
      case "$c" in
        unstaged) echo mine > "$WS/work/a.txt" ;;
        staged) echo mine > "$WS/work/a.txt"; git -C "$WS/work" add a.txt ;;
        untracked) echo mine > "$WS/work/untracked.txt" ;;
        nested) mkdir -p "$WS/work/deep/er"; echo mine > "$WS/work/deep/er/file" ;;
      esac
      [ -n "$(git -C "$WS/work" status --porcelain --untracked-files=all)" ]
      other_identity
      halted "is not clean"
    done
  done

  # A sparse checkout's absent file is not an edit.
  WS="$T/d-sparse"; mkdir -p "$WS"
  init_lib
  [ "$status" -eq 0 ]
  git -C "$WS/work" update-index --skip-worktree a.txt
  rm "$WS/work/a.txt"
  init_lib
  [ "$status" -eq 0 ]
  [ ! -e "$WS/work/a.txt" ]
}

@test "a missing HEAD object is inspected without lazy fetch or transport" {
  local missing marker
  missing=1111111111111111111111111111111111111111
  WS="$T/missing-head"; mkdir -p "$WS/work"
  git -C "$WS/work" init -q -b arb/feat-x
  git -C "$WS/work" config remote.origin.url "$URL"
  mkdir -p "$WS/work/.git/refs/heads/arb"
  printf '%s\n' "$missing" > "$WS/work/.git/refs/heads/arb/feat-x"
  marker="$T/ssh-marker.sh"
  printf '#!/bin/sh\ntouch "%s/RAN_ssh"\nexit 1\n' "$T" > "$marker"
  chmod +x "$marker"
  git -C "$WS/work" config core.repositoryformatversion 1
  git -C "$WS/work" config extensions.partialClone evil
  git -C "$WS/work" config remote.evil.url ssh://example.com/repo
  git -C "$WS/work" config remote.evil.promisor true
  git -C "$WS/work" config remote.evil.fetch '+refs/heads/*:refs/remotes/evil/*'
  git -C "$WS/work" config core.sshCommand "$marker"
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot read HEAD"* ]]
  [ ! -e "$T/RAN_ssh" ]
}

@test "dirty submodules halt init without changes" {
  local before
  mkrepo "$T/subrepo"
  git -C "$T/subrepo" config user.name seed
  git -C "$T/subrepo" config user.email seed@example.com
  commit_file "$T/subrepo" sub.txt base
  git -C "$T/seed" config user.name seed
  git -C "$T/seed" config user.email seed@example.com
  git -C "$T/seed" -c protocol.file.allow=always submodule add -q "$T/subrepo" sm
  git -C "$T/seed" commit -q -m add-submodule
  push_from_seed main

  WS="$T/sub"; mkdir -p "$WS"
  init_lib
  [ "$status" -eq 0 ]
  git -C "$WS/work" -c protocol.file.allow=always submodule update -q --init
  [ -f "$WS/work/sm/sub.txt" ]
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"

  # The submodule's own config must neither run nor hide its changes.
  git -C "$WS/work/sm" config core.fsmonitor "touch $T/SUBMOD_FSMON; false"
  git -C "$WS/work/sm" config status.showUntrackedFiles no

  echo dirty >> "$WS/work/sm/sub.txt"
  before="$(snapshot)"
  init_lib
  refused "is not clean"
  [ "$(snapshot)" = "$before" ]
  [ ! -e "$T/SUBMOD_FSMON" ]

  git -C "$WS/work/sm" -c core.fsmonitor=false checkout -q -- sub.txt
  echo untracked > "$WS/work/sm/extra.txt"
  before="$(snapshot)"
  init_lib
  refused "is not clean"
  [ "$(snapshot)" = "$before" ]
  [ ! -e "$T/SUBMOD_FSMON" ]

  rm "$WS/work/sm/extra.txt"
  git -C "$WS/work/sm" -c core.fsmonitor=false update-index --assume-unchanged sub.txt
  echo hidden >> "$WS/work/sm/sub.txt"
  before="$(snapshot)"
  init_lib
  refused "is not clean"
  [ "$(snapshot)" = "$before" ]
  git -C "$WS/work/sm" -c core.fsmonitor=false update-index --no-assume-unchanged sub.txt
  git -C "$WS/work/sm" -c core.fsmonitor=false checkout -q -- sub.txt

  # On a different branch the work tree would be replaced; a dirty submodule
  # must still halt before anything is removed.
  git -C "$WS/work" checkout -q -b elsewhere
  echo untracked > "$WS/work/sm/extra.txt"
  before="$(snapshot)"
  init_lib
  refused "is not clean"
  [ "$(snapshot)" = "$before" ]
  [ -f "$WS/work/sm/extra.txt" ]

  rm "$WS/work/sm/extra.txt"
  git -C "$WS/work" checkout -q arb/feat-x
  mv "$WS/work/sm/.git" "$WS/work/sm/.git.bak"
  printf 'gitdir: %s\n' "$T/missing-submodule-git-dir" > "$WS/work/sm/.git"
  before="$(snapshot)"
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ -n "$stderr" ]
  [ "$(snapshot)" = "$before" ]
  mv "$WS/work/sm/.git.bak" "$WS/work/sm/.git"
}

# pending_submodule_merge: a reused workspace whose initialized submodule has
# a real merge in progress with an index and files that still match its HEAD.
pending_submodule_merge() {
  mkrepo "$T/subrepo"
  git -C "$T/subrepo" config user.name seed
  git -C "$T/subrepo" config user.email seed@example.com
  commit_file "$T/subrepo" sub.txt base
  git -C "$T/seed" config user.name seed
  git -C "$T/seed" config user.email seed@example.com
  git -C "$T/seed" -c protocol.file.allow=always submodule add -q "$T/subrepo" sm
  git -C "$T/seed" commit -q -m add-submodule
  push_from_seed main
  init_lib
  [ "$status" -eq 0 ]
  git -C "$WS/work" -c protocol.file.allow=always submodule update -q --init
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  git -C "$WS/work/sm" checkout -q -b side
  git -C "$WS/work/sm" commit --allow-empty -q -m side
  git -C "$WS/work/sm" checkout -q -
  git -C "$WS/work/sm" merge --no-commit --no-ff side
  [ -n "$(git -C "$WS/work/sm" rev-parse -q --verify MERGE_HEAD)" ]
  [ -z "$(git -C "$WS/work/sm" status --porcelain)" ]
}

@test "an unfinished submodule merge halts reuse" {
  local before
  WS="$T/submerge-reuse"; mkdir -p "$WS"
  pending_submodule_merge
  before="$(snapshot)"
  init_lib
  refused 'already in progress'
  [ "$(snapshot)" = "$before" ]
  [ -n "$(git -C "$WS/work/sm" rev-parse -q --verify MERGE_HEAD)" ]
  [ "$(cat "$WS/work/sm/sub.txt")" = base ]
}

@test "an unfinished submodule merge halts replacement" {
  local before
  WS="$T/submerge-replace"; mkdir -p "$WS"
  pending_submodule_merge
  git -C "$WS/work" checkout -q -b elsewhere
  before="$(snapshot)"
  init_lib
  refused 'already in progress'
  [ "$(snapshot)" = "$before" ]
  [ "$(git -C "$WS/work" symbolic-ref --short HEAD)" = elsewhere ]
  [ -n "$(git -C "$WS/work/sm" rev-parse -q --verify MERGE_HEAD)" ]
  [ "$(cat "$WS/work/sm/sub.txt")" = base ]
}

@test "an existing merge is refused on a no-op resume and before replacement" {
  local before
  WS="$T/noop"; mkdir -p "$WS"
  init_lib
  [ "$status" -eq 0 ]
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  git -C "$WS/work" rev-parse HEAD > "$(git -C "$WS/work" rev-parse --git-path MERGE_HEAD)"
  before="$(snapshot)"
  init_lib
  refused 'already in progress'
  [ "$(snapshot)" = "$before" ]
  [ "$(git -C "$WS/work" rev-parse MERGE_HEAD)" = "$OLD" ]

  WS="$T/replace"; mkdir -p "$WS"
  init_lib
  [ "$status" -eq 0 ]
  git -C "$WS/work" checkout -q -b elsewhere
  OLD="$(git -C "$WS/work" rev-parse HEAD)"
  git -C "$WS/work" rev-parse HEAD > "$(git -C "$WS/work" rev-parse --git-path MERGE_HEAD)"
  before="$(snapshot)"
  init_lib
  refused 'already in progress'
  [ "$(snapshot)" = "$before" ]
  [ "$(git -C "$WS/work" rev-parse MERGE_HEAD)" = "$OLD" ]
}

@test "conflict halts with branch and work tree untouched" {
  write_identity "$ARB_TRUSTED_ROOT"
  conflicting_reuse
  other_identity
  local before
  before="$(snapshot)"
  guarded_git
  : > "$T/stub.log"
  PATH="$T/stubs:$PATH" init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"merge conflict with target 'main'"*conflict.txt* ]]
  [ "$(snapshot)" = "$before" ]
  grep -q ' merge-tree ' "$T/stub.log"
  run grep -E ' (commit-tree|checkout|update-ref)( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
  run git -C "$WS/work" rev-parse -q --verify MERGE_HEAD
  [ "$status" -ne 0 ]
  [ -z "$(git -C "$WS/work" ls-files -u)" ]

  git -C "$WS/work" push -q "$T/origin.git" arb/feat-x
  local remote
  remote="$(git -C "$T/origin.git" for-each-ref)"
  WS="$T/fresh"; mkdir -p "$WS"
  : > "$T/stub.log"
  PATH="$T/stubs:$PATH" init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"merge conflict with target 'main'"*conflict.txt* ]]
  run grep -E ' (commit-tree|checkout|update-ref)( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
  untouched "$WS/work" "$OLD"
  [ "$(cat "$WS/work/conflict.txt")" = work ]
  [ "$(git -C "$T/origin.git" for-each-ref)" = "$remote" ]
  no_identity "$WS/src"
}

# observer_stub: looks at the real work tree when the branch is about to move
# and when HEAD is about to be reattached.
observer_stub() {
  local real
  real="$(command -v git)"
  stub git "w=\"$WS/work\"
see() { env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_OBJECT_DIRECTORY -u GIT_COMMON_DIR -u GIT_ATTR_SOURCE GIT_OPTIONAL_LOCKS=0 \"$real\" -C \"\$w\" \"\$@\"; }
files() { find \"\$w\" -name .git -prune -o -printf '%i %T@ %p\\n' | sort; sha256sum < \"\$(see rev-parse --path-format=absolute --git-path index)\"; }
case \" \$* \" in
  *' update-ref '*' refs/heads/arb/feat-x '*)
    { see symbolic-ref -q HEAD || echo detached; see rev-parse HEAD; see rev-parse refs/heads/arb/feat-x
      see diff --cached --quiet HEAD && see diff --quiet && echo clean; } > \"$T/at-update\"
    printf '%s\\n' \"\$*\" > \"$T/update-args\" ;;
  *' symbolic-ref HEAD refs/heads/arb/feat-x '*)
    { see rev-parse HEAD; see rev-parse refs/heads/arb/feat-x; } > \"$T/at-attach\"
    files > \"$T/files-at-attach\" ;;
esac
exec \"$real\" \"\$@\""
}

@test "clean merge checks out detached before moving the branch" {
  write_identity "$ARB_TRUSTED_ROOT"
  drop_identity_env
  mkdir "$T/outside"
  echo keep > "$T/outside/keep"
  echo file > "$T/seed/flip"
  mkdir "$T/seed/dir"
  echo one > "$T/seed/dir/one"
  ln -s "$T/outside" "$T/seed/linked"
  git -C "$T/seed" add -A
  git -C "$T/seed" commit -q -m base
  push_from_seed main
  local c n=0 old head
  for c in behind divergent fresh reshape; do
    n=$((n + 1))
    echo "case: $c"
    WS="$T/m-$c"; mkdir -p "$WS"
    init_lib
    [ "$status" -eq 0 ]
    [ "$c" = behind ] || [ "$c" = reshape ] || commit_file "$WS/work" "work-$c.txt" w
    old="$(git -C "$WS/work" rev-parse HEAD)"
    if [ "$c" = fresh ]; then
      git -C "$WS/work" push -q "$T/origin.git" arb/feat-x
      WS="$T/m-fresh-resume"; mkdir -p "$WS"
    fi
    if [ "$c" = reshape ]; then
      git -C "$T/seed" rm -q -r dir flip linked
      echo now-a-file > "$T/seed/dir"
      mkdir "$T/seed/flip" "$T/seed/linked"
      echo inside > "$T/seed/flip/inside"
      echo one > "$T/seed/linked/one"
      ln -s a.txt "$T/seed/newlink"
      git -C "$T/seed" add -A
      git -C "$T/seed" commit -q -m reshape
    else
      commit_file "$T/seed" "adv-$n.txt" advanced
    fi
    TIP="$(git -C "$T/seed" rev-parse HEAD)"
    push_from_seed main
    observer_stub
    : > "$T/stub.log"
    rm -f "$T/at-update" "$T/at-attach" "$T/update-args"
    # The environment's identity never overrides the work tree's.
    GIT_AUTHOR_NAME=e GIT_AUTHOR_EMAIL=e@example.com GIT_COMMITTER_NAME=e GIT_COMMITTER_EMAIL=e@example.com \
      PATH="$T/stubs:$PATH" init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = true ]
    head="$(git -C "$WS/work" rev-parse HEAD)"
    [ "$(j .head_sha)" = "$head" ]
    [ "$(j .base_sha)" = "$TIP" ]
    [ "$(git -C "$WS/work" log -1 --format=%P)" = "$old $TIP" ]
    [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$IDENTITY" ]
    [ "$(git -C "$WS/work" symbolic-ref HEAD)" = refs/heads/arb/feat-x ]
    [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$head" ]
    [ -z "$(git -C "$WS/work" status --porcelain --untracked-files=all)" ]
    [ "$(cat "$T/at-update")" = "$(printf 'detached\n%s\n%s\nclean' "$head" "$old")" ]
    [[ "$(cat "$T/update-args")" == *"refs/heads/arb/feat-x $head $old" ]]
    [ "$(cat "$T/at-attach")" = "$(printf '%s\n%s' "$head" "$head")" ]
    [ "$(grep -c ' checkout ' "$T/stub.log")" = 1 ]
    [ "$(cat "$T/files-at-attach")" = "$(find "$WS/work" -name .git -prune -o -printf '%i %T@ %p\n' | sort
      sha256sum < "$(git -C "$WS/work" rev-parse --path-format=absolute --git-path index)")" ]
    if [ "$c" = reshape ]; then
      [ "$(cat "$WS/work/dir")" = now-a-file ]
      [ "$(cat "$WS/work/flip/inside")" = inside ]
      [ ! -L "$WS/work/linked" ]
      [ "$(cat "$WS/work/linked/one")" = one ]
      [ "$(readlink "$WS/work/newlink")" = a.txt ]
    else
      [ "$(cat "$WS/work/adv-$n.txt")" = advanced ]
    fi
    [ "$(ls -A "$T/outside")" = keep ]
    [ "$(cat "$T/outside/keep")" = keep ]
    init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = false ]
    [ "$(j .head_sha)" = "$head" ]
  done
}

@test "branch update race leaves head detached and halts next init" {
  stale_reuse
  local real race
  real="$(command -v git)"
  race="$(git -C "$WS/work" commit-tree "HEAD^{tree}" -p HEAD -m race)"
  stub git "case \" \$* \" in *' update-ref '*' refs/heads/arb/feat-x '*)
  see() { env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_OBJECT_DIRECTORY -u GIT_COMMON_DIR -u GIT_ATTR_SOURCE \"$real\" -C \"$WS/work\" \"\$@\"; }
  if ! see symbolic-ref -q HEAD >/dev/null && see rev-parse HEAD > \"$T/merge\"; then
    see update-ref refs/heads/arb/feat-x $race && : > \"$T/reached\"
  fi
  \"$real\" \"\$@\" 2> \"$T/cas\"; rc=\$?; cat \"$T/cas\" >&2; exit \$rc ;;
esac
exec \"$real\" \"\$@\""
  : > "$T/stub.log"
  PATH="$T/stubs:$PATH" init_lib
  [ -e "$T/reached" ]
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"cannot update arb/feat-x"* ]]
  grep -q 'but expected' "$T/cas"
  [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$race" ]
  run git -C "$WS/work" symbolic-ref -q HEAD
  [ "$status" -ne 0 ]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$(cat "$T/merge")" ]
  [ "$(git -C "$WS/work" log -1 --format=%P)" = "$OLD $TIP" ]
  [ -z "$(git -C "$WS/work" status --porcelain)" ]
  [ "$(cat "$WS/work/later.txt")" = advanced ]
  [ "$(grep -c ' checkout ' "$T/stub.log")" = 1 ]
  [ "$(grep -c ' update-ref .* refs/heads/arb/feat-x ' "$T/stub.log")" = 1 ]
  run grep ' symbolic-ref HEAD refs/heads/' "$T/stub.log"
  [ "$status" -eq 1 ]
  halted "HEAD is detached"
}

@test "detached head halts init before reuse or replacement" {
  local layout advance n=0
  for layout in linked standalone; do
    for advance in no yes; do
      n=$((n + 1))
      echo "case: $layout $advance"
      WS="$T/h-$n"; mkdir -p "$WS"
      if [ "$layout" = linked ]; then
        init_lib
        [ "$status" -eq 0 ]
      else
        git clone -q "$URL" "$WS/work"
        git -C "$WS/work" checkout -q -b arb/feat-x
      fi
      git -C "$WS/work" checkout -q --detach
      if [ "$advance" = yes ]; then
        commit_file "$T/seed" "adv-$n.txt" advanced
        push_from_seed main
      fi
      [ -z "$(git -C "$WS/work" status --porcelain)" ]
      halted "HEAD is detached"
    done
  done
}

# unnamed <text>: the merge is halted for want of a configured identity.
unnamed() {
  : > "$T/stub.log"
  guarded_git
  PATH="$T/stubs:$PATH" init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"identity"* ]]
  run grep -E ' (checkout|update-ref)( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
  untouched "$WS/work" "$1"
  [ ! -e "$WS/work/later.txt" ]
}

@test "missing work tree identity halts the merge" {
  drop_identity_env
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  local old
  old="$(git -C "$T/seed" rev-parse HEAD)"
  git -C "$T/seed" checkout -q main
  local reused="$WS"
  init_lib
  [ "$status" -eq 0 ]
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  printf '[user]\n\tname = global\n\temail = global@example.com\n' > "$T/gitconfig"

  local c path
  for path in reused fresh; do
    for c in none environment global; do
      echo "case: $path $c"
      if [ "$path" = reused ]; then WS="$reused"; else WS="$T/n-$c"; mkdir -p "$WS"; fi
      case "$c" in
        none) unnamed "$old" ;;
        environment)
          GIT_AUTHOR_NAME=e GIT_AUTHOR_EMAIL=e@example.com \
            GIT_COMMITTER_NAME=e GIT_COMMITTER_EMAIL=e@example.com unnamed "$old" ;;
        global) GIT_CONFIG_GLOBAL="$T/gitconfig" unnamed "$old" ;;
      esac
    done
  done

  # A trusted record that cannot be written to the clone is no identity.
  WS="$reused"
  write_identity "$ARB_TRUSTED_ROOT"
  : > "$WS/src/.git/config.lock"
  unnamed "$old"
  rm "$WS/src/.git/config.lock" "$ARB_TRUSTED_ROOT/git-identity.json"

  # The work tree's own identity is enough.
  git -C "$WS/work" config user.name own
  git -C "$WS/work" config user.email own@example.com
  GIT_AUTHOR_NAME=e GIT_AUTHOR_EMAIL=e@example.com init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
  [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = 'own|own@example.com|own|own@example.com' ]
}

# --- Hardening: bad input, failing dependencies, edges and limits

@test "empty or non-object stdin exits 2 with no stdout" {
  local v
  for v in '' '[]' 'null' '"x"' '123' 'true'; do
    echo "case: $v"
    run_lib init.sh "$v"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "failing work tree inspection commands halt without changes" {
  stale_reuse
  local real c cmd text before
  real="$(command -v git)"
  mkdir -p "$T/tmp"
  for c in 'rev-parse|cannot inspect the work tree' 'symbolic-ref|HEAD is detached' \
    'ls-files|cannot inspect the index' 'read-tree|cannot inspect the work tree' \
    'update-index|cannot inspect the work tree' 'diff-files|cannot inspect the work tree'; do
    echo "case: $c"
    cmd="${c%%|*}"
    text="${c#*|}"
    before="$(snapshot)"
    stub git "case \" \$* \" in *' $cmd '*) : > \"$T/reached-$cmd\"; exit 128 ;; esac; exec \"$real\" \"\$@\""
    : > "$T/stub.log"
    TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
    [ -e "$T/reached-$cmd" ]
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [[ "$stderr" == *"$text"* ]]
    [ "$(snapshot)" = "$before" ]
    run grep -E ' (fetch [^"]*refs/arb/target|merge-tree|commit-tree|checkout|update-ref)( |$)' "$T/stub.log"
    [ "$status" -eq 1 ]
    [ -z "$(ls -A "$T/tmp")" ]
  done
}

@test "merge decision, import and checkout failures halt without publication" {
  stale_reuse
  local real
  real="$(command -v git)"
  mkdir -p "$T/tmp"

  # merge-tree exits 0 but names no tree object.
  stub git "case \" \$* \" in *' merge-tree '*) echo 0123456789012345678901234567890123456789; exit 0 ;; esac; exec \"$real\" \"\$@\""
  TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
  refused "no result tree"
  untouched "$WS/work" "$OLD"
  [ -z "$(ls -A "$T/tmp")" ]

  # commit-tree returns something other than the expected two-parent merge.
  stub git "case \" \$* \" in *' commit-tree '*) echo \"$OLD\"; exit 0 ;; esac; exec \"$real\" \"\$@\""
  TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
  refused "the result is not the expected merge commit"
  untouched "$WS/work" "$OLD"
  [ -z "$(ls -A "$T/tmp")" ]

  # index-pack reports success without importing the merge objects.
  stub git "case \" \$* \" in *' index-pack '*) case \"\${GIT_OBJECT_DIRECTORY:-}\" in *'/src/.git/objects') : > \"$T/reached-import\"; exit 0 ;; esac ;; esac; exec \"$real\" \"\$@\""
  TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
  [ -e "$T/reached-import" ]
  refused "the imported target is incomplete"
  untouched "$WS/work" "$OLD"
  [ -z "$(ls -A "$T/tmp")" ]

  # checkout reports success without moving HEAD.
  stub git "case \" \$* \" in *' checkout '*) : > \"$T/reached-checkout\"; exit 0 ;; esac; exec \"$real\" \"\$@\""
  TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
  [ -e "$T/reached-checkout" ]
  refused "HEAD is not detached at the merge"
  untouched "$WS/work" "$OLD"
  [ -z "$(ls -A "$T/tmp")" ]

  # A work tree that becomes dirty after the merge decision is refused before
  # publication, without touching the branch.
  stub git "case \" \$* \" in *' commit-tree '*) \"$real\" \"\$@\"; rc=\$?; echo dirt > \"$WS/work/dirt.txt\"; exit \$rc ;; esac; exec \"$real\" \"\$@\""
  : > "$T/stub.log"
  TMPDIR="$T/tmp" PATH="$T/stubs:$PATH" init_lib
  refused "is not clean"
  run grep -E ' (checkout|update-ref)( |$)' "$T/stub.log"
  [ "$status" -eq 1 ]
  rm "$WS/work/dirt.txt"
  untouched "$WS/work" "$OLD"
  [ -z "$(ls -A "$T/tmp")" ]
}

@test "a partial or inherited environment identity halts the merge" {
  stale_reuse
  rm -f "$ARB_TRUSTED_ROOT/git-identity.json"
  drop_identity_env
  git -C "$WS/src" config --local --unset-all user.name || :
  git -C "$WS/src" config --local --unset-all user.email || :

  git -C "$WS/src" config --local user.name only-name
  init_lib
  refused "no configured work tree identity (user.email)"
  untouched "$WS/work" "$OLD"

  git -C "$WS/src" config --local --unset-all user.name
  git -C "$WS/src" config --local user.email only@example.com
  init_lib
  refused "no configured work tree identity (user.name)"
  untouched "$WS/work" "$OLD"

  git -C "$WS/src" config --local --unset-all user.email
  EMAIL=fallback@example.com init_lib
  refused "no configured work tree identity"
  untouched "$WS/work" "$OLD"

  GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=envname \
    GIT_CONFIG_KEY_1=user.email GIT_CONFIG_VALUE_1=env@example.com init_lib
  refused "no configured work tree identity"
  unset GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0 GIT_CONFIG_KEY_1 GIT_CONFIG_VALUE_1
  untouched "$WS/work" "$OLD"
}

@test "the trusted identity takes precedence over included and worktree identity" {
  local where n=0 f k v
  drop_identity_env
  for where in include includeif worktree; do
    n=$((n + 1))
    echo "case: $where"
    WS="$T/idt-$n"; mkdir -p "$WS"
    write_identity "$ARB_TRUSTED_ROOT"
    init_lib
    [ "$status" -eq 0 ]
    OLD="$(git -C "$WS/work" rev-parse HEAD)"
    commit_file "$T/seed" "adt-$n.txt" advanced
    push_from_seed main
    TIP="$(git -C "$T/seed" rev-parse HEAD)"
    f="$T/idt-$n.inc"
    for k in user.name author.name committer.name; do git config -f "$f" "$k" included; done
    for k in user.email author.email committer.email; do git config -f "$f" "$k" included@example.com; done
    case "$where" in
      include) git -C "$WS/work" config include.path "$f" ;;
      includeif) git -C "$WS/work" config "includeIf.onbranch:arb/feat-x.path" "$f" ;;
      worktree)
        git -C "$WS/work" config extensions.worktreeConfig true
        for k in user.name author.name committer.name; do
          git -C "$WS/work" config --worktree "$k" hostile
        done
        for k in user.email author.email committer.email; do
          git -C "$WS/work" config --worktree "$k" hostile@example.com
        done ;;
    esac
    init_lib
    merged_ok
    [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$IDENTITY" ]
    [[ "$output$stderr" != *included@example.com* ]]
    [[ "$output$stderr" != *hostile@example.com* ]]
  done
}

@test "merge commit failure does not print identity values" {
  stale_reuse
  local name='<>' email='angle-only@example.com'
  write_identity "$ARB_TRUSTED_ROOT" "$(jq -nc --arg n "$name" --arg e "$email" '{name:$n, email:$e}')"
  drop_identity_env
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"no merge commit could be made"* ]]
  [[ "$output$stderr" != *"$name"* ]]
  [[ "$output$stderr" != *"$email"* ]]
  [[ "$output$stderr" != *"fatal:"* ]]
  untouched "$WS/work" "$OLD"
}

@test "configured identity in an included or worktree config permits the merge" {
  local where n=0 f
  drop_identity_env
  for where in include includeif worktree; do
    n=$((n + 1))
    echo "case: $where"
    WS="$T/own-$n"; mkdir -p "$WS"
    rm -rf "$T/seed" "$T/origin.git"
    new_seed
    git clone -q --bare "$T/seed" "$T/origin.git"
    git -C "$T/seed" checkout -q -b arb/feat-x
    commit_file "$T/seed" work.txt w1
    push_from_seed arb/feat-x
    git -C "$T/seed" checkout -q main
    init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = false ]
    commit_file "$T/seed" "own-$n.txt" advanced
    push_from_seed main
    TIP="$(git -C "$T/seed" rev-parse HEAD)"
    f="$T/own-$n.inc"
    git config -f "$f" user.name own
    git config -f "$f" user.email own@example.com
    case "$where" in
      include) git -C "$WS/work" config include.path "$f" ;;
      includeif) git -C "$WS/work" config "includeIf.onbranch:arb/feat-x.path" "$f" ;;
      worktree)
        git -C "$WS/work" config extensions.worktreeConfig true
        git -C "$WS/work" config --worktree user.name own
        git -C "$WS/work" config --worktree user.email own@example.com ;;
    esac
    init_lib
    [ "$status" -eq 0 ]
    [ "$(j .merged_target)" = true ]
    [ "$(j .base_sha)" = "$TIP" ]
    [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = 'own|own@example.com|own|own@example.com' ]
  done
}

@test "every protected metadata binding refuses a symbolic link" {
  stale_reuse
  local c which rel base p target before moved
  mkdir -p "$T/elsewhere/dir"
  : > "$T/elsewhere/file"
  for c in 'CD:objects' 'CD:refs' 'CD:packed-refs' 'GD:index' 'GD:HEAD' \
    'GD:HEAD.lock' 'GD:index.lock' 'GD:logs' 'GD:logs/HEAD'; do
    echo "case: $c"
    which="${c%%:*}"
    rel="${c#*:}"
    if [ "$which" = CD ]; then
      base="$(git -C "$WS/work" rev-parse --path-format=absolute --git-common-dir)"
    else
      base="$(git -C "$WS/work" rev-parse --path-format=absolute --git-dir)"
    fi
    p="$base/$rel"
    mkdir -p "$(dirname "$p")"
    before="$(snapshot)"
    moved=false
    if [ -e "$p" ] || [ -L "$p" ]; then
      rm -rf "$T/elsewhere/saved"
      mv "$p" "$T/elsewhere/saved"
      moved=true
      target="$T/elsewhere/saved"
    else
      case "$rel" in logs) target="$T/elsewhere/dir" ;; *) target="$T/elsewhere/file" ;; esac
    fi
    ln -s "$target" "$p"
    init_lib
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [ -n "$stderr" ]
    rm "$p"
    if [ "$moved" = true ]; then mv "$T/elsewhere/saved" "$p"; fi
    [ "$(snapshot)" = "$before" ]
    [ ! -e "$WS/work/later.txt" ]
  done
}

@test "ref storage other than files refuses the merge" {
  drop_identity_env
  git -C "$T/seed" checkout -q -b arb/feat-x
  commit_file "$T/seed" work.txt w1
  push_from_seed arb/feat-x
  OLD="$(git -C "$T/origin.git" rev-parse arb/feat-x)"
  git -C "$T/seed" checkout -q main
  commit_file "$T/seed" later.txt advanced
  push_from_seed main
  WS="$T/reftable"; mkdir -p "$WS"
  git clone -q --ref-format=reftable "$URL" "$WS/work"
  git -C "$WS/work" checkout -q -b arb/feat-x origin/arb/feat-x
  [ "$(git -C "$WS/work" rev-parse --show-ref-format)" = reftable ]
  init_lib
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [[ "$stderr" == *"unsupported ref storage"* ]]
  [ "$(git -C "$WS/work" rev-parse HEAD)" = "$OLD" ]
  [ "$(git -C "$WS/work" symbolic-ref --short HEAD)" = arb/feat-x ]
  [ ! -e "$WS/work/later.txt" ]
  [ -z "$(git -C "$WS/work" status --porcelain)" ]
}

@test "a post-publication verification failure leaves HEAD detached for the next run" {
  drop_identity_env
  local real c n=0 merge
  real="$(command -v git)"
  for c in reused fresh; do
    n=$((n + 1))
    echo "case: $c"
    WS="$T/ver-$n"; mkdir -p "$WS"
    rm -rf "$T/seed" "$T/origin.git"
    new_seed
    git clone -q --bare "$T/seed" "$T/origin.git"
    git -C "$T/seed" checkout -q -b arb/feat-x
    commit_file "$T/seed" work.txt w1
    push_from_seed arb/feat-x
    OLD="$(git -C "$T/origin.git" rev-parse arb/feat-x)"
    write_identity "$ARB_TRUSTED_ROOT"
    if [ "$c" = reused ]; then
      git -C "$T/seed" checkout -q main
      init_lib
      [ "$status" -eq 0 ]
      [ "$(j .merged_target)" = false ]
      [ "$(j .head_sha)" = "$OLD" ]
    fi
    git -C "$T/seed" checkout -q main
    commit_file "$T/seed" later.txt advanced
    push_from_seed main
    TIP="$(git -C "$T/seed" rev-parse HEAD)"
    stub git "case \" \$* \" in *' merge-base '*) if ! env -u GIT_DIR -u GIT_COMMON_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE \"$real\" -C \"$WS/work\" symbolic-ref -q HEAD >/dev/null 2>&1; then : > \"$T/reached-$n\"; exit 1; fi ;; esac; exec \"$real\" \"\$@\""
    rm -f "$T/reached-$n"
    PATH="$T/stubs:$PATH" init_lib
    [ -e "$T/reached-$n" ]
    [ "$status" -eq 1 ]
    [ -z "$output" ]
    [[ "$stderr" == *"no merge-base after merging"* ]]
    merge="$(git -C "$WS/work" rev-parse HEAD)"
    [ "$merge" != "$OLD" ]
    [ "$(git -C "$WS/work" log -1 --format=%P)" = "$OLD $TIP" ]
    run git -C "$WS/work" symbolic-ref -q HEAD
    [ "$status" -ne 0 ]
    [ "$(git -C "$WS/work" rev-parse refs/heads/arb/feat-x)" = "$merge" ]
    [ "$(cat "$WS/work/later.txt")" = advanced ]
    [ -z "$(git -C "$WS/work" status --porcelain)" ]
    rm -f "$T/stubs/git"
    halted "HEAD is detached"
  done
}

# --- pre_merge_head

@test "pre_merge_head is the unpushed local head, whatever the caller or environment claim" {
  stale_reuse
  commit_file "$WS/work" local.txt mine
  local head spoof
  head="$(git -C "$WS/work" rev-parse HEAD)"
  [ "$head" != "$(git -C "$T/origin.git" rev-parse main)" ]
  [ "$head" != "$OLD" ]
  spoof="$TIP"
  PRE_HEAD="$spoof" pre_merge_head="$spoof" init_lib \
    "$(snap | jq -c --arg s "$spoof" '. + {pre_merge_head:$s, PRE_HEAD:$s, head_sha:$s}')"
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  [ "$(j .merged_target)" = true ]
  [ "$(j .pre_merge_head)" = "$head" ]
  [ "$(git -C "$WS/work" log -1 --format=%P)" = "$head $TIP" ]
}

@test "a retry after a failed merge reports the head from before the merge" {
  stale_reuse
  local real
  real="$(command -v git)"
  stub git "case \" \$* \" in *' checkout '*) exit 1 ;; esac; exec \"$real\" \"\$@\""
  PATH="$T/stubs:$PATH" init_lib
  refused "the work tree cannot be updated"
  init_lib
  [ "$status" -eq 0 ]
  [ "$(j .merged_target)" = true ]
  [ "$(j .pre_merge_head)" = "$OLD" ]
  [ "$(j .head_sha)" != "$OLD" ]
}
