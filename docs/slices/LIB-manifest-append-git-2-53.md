---
slice: lib-manifest-append-git-2-53
title: manifest-append retries a push that lost a race under git 2.53
root_test: samples/_lib/manifest-append_test.bats:a push lost to a concurrent clone under git 2.53 is retried once
entry_point: samples/_lib/manifest-append.sh
scope_paths: [samples/_lib/, docs/slices/LIB-manifest-append-git-2-53.md]
depends_on: []
produces: []
consumes: []
---

# manifest-append must recognise a lost push race under git 2.53

`samples/_lib/manifest-append.sh` pushes a manifest commit and, when the push
lost a race (another clone pushed first), re-fetches, rebuilds on the new tip
and retries once. It decides that a push lost a race with `rejected()`, which
greps git's push stderr for `[rejected]`, `cannot lock ref` or
`failed to update ref`.

Git 2.53 (the host's and the gate image's git) reports the same race as

    ! [remote rejected] HEAD -> dev-x (incorrect old value provided)

which none of those patterns match. The script therefore treats the race as a
hard push failure and exits 1 without retrying. Tests 34 and 35 of
`samples/_lib/manifest-append_test.bats` ("concurrent append: a second clone
pushes first, then one retry succeeds" and "conflict again on retry exits 1")
fail on main because of it, on the host and in the gate container.

This lands as an ARB-slice, not an ARB-fix: ARB-fix's red gate runs Go tests
only, and this fix's proof is a bats test.

## The contract

- A push whose stderr contains `incorrect old value provided` lost a race,
  exactly like the forms `rejected()` already matches: the script re-fetches,
  rebuilds and retries once, and a second loss exits 1 with
  "push of <branch> failed twice".
- Any other push failure is unchanged: git's message is printed and the
  script exits 1 without retrying. In particular a `[remote rejected]` with
  any other reason (a hook declining) is NOT a race.
- The three existing patterns keep matching (older git versions).

## Task 1: Recognise git 2.53's lost-race message

- [ ] Add the root test samples/_lib/manifest-append_test.bats:a push lost to a concurrent clone under git 2.53 is retried once
- [ ] Write it like "concurrent append: a second clone pushes first, then one retry succeeds" (same `install_racing_hook 1` setup), except that its own body runs the script by its repository path, so the body names `samples/_lib/manifest-append.sh` literally: pipe `"$(snap)"` into `sh "$REPO_ROOT/samples/_lib/manifest-append.sh" --workflow spec spec done '{}'` through `run --separate-stderr`, where `REPO_ROOT` is the repository root computed from `$BATS_TEST_DIRNAME`. Assert: exit 0; stderr contains "retrying once"; `race-count` is 1; origin's `dev-x` has `race-0.txt` and a manifest with one stage.
- [ ] Add `@test "a remote rejection for another reason is not retried"`: a `pre-receive` hook in the origin repository that prints "declined by policy" and exits 1; run the script; exit 1; stderr contains "declined by policy" and "push of dev-x failed"; stderr does NOT contain "retrying once".
- [ ] Run `bats samples/_lib/manifest-append_test.bats` and confirm the root test, test 34 and test 35 fail, and the new not-retried test passes.
- [ ] In `rejected()` (`samples/_lib/manifest-append.sh`) add the fixed string `incorrect old value provided` to the patterns, and update the comment above it to name the git 2.53 form. Change nothing else.
- [ ] Run `bats samples/_lib/manifest-append_test.bats`; all pass.
