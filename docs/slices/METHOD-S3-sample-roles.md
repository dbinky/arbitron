---
slice: METHOD-S3-sample-roles
title: Run the bundled stage samples on the default profile roles
depends_on: [METHOD-S1-default-profiles, METHOD-S5-second-family-defaults]
root_test: adapter/config:TestBundledStageSamples_Root
entry_point: workflow.Validate
scope_paths:
  - docs/slices/METHOD-S3-sample-roles.md
  - docs/install/upgrading.md
  - adapter/config/
  - cmd/arbitron/checkrefs_samples_fixture_test.go
  - samples/commit-review/
  - samples/design/
  - samples/feature-pipeline/PROFILES.md
  - samples/harden/
  - samples/ideate/
  - samples/implement/
  - samples/legacy-feature-pipeline/
  - samples/plan/
  - samples/pr-review/
  - samples/ralph-loop/
  - samples/spec/
  - samples/commit_review_test.go
  - samples/family_test.go
  - samples/interview_turns_test.go
  - samples/pr_review_sync_test.go
  - samples/sample_harness_test.go
  - samples/tamper_wiring_test.go
produces: []
consumes: [provider.BundledDefaults, provider.NewProfileCacheFromProfiles, provider.NewDynamicProfileResolver, provider.NewResolverChecker, filesystem.NewSampleSource, workflow.Validate, initDomainWithModelDependencies, modelidentity.ClassifyFamily]
---

# METHOD-S3 — Bundled stage sample roles

Arbitron Method §4.5 and §9 step 3. Apply decision 0068 and DR-031 answer 1A
to the non-ARB samples. Consume the role definitions and startup seeding
from METHOD-S1 and METHOD-S5. Decision 0069 governs the family split. DR-077
answers 1A, 2A and 3A govern the Ralph lanes, commit-review and the spec
interviews (0167, 0168 and 0169).

The ten model-using samples are commit-review, design, harden, ideate,
implement, legacy-feature-pipeline, plan, pr-review, ralph-loop and spec.
Feature-pipeline delegates to fully mapped child workflows, and
harness-update has no model consumer. Both keep their manifests.
Feature-pipeline's profile guide still needs its manual provisioning
instruction replaced. Within `adapter/config/`, edit only
`sample_validation_test.go`. METHOD-S2 owns readiness and METHOD-S4 owns
`samples/ARB-*`, the export and its mirror, and `samples/_lib/arb/`.
The shipped defaults, shared library, and the live server's installed
workflows and profiles are outside this slice.

## Alias mapping

All roles in the table are agent-kind except `assessor`, which is chat-kind.
The stock Anthropic roles available here are `planner`, `coder`, `rescue`,
`interviewer`, `toil`, `reviewer`, `assessor`, `default-agent` and
`default-chat`. The two agent judges follow the OpenAI Sol tier on Codex.
Use the family of the resolved model, stripping provider prefixes where
applicable. Both judge aliases supply the same judge family.

| Old alias | Bundled role | Reason and use |
|---|---|---|
| `approver-codex-high` | `judge` | Independent approval or verification of the Anthropic coder. Covers harden tamper and equivalence, PR fix verification, Ralph and legacy wiring and paired approvals, and Ralph wiring and paired tamper rulings. |
| `approver-opus-medium` | `second-judge` | Keeps the medium-effort approval or tamper lane on the opposite family after its writer moves to `coder`. Covers the Ralph and legacy failure-lens approvals, Ralph failure-lens tamper and implement's tamper review. |
| `assessor-opus-high` | `assessor` | Chat bookkeeping for dependency summaries and implementation progress in plan, implement and legacy. |
| `assessor-sonnet5-high` | `assessor` | Chat disambiguation of the legacy feature slug and progress bookkeeping in both refinement loops. |
| `coder-codex-high` | `coder` | Failure-lens refiner in both loops, now on the common Anthropic doer family under 0167. |
| `coder-opus-high` | `planner` | Authors the plans in plan and legacy and restores missing TDD steps in plan. Alignment stays on OpenAI. |
| `coder-opus-medium` | `coder` | Paired-seam refiner in both loops. |
| `coder-pi-sol-high` | `coder` | Implements plan tasks in implement and legacy on the bundled doer role. Implement's tamper judge moves across with it. Legacy's planner and implementer now share a family under 0167. |
| `coder-sonnet5-high` | `coder` | Writes hardening tests, makes PR fixes and refines the wiring lane of both loops. |
| `coder-sonnet5-medium` | `coder` | Baseline test discovery and recording in implement, legacy and Ralph stay on an agent with the doer's tools. |
| `critic-codex-high` | `judge` | Critiques the Anthropic `planner`'s seed in both loops and the existing review plan on an operator-requested Ralph replan. |
| `interviewer-codex` | `interviewer` | Interactive spec interview in spec and legacy under 0169. |
| `interviewer-opus-high` | `interviewer` | Interactive ideation, design and dependency resolution. |
| `planner-opus-high` | `planner` | Seeds each loop's review plan on the Anthropic family before the OpenAI critique. |
| `refine-deep` | `rescue` | Legacy stagnation recovery uses the stronger bundled doer role. |
| `reviewer-GLM` | Retired | Remove the commit-review branch and refuse its old choice `glm` under 0168. |
| `reviewer-codex-high` | `judge` | Aligns Anthropic-authored designs and plans, synthesizes the PR panel findings as manager, and supplies the default OpenAI commit reviewer. |
| `reviewer-codex-medium` | `second-judge` | The OpenAI Architect lens in both PR review rounds, opposite the 10x lens. |
| `reviewer-ds4-pro` | Retired | Remove the commit-review branch and refuse its old choice `deepseek` under 0168. |
| `reviewer-opus-high` | `reviewer` | The Anthropic 10x first-round lens in PR review and the surviving Anthropic branch in commit-review. The old menu value `opus` is refused. |
| `reviewer-opus-medium` | `reviewer` | The Anthropic 10x second-round lens in PR review. |
| `reviewer-sonnet5-high` | `reviewer` (consolidated) | The former Anthropic Sonnet branch folds into the one Anthropic commit reviewer. Remove the redundant node and refuse `sonnet` under 0168. |
| `security-astra-high` | `judge` | The OpenAI dependency and configuration lens, opposite the Anthropic code lens. |
| `security-opus-high` | `reviewer` | The Anthropic security code lens, paired with the OpenAI second security reviewer. |

## Sample contracts

- Preserve each surviving node's kind and existing input, output and file
  contracts within the changes authorized by DR-077. Use the profiles'
  inherited or bundled backend settings. The commit-review menu and
  rejection path are the only routing changes. Script edits cover that
  rejection message and the comments and `single_2` summary in both
  refinement loops' `scripts/select-work.sh`.
- In each model-using sample keep one plain `| alias | kind | backend | model |`
  table (additional columns are fine), with one row per used role and its
  actual node uses. Alias and kind cells are bare text so all three fixture
  readers accept them. For `model`, give a representative model from the
  bundled role's family and mark it as an example of the following tier in
  the prose. The existing sample family test classifies this column.
  Document inherited backends and following tiers from the dependency
  plans. Replace the DB-only recreation instructions and obsolete
  model-specific prerequisites with the relevant default harness login
  prerequisites. GitHub and other sample prerequisites still apply.
- In the bundles an Anthropic author has OpenAI alignment, approval, tamper
  and equivalence judging as applicable. Plan dependency summaries, legacy
  slug disambiguation, and implementation and refinement progress assessors
  keep their bookkeeping roles. Keep the existing deterministic gates and
  their inputs.
- In PR review the OpenAI Architect and Anthropic 10x lenses cross in both
  rounds, and security's Anthropic code lens pairs with security-2's OpenAI
  dependency and configuration lens. The manager synthesizes findings to
  decide the external PR, and `verify-fix` is the OpenAI check of the
  Anthropic senior engineer's commits. Keep the persona prefixes and
  completeness gate, fix verdict file, and both push paths.
- In both refinement loops each lane has a `coder` doer. Wiring and paired
  approval use `judge`. Failure approval uses `second-judge`. Keep distinct
  wiring and failure questions and the separate paired seam review. In
  both `select-work.sh` copies, describe the failure lens as the second
  question and put the family distinction between each refiner and its
  approver. Both approvals use the OpenAI family. Keep the selection
  logic, tracking and JSON output fields intact. The Ralph tamper path
  retains its existing lane selection and verdict flow.
  For `single_1` and `paired`, the existing `tamper-judge-codex` node uses
  `judge`. For `single_2`, the existing `tamper-judge-opus` node uses
  `second-judge`. The ids and ports remain graph identifiers. Relabel the
  two nodes by role and describe the routing by lens, including the
  outgoing `judge-pick` edge labels. Both judge the Anthropic doer from
  OpenAI. Keep the rescue's deterministic baseline check and the normal
  approval path on later passes.
- In both loops `critique-seed` judges the seed from `planner`. In Ralph,
  `critique-replan` stays on `judge` opposite the bundled `planner`.
  Preserve the operator-controlled `replan` input and fresh/resume routing.
  The replan path still verifies and pushes before it restores counters.
- Commit-review keeps its `reviewer` input with two choices, `judge`
  (default) and `reviewer`. Document that the caller must pick the family
  opposite the commit's author. Keep the preflight, common review prompt,
  two surviving branch ids and the `collect` contract. The existing
  unknown-reviewer path refuses all old values and names the two current
  choices.
- In spec and legacy, `brainstorm-spec` remains interactive and writes and
  commits the spec only after explicit whole-spec approval. One turn ends
  with one answerable question or proposal. `checkpoint-push-spec` remains
  the separate push step in both graphs. Remove Codex-specific sandbox
  claims and resolve the legacy orchestration prompt's old instruction
  to push inside the turn, so both prompts agree on commit-only.

## Task 1 — Prove bundled-profile validation and convert the direct stages

- [x] Add `adapter/config:TestBundledStageSamples_Root` in
  `adapter/config/sample_validation_test.go`. Discover the non-ARB manifests
  and assert discovery includes the ten model-using samples and the two
  model-free samples listed above. Read the real workflows via the
  filesystem sample source. Populate the profile cache solely from
  `provider.BundledDefaults()`, and use the same dynamic resolver and
  resolver checker as the server. Call `workflow.Validate` directly inside
  the root with that checker and the seam's `allFilesExist` checker. The
  boot test below checks real file references. Require no hard validation
  findings.
  Compare each parsed PROFILES.md alias/kind set independently with the
  manifest's actual role uses and the bundled kinds. Require no profile
  table rows for the two model-free samples and no missing aliases, kind
  mismatches, or old table rows for the ten. Run the root by name before
  any sample edit and confirm it fails on the old aliases.
- [x] In `cmd/arbitron/checkrefs_samples_fixture_test.go` add
  `TestBundledStageSamplesValidateAfterBoot` and see it fail on the real
  manifests' unknown profiles before editing samples. Start a fresh
  in-process stack with `initDomainWithModelDependencies` and `Start`, boot
  seeding enabled and the real sample tree as its source. Use the healthy
  Anthropic and Codex discovery and probe fixtures of METHOD-S1/S5, with
  no explicit profiles in the config, no external calls and no installed
  harnesses. Wait for the required bundled aliases to settle using the
  dependency tests' existing helpers. Require every listed non-ARB sample
  to be published by the normal boot seeder. Drive the production router's
  workflow validation endpoint for each, checking `valid` and displaying
  findings on failure. Through the booted profile resolver, classify the
  models used by the judge/doer pairs enumerated below and verify that both
  resolve and their families differ. Keep this boot separate from the
  check-refs fixture's doc-derived profile overrides.
- [x] Remap design, harden, ideate, implement and plan according to the
  alias table. Document the used roles in each PROFILES.md. Update profile
  and family language in descriptions and labels, especially implement's
  former Pi/GPT doer and Claude judge, harden's named models, and plan's
  alignment loop. Update `samples/feature-pipeline/PROFILES.md` to point at
  the children's bundled role tables and login prerequisites while keeping
  its child links and fully mapped spawn explanation.
- [x] Keep the existing config tests for profile kind resolution, table
  parsing and undocumented-profile failure. Update the documented-profile
  test's explanation of the recovery table so it still accurately describes
  documented-profile validation for the entire shipped tree, including
  METHOD-S4 samples when present. The strict defaults-only root is for the
  non-ARB samples. Run the root's converted stage subtests and their
  existing sample tests and make them pass.

## Task 2 — Preserve the PR review panel

- [ ] Update `TestPRReviewProfileRemap` first and see it fail. Expect every
  PR model node's exact role from the alias table and require the reworded
  `verify-fix` description to name both roles. Keep the git-variable
  assertion and the separate `TestPRReviewProfilesTableMatches` coverage.
  Expand `judgePairings` in `samples/family_test.go` to exercise the
  cross-family exchanges in panel order (`10x-r1` with `architect-r1`,
  `architect-r2` with `10x-r1`, `10x-r2` with `architect-r2`) and the
  complementary `security-2` and `security` pair. Keep the existing fix
  verification pairing.
- [ ] Convert the PR manifest and its profile table. Preserve the two
  different security lenses, all routing, and the existing verdict and
  push behavior. Update the profile documentation's vendor-specific tool
  descriptions to reflect the bundled roles' tool intent and actual
  backends. Run the PR profile and family assertions and the PR subtest of
  the root.

## Task 3 — Move both spec interviews to the default interviewer

- [ ] In `samples/interview_turns_test.go`, add
  `TestBundledSpecInterviewUsesDefaultRole` and see it fail. For both
  manifests require `brainstorm-spec` to be an `interactive_agent` on
  `interviewer`, using its real template and orchestration files. Assert
  the whole-spec approval, commit-only and answerable-turn instructions
  and the downstream `checkpoint-push-spec` script (via
  `repromote-slug` in legacy). Check the existing result fields
  (`spec_path` in spec, `slug` and `spec_path` in legacy).
- [ ] Change both spec interview profiles. Update the interview prompts
  and the legacy push-node description to reflect the contract above.
  Convert spec's PROFILES.md and update the legacy spec-interview entry
  as part of the legacy table rewrite in Task 4. Run the new interview
  test, the existing turn-taking test and the spec subtest of the root.

## Task 4 — Convert both refinement loops and the legacy pipeline

- [ ] In `samples/sample_harness_test.go`, update
  `TestProfileTableReadsRealSamples` before editing any Ralph profile
  rows. Require the real `ralph-loop` table to contain `judge` with kind
  `agent`, backend `codex` and representative model `gpt-6.2-sol`
  from METHOD-S5's Sol following fixture. Keep the `harness-update`
  empty-table assertion. Run the test alone and see the new row
  expectation fail.
- [ ] Add `TestBundledRefinementFailureLensSummary` in
  `samples/tamper_wiring_test.go` and see it fail on both shipped scripts.
  For each manifest, execute the script referenced by `select-work`
  with a temporary workspace and a high-risk focus-area row whose first
  box is checked and second box is open. Parse stdout as JSON. Require
  `next_kind` to be `single_2` and the summary to identify the failure
  lens as a distinct question and put the family split between refiner
  and approver for this pass. Reject the old claim that the second look
  uses a different model family from the first.
- [ ] Extend the Ralph routing and family tests in `samples/tamper_wiring_test.go`
  and `samples/family_test.go` before editing the remaining manifests.
  Run them and see the new expectations fail. For each lane in both
  workflows, check `select-work.next_kind` through the real conditional
  executor to its refiner, then follow its `verify-tests-*` step to the
  expected approval node and check its role. In Ralph, extend
  `TestRalphJudgePick` to check each reached tamper node's role as well as
  its existing route target, and update the test's lane comment. Add
  checks that fresh routing critiques the planner's seed and that only
  the resumed opt-in path visits `critique-replan`, followed by verify,
  checkpoint push and restore. Keep force-void precedence and the existing
  gate, tracking-file and approval assertions.
- [ ] Add family rows for the three refiner/approver pairs in each loop,
  `critique-seed` versus `seed-ralph` in each, and Ralph
  `critique-replan` versus `seed-ralph`. Include `align-designs` versus
  `brainstorm-design` in design and legacy. Pair the alignments with
  `produce-plans` in plan and legacy, with `resolve-deps` in the legacy loop
  and plan's second alignment, and with `resolve-deps-2` in plan's third
  alignment. Each `restore-steps*` node uses `planner` and goes through a
  deterministic recheck and gate. Keep the existing harden,
  implement and Ralph tamper rows. Check the family table's pairs against
  resolved model families in the boot fixture. Require the explicit roles
  on lane, critic and bookkeeping nodes in addition to the family checks.
- [ ] Convert both loops and the remaining legacy aliases. Rewrite both
  profile tables, workflow and node descriptions, and the role protocols
  generated by each `templates/seed-ralph.md`. Update `refine-single.md`,
  `refine-paired.md`, the approval prompts and progress assessor wording
  where they imply rotation or conflate scoring with approval. Describe
  cross-family approval of each lane, different review questions across
  the two single reviews, and both approvers sharing the same OpenAI
  family. In both copies of `scripts/select-work.sh`, revise the header
  comments and the emitted `single_2` summary to describe the same
  arrangement. Make these wording-only edits with the route, emitted
  fields and tracking-file formats intact. Keep the role headings.
  Update the legacy planner and implementer descriptions and its
  `refine-rescue.md` to match the existing deterministic rescue path and
  its `rescue` role.
- [ ] Run the Ralph and legacy subtests of the root, family and routing
  tests, the legacy rescue and loop gates, and interview coverage. Run
  `TestProfileTableReadsRealSamples` and
  `TestBundledRefinementFailureLensSummary` again and make the updated
  expectations pass.

## Task 5 — Convert commit-review and check the complete bundle

- [ ] Add `TestCommitReviewBundledChoices` in
  `samples/commit_review_test.go` and see it fail. Read the manifest
  default and drive the real conditional with that default, with each
  current choice, and with each of `gpt-sol`, `opus`, `sonnet`, `glm`
  and `deepseek`. Assert the matched agent nodes and roles, their edges
  to collect, and the rejection edge to `unknown-reviewer`. Execute the
  actual rejection script with each rejected input on stdin. Require a
  nonzero exit and stderr that lists exactly the two supported choices.
  Drive the actual collect script with one synthetic successful review
  result from each surviving branch and assert that `review`, `reviewer`,
  `node` and `verdict` retain their meanings.
- [ ] Set the manifest default and conditions to `judge` and `reviewer`
  as specified above. Remove the three redundant or retired review
  branches and their edges and update the refusal script, manifest help
  and profile table. Run the menu test and the commit-review root subtest.
- [ ] Run `TestSampleDispositionProofRejectsChangedOrUnknownContent` and
  observe the stale source hashes. Review the finalized sample diff and
  refresh every changed path already pinned in `reviewedSampleDigests`
  from the raw shipped bytes. The affected pin entries are the nine
  changed manifests other than commit-review. Check the final changed-path
  list against the map. Keep the set of reviewed paths and the proof logic
  intact. Run both `TestCheckRefsFixture_RepairedSamplesAreClean` and
  `TestSampleDispositionProofRejectsChangedOrUnknownContent` to check live
  seed and source coverage in the in-process fixture.
- [ ] Add the 0068 migration note under the existing seed-once heading in
  `docs/install/upgrading.md`. Freshly seeded bundles use the bundled
  roles after the relevant harness logins. Existing installations keep
  their workflow copies and stored profiles. An administrator who chooses
  to adopt the updated bundles can use the existing compare and republish
  procedure and should check callers of commit-review for the retired
  input values.
- [ ] Run `go test ./adapter/config/ -run '^TestBundledStageSamples_Root$' -count=1`
  and `go test ./adapter/config/ ./samples/ ./cmd/arbitron/ -count=1`.
  Require the fresh-boot validation test and the unchanged source-proof
  checks to pass. Review the final scope against the front matter and
  confirm each changed model sample has an exact role table.
