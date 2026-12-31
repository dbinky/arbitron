---
slice: INIT-resume-merge
title: a resumed ARB work branch merges its target at init; a conflict halts
root_test: tests/arb/init.bats:resume merges the new target commits into the work branch
entry_point: scripts/arb/lib/init.sh
scope_paths: [scripts/arb/lib/init.sh, samples/_lib/arb/init.sh, tests/arb/init.bats, scripts/arb/README.md, docs/slices/INIT-resume-merge.md]
produces: []
consumes: []
---

# INIT-resume-merge

Record [0201](../decisions/0201-a-resumed-slice-merges-its-target-on-init.md)
(DR-089) requires init to catch an existing work branch up to its current
target before the doer starts. Before Task 1, init reported the old fork
point if the target had advanced, while CI tested the merge with the target.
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
one merge commit with the old work head and the pinned target as its
ordered parents, even when a fast-forward would be possible. The success
JSON gains the boolean `merged_target`, true only when init made a merge
commit in that invocation. `base_sha` remains the merge-base with the
fetched target (its tip after a successful merge), and `head_sha` is the
actual head after init. Preserve all other fields. A fresh branch is
still cut from the target tip and has `merged_target: false`.

The trust boundary in `lib/trust.sh`, `scripts/arb/README.md` and
`scripts/arb/RESIDUAL-RISKS.md` item 6 applies to these local write
operations. The doer controls the work tree, including its Git metadata.
Only the trusted fetch may access the target remote on reuse. Git itself
must decide whether the pinned commits merge cleanly, in an isolated
repository with no doer-controlled configuration or attributes. Use the
ordinary Git merge strategy, with default rename and directory rename
conflict handling and no automatic resolution of conflicts.

Tasks 1 and 2 record the completed builds in PR #403, respectively at
`e3ca37e4` and `fa871c33`. Both passed the gates. This revision continues
from `fa871c33` on `arb/init-resume-merge-1`, targeting main. Task 3 is the
only open task. Records
[0204](../decisions/0204-resume-merge-uses-git-alone-with-no-rollback.md)
(DR-093 1A) and
[0205](../decisions/0205-init-checks-out-detached-before-moving-the-branch.md)
(DR-094 1B) supersede the earlier tasks' dirty-tree, identity fallback,
publication and rollback requirements. Retain their neutral merge,
trusted fetch, identity setup, parent order and JSON requirements as
specified in Task 3. The completed steps below are retained as history.

On every invocation inspect an existing Git work tree before reuse or
replacement. Detached HEAD or nonempty output from
`git status --porcelain --untracked-files=all` halts init for a decision. For a resumed branch
requiring a merge, decide it entirely within Git in the neutral scratch
repository before changing the real branch, index or work tree. A
conflict or any merge-tree failure halts with the target and Git's
conflict diagnostics. Only after a clean result, create the merge commit
with the configured work-tree identity (0194), check it out detached,
move the branch ref with the expected old head, and reattach HEAD to the
branch without another checkout. Use Git's existing state to detect an
interrupted publication on the next run. Keep the earlier ignored-file
overwrite protection (`--no-overwrite-ignore`), including paths ignored
by the work tree's own rules. All these failures use the existing init
failure path (exit 1, diagnostic on stderr, empty stdout) that halts for
a decision request under 0201. Init keeps no backup, rollback or pending
publication record.

## Task 1. Merge the fetched target on resume before reporting init success

- [x] Add the failing root test `tests/arb/init.bats:resume merges the new target commits into the work branch` in one plain `@test` block with that exact title and a closing brace at column zero.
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
- [x] Add `resume with nothing new on the target makes no merge commit`
  in the same suite. Seed a remote work branch with a commit on top
  of the current target and run init, then run it again in the same
  workspace. Require success, the identical original work head,
  unchanged merge-base, and a boolean false `merged_target` on both
  invocations. Assert the resume and reuse flags for each invocation
  and that a work-only file survives.
- [x] Add `a resume whose merge conflicts exits 1 and leaves the branch at its old head`.
  Push a work branch with conflicting changes to tracked files and
  initialise one workspace while the target still points at the fork.
  Advance the target with different changes to the same paths. Exercise
  both a fresh clone resuming that remote branch in a separate empty
  workspace and the previously initialized worktree. For each invocation
  assert exit 1, empty stdout, stderr naming the target and all the
  conflicting paths, the same saved branch ref and HEAD, no MERGE_HEAD
  or unmerged index entries, and the original clean tree and file
  contents. On the reused invocation set
  `branch.arb/feat-x.mergeOptions` to `-X ours` before init so it
  would otherwise resolve the conflict in favour of the work branch.
  Require the same conflict failure with this setting present.
  The remote branch also retains its previous head.
- [x] Add `a reused worktree merges the target from the trusted fetch`.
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
- [x] Extend `a reused worktree merges the target from the trusted fetch`
  with independent hostile-config fixtures in the same Bats block.
  Each starts from a new ordinary linked worktree, with the target
  advanced after that worktree was created and the new tip absent
  from its local object store. Plant hostile settings
  after fixture creation and immediately before init. Supply
  executable fixture scripts under `T` that create distinct marker
  files if invoked. Keep the real Git delegation and fetch log for
  every invocation. Cover the following cases independently, so an
  early refusal cannot hide another unsafe command or merge option.
  - Set `commit.gpgSign=true`, a marker `gpg.program` and
    `branch.arb/feat-x.mergeOptions=-s ours`. Require a successful
    real merge with both expected parents, target-only content in
    HEAD and the worktree, the trusted identity, `base_sha`,
    `head_sha`, `merged_target` and no signing marker. Also exercise
    `merge.verifySignatures=true` with a marker GPG program in a
    separate fixture. Require an ordinary unsigned merge and no
    marker. The conflict test above separately covers `-X ours`.
  - Define each of `filter.<name>.smudge`, `filter.<name>.clean`
    and `filter.<name>.process` in separate cases. Commit
    `.gitattributes` and a file changed by the target that selects
    that filter, so the command would be relevant to checkout or
    index updates. Cover direct local config, a repo-local include
    (including a matching conditional include) and worktree config
    (enable `extensions.worktreeConfig`).
  - Define a `merge.<name>.driver` that writes a marker and reports
    success, with its attribute selecting it on a file both branches
    edit. Cover direct local config, an included file and worktree
    config. For each filter and merge-driver case require exit 1,
    empty stdout, a diagnostic on stderr, the old branch ref and
    HEAD, no merge in progress and no marker. Remove the fixture's
    hostile settings only after init returns, before inspecting the
    index and file state; verify the original tree is intact.
  - In an otherwise valid reused merge configure a promisor remote
    with a marker transport. Have the delegating Git stub check the
    new local commands (pack import, ref update and merge, and abort
    in the reused-conflict test) run with lazy fetch and every
    transport disabled. Require no local fetch, no transport marker
    and a correct merge including the target content. With all required
    objects available after import, a failed merge fails this test.
    Git itself can launch a lazy fetch without going through a PATH
    stub for `git fetch`.
- [x] In the same red step update the existing test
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
- [x] In `scripts/arb/lib/init.sh`, retain the current branch creation,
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
- [x] Before the first new local write on the reused path, establish
  a merge-specific safe local Git invocation in `init.sh`. Retain
  the `gx` hook and fsmonitor overrides. Set `GIT_NO_LAZY_FETCH=1`
  and `GIT_ALLOW_PROTOCOL` to the empty string for these commands,
  including pack import, ref update, merge, conflict inspection and
  abort. The latter denies every transport even if the repo config
  sets `protocol.<name>.allow`. Keep the restrictions local to these
  operations; the existing trusted target fetch still uses `tgn`.
  Disable automatic maintenance/GC (`maintenance.auto=false`,
  `gc.auto=0`), submodule recursion (`submodule.recurse=false`,
  `fetch.recurseSubmodules=false`), replacement objects
  (`GIT_NO_REPLACE_OBJECTS=1`), rerere (`rerere.enabled=false`,
  `rerere.autoupdate=false`) and autostash (`merge.autostash=false`).
  Override `commit.gpgSign=false`,
  `merge.verifySignatures=false` and `branch.$BRANCH.mergeOptions=`
  with command-line config, and prevent config selecting an alternate
  default merge driver or renormalisation (`merge.default=text`,
  `merge.renormalize=false`). Use the normal Git merge strategy and
  explicit `--no-ff --no-edit --no-gpg-sign --no-stat` options.
  Use the same protections
  for merge abort; no external diff, textconv, filter or merge command
  may execute in reporting or restoring the conflicted state. Ignore
  system/global config and attributes for these new local operations
  (`GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`,
  `GIT_ATTR_NOSYSTEM=1` and `-c core.attributesFile=/dev/null`),
  as `tg` already does. Preserve 0194's
  optional identity setup and normal Git identity fallback when the
  record is unavailable (read only identity values before isolating
  config if needed). When init sets the trusted identity, ensure it
  takes precedence over included and worktree identity settings for
  the merge commit.

  Inspect the effective repo-local and worktree config from `$WORK`
  using Git's config reader with includes (including conditional
  includes) followed. Refuse before pack import or merge if any
  `filter.<name>.smudge`, `filter.<name>.clean`,
  `filter.<name>.process` or `merge.<name>.driver` command is defined,
  or the config cannot be inspected reliably. Read NUL-delimited keys
  with case-insensitive matching of section and variable names,
  without evaluating or printing command values; either scope and
  any included file can supply a definition. Refuse or neutralise
  other repo-configured commands these new operations could invoke;
  in particular refuse `core.alternateRefsCommand`. Use `--no-pager`
  and omit merge diffstats and external diff/textconv in diagnostics.
  A refusal uses `fail`,
  names the unsafe setting or inspection failure on stderr without
  echoing its value, and leaves the branch at its old head. Do not
  rewrite or temporarily remove doer config to pass this check.
  No-op and fresh-branch init keep their existing paths.
- [x] On the reused path bring the objects for the pinned target
  into the worktree from the trusted repository via local pack
  transfer (trusted `tg pack-objects --revs --stdout`, local
  safe Git `index-pack --stdin`). Stage the pack temporarily and check
  both commands separately before updating the local tracking ref.
  Use the pinned target revision and the known old work head to
  select the needed objects. Set `refs/remotes/origin/$TARGET` in the
  worktree to that verified commit for the merge, updating that exact
  ref without dereferencing a doer-controlled symbolic ref. Clean up
  the scratch pack on success and failure. All target network access stays in
  the existing trusted fetch; no fetch runs in the reused worktree
  or its clone, and the old tracking ref is never the authority for
  the target. Use the safe local invocation from the preceding step
  for pack import and ref update. Report Git or transfer errors
  through init's operational failure path with no JSON.
- [x] For both resume paths merge the pinned origin target in
  `$WORK` with `--no-ff` and `--no-edit`, using the full
  remote-tracking ref to avoid an ambiguous name. Redirect Git
  chatter to stderr. Use the safe invocation for merge, conflict
  inspection and abort on both resume paths, with all protections
  above. On failure, collect and report unmerged paths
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
- [x] Update the `init.sh` header and the init entry in
  `scripts/arb/README.md` to document both resume paths, trusted
  fetch, the no-op rule, conflict abort and exit 1, post-merge head
  and merge-base, the new boolean, and the reused merge's protection
  against doer-controlled config and refusal of unsafe command
  definitions. Run
  `bats --tap --filter '^resume merges the new target commits into the work branch$' tests/arb/init.bats`
  and require exactly its one passing result. Run
  `bats tests/arb/init.bats` and
  `shellcheck scripts/arb/lib/init.sh`. Leave the remaining suites
  to the gate nodes (0196); the changed suite must be green under
  decision 0143. Record baseline failures with a NOTE line,
  without changing baselines or waiving gates.
- [n/a] Before the task's implementation commit, run `make arb-samples`
  and include `samples/_lib/arb/init.sh` in the commit with
  `scripts/arb/lib/init.sh` (0206).
- [n/a] Verify `go test ./samples/ -run TestARBSamples_Root` passes
  before committing.

## Task 2. Decide and apply the resume merge in a neutral Git repository

- [x] Add `tests/arb/init.bats:carriage returns in attributes cannot resolve a conflict` and `tests/arb/init.bats:escaped attribute macros cannot resolve a conflict` before changing the script.
  Use a separate reused workspace for each fixture. Begin with the
  `conflicting_reuse` setup: the two commits change the same line of
  `conflict.txt` differently and the tracked attributes define the
  `appendonly` macro. In the first test write the bytes
  `conflict.txt\rappendonly\n` to the common Git directory's
  `info/attributes` with `printf`. In the second start with a committed
  quoted macro definition `"[attr]append\157nly" merge=union` and an
  `info/attributes` rule `conflict.txt appendonly`. Use literal octal
  escape text in the definition. In each fixture prove with Git's
  `check-attr merge -- conflict.txt` that Git actually selects `union`
  before init, and prove the same pair of commits conflicts without
  attributes in a disposable control repository. Require the real init
  invocation to fail at the conflict, including the target and path
  in stderr, and leave the old branch head and original work tree
  intact. Neither malformed-fixture rejection nor a generic safety
  refusal satisfies this test. Keep the hostile attribute files as
  written and require them byte-identical after init.
- [x] Add `tests/arb/init.bats:distinct byte paths do not collide during resume`.
  Use Bash byte strings such as `$'name\200.txt'` and
  `$'name\201.txt'`, both distinct Git paths but invalid UTF-8.
  Commit a target addition at one name and put an ignored untracked
  file at the other in the reused work tree. Require a real clean
  merge (`merged_ok` or its main-target equivalent), the exact target
  blob at its original byte name in the merge commit and work tree,
  and the other file's original bytes and untracked status. Assert
  paths by bytes, using quoted shell paths or checked NUL-delimited
  Git output, without decoding them to JSON strings. In an independent
  fixture use the identical byte name on both sides and require the
  overwrite failure with both HEAD and the untracked file preserved.
  Also exercise a file/directory prefix collision with these names.
- [x] Add `tests/arb/init.bats:rename configuration cannot resolve a directory conflict`.
  Use the directory rename and rename/rename fixtures from the existing
  suite. Prove in disposable Git controls that the neutral defaults
  report conflicts and the hostile rename settings can resolve or hide
  them. Cover `merge.directoryRenames=true`, `merge.renames=false` and
  `diff.renames=false` (without an explicit `merge.renames` setting) in
  independent cases, including a matching config include and per-worktree
  config. For a low `merge.renameLimit` include enough inexact renames
  on both sides to exceed the hostile limit and hide a conflict; pure
  exact renames alone do not exercise that limit.
  Require init to report the Git conflicts and preserve the old heads
  and files, as for the neutral controls.
- [x] Add `tests/arb/init.bats:ignored files cannot be overwritten during resume`.
  Use divergent tips with independent work-only and target-only
  commits, so this covers the ordinary two-parent merge as well as a
  separate fast-forward-possible case. In each create an ignored
  untracked file at the target's new path, and set hostile merge
  options including `--overwrite-ignore`. Prove with Git's
  `check-ignore` that the file is ignored before init, and that an
  ordinary non-neutral Git merge can overwrite an ignored file in a
  disposable control. Test each collision shape with the ignore rule
  in a worktree `.gitignore` (including an untracked one) and, in
  independent cases, in the common Git directory's `info/exclude`.
  Cover a file of the same name, a file obstructing a needed directory
  and a file under a directory replaced by a tracked file, including
  a directory with an existing tracked child. Cover both top-level
  and nested worktree ignore files. In particular the
  worktree ignore rule remains present even when Git uses a neutral
  Git directory. Include a control with an unrelated ignored file
  that survives a clean merge. In the collision cases Git's worktree
  update must report failure, naming the path, and init must retain
  the file bytes, ignore files, index and old head.
- [x] Add `tests/arb/init.bats:attribute macros cannot resolve a resume conflict`.
  Use independent conflicting fixtures selecting Git's built-in union
  merge through `info/attributes`, a macro defined in the tracked
  top-level `.gitattributes` and applied in `info/attributes`, and a
  modified or untracked worktree `.gitattributes` (including a nested
  file). Also exercise committed attributes selecting `merge=union`
  directly and through a macro in both resume paths. Git must report
  the same conflict with each hostile attribute source present as it
  does in the empty-attribute control. Check that the attributes
  themselves and any local edits survive the failure.
- [x] Add `tests/arb/init.bats:configured merge drivers cannot resolve a conflict`.
  Use a real executable fixture driver that records its invocation and
  returns success on a file whose same line was changed on both
  branches. Select it with Git attributes; confirm the selection and
  the driver's resolving behavior in a disposable control only.
  Install the driver definition in turn in local config, an included
  file, a conditional include and worktree config. Run the real init
  with each definition present, and require the ordinary Git conflict,
  unchanged old head, and no driver marker from init. Use separate
  clean merge cases with the same hostile settings to prove that a
  harmless setting alone does not count as a merge conflict.
- [x] In the same test commit, update the existing security and failure
  regressions for the new mechanism. Keep their exact test identities,
  including the old titles that refer to refusal or abort. Replace
  assertions specific to the old refusal lists with stronger functional
  assertions: real conflicts remain conflicts, clean merges succeed
  with the hostile settings present, no command marker is produced,
  hostile config and attributes are untouched (apart from the existing
  optional identity setup), and neither stdout nor stderr prints
  configured command values. In particular retain all local,
  included, conditional and worktree cases in `refused_case`, the
  info/attributes pattern, macro, unreadable-file and comment cases,
  and the hook command case. A malformed or unreadable attribute file
  outside the isolated repository cannot influence the merge. Preserve
  the existing assertions for the trusted fetch, identity, parent
  order, result tree, local edits, untracked and ignored paths,
  already-in-progress refusal, symbolic tracking ref, and pack/import/
  ref-update failures. Adapt `guarded_git` and its call assertions to
  require the neutral `merge-tree`, detached checkout, index update,
  pack import and ref publication to run with transport and lazy fetch disabled. For
  conflicts, require no merge or abort in the real work tree and no
  merge state to clean up there. Add a failure injection for the
  detached checkout and the work branch ref update after a clean neutral
  merge. Ensure each injected failure is reached, including a checkout
  that has already updated the index and files before reporting failure
  and a branch ref update failure after a successful checkout. Keep
  tracking-ref failure injection separate from the scratch HEAD setup
  and branch ref update. Assert the old symbolic HEAD and work branch
  ref, original index bytes, original unstaged file bytes and unrelated
  untracked files are intact and no scratch state remains. Exercise
  both overlapping and unrelated staged local changes that prevent
  an ordinary `--no-ff` merge, including an index entry already equal
  to the incoming result. Demonstrate the refusal with neutral Git in
  the fixture control and require init to preserve the staged blob
  and index. Keep the overlapping and unrelated unstaged edit tests.
  Exercise overlapping edits hidden by assume-unchanged and
  skip-worktree flags too.
  Every new conflict test runs init itself through `init_lib`, checks
  exit 1, empty stdout, the target and conflicting paths on stderr,
  old HEAD and work branch ref (and unchanged remote branch), no
  MERGE_HEAD or unmerged entries introduced and unchanged pre-init
  index and worktree content. Use independent workspaces and the
  existing local fixture origin; run no external network or server.
  Run the new and changed tests against the Task 1 implementation
  from `e3ca37e4` before production edits. Observe the failures at the CR and escaped macro conflict
  assertions and the distinct byte path success assertion; record
  which of the other regressions already pass. Run the new tests
  individually so one early failure cannot mask another. Commit the
  test changes and completed red step boxes before editing `init.sh`.
- [x] Replace the merge decision in `scripts/arb/lib/init.sh` on both
  resume paths with `git merge-tree --write-tree` in a newly created
  private scratch repository. Create it at an init-owned temporary
  location outside the doer's work tree, with an empty template, clean
  Git configuration and no checkout. Copy only the objects for the
  pinned old and target commit histories using checked Git pack/import
  commands; on reuse their authority is the existing trusted fetch
  repository, and on fresh resume the newly created clone. Verify
  the two commit ids and their merge-base inside the scratch repo.
  Use a scoped clean Git environment with explicit repository, object
  and index locations and without inherited Git config injection,
  attribute-source, index, object, alternate, namespace, graft or
  replace overrides. Disable system and global config and attributes,
  hooks, fsmonitor, lazy fetch and every transport, signing, maintenance,
  submodule recursion, rerere and autostash as in the earlier security
  requirements. Set `GIT_ATTR_SOURCE` to the scratch repo's actual
  empty tree object (created by Git) and require empty system/global
  and info attribute sources. Neither the work tree nor a committed
  `.gitattributes` can then select a merge driver, macro, encoding or
  filter. Do not use a doer-controlled index, config, config include,
  Git directory or attribute file in this merge decision. Pin the
  normal `ort` rename handling (`merge.renames=true`, the Git default
  rename limit, `merge.directoryRenames=conflict`), with ordinary text
  merging and no strategy options or renormalisation. No custom driver
  definitions exist in this repository. If the isolation or the
  requested Git functionality is unavailable, fail before publication.
  A fresh repository and empty attribute tree exclude the whole classes
  of settings, including includes, macros, Git's CR and C-quoted
  attribute syntax and future config keys; no parser or denylist in
  init has to recognise them.
- [x] Run that neutral merge on the two pinned commit ids, with Git's
  own status as the sole content-conflict verdict. Capture the result
  and diagnostics separately, with no pipeline that loses Git's exit
  status. An exit other than zero is a failure, including a result
  tree accompanied by conflict status. Name the target and Git's
  reported conflict paths on stderr, exit 1 with empty stdout, and
  leave the real branch, index and work tree untouched. Preserve the
  pre-existing merge-in-progress check. Only for exit zero use the
  resulting verified tree to make an unsigned merge commit with exactly
  the saved work and fetched target commits as its ordered parents.
  Use the existing trusted work-tree identity when set and otherwise
  the earlier identity fallback. Obtain identity values through Git's
  identity/config reader only, pass them as data to the scratch repo,
  and never copy the original config or let identity values affect
  merge options. Keep the optional clone-local identity setup in
  `set_identity` from 0194.
- [x] Publish exactly that checked tree and commit, with no second merge
  in the doer's repository. Use Git's
  `checkout --no-overwrite-ignore --detach <merge commit>`
  in a clean Git directory whose own detached HEAD initially points
  at the pinned old work commit. Bind the real work tree and its
  per-worktree index explicitly through `GIT_WORK_TREE` and
  `GIT_INDEX_FILE`, and read the verified objects from the scratch
  store. The checkout moves only the clean Git directory's HEAD.
  the real symbolic HEAD and branch ref remain at the old head until
  the separately checked ref publication. No forced checkout, pathspec,
  or submodule recursion. Keep the same empty attribute source and
  isolated config used for the merge decision. Git's checkout with
  `--no-overwrite-ignore` refuses to overwrite ignored as well as
  ordinary untracked files, even when the ignore rule is in the actual
  worktree. Git 2.53.0 was checked with this metadata arrangement for
  all three file and directory collision shapes, using both worktree
  `.gitignore` and `info/exclude` rules. Checkout exited 1 and
  preserved the file bytes, index and real HEAD in every case.
  It succeeded with an unrelated ignored file and with distinct
  invalid-UTF-8 byte paths. The three collision shapes, an existing
  tracked directory with an ignored child and a nested ignore rule
  were also checked with a linked worktree, a separate object store
  and a two-parent merge commit. Reproduce these controls with the
  actual publication bindings in the tests. Git's two-tree checkout
  checks paths byte-for-byte, replacing init's path-collision checker.
  A `read-tree -m -u` dry run is insufficient because
  `read-tree` can overwrite files ignored by a worktree `.gitignore`.

  Require the actual index to have no staged changes against the
  pinned old commit before publication, as the ordinary `ort`
  `--no-ff` merge requires in these resume cases. Use Git's
  `diff-index --cached --quiet <old commit> --` for the check,
  and Git's own staged-path diagnostics on refusal. Distinguish a
  changed index from an inspection failure. Preserve unrelated
  unstaged edits and fail when checkout would overwrite an unstaged
  edit. Save the real index before any refresh or flag change.
  Compare and refresh using neutral Git with the actual affected
  content, so assume-unchanged, skip-worktree, sparse checkout or
  fsmonitor cannot conceal an edit that would be overwritten.
  Keep the merge decision independent of the index. Use Git's
  quoted diagnostics or byte-safe NUL-delimited paths for reporting
  and backups, without jq, Unicode decoding or newline-delimited
  path comparison. Checkout has no dry-run mode. Prepare the
  restoration data before running it and check its status directly.
  An unsuccessful checkout is an init failure and never authorizes
  publication of the merge commit.

  Carry the scratch isolation through publication, including object
  import, worktree/index update and tracking and branch ref updates.
  Use a separate clean Git metadata view for local publication with
  explicit bindings only to the needed metadata destinations. In the
  ordinary files-ref layout, use `GIT_OBJECT_DIRECTORY` for verified
  pack import, the actual per-worktree `GIT_INDEX_FILE` for the index
  update and a validated binding of the common `refs/` directory and
  packed refs to the clean Git directory for `update-ref`. Read the
  verified tree objects from the scratch store during the worktree
  update. Keep the clean view's own config, attribute sources, HEAD
  and hook directory separate. Never bind the whole original Git
  directory or replace its metadata wholesale.
  Resolve and validate the actual common Git directory and per-worktree
  metadata, preserving the ordinary linked-worktree and standalone
  resume paths. Keep Git's locking and expected-old-value checks at
  the real destinations. Do not copy or temporarily edit doer config
  or attributes and do not follow a symbolic tracking ref to another
  branch. If the metadata cannot be bound safely, fail before writing
  the branch. Import the complete verified objects and update the
  pinned tracking ref without dereferencing it. Check the expected
  work branch and old HEAD before applying. Save the pre-checkout
  index and affected worktree paths, including original file bytes,
  modes, symlinks, directories and absence of paths, in private
  restoration data. Use Git's NUL-delimited old-to-result changed
  paths for the backup, accounting for directory prefixes and any
  contents of a directory affected by a file/directory transition.
  Back up and restore paths without following worktree symlinks
  outside their original locations. This backup is for restoration.
  Git checkout alone makes the
  overwrite-safety decision. Keep the real index and affected
  paths unchanged until the backup is complete. Publish the work
  branch ref with the saved old head as its compare-and-swap value
  only after the isolated checkout succeeds and its private HEAD
  and index tree match the verified merge commit. Confirm the
  real HEAD is still the expected symbolic work branch before
  publishing. Check the worktree result, commit tree and exact
  parents. On any checkout, index validation or ref publication
  failure restore any index and worktree changes made by init,
  including changes left by a partially completed checkout, and
  leave the old head in place. Never force checkout or reset to
  recover, or discard unrelated local edits. If post-publication
  verification fails, restore the old ref using an expected value
  of only this invocation's merge commit, and restore the saved
  index and paths. Check restoration failures and report them
  explicitly. Ensure the scratch state is cleaned on success and
  failure.
  On reuse confirm the published head and merge-base via `arb_sync`
  and the original pinned target in the trusted repo, without another
  target fetch. Report the existing JSON with the actual `head_sha`,
  `base_sha` and boolean `merged_target` only after success; keep both
  fresh-branch and already-up-to-date paths as in Task 1.
- [x] Remove `refuse_unsafe`, `refuse_macros`, `refuse_overwrite`, the
  jq path-comparison code and the old `mg`/`merge_origin` in-place
  merge and abort handling that the neutral repository replaces.
  Retain any still-needed safe non-merge operations and validation,
  with the same trust boundary. Update the header and the resume
  section in `scripts/arb/README.md` to describe the isolation,
  byte-safe worktree update, failure path and unchanged JSON contract.
  Run all new regressions separately, then the original root
  `tests/arb/init.bats:resume merges the new target commits into the work branch`
  alone with
  `bats --tap --filter '^resume merges the new target commits into the work branch$' tests/arb/init.bats`
  and require exactly one passing result. Run `bats tests/arb/init.bats`
  and `shellcheck scripts/arb/lib/init.sh`; both must be green. The
  remaining gate suites run in the gate nodes under 0196 and 0143.
- [n/a] Before the task's implementation commit, run `make arb-samples`
  and include `samples/_lib/arb/init.sh` in the commit with
  `scripts/arb/lib/init.sh` (0206).
- [n/a] Verify `go test ./samples/ -run TestARBSamples_Root` passes
  before committing.

## Task 3. Decide the merge before publishing it with Git alone

- [x] Add the failing tests below to `tests/arb/init.bats` before changing
  the script. Use the reviewed suite's local origin, `init_lib`,
  `stale_reuse`, `conflicting_reuse`, `state`, `guarded_git`,
  `write_identity` and delegating stubs. Use independent fixtures for
  each case. Every failure must exit 1 with empty stdout and stderr
  explaining the reason for the decision request. Snapshot actual HEAD
  (including its symbolic or detached state), branch and tracking refs,
  index bytes, worktree paths and contents before the invocation. Use
  read-only Git inspection or disable optional index writes in assertions.
  Compare remote refs too. The names below are the exact Bats titles.
  - `dirty work tree halts init without changes`: with an advanced
    target, exercise unstaged edits, staged edits, unrelated ordinary
    untracked files (including nested ones) and edits that do not overlap
    the target. Include dirty cases when the target is already an
    ancestor of HEAD and when the existing worktree is on a different
    branch (the old replacement path would delete it). Prove nonempty
    porcelain status before init. Require the dirty diagnostic, unchanged
    snapshots including clone config, no target fetch, merge-tree,
    checkout or branch update, and no replacement of the source clone
    or worktree. Set a valid trusted identity different from the saved
    local one to detect any premature config write.
  - `conflict halts with branch and work tree untouched`: use the
    existing divergent same-line conflict fixture, with a clean index
    and worktree and an advanced target. Require a real neutral
    merge-tree conflict, naming target and paths, no commit-tree, no
    checkout or publication, unchanged HEAD, branch, tracking refs,
    index and worktree, without MERGE_HEAD or unmerged entries. Change
    the valid trusted identity record after initial setup and snapshot
    clone config to prove even identity setup waits for a clean verdict.
    Cover fresh-clone resume too, checking the checked-out tree is
    exactly the original work commit and origin is unchanged.
  - `clean merge checks out detached before moving the branch`: for
    reused linked worktrees and a fresh-clone resume, check both parents
    in order, actual attached HEAD and branch ref, index and checked-out
    bytes, clean status, post-merge JSON and configured identity. Cover
    divergent and fast-forward-possible merges and file/directory and
    symlink transitions, checking that a symlink referent outside the
    worktree remains intact. A delegating Git stub inspects the actual
    worktree (clearing the delegated command's scratch Git bindings
    for these observations) after detached checkout and before the
    work branch `update-ref`: HEAD must be detached at the new commit,
    index and files must match it, and the branch must still point at
    the old head. Assert the update-ref arguments include that old head.
    At reattachment assert the ref is already at the detached commit;
    no second checkout or file update is made. Require the observations
    to have been reached and use real checkout and ref operations.
    Re-run init and require the same head with false `merged_target`.
  - `branch update race leaves head detached and halts next init`:
    immediately before the actual branch update-ref call, after verifying
    that real HEAD is detached at the merge commit, use real Git to
    advance the work branch to a different fixture commit, without
    touching HEAD, index or files. Delegate the original update-ref
    unchanged. Require it to fail with an expected-old-value mismatch
    (the race changed the actual ref). Require the racing ref to remain
    at that commit, HEAD detached at the verified merge commit and its
    index and files checked out. Check no undo, forced ref reset,
    reattach or further checkout runs. Remove the racing stub and
    invoke init again with the same workspace; require a detached-HEAD
    diagnostic, unchanged snapshots including clone config, and no
    clone, replacement, fetch, merge or publication.
  - `detached head halts init before reuse or replacement`: initialize a
    linked worktree, check out its current commit detached with real
    Git, leave its files clean, and run init with the original request.
    Cover both an up-to-date and stale target, and the standalone
    worktree layout. Require preservation of detached HEAD, named
    branch, index, files, source clone and config, with no fetch, clone
    or merge.
  - `missing work tree identity halts the merge`: on each resume path
    arrange a clean merge requiring a commit, no valid trusted identity
    record and no configured clone/worktree identity. Disable global
    and system config and clear identity overrides. In separate cases
    supply author/committer environment overrides or global identity but
    no work-tree identity. Neither guessed nor inherited identity can
    make the merge pass. Require an identity diagnostic, no checkout or
    branch publication and unchanged old HEAD, branch, index and files.
    Exercise the existing `set_identity` write failure with no local
    identity too. A control with an explicitly configured work-tree
    identity and no trusted record must merge with that identity.
- [x] In the same red test commit retain all existing test identities
  except the rollback-only blocks explicitly authorized below. Adapt
  the existing mixed tests to records 0204 and 0205 as follows.
  - Keep the original root `tests/arb/init.bats:resume merges the new target commits into the work branch`
    in its one plain block with the entry path in its body. Keep fresh,
    no-op, trusted-fetch, identity setup and containment, standalone,
    merge-in-progress, no-common-history and metadata safety tests.
    Supply a configured identity fixture in cases that actually need a
    merge commit; retain optional identity setup on fresh branches and
    no-op resumes. Add hostile author/committer environment overrides
    to a trusted-identity merge and assert both commit identities.
  - Keep the attribute, config, rename, merge-driver, filter, hook and
    promisor cases from Task 2, including `refused_case`, actual Git
    controls, CR attributes, escaped macros, direct and macro-selected
    union, includes and conditional includes, worktree config, rename
    limits and both resume paths. For clean conflicting fixtures require
    the actual neutral Git conflict with path diagnostics. A dirty or
    generic safety refusal cannot satisfy these cases. For modified and
    untracked `.gitattributes` (including nested files) require dirty
    refusal and byte preservation, and exercise the hostile selection
    on clean committed fixtures or an ignored untracked attribute file
    too, so the neutral merge verdict itself is tested. Keep clean
    merge controls with hostile settings and no command marker. Retain
    assertions that config/attribute contents are unchanged and command
    values are not printed. Extend `guarded_git` call checks to cover
    status, commit-tree, detached checkout, object import, tracking
    and branch ref updates and reattachment under the neutral
    restrictions. No in-place merge or abort is allowed.
  - Keep `local edits the merge would overwrite fail init and are kept`,
    `an untracked file the target adds fails init and is kept` and
    `unrelated local edits survive a successful merge` with their exact
    existing titles. Under 0204 the last test now requires refusal of
    unrelated edits and untracked files, retaining their contents and
    old HEAD and index. Preserve staged (including staged-same and
    staged-unrelated), assume-unchanged and skip-worktree cases and
    assert refusal before publication. Keep all byte-path and ignored-file
    collision tests and controls, including names consisting of newlines,
    invalid UTF-8, same-name and file/directory prefix collisions, tracked
    directory children, nested and top-level worktree ignore rules and
    common `info/exclude`. The required porcelain status excludes
    already ignored paths. Retain checkout overwrite protection for
    these paths, including successful controls with an unrelated ignored
    file or distinct byte paths. Require collision fixtures to be clean
    by the porcelain check and reach the Git checkout refusal, with
    original bytes and refs intact.
  - In `a failing pack, import or ref update exits 1 without moving the branch`
    keep pack, import and tracking-ref failure cases. A tracking-ref
    failure after checkout must leave HEAD detached with the work branch
    and tracking ref unchanged, and the next init must refuse. Remove the
    subcases that assert rollback after checkout or branch update,
    including blind and stuck ref restore cases. Exercise real checkout
    refusal before HEAD moves, and failed reattachment after successful
    detached checkout and branch update. For the latter require branch
    at the merge, detached HEAD at the same commit, matching index and
    files and next init halting before any changes. Verify each injected
    failure is reached. Exercise interruption after checkout or ref
    update, with the branch left at the old head if checkout failed,
    and require the next init to refuse dirty or detached state. In
    `a failing git or scratch directory exits 1 and changes nothing`
    retain failures of merge-tree (including output containing a tree
    with a nonzero exit), commit-tree, scratch init, empty-tree creation
    and mktemp. Adapt the index-inspection failure to the status/check
    path and drop the diff-tree changed-path failure specific to backup.
    Keep the successful symbolic tracking-ref replacement and standalone
    merge tests. Keep verification failure coverage by injecting a
    failed read-back while still detached and requiring failure and the
    next init refusal. Continue checking scratch cleanup on normal exit
    and failure. The new clean-merge test retains successful directory
    and link transition coverage of the old restoration fixture.
- [x] Run each new and changed test independently against the reviewed
  `fa871c33` script before modifying production code. Observe red at
  dirty and detached refusals, actual detachment and CAS publication,
  conflict with premature identity write, and missing configured
  identity (including attempted identity bypass). Record assertions
  already passing and the missing behavior for each red result. Commit
  the tests and completed red steps before editing `init.sh`.
- [x] ARB-ALLOW delete-test tests/arb/init.bats:a removal that fails during rollback does not stop the restore
- [x] ARB-ALLOW delete-test tests/arb/init.bats:a failed publication never writes through a restored symbolic link
- [x] ARB-ALLOW delete-test tests/arb/init.bats:a failed publication restores directories, files, links and modes
- [x] ARB-ALLOW delete-test tests/arb/init.bats:a signal during publication leaves the branch, index and tree as before
- [x] ARB-ALLOW delete-test tests/arb/init.bats:a merge that cannot be verified after publication is taken back
- [x] Delete exactly the five rollback-only tests authorized above and
  their now-unused helpers under 0204. Tick the allowance steps on
  deletion. Retain the security, dirty-path, ignored-path and failure
  coverage specified above and all other test names. No skips or time
  limit changes.
- [x] In `scripts/arb/lib/init.sh`, check any existing Git worktree at
  `$WORK` immediately after input validation and before `reusable`,
  trusted sync/fetch, identity setup, cleanup, replacement or clone.
  Detached HEAD is a refusal even if the remote or branch would make
  `reusable` false. Check symbolic HEAD and inspect cleanliness using
  `git status --porcelain --untracked-files=all`; require successful
  exit and empty output, failing closed on inspection failure. Repeat
  the check for a freshly checked-out resumed branch and immediately
  before publication. Preserve ordinary non-repository leftover
  replacement. Inspect read-only with `GIT_OPTIONAL_LOCKS=0`, the
  neutral environment and safe metadata inspection from Task 2. Bind a
  clean metadata view to the actual HEAD, index, objects and worktree
  so no repo/worktree config or attributes, filter, fsmonitor, hook or
  transport can influence the check. Retain worktree `.gitignore` and
  common `info/exclude` as ignore-rule data. Use Git's own content
  comparison through a private index for additional checks against
  flags or stat data that hide edits, and compare the actual staged
  entries to the old HEAD. Assume-unchanged, skip-worktree, sparse
  checkout and stale stat data cannot conceal an edited file. The real
  index must remain unchanged on refusal. Keep merge-in-progress
  refusal. Preserve the earlier read-only no-op resume and identity
  containment cases, including external metadata that is only read;
  validate actual write destinations before publication. No worktree
  files, branch or tracking refs, or clone config change on dirty or
  detached refusal, even when no merge was required.
- [x] Keep Task 2's neutral scratch merge: pinned old work head and
  fetched target, complete verified histories, checked pack/import,
  private scratch repository outside the worktree, empty template,
  empty attribute tree, default `ort` rename behavior and scoped clean
  Git environment. Preserve trusted fetch and no-op rules. Capture
  `git merge-tree --write-tree` status and output separately; only
  exit zero with a verified result tree is clean. Report the target and
  Git's conflict paths on failure, using the existing failure path,
  leaving actual HEAD, branch, index, tracking refs and worktree
  untouched. Do not import result objects, set clone identity or change
  local refs before the verdict. Fresh clone creation and trusted fetch
  on reuse retain their existing roles. On an already-current target
  or fresh branch keep optional identity setup. On a clean result apply
  the existing validated 0194 identity setup, then require a configured
  work-tree name and email. Read identity values only through Git's
  config reader, preferring the identity from the trusted record when
  set; the original standalone or clone-local configured identity
  remains valid when no trusted identity is set. No global/system,
  environment or guessed identity may satisfy the check or override
  the work-tree author and committer. Supply those values as data to
  neutral `git commit-tree` with `user.useConfigOnly=true`, unsigned,
  using the verified tree, old head as first parent and pinned target
  as second parent. Fail on absent identity or commit failure. Verify
  the resulting commit tree and exact ordered parents before publication.
  Never print identity values.
- [x] Replace publication and recovery with the Git-only ordering of
  0205. Carry Task 2's isolated Git metadata view and disabled lazy
  fetch/transports through inspection, object import, checkout, ref
  updates and reattachment. Resolve and validate the actual common and
  per-worktree Git directories and every write destination, now
  including the real per-worktree HEAD, lock and reflog destinations.
  Keep standalone and linked worktrees. Use a clean common metadata
  view with explicit bindings to the actual per-worktree HEAD and
  index for checkout (Git supports `GIT_COMMON_DIR`, `GIT_DIR`,
  `GIT_INDEX_FILE`, `GIT_WORK_TREE` and `GIT_OBJECT_DIRECTORY` bindings).
  Ensure the neutral config and attribute sources still apply and no
  worktree-specific config is loaded. Do not bind the whole original
  common Git directory, edit its config or detach only a scratch HEAD.
  Keep Git's own locking at real destinations. Fail before publication
  if safe bindings cannot be established.
  - Import complete verified merge objects into the worktree's object
    store. Recheck that actual HEAD is attached to the expected plain
    branch, the branch points at the pinned old head and the worktree
    is clean before changing HEAD, index or files.
  - Run `git checkout --no-overwrite-ignore --detach <merge commit>`
    into the real worktree and index, using the neutral setup with no
    force, pathspec or submodule recursion. Check its status directly.
    A Git refusal leaves the branch at its old head, with ordinary
    overwrite collisions preserving the original files and index.
    On an operational failure or interruption leave Git's state as it
    is and halt; the next invocation checks for detached or dirty state.
    Verify actual HEAD is detached at the merge and the index and
    worktree agree with it before moving the branch. Git makes the
    overwrite-safety decision byte-for-byte, including ignored paths.
    No hand-written path walker, backup or restoration is needed.
  - After successful checkout and verification, retain the checked,
    non-dereferencing update of the pinned tracking ref on reuse. This
    local bookkeeping waits for successful checkout so a checkout
    refusal moves no ref. If the tracking update fails, halt with HEAD
    still detached and the work branch at the old head. Then run
    `git update-ref --no-deref refs/heads/<branch> <merge commit> <old head>`
    against the actual branch ref with Git's expected-old-value check.
    Check status and never retry with a fresh expected value. If the
    update fails, halt with the reason, leave actual HEAD detached at
    the merge commit with its tree checked out, and leave the ref as
    Git reports it. Never move a ref back or reattach after failure.
    Verify actual HEAD, branch and merge-base before reattaching,
    including `arb_sync` on reuse against the already pinned target
    (no second target fetch); a verification failure halts while
    HEAD is detached.
  - Use Git's `symbolic-ref` to reattach actual HEAD to the now
    published branch, whose tree is the same. No second checkout,
    index rewrite or file change. Check reattachment status and verify
    actual HEAD is symbolic to the expected branch at the merge commit.
    On failure report the error, leaving Git's state for the next
    invocation. Emit the existing JSON only after success, with `merged_target: true`,
    actual merged `head_sha` and `base_sha` equal to the pinned target.
    The next invocation catches dirty or detached state before it can
    mistake the branch for a completed merge or replace the checkout.
- [x] Remove `BACKUP`, `LINKED`, `REMOVE`, `RESTORE`, `CHMOD`, `PRESENT`,
  `restore`, `take_back`, `undo`, `recover`, `PENDING`, backup-specific
  changed-path/index restoration code and rollback traps. Keep private
  scratch cleanup (only scratch paths, never the bound real metadata)
  and still-needed neutral Git helpers. Do not keep
  any pending record, rollback path, manual restoration copies or
  forced reset. Update the `init.sh` header and `scripts/arb/README.md`
  to document unconditional dirty/detached refusal, neutral merge
  verdict, configured identity requirement for merge commits, detached
  checkout, expected-old-value ref update and reattachment, exit 1
  decision path, next-run refusal and existing success JSON. Remove
  promises of preserving unrelated uncommitted edits through success
  and restoring partial publication.
- [x] Run the new tests individually and the original root alone with
  `bats --tap --filter '^resume merges the new target commits into the work branch$' tests/arb/init.bats`.
  Require its single passing result, `bats tests/arb/init.bats` and
  `shellcheck scripts/arb/lib/init.sh` green. The remaining gates run
  in the gate nodes (0196); the changed suite must pass under 0143.
  Verify only scoped paths changed and tick every completed step.
- [ ] Before the task's implementation commit, run `make arb-samples`
  and include `samples/_lib/arb/init.sh` in the commit with
  `scripts/arb/lib/init.sh` (0206).
- [ ] Verify `go test ./samples/ -run TestARBSamples_Root` passes
  before committing.

NOTE: After this slice, item 6 of `scripts/arb/RESIDUAL-RISKS.md` needs
to describe the protected local merge operations. That document is
outside the fixed scope of this slice.
