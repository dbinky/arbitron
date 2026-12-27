---
slice: INIT-resume-merge
title: a resumed ARB work branch merges its target at init; a conflict halts
root_test: tests/arb/init.bats:resume merges the new target commits into the work branch
entry_point: scripts/arb/lib/init.sh
scope_paths: [scripts/arb/lib/init.sh, tests/arb/init.bats, scripts/arb/README.md, docs/slices/INIT-resume-merge.md]
produces: []
consumes: []
---

# INIT-resume-merge

Record [0201](../decisions/0201-a-resumed-slice-merges-its-target-on-init.md)
(DR-089) requires init to catch an existing work branch up to its current
target before the doer starts. Today init reports the old fork point if
the target has advanced, while CI tests the merge with the target.
Merge the fetched target into the resumed branch before returning the
trusted init object, so the doer and gates work on the merged tree.
Keep the merge-base definition of `base_sha` from the
[ARB workflow design](../designs/2026-11-30-arb-workflows-design.md) and
use the repo-local identity from record
[0194](../decisions/0194-arb-commits-use-a-repo-local-noreply-identity.md),
already implemented by [INIT-identity](INIT-identity.md) on main.

This slice targets main and runs through ARB-slice under decisions 0116
and 0120. The outer gates run from the trusted target library (0096).
The root test executes the proposed script in the branch snapshot.
The scope is R2 tooling, with no R3 area.

On either resume path, if the fetched target is already an ancestor of
the work branch, keep its head and make no merge commit. Otherwise make
one merge commit with `git merge --no-ff --no-edit origin/<target>`,
even when a fast-forward would be possible. If a merge conflicts, report
the target and conflicting paths on stderr, abort the merge and exit 1
with empty stdout and the branch at its previous head. This is the init
failure that halts the run for the decision in record 0201. No model
resolves the conflict.

The success JSON gains the boolean `merged_target`, true only when init
made a merge commit in that invocation. `base_sha` remains the merge-base
with the fetched target (its tip after a successful merge), and
`head_sha` is the actual head after init. Preserve all other fields.
A fresh branch is still cut from the target tip and has
`merged_target: false`.

## Task 1. Merge the fetched target on resume before reporting init success

- [ ] Add the failing root test `tests/arb/init.bats:resume merges the new target commits into the work branch` in one plain `@test` block with that exact title and a closing brace at column zero.
  Use the existing local seed, bare origin and workspace fixtures. Fork
  and push a branch with a work-only commit, then add and push a
  non-conflicting commit to its target. Save the original branch head
  and the new target tip. Write the trusted identity with the suite's
  existing `write_identity` helper. After making the fixture commits,
  unset the four author and committer name and email environment
  overrides and the other identity overrides as in the existing identity
  test. Keep the fixture's isolated global and system Git config.
  Execute the real script in the root test's own body, using
  `run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"`.
  Assert exit 0, exactly one stdout JSON object, the expected branch,
  `resumed == true`, `reused_worktree == false` and the boolean
  `merged_target == true`. Read the actual worktree HEAD and require
  both saved commits as ancestors, its two parents to be the old work
  head and the new target tip in that order, and exactly one merge
  commit in the range from the old head to the new head. Assert that
  both the work-only and target-only file contents are present.
  Require `base_sha` to equal the new target tip and `head_sha` to
  equal the actual HEAD. Inspect the merge commit's author and
  committer name and email against the fixture identity.
- [ ] Add `resume with nothing new on the target makes no merge commit`
  in the same suite. Seed a remote work branch with a commit on top
  of the current target and run init, then run it again in the same
  workspace. Require success, the identical original work head,
  unchanged merge-base, and a boolean false `merged_target` on both
  invocations. Assert the resume and reuse flags for each invocation
  and that a work-only file survives.
- [ ] Add `a resume whose merge conflicts exits 1 and leaves the branch at its old head`.
  Push a work branch with conflicting changes to tracked files and
  initialise one workspace while the target still points at the fork.
  Advance the target with different changes to the same paths. Exercise
  both a fresh clone resuming that remote branch in a separate empty
  workspace and the previously initialized worktree. For each invocation
  assert exit 1, empty stdout, stderr naming the target and all the
  conflicting paths, the same saved branch ref and HEAD, no MERGE_HEAD
  or unmerged index entries, and the original clean tree and file
  contents. The remote branch also retains its previous head.
- [ ] Add `a reused worktree merges the target from the trusted fetch`.
  Start a fresh worktree against the fixture's non-main target, then
  advance that target on origin, leaving the worktree's target tracking
  ref stale and the new commit absent from its object store. Resume in
  the same workspace with the trusted identity fixture set, taking
  away the local identity keys and environment identity overrides
  before resume so that the identity assertion exercises this init.
  Use a delegating Git stub to record fetch invocations and assert the
  target fetch runs in the trusted repository (the fixture's
  `$ARB_TRUSTED_ROOT/repos/<run_id>`), with no fetch in either the
  worktree or its source clone. Retain the existing hostile remote,
  hooks and fsmonitor regression tests. Require success,
  `resumed == true`, `reused_worktree == true`, `merged_target == true`,
  the target-only change in the worktree, and actual HEAD equal to
  `head_sha`. Assert the merge has the old work head and the new target
  tip as its two parents, despite a fast-forward being possible, and
  the expected trusted author and committer identity. Require
  `base_sha` to be the fetched target tip. Resume once more and verify
  no second merge and `merged_target == false`.
- [ ] In the same red step update the existing test
  `resume: an existing remote branch is checked out and base_sha is the merge-base`
  to require the new target tip as merge-base, the actual merged HEAD
  as `head_sha`, both histories and both files. Keep its title and
  branch checkout assertions. Extend the existing fresh-branch test
  with the boolean false field, and the existing already-merged and
  reused-local-commits tests with false and unchanged head assertions.
  Keep every existing test, with no skips or timeout increases.
  Run each of the four new tests separately against the unchanged
  `init.sh` and observe failure at the missing behavior or field
  assertions. Run the updated tests too. Commit all the red test
  changes together in one test commit, with the completed plan boxes,
  before editing `init.sh`.
- [ ] In `scripts/arb/lib/init.sh`, retain the current branch creation,
  resume detection and validation. On fresh-clone resume pin the tip
  from `refs/remotes/origin/$TARGET`; on reuse pin the tip from
  `refs/arb/target` after the existing `arb_sync` and
  `arb_fetch_target` in the trusted repo. Preserve the existing
  no-merge-base and missing-target failures. Keep the pre-merge head
  and merge-base calculated in the corresponding repository. Call
  the existing `set_identity` before any merge, retaining its optional
  identity validation, containment checks and clone-local writes from
  0194. Initialise the new boolean to false. When resumed and the
  pinned target differs from the merge-base, prepare the merge.
- [ ] On the reused path bring the objects for the pinned target
  into the worktree from the trusted repository via local pack
  transfer (trusted `tg pack-objects --revs --stdout`, local
  `gx index-pack --stdin`). Stage the pack temporarily and check
  both commands separately before updating the local tracking ref.
  Use the pinned target revision and the known old work head to
  select the needed objects. Set `refs/remotes/origin/$TARGET` in the
  worktree to that verified commit for the merge. Clean up the scratch
  pack on success and failure. All target network access stays in
  the existing trusted fetch; no fetch runs in the reused worktree
  or its clone, and the old tracking ref is never the authority for
  the target. Keep using `gx` for local Git operations with hooks and
  fsmonitor disabled. Report Git or transfer errors through init's
  operational failure path with no JSON.
- [ ] For both resume paths merge the pinned origin target in
  `$WORK` with `gx`, `--no-ff` and `--no-edit`, using the full
  remote-tracking ref to avoid an ambiguous name. Redirect Git
  chatter to stderr. On failure, collect and report unmerged paths
  and name the target before aborting a merge put in progress by
  this invocation. Check the abort and restoration of HEAD and
  fail with exit 1, with no JSON and no automatic conflict
  resolution. Preserve the reused worktree's local commits and
  edits; use Git's merge-abort path and keep operational failures
  that occur before a merge starts as failures. Never reset the branch
  or discard local changes to force a merge. On success set the
  boolean true, and recompute head and merge-base from the merged
  tree and the same pinned target. For reuse, refresh the trusted
  repo's work head with `arb_sync` and compute the result there
  against the already fetched target; do not fetch the target again
  for the reported base. In the no-op and fresh branch cases keep
  the existing head and merge-base. Emit the existing JSON plus
  `merged_target` using a JSON boolean.
- [ ] Update the `init.sh` header and the init entry in
  `scripts/arb/README.md` to document both resume paths, trusted
  fetch, the no-op rule, conflict abort and exit 1, post-merge head
  and merge-base, and the new boolean. Run
  `bats --tap --filter '^resume merges the new target commits into the work branch$' tests/arb/init.bats`
  and require exactly its one passing result. Run
  `bats tests/arb/init.bats` and
  `shellcheck scripts/arb/lib/init.sh`. Leave the remaining suites
  to the gate nodes (0196); the changed suite must be green under
  decision 0143. Record baseline failures with a NOTE line,
  without changing baselines or waiving gates.
