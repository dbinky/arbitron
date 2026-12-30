---
slice: RISK-generated-lib-copy
title: A generated ARB library copy takes its source rating
root_test: tests/arb/risk.bats:a generated lib copy changed with its source takes the source rating
entry_point: scripts/arb/lib/risk.sh
scope_paths: [scripts/arb/lib/risk.sh, samples/_lib/arb/risk.sh, tests/arb/risk.bats, docs/slices/RISK-generated-lib-copy.md]
depends_on: []
produces: []
consumes: []
---

# RISK-generated-lib-copy

Implement [record 0206](../decisions/0206-a-generated-lib-copy-takes-its-source-rating.md)
(DR-095 1A) on main, after METHOD-S4-arb-samples already on the base.
`internal/arbgen` generates the bundled library from `scripts/arb/lib/`
under `samples/_lib/arb/`. The existing drift check in
`samples:TestARBSamples_Root` enforces byte equality (0087). The current
risk table gives the generated copy the same R3 shared-lib classification
as hand-edited shared-library files, even when its source changes with it.

The exception uses the source's area and tier, as settled by record 0206's
clarification. Under the existing table, `scripts/arb/lib/` is R2 tooling.
Keep the copy path in the report and count it in the source's area. Keep
the existing area table, JSON shapes, input validation, ordering,
deduplication, tier aggregation and tier dials, including the R2 canary
rule for changed sample paths.

This slice itself is R3 under the trusted target's old rule, with one R3
area (`shared-lib`), the R3 requirement for two judges from families
other than the author's, and the owner's approval as specified in 0206. The outer gates use the trusted target scripts (0096).
The Bats root executes the branch script (0116, 0120). After merge and the
normal library sync, the queued gate-script slices get separate plan
revisions to include their generated copies and regeneration steps.

## Task 1. Classify generated copies with their accompanying sources

- [x] Write the failing root test `tests/arb/risk.bats:a generated lib copy changed with its source takes the source rating`.
  Use `mkrepo` and `commit_file` to seed both `scripts/arb/lib/risk.sh`
  and `samples/_lib/arb/risk.sh` in a fixture repo with equal contents.
  Save its base commit, change both files to equal new contents and commit
  them. In the one plain `@test` block with the exact title and closing
  brace at column zero, drive diff mode on stdin with the fixture's
  `work_dir` and `base_sha` in JSON built with `jq -nc` as `input`, using
  the real branch script in the body via
  `run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$input" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/risk.sh"`.
  Assert exit 0 and exactly one stdout JSON object. Require precisely the
  two sorted path records, with the source `tooling R2` and the copy's
  area and tier equal to the source's. Require exactly one area record,
  `{"area":"tooling","tier":"R2","paths":2}`. Require
  overall R2, `r3_areas: 0`, empty `r3_area_names`,
  `dials.owner_approval: false` and empty `dials.owner_approval_areas`.
  Check the other existing R2 dials, including canary true.
  Run the named root alone and observe the old shared-lib classification
  fail these assertions before touching the script.
- [x] Add `a generated lib copy alone keeps shared lib approval` using
  a fixture repo with source and copy at base but only the copy changed
  at head. Assert R3 shared-lib for the copy, one R3 area named shared-lib,
  owner approval true and exactly shared-lib in approval areas. Repeat
  in path mode using only the copy path. This guards against using a
  source's existence at base or head as evidence of a source change.
- [x] Add `path mode pairs generated copies by their full relative path`.
  Use `risk_paths` with a nested source and copy, a leading `./`, duplicate
  paths and the copy before the source. Assert sorted unique path records
  and the same paired tier, areas, counts and approval fields as the root.
  Add an invocation with the pair and a changed migration; require the
  same paired classification and overall R3 with only db-schema in the
  R3 and owner-approval area lists. Add
  `an unrelated source does not lower a generated copy rating` with a
  copy and a different source with the same basename in another directory,
  and with a source whose name merely starts with the expected source
  path. Require shared-lib R3 and owner approval in each case. Check a
  mixed change with a genuine pair and an unmatched copy, requiring the
  paired classification (two tooling R2 paths) and shared-lib R3 for
  the unmatched copy, with exactly shared-lib in the R3 and owner-approval
  area lists, one R3 area and owner approval true.
- [x] Add `scope mode pairs a generated copy with its source scope`.
  Exercise `risk_scope` with the exact copy and source entries in both
  orders and with a leading `./` on the source. Require R2, zero R3 areas
  and empty R3 names, the source's per-entry area tooling R2 and the copy's
  per-entry area and tier equal to the source's, with exactly one tooling
  R2 area in the aggregate. Repeat with a nested copy and a covering
  source directory entry, both with and without its trailing slash. Also
  send scope and files JSON through stdin as slice-check does, including
  the existing source and copy files in `files`, with the same assertions.
- [x] Add `scope mode keeps unpaired generated copies at shared lib risk`.
  Require the copy-only scope to retain shared-lib R3 and one R3 area
  named shared-lib, even when `files` lists the matching source outside
  the scope. Repeat with a non-covering sibling source directory, with
  a source directory whose name is only a partial segment match, and
  with an exact source entry for only a different file. Check a scope
  containing a valid pair and a second unmatched copy and require the
  paired entries to share tooling R2, with shared-lib as the sole R3 area
  for the unmatched copy. For an exact copy file, a source scope
  consisting only of the mapped filename with a trailing slash reaches
  possible descendants and must leave the copy R3. Check a broad
  `samples/_lib/` scope with
  the source directory also in scope and require shared-lib R3 to remain.
- [x] Add `other shared lib paths keep shared lib risk` in path and scope
  modes. Pair `samples/_lib/risk.sh` and `samples/_lib/arbish/risk.sh`
  with `scripts/arb/lib/risk.sh` in separate invocations. Require the
  former two paths to retain shared-lib R3, one R3 area named shared-lib
  and, in path mode, its owner approval. Also pass `samples/_lib/arb/`
  and `scripts/arb/lib/` as entries in both modes and require shared-lib
  R3 for the empty relative suffix. These guard the exact `arb/` path
  boundary and the nonempty suffix requirement. Run the new tests
  against the old script, recording
  the paired-mode failures and the passing unchanged-behaviour controls.
- [x] In `scripts/arb/lib/risk.sh`, keep the first-match table as the
  ordinary classifier. In the common paths/diff pipeline, gather the
  full normalized unique path array before classifying any entry. For
  each path with prefix `samples/_lib/arb/` and a nonempty relative
  suffix, replace that prefix with `scripts/arb/lib/` to find the source.
  Only when the exact mapped source path is in that array, use the
  ordinary classifier's area and tier for the source with the original
  copy path. All other paths use the ordinary classifier.
  Keep the existing diff enumeration and normalization, including both
  sides of renames. Keep classification independent of file contents or
  existence; the existing generator and drift gate enforce equality.
- [x] In scope mode, use the full `.scope` array with the existing leading
  `./` normalization. For each entry under `samples/_lib/arb/` with a
  nonempty relative suffix, map the suffix to its source as above. Check
  source coverage using slice-check's path-segment scope semantics:
  an exact entry or a directory prefix at a slash boundary, including
  entries with or without a trailing slash as in `file_in_scope`. When
  covered, use the source's ordinary area and tier classification for the
  copy entry. Apply the exception to the entire per-entry
  area computation (literal rows, probes, the entry and listed files),
  so no legacy shared-lib area leaks into that entry from another route.
  Use the original scope expansion for every nonqualifying entry,
  including broad scopes reaching other shared-lib paths. A source in
  `files` alone cannot establish scope coverage. Keep the existing
  per-entry and aggregate output shape, including the absence of dials
  in scope mode. Update the script header to describe the pairing rule.
- [x] Run the root alone with `bats --filter '^a generated lib copy changed with its source takes the source rating$' tests/arb/risk.bats`
  and require one passing test. Run `bats tests/arb/risk.bats`. Verify
  the new tests by temporarily removing each new guard in turn (exact
  generated path boundary and nonempty suffix, full suffix pairing and
  source membership,
  scope coverage and its segment boundary), and by restoring the old
  classification in each mode. Require the corresponding tests to fail,
  then restore the implementation and rerun green.
- [x] Run `make arb-samples` from the repository root. Require the only
  generated diff to be `samples/_lib/arb/risk.sh`, byte-identical to
  `scripts/arb/lib/risk.sh` (`cmp`), and commit the regenerated copy with
  the source in this slice. Run `go test ./samples -run '^TestARBSamples_Root/drift$' -count=1`
  and `make test-arb`. Require the normal ARB-slice gates and R3 review
  using the trusted target library to pass. Keep all existing tests and
  baselines, record any baseline failures with NOTE lines and tick the
  plan steps. Check that the final committed diff contains only the four
  declared scope paths.
