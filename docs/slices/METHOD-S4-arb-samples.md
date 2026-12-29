---
slice: METHOD-S4-arb-samples
title: The four standalone ARB-* workflows ship as samples, generated from the export
root_test: samples:TestARBSamples_Root
entry_point: Generate
scope_paths: [internal/arbgen/, cmd/arbgen/, samples/, cmd/arbitron/arb_samples_seed_test.go, Makefile, scripts/ops/docs-paths.sh, tests/ops/docs-paths.bats, docs/slices/METHOD-S4-arb-samples.md]
produces: [Generate, Table, LoadTable, TestARBSamples_Root]
consumes: []
depends_on: [METHOD-S1-default-profiles]
---

# METHOD-S4-arb-samples

Arbitron Method §9 step 4. It carries out decisions 0085 (samples name role
aliases, through a generated alias-to-role table), 0087 (samples/ARB-* and
samples/_lib/arb are generated from the export, with a drift test), 0093 (the
table also maps family literals; every literal is mapped or listed as kept),
0094 (the standalone workflows ship first), 0141 (an over-budget review of a
bundled R3 pass promotes, as live) and 0142 (the generator rewrites bundled
descriptions and labels, each one listed with its live text).

The source is read-only to this slice:

- `docs/state/orchestrator/arbitron-export/<workflow>/`: the live ARB-*
  workflows, written only by the orchestrator;
- `scripts/arb/lib/`: the live `@lib/arb` files.

## Covered, and not covered

Covered: a generator; its table; `make arb-samples`; the generated
samples/ARB-fix, samples/ARB-docfix, samples/ARB-baseline,
samples/ARB-gate-smoke and samples/_lib/arb; a drift test.

Not covered, and not to be changed: every other sample under `samples/`
(the scope names `samples/` only because the root test lives in that package;
the files this slice may write there are the four `samples/ARB-*` dirs,
`samples/_lib/arb/`, `samples/_lib/README.md`, `samples/arb_samples_test.go`
and the `judgePairings` rows in `samples/family_test.go`); ARB-slice, ARB-review and ARB-smoke (they
ship later; ARB-slice spawns ARB-review); anything under
`docs/state/orchestrator/` or `scripts/arb/lib/`; the default profile list
(the `judge` role is added by its own slice); the seeder; making the lib
scripts runnable on a fresh install (the method's end-to-end check covers it).

## How the bundled ARB-fix judges, and its two route rewrites

On a default install the doers are Claude (`coder`, `rescue`), so a Claude
judge would judge its own family, which decisions 0069 and 0086 forbid.
Decision 0076 keeps the live second judge on Claude because the live doers are
DeepSeek or GLM; it binds the live profiles, not the bundle. So every
`ARB-judge-*` maps to `judge` (GPT).

That leaves one eligible judge family on every R3 pass. Decision 0102 (DR-039)
sends such a pass to the live workflow's existing "none" route (`end-no-judge2`,
outcome `blocked_no_panel`) after GPT reviews it. Under decisions 0108 and 0109 (DR-044)
the owner holds no judge seat: the run stops there, and the orchestrator raises
a decision request carrying GPT's verdict; the owner never reads the diff. Every
R3 pass, rescued or not, gets GPT's review first. Two route rewrites do this,
both listed in the table with their decisions:

1. `pick-judge2` `defaultOutput` `sonnet` → `none` (0102): an R3 pass that
   reached the second-judge pick goes to the stop instead of `review2-sonnet`.
2. `elig-rescue`, its condition `rescued` = `yes`, output `block` → `ok`
   (0110): a rescued or unknown-history R3 pass (`hist-unknown` sets
   `rescued` to `yes`) goes on to `judge-needed` and the review, instead of
   stopping before any review as it does live. After the review, `pick-judge2`
   (whose `rescued` = `yes` condition already outputs `none`) sends it to the
   stop.

A review over the fix budget is not one of these: `review-verdict` sends a
`changes` verdict with more must-fix findings than `fix_budget` to
`end-promote` before `is-r3`, as the live graph does for every tier, and
that route governs (decision 0141, an explicit exception to 0109). The pass
is re-planned as a larger slice, which gets its own review and, being R3
with one family, its own stop and decision request; nothing is approved or
merged on the promoted run. A `changes` verdict within the budget on an R3 pass
reaches `pick-judge2` and stops at `end-no-judge2` like an approval.

Nothing else in the graph's routing changes (`review2-sonnet` and `j2-sonnet`
stay, unreachable). The labels and descriptions that name the live profiles
or the live routing are rewritten (see `labels` below, decision 0142), so
the dashboard describes what the bundle does. The bundled ARB-fix PROFILES.md says, under the table, that on a
two-family install an R3 pass is reviewed by GPT; a review within the fix
budget then stops for a decision request, and a review over it promotes the
fix to ARB-slice (0141).

## Prerequisites, and what this slice does not prove

- **Merge gate.** This slice's PR is not merged until the seeder skips a taken
  name (decisions 0091, 0092; DR-034) on main and that build is on the
  production server. The seeder's own changes and their boot-path tests belong
  to that fix, not to this slice. It is also not merged until METHOD-S2's
  one-family start refusal (decision 0086) is merged on main with its tests:
  ARB-baseline and ARB-gate-smoke name no model profile, so a missing role
  cannot stop them starting, and only that refusal keeps a one-family
  install from running them.
- **Build gate.** This slice is built only after METHOD-S1 and the
  second-family judge defaults slice are merged on main, so that the boot
  test below can prove, through the booted service, that every role the
  bundled workflows name resolves and that each judge's family differs from
  its doers' (decision 0085, Method §9). Building it earlier is a failed run,
  not a skipped test.
- **Runnable on a fresh install.** Two of the four name models: ARB-fix
  names `coder`, `rescue` and `judge`, and ARB-docfix names `coder` and
  `judge`; none names `planner`. `rescue` arrives with METHOD-S1 and `judge`
  with the second-family slice; until both land, ARB-fix and ARB-docfix
  seed and pass this slice's sample tests (which read PROFILES.md), but the
  server's `workflow_validate` reports `UNKNOWN_PROFILE` for each missing
  role and they cannot start. ARB-baseline and ARB-gate-smoke name no
  model, so a missing role never stops them; what keeps all four from
  starting on a one-family install is METHOD-S2's refusal (0086), a separate
  prerequisite (the merge gate above). PROFILES.md tables
  here are documentation and test input, not proof that the roles resolve. The
  method's end-to-end check on a fresh install proves the runtime bindings. No
  skill or doc may point users at these samples before then.

## Contract (owned by this plan)

- `internal/arbgen` (new package):
  - `type Table struct` loaded by `LoadTable(path string) (Table, error)` from
    `internal/arbgen/table.json`. It holds:
    - `workflows`: the workflows to bundle, exactly `ARB-baseline`,
      `ARB-docfix`, `ARB-fix`, `ARB-gate-smoke`;
    - `roles`: live profile alias → role alias. `ARB-LR-doer` and
      `ARB-LR-doer-glm` → `coder`; `ARB-rescue-sonnet` → `rescue`;
      `ARB-design-opus` → `planner`; every `ARB-judge-*` → `judge`;
    - `role_families`: role → family token and a representative model for
      PROFILES.md: `coder`, `rescue`, `reviewer`, `planner` → `claude`, with
      representative models `claude-sonnet-5-6` for `coder` and `reviewer`
      and `claude-opus-5-6` for `rescue` and `planner` (decision 0124);
      `judge` → `gpt` (`gpt-6.2-sol`);
    - `literals`: per workflow, one entry per family-token string in the live
      workflow.json (a JSON string value exactly `gpt`, `claude`, `deepseek` or
      `glm`), addressed by node id and JSON pointer within that node, each with
      `action` `map` (rewritten to the family of the role its profile maps to,
      named in `role`) or `keep` (left as is, with a `reason`);
    - `routes`: per workflow, conditional outputs to rewrite, each by node id,
      field (`defaultOutput`), live value and bundled value, with the decision
      that authorizes it. Exactly two, both in ARB-fix: `pick-judge2`
      `defaultOutput` `sonnet` → `none` (0102), and `elig-rescue`'s first
      condition's `output` `block` → `ok` (0110); a route entry may
      therefore name `defaultOutput` or one condition's `output` by index;
    - `descriptions`: per workflow, the live top-level `description` and the
      bundled one, so a change to the live text fails generation (0142). The
      live export's descriptions name the live profiles and routing (a
      DeepSeek or GLM doer, a Sonnet rescue, a Sonnet second judge), which
      the bundle does not have, so each bundled description is written in the
      table in terms of roles (`coder`, `rescue`, `judge`) and, for ARB-fix,
      says that an R3 pass with one eligible judge family gets that family's
      review, then stops with a decision request when the review is within
      the fix budget, or promotes to ARB-slice when it is over (0109, 0110,
      0141);
    - `labels`: per workflow, node text to rewrite, each by node id, field
      (`label` or `description`), live value and bundled value. Exactly
      these, in terms of roles and the bundled routing:
      - ARB-fix `pre-repro` and `pre-fix` `label`: `Count the pass; doer
        family deepseek` → `Count the pass; doer family claude (coder)`;
      - ARB-fix `review2-sonnet` `label` → `Second judge (not reached in the
        bundle: see pick-judge2)`;
      - ARB-fix `j2-sonnet` `label` → `Judge 2 (not reached in the bundle)`;
      - ARB-fix `pick-judge2` `description` → `The bundled doers are Claude
        and GPT is the only other judge family, so an R3 pass that reaches
        this point stops for a decision request after GPT's review
        (decisions 0102, 0109).`;
      - ARB-fix `end-no-judge2` `label` → `Outcome: no eligible second judge
        (the doers are Claude; GPT is the only family left); a decision
        request follows`;
      - ARB-fix `elig-rescue` `label` → `R3 after a rescue: go on to GPT's
        review; within budget it then stops for a decision request, over
        budget it promotes (decisions 0110, 0141)`;
      - ARB-fix `is-r3` `label`: `R3: a second judge before routing` →
        `R3: no second judge family in the bundle; go to the stop`;
      - ARB-fix `hist-unknown` `label` → `Earlier commits by unknown doers:
        treat as rescued (an R3 pass gets GPT's review, then stops or, over
        budget, promotes; GPT judges R1/R2)`;
      - ARB-docfix `edit` `label`: `Edit the docs (DeepSeek doer)` → `Edit
        the docs (coder)`;
  - `Generate(exportDir, libDir string, t Table) (map[string][]byte, error)`
    returns every generated file, keyed by its path relative to `samples/`:
    - `<wf>/workflow.json`: the export's manifest with each `model_profile`
      replaced by its role, each `map` literal rewritten, each listed route
      and label rewritten, and its top-level `description` replaced by the
      table's; formatting stable (two-space indent, trailing newline);
    - every other file in `<exportDir>/<wf>/`, byte for byte;
    - `<wf>/PROFILES.md`: generated, a header saying it is generated by
      `make arb-samples` and must not be edited, and the alias table
      `| alias | kind | backend | model | ... |` in the format
      `samples/sample_harness_test.go`'s `profileTable` parses, one row per
      role the workflow uses, with the representative model;
    - `_lib/arb/<file>`: the bundled workflows' lib reference closure, byte
      for byte from `libDir`. References are found by textual token scan.
      In workflow.json string values and in their prompt files (each prompt
      starts with `@lib/arb/preamble.md`), every occurrence of `@lib/arb/`
      immediately followed by one or more characters from `[A-Za-z0-9._/-]`
      references that path. In a lib script, every occurrence anywhere in
      the file of `$HERE/` or `${HERE}/` immediately followed by one or more
      characters from `[A-Za-z0-9._-]` references that file name.
      In both rules the name ends at the first character outside the set or
      the end of the text. Apply the token scan transitively to every included
      lib file until the closure is complete. Shell constructs (quoting,
      comments, here-documents, arithmetic and substitutions) are out of scope
      for the scanner: it scans all text without shell parsing. Over-inclusion
      is intended and acceptable: references in comments or dead code pull in
      files too, and a missing file fails generation. Omission is a failure.
      A `$HERE/` or `${HERE}/` with no name character immediately after it
      (for example `$HERE/$name` or `"$HERE/"`) is a dynamic reference and
      makes `Generate` return an error naming the containing file and line.
  - `Generate` returns an error (and nothing) when: a `model_profile` has no
    role; a family literal in the export has no `literals` entry; a `literals`
    entry names a node or pointer that does not hold that literal; a `routes`
    entry's node or live value does not match the export; a `descriptions`
    entry's live value does not match the export; a `labels` entry's
    node or live value does not match the export; a referenced lib file is
    missing.
- `cmd/arbgen`: `go run ./cmd/arbgen` writes `Generate`'s output under
  `samples/`, removing files under the four `samples/ARB-*` dirs and
  `samples/_lib/arb/` that it did not generate. `make arb-samples` runs it.

## Task 1: the generator and the drift test

- [ ] Add `samples:TestARBSamples_Root` in `samples/arb_samples_test.go`.
  Subtests:
  1. drift: `Generate` over `../docs/state/orchestrator/arbitron-export` and
     `../scripts/arb/lib` with `../internal/arbgen/table.json` equals the files
     on disk under the four `samples/ARB-*` dirs and `samples/_lib/arb/`, both
     ways (no file missing, none extra, bytes equal); on failure it names the
     file and says "run make arb-samples";
  2. every literal accounted for: the test lists, per workflow, each literal
     the table maps and each it keeps (with its reason) in the test log, and
     fails if `Generate` reports an unlisted literal;
  2b. generated family values, read from the generated files, not from the
     table or PROFILES.md: in every bundled workflow, every transform
     operation that sets `doer_family` sets `claude` (in ARB-fix: `setup`,
     `pre-repro`, `pre-fix`, `pre-repro-rescue` and `pre-fix-rescue`), and
     ARB-fix's `record-judge` args still carry `--judge-family` followed by
     `gpt`;
  3. no bundled workflow names an `ARB-` profile; every `model_profile` is a
     role in the table;
  4. routes: the bundled ARB-fix's `pick-judge2` has `defaultOutput` `none`
     and its `elig-rescue` sends `rescued` = `yes` to `ok`; every other
     conditional in every bundled workflow equals the export's; the export is
     unchanged (`pick-judge2` default `sonnet`, `elig-rescue` → `block`);
  4b. executed R3 route: walking the bundled ARB-fix graph from `elig-tier`,
     evaluating each conditional with the engine's own condition evaluation
     and following edges, for an R3 pass (`gates.tier` = `R3`) that is
     fresh (`rescued` = `no`), rescued (`rescued` = `yes`) and of unknown
     history (entered through `hist-unknown`), each with three review
     results: approve, `changes` with must-fix count within `fix_budget`
     (its default, 3), and `changes` over it (4). Each of those nine runs
     once with `gates.judge_required` = `false` and once with it `true` and
     a tamper ruling that passes (`record-judge.verdict` = `pass`); with it
     `true` the walk visits `tamper-judge`, `read-tamper`, `record-judge`
     and `judge-ok` and reaches `review-start` before `review`. The first
     two review results visit `review` and end at `end-no-judge2`; the
     over-budget one visits `review` and ends at `end-promote`, never
     reaching `is-r3`. None visits `review2-sonnet`. The walk executes each
     terminal transform it reaches with the engine's transform evaluation
     and asserts the resulting `outcome`: `blocked_no_panel` at
     `end-no-judge2`, `promote_to_slice` at `end-promote`;
  4e. the rest of the export is preserved, independent of `Generate`: for
     each bundled workflow, the test diffs the export's workflow.json and the
     bundled one as JSON trees and allows a difference only at a pointer the
     table names (a node's `model_profile` whose alias is in `roles`, a
     `literals` pointer, a `routes` entry, the top-level `description`, a
     `labels` entry); every other value is equal, every edge included (for
     example ARB-baseline's `--record-baseline` argument); every other file
     in the export's workflow dir is present in the bundled dir with
     identical bytes (the generated PROFILES.md is covered by the drift
     test, not here); and every file under `samples/_lib/arb/` equals its
     source file's bytes;
  4c. lib closure, independent of `Generate`: the test's own expected list of
     `_lib/arb` files (`finalize-pr.sh`, `gates.sh`, `halt-check.sh`,
     `init.sh`, `judge-verdict.sh`, `mark.sh`, `preamble.md`,
     `repro-check.sh`, `slice-check.sh`, `docs-check.sh`, `review-export.sh`,
     `trust.sh`, `risk.sh`, `tamper-gate.sh`, `gate-container.sh`, and any
     further file the doer finds referenced under the token scan rules, added
     with the line containing its reference) equals the files under
     `samples/_lib/arb/`;
  4d. descriptions and labels: every bundled workflow.json's top-level
     `description` equals the table's entry for it; each `labels` entry is
     applied, including `is-r3`'s, whose rewritten label must not say a
     second judge is seated (the walk in 4b shows every R3 route from it
     ends at `end-no-judge2` or, over budget, never reaches it); no
     top-level description and no node `label` or
     `description` in a bundled workflow names `DeepSeek`, `GLM`, `Sonnet`
     or a live profile alias from `roles` (case-insensitive); the export's
     descriptions and labels are unchanged;
  5. table errors: a copy of the table with one profile removed, one literal
     entry removed, one literal pointer pointing at the wrong value, and one route
     entry whose live value does not match, one `descriptions` entry whose
     live value does not match, and one `labels` entry whose live value does
     not match, each make `Generate` return an error.
- [ ] Confirm it fails.
- [ ] Before generating any sample (no `samples/ARB-*` dir and no
  `samples/_lib/arb/` exists yet), add
  `cmd/arbitron/arb_samples_seed_test.go` and see it fail: boot the in-process
  `cmd/arbitron` composition root (as the other boot tests in that package do)
  with `samples.seed` on and `samples.sourcedir` set to the real `samples/`
  tree, so seeding runs exactly as `main` wires it (revision stamper, mutation
  coordinator, registry, file checker and profile checker all live); assert
  each of the four ARB-* workflows is published in the shared scope and every
  `_lib/arb` file from 4c lands in the shared library byte for byte; then,
  through the booted service with its bundled default profiles seeded, that
  `workflow_validate` reports no `UNKNOWN_PROFILE` for any of the four, and
  that for ARB-fix and ARB-docfix the family each `judge` node's profile
  resolves to differs from the family of every doer node it judges (the
  `judgePairings` rows), read from the resolved profiles, not PROFILES.md.
- [ ] Write `internal/arbgen` (with unit tests in that package for the literal
  rewrite and the lib closure) and `internal/arbgen/table.json`, built from the
  export as merged on main. Write the unit tests first and see them fail.
  Exercise the lib closure through `Generate` with a small export and `libDir`
  fixture. Assert the exact set of generated lib files, covering references
  within workflow.json string values and prompt files (including more than
  one token in a string value or prompt line, and paths with `/`), references
  in a comment, in dead code, in a here-document, and inside
  `$(( $(sh "$HERE/x.sh") + 1 ))`. Use distinct referenced files so each case
  is necessary to the expected closure. Cover both `$HERE/` and `${HERE}/`.
  For the lib-script and `@lib/arb/` tokens, test that names end at `}`
  (including a `}new` suffix), `"`, `'` and whitespace. Include a file whose
  only reference is in a transitively included lib file. In separate error
  cases, `$HERE/$x`, `${HERE}/$x` and `"$HERE/"` on a known non-first line in
  an included lib file make `Generate` fail with that file and the correct
  line in its error. A referenced name absent from `libDir` (including a
  reference in a comment) makes `Generate` fail. In each error case it
  returns no generated files.
- [ ] Add a test in `cmd/arbgen` and see it fail first: the command, pointed at
  a temporary copy of `samples/` that holds a stale extra file under
  `ARB-fix/` and `_lib/arb/`, a changed file in another sample, no
  `ARB-fix/workflow.json`, and a `_lib/arb/gates.sh` cut to its first line,
  writes every generated file (`ARB-fix/workflow.json` and `gates.sh`
  restored byte for byte), removes both stale files, and leaves the other
  sample untouched.
- [ ] Add `TestMakeArbSamples` in `cmd/arbgen` and see it fail, before the
  Makefile has an `arb-samples` target: it copies `Makefile`, `go.mod`,
  `go.sum`, `cmd/arbgen/`, `internal/arbgen/`,
  `docs/state/orchestrator/arbitron-export/`, `scripts/arb/lib/` and
  `samples/` into `t.TempDir()`, then removes `samples/ARB-fix/workflow.json`,
  cuts `samples/_lib/arb/gates.sh` to its first line, adds a stale extra file
  under `samples/ARB-fix/` and `samples/_lib/arb/` and changes one file in
  another sample, runs the shipped `make arb-samples` there (an exec of
  `make`, using the module cache, no network), and asserts that the generated
  files equal `Generate`'s output for that copy (the removed and cut files
  restored), both stale files are gone and the other sample's changed file is
  untouched. The direct `Generate` drift subtest (1) stays.
- [ ] Write `cmd/arbgen` (its logic in a function the test calls), add
  `arb-samples` to the Makefile, run `make arb-samples`, commit the generated
  files, and run `cmd/arbitron/arb_samples_seed_test.go` again: it now
  passes against the generated tree.
- [ ] Add the bundled judge nodes to `judgePairings` in `samples/family_test.go`
  (each judge node with its doer nodes, as the live graph pairs them), so
  `TestJudgeFamilyDiffersFromDoer` checks them; do not change any other test.
- [ ] In `tests/ops/docs-paths.bats`, add a case and see it fail: a change
  touching only `docs/state/orchestrator/arbitron-export/ARB-fix/workflow.json`
  classifies as `none`, and one touching that file and `docs/README.md` as
  `mixed`. Then make `scripts/ops/docs-paths.sh` count every path under
  `docs/state/orchestrator/arbitron-export/` as code, before its `docs/*`
  rule, and say in its header comment that the export is code because the
  samples are generated from it and the drift test reads it. Run
  `bats tests/ops/docs-paths.bats`; it passes.
- [ ] Add one paragraph to `samples/_lib/README.md`: `_lib/arb` is generated by
  `make arb-samples` from `scripts/arb/lib`, never edited here.
- [ ] `go test ./internal/arbgen/ ./cmd/arbgen/ ./samples/ ./cmd/arbitron/` passes.
