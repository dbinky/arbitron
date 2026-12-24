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

# --- Work-tree git identity comes from the trusted root (INIT-identity)

# own_commit <file>: commit in the work tree with no identity from the
# environment, global or system config, so only the repo's config applies.
own_commit() {
  printf '%s\n' "$1" > "$WS/work/$1"
  git -C "$WS/work" add -A
  env -u GIT_AUTHOR_NAME -u GIT_AUTHOR_EMAIL -u GIT_COMMITTER_NAME -u GIT_COMMITTER_EMAIL \
    GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
    git -C "$WS/work" -c user.useConfigOnly=true commit -q -m "$1"
}

@test "the work tree commits with the trusted root git identity" {
  local e=1+arb-test@users.noreply.github.com
  local want="arb test|$e|arb test|$e"
  mkdir -p "$ARB_TRUSTED_ROOT"
  printf '{"name":"arb test","email":"%s"}\n' "$e" > "$ARB_TRUSTED_ROOT/git-identity.json"
  init
  [ "$status" -eq 0 ]
  own_commit one.txt
  [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$want" ]
  # Resume: the second init must set the identity again by itself.
  git -C "$(j .src_dir)" config --local --unset user.name
  git -C "$(j .src_dir)" config --local --unset user.email
  init
  [ "$status" -eq 0 ]
  [ "$(j .reused_worktree)" = true ]
  own_commit two.txt
  [ "$(git -C "$WS/work" log -1 --format='%an|%ae|%cn|%ce')" = "$want" ]
}

@test "without a valid trusted root identity init leaves git identity alone" {
  local f="$ARB_TRUSTED_ROOT/git-identity.json" c n=0
  mkdir -p "$ARB_TRUSTED_ROOT"
  for c in none notjson noemail emptyname newline symlink; do
    rm -f "$f"
    case "$c" in
      none) ;;
      notjson) echo 'not json' > "$f" ;;
      noemail) echo '{"name":"x"}' > "$f" ;;
      emptyname) echo '{"name":"","email":"a@b"}' > "$f" ;;
      newline) jq -n '{name:"x", email:"a@b\nc"}' > "$f" ;;
      symlink)
        echo '{"name":"x","email":"a@b"}' > "$T/identity.json"
        ln -s "$T/identity.json" "$f" ;;
    esac
    n=$((n + 1))
    WS="$T/ws-$n"
    mkdir -p "$WS"
    init
    [ "$status" -eq 0 ]
    run git -C "$(j .src_dir)" config --local user.email
    [ "$status" -eq 1 ]
    [ -z "$output" ]
  done
}
