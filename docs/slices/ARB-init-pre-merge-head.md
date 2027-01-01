---
slice: ARB-init-pre-merge-head
title: Report the work branch head before init merges its target
depends_on: []
root_test: tests/arb/init.bats:resume merges the new target commits into the work branch
entry_point: scripts/arb/lib/init.sh
scope_paths: [scripts/arb/lib/init.sh, samples/_lib/arb/init.sh, tests/arb/init.bats, docs/slices/ARB-init-pre-merge-head.md]
produces: []
consumes: []
---

# ARB-init-pre-merge-head

Target main. The resume merge from [0201](../decisions/0201-a-resumed-slice-merges-its-target-on-init.md),
[0204](../decisions/0204-resume-merge-uses-git-alone-with-no-rollback.md)
and [0205](../decisions/0205-init-checks-out-detached-before-moving-the-branch.md)
is already on the base. ARB-review's `head-expected` conditional accepts
an empty `expected_head` or a match with `init.head_sha`. When init catches
up a resumed branch, `head_sha` becomes the merge commit, so a review of
the caller's published pre-merge head ends `head_mismatch` before judging.
This occurred twice on 2027-01-01.

Add `pre_merge_head` to init's successful stdout JSON as a string containing
the full work branch commit ID found before any merge by this invocation.
This is the old remote work branch head on a fresh-clone resume and the
actual local worktree head on reuse. When `merged_target` is false, including
a fresh branch cut from the target, `pre_merge_head` equals `head_sha`.
Keep `head_sha` as the actual post-init head and `base_sha` as the merge-base
with the fetched target. All existing fields, merge and failure behaviour
remain as shipped.

Once the library is live, the orchestrator will manually add a condition
`init.pre_merge_head eq {{expected_head}} -> ok` to ARB-review's
`head-expected` node. The manifest edit and live library deployment are
outside this slice. The new field is available through the existing init
script entry point (decisions 0116 and 0120). The outer gates run from the
trusted target library (0096).

The scope is R2 under `risk.sh`, with zero R3 areas. Record
[0206](../decisions/0206-a-generated-lib-copy-takes-its-source-rating.md)
pairs `samples/_lib/arb/init.sh` with its R2 tooling source when both
are changed together. The generated copy and source land in the same task.

## Task 1. Emit pre_merge_head on every successful init

- [ ] Extend the existing root test `tests/arb/init.bats:resume merges the new target commits into the work branch`
  in its single plain `@test` block with the same title and closing brace
  at column zero. Keep the existing divergent, non-conflicting local seed
  and bare origin fixture, saved branch head `old`, target tip `tip`, and
  trusted identity setup. Keep the direct invocation in the test body,
  `run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"`.
  Retain the success, single JSON object, resume flags, true `merged_target`,
  two ordered parents, merged content, `base_sha` and actual post-merge
  `head_sha` assertions. Require `pre_merge_head` to have JSON type string,
  equal `old`, and differ from the actual merge commit `head`.
  In the same red step, extend these existing tests in `tests/arb/init.bats`,
  retaining all their checks:
  - `a reused worktree merges the target from the trusted fetch`: following
    the first `merged_ok` call, require string `pre_merge_head` equal to
    the independently saved `OLD` and distinct from `head_sha`. After the
    subsequent no-op resume require `pre_merge_head` equal to the saved
    merged head and `head_sha`.
  - `resume with nothing new on the target makes no merge commit`: on both
    fresh-clone resume and reuse iterations require string `pre_merge_head`
    equal to `old` and `head_sha`, with `merged_target` still false.
  - `new branch arb/<slug> cut from the target tip`: require string
    `pre_merge_head` equal to `MAIN1` and `head_sha`, with `resumed` and
    `merged_target` both false.
  - `an existing worktree on the branch is reused with its local commits`:
    require string `pre_merge_head` equal to the saved unpushed local
    `head` and `head_sha`, with `merged_target` false.
  Run each extended test alone with `bats --tap --filter` and its exact
  anchored title against the unchanged script. Observe each failing at
  the missing field assertion before editing the script. Keep all existing
  tests and their timeouts.
- [ ] In `scripts/arb/lib/init.sh`, reuse the existing `PRE_HEAD="$HEAD_SHA"`
  assignment where both init paths converge, before the conditional call
  to `merge_target`. Pass `PRE_HEAD` to the final `jq -n` as a string via
  `--arg` and add `pre_merge_head` to that JSON object. Document it next to
  `merged_target` in the stdout header field list and explanation. Preserve
  the trusted head calculation, merge decision, publication order,
  post-merge head and base calculations, identity handling, and all exit
  codes and stderr/empty-stdout failure paths. The additional field uses
  the pinned pre-merge commit already held by init; it needs no Git call,
  additional input, or persistent record.
- [ ] Run `bats --tap --filter '^resume merges the new target commits into the work branch$' tests/arb/init.bats`
  and require exactly one passing result. Run `bats tests/arb/init.bats`
  and `shellcheck scripts/arb/lib/init.sh`; require both green (0143).
  Record any baseline failure with a `NOTE:` line and preserve the
  existing tests, baselines and gate requirements.
- [ ] Run `make arb-samples` from the repository root. Require the only
  generated diff to be `samples/_lib/arb/init.sh` and require
  `cmp scripts/arb/lib/init.sh samples/_lib/arb/init.sh` to succeed. Run
  `go test ./samples -run '^TestARBSamples_Root/drift$' -count=1` and
  require a pass. Commit the regenerated copy with its source under 0206.
- [ ] Tick the completed plan steps and commit the task green. Verify
  that the task's committed diff is confined to the four declared
  scope paths. Leave whole-repository and race suites to the normal
  gate nodes (0196); require the normal ARB-slice gates, including wiring,
  and R2 review to pass.
