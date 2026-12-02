#!/usr/bin/env bats
# Tests for scripts/ops/hooks/pre-push: the redaction check on the books before
# anything reaches the public remote.

setup() {
  HOOK="$BATS_TEST_DIRNAME/../../scripts/ops/hooks/pre-push"
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/deny"
  printf 'AcmeSecretProj\n' > "$ARB_REDACT_DENYLIST"
  R="$BATS_TEST_TMPDIR/repo"
  git init -q -b main "$R"
  mkdir -p "$R/docs/state"
  echo base > "$R/docs/state/STATUS.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m base
  git -C "$R" update-ref refs/remotes/origin/main main
  git -C "$R" checkout -q -b books
  cd "$R"
  Z=0000000000000000000000000000000000000000
}

commit() { git -c user.email=t@t -c user.name=t commit -qam "$1"; }

@test "a clean new branch may be pushed" {
  echo "all fine" >> docs/state/STATUS.md; commit ok
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' origin url"
  [ "$status" -eq 0 ]
}

@test "a new branch with a finding is refused, base is the merge-base with origin/main" {
  echo "AcmeSecretProj status" >> docs/state/STATUS.md; commit bad
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' origin url"
  [ "$status" -ne 0 ]
  [[ "$output" == *"denylist"* ]]
  [[ "$output" != *"AcmeSecretProj"* ]]
}

@test "an update scans only what the remote does not have" {
  echo "AcmeSecretProj" >> docs/state/STATUS.md; commit bad
  old="$(git rev-parse HEAD)"
  echo "fine" >> docs/state/STATUS.md; commit ok
  # The remote already has $old, so only the newest commit is checked.
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $old' | '$HOOK' origin url"
  [ "$status" -eq 0 ]
}

@test "a finding in a commit message is refused" {
  echo "x" >> docs/state/STATUS.md; commit "from AcmeSecretProj"
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' origin url"
  [ "$status" -ne 0 ]
}

@test "deleting a remote branch is allowed" {
  run bash -c "echo '(delete) $Z refs/heads/books $(git rev-parse HEAD)' | '$HOOK' origin url"
  [ "$status" -eq 0 ]
}

@test "a missing denylist refuses the push" {
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/none"
  echo "x" >> docs/state/STATUS.md; commit x
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' origin url"
  [ "$status" -ne 0 ]
}

@test "content added then removed before the push is still refused" {
  echo "AcmeSecretProj" >> docs/state/STATUS.md; commit a
  sed -i '$d' docs/state/STATUS.md; commit b
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' origin url"
  [ "$status" -ne 0 ]
}

@test "a new branch built on an unpublished local origin/main commit is scanned for it" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git push -q "$BATS_TEST_TMPDIR/pub.git" main
  git checkout -q main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, only local"
  git update-ref refs/remotes/origin/main main        # local tracking ref, never pushed
  git checkout -q -b fresh main
  echo fine >> docs/state/STATUS.md; commit ok
  run bash -c "echo 'refs/heads/fresh $(git rev-parse HEAD) refs/heads/fresh $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -ne 0 ]
}

@test "a merge bringing in history the destination already has is not refused for it" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, published long ago"
  git remote add pub "$BATS_TEST_TMPDIR/pub.git"
  git push -q "$BATS_TEST_TMPDIR/pub.git" old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  echo fine >> docs/state/STATUS.md; commit ok
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -eq 0 ]
}

@test "a local tracking ref that the destination does not have is not proof of publication" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, never pushed"
  git update-ref refs/remotes/pub/old old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -ne 0 ]
}

@test "an unreachable destination means nothing is skipped" {
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj"
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/missing.git'"
  [ "$status" -ne 0 ]
}

@test "a new annotated tag's own message is scanned even when its commit is public" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git push -q "$BATS_TEST_TMPDIR/pub.git" books
  git -c user.email=t@t -c user.name=t tag -a v9 -m "release for AcmeSecretProj" books
  run bash -c "echo 'refs/tags/v9 $(git rev-parse v9) refs/tags/v9 $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -ne 0 ]
  [[ "$output" == *"denylist"* ]]
}

@test "a clean annotated tag on a public commit may be pushed" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git push -q "$BATS_TEST_TMPDIR/pub.git" books
  git -c user.email=t@t -c user.name=t tag -a v9 -m "release" books
  run bash -c "echo 'refs/tags/v9 $(git rev-parse v9) refs/tags/v9 $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -eq 0 ]
}

@test "the destination ref name is scanned" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git push -q "$BATS_TEST_TMPDIR/pub.git" books
  run bash -c "echo 'refs/heads/books $(git rev-parse books) refs/heads/AcmeSecretProj-work $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -ne 0 ]
}

@test "the destination is asked by remote name, as the push resolved it" {
  git init -q --bare "$BATS_TEST_TMPDIR/real.git"
  git init -q --bare "$BATS_TEST_TMPDIR/decoy.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, never on real"
  git push -q "$BATS_TEST_TMPDIR/decoy.git" old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  git remote add pub "$BATS_TEST_TMPDIR/real.git"
  # Rewrites that would make a second lookup of the resolved URL land on
  # the decoy.
  git config "url.$BATS_TEST_TMPDIR/decoy.git.insteadOf" "mid:"
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub 'mid:'"
  [ "$status" -ne 0 ]
}

@test "a remote whose push URL differs from its fetch URL skips nothing" {
  git init -q --bare "$BATS_TEST_TMPDIR/fetch.git"
  git init -q --bare "$BATS_TEST_TMPDIR/push.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, only on fetch"
  git push -q "$BATS_TEST_TMPDIR/fetch.git" old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  git remote add pub "$BATS_TEST_TMPDIR/fetch.git"
  git remote set-url --push pub "$BATS_TEST_TMPDIR/push.git"
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/push.git'"
  [ "$status" -ne 0 ]
}

@test "URLs that differ only by a trailing newline are different destinations" {
  nl='
'
  git init -q --bare "$BATS_TEST_TMPDIR/r.git$nl"
  git init -q --bare "$BATS_TEST_TMPDIR/r.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, only on the first"
  git push -q "$BATS_TEST_TMPDIR/r.git$nl" old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  git remote add pub "$BATS_TEST_TMPDIR/r.git$nl"
  git remote set-url --push pub "$BATS_TEST_TMPDIR/r.git"
  printf 'refs/heads/books %s refs/heads/books %s\n' "$(git rev-parse HEAD)" "$Z" > "$BATS_TEST_TMPDIR/in"
  run "$HOOK" pub "$BATS_TEST_TMPDIR/r.git" < "$BATS_TEST_TMPDIR/in"
  [ "$status" -ne 0 ]
}

@test "a remote with its own receive-pack command skips nothing" {
  git init -q --bare "$BATS_TEST_TMPDIR/pub.git"
  git checkout -q -b old main
  git -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj, read side only"
  git push -q "$BATS_TEST_TMPDIR/pub.git" old
  git checkout -q books
  git -c user.email=t@t -c user.name=t merge -q --no-edit old
  git remote add pub "$BATS_TEST_TMPDIR/pub.git"
  git config remote.pub.receivepack "git receive-pack $BATS_TEST_TMPDIR/elsewhere.git #"
  run bash -c "echo 'refs/heads/books $(git rev-parse HEAD) refs/heads/books $Z' | '$HOOK' pub '$BATS_TEST_TMPDIR/pub.git'"
  [ "$status" -ne 0 ]
}
