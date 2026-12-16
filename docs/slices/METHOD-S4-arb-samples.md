---
slice: METHOD-S4-arb-samples
title: The four standalone ARB-* workflows ship as samples, generated from the export
root_test: samples:TestARBSamples_Root
entry_point: Generate
scope_paths: [internal/arbgen/, cmd/arbgen/, samples/, cmd/arbitron/arb_samples_seed_test.go, Makefile, docs/slices/METHOD-S4-arb-samples.md]
produces: [Generate, Table, LoadTable, TestARBSamples_Root]
consumes: []
depends_on: []
---

# METHOD-S4-arb-samples

Arbitron Method §9 step 4. It carries out decisions 0085 (samples name role
aliases, through a generated alias-to-role table), 0087 (samples/ARB-* and
samples/_lib/arb are generated from the export, with a drift test), 0093 (the
table also maps family literals; every literal is mapped or listed as kept) and
0094 (the standalone workflows ship first).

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

Nothing else in the graph changes (`review2-sonnet` and `j2-sonnet` stay,
unreachable). The bundled ARB-fix PROFILES.md says, under the table, that on a
two-family install an R3 pass is reviewed by GPT and then stops for a decision
request.

## Prerequisites, and what this slice does not prove

- **Merge gate.** This slice's PR is not merged until the seeder skips a taken
  name (decisions 0091, 0092; DR-034) on main and that build is on the
  production server. The seeder's own changes and their boot-path tests belong
  to that fix, not to this slice.
- **Runnable on a fresh install.** The bundled ARB-* name `coder`, `rescue`,
  `planner` and `judge`. `rescue` arrives with METHOD-S1, `judge` with the
  second-family slice, and the one-family refusal (0086) with METHOD-S2. Until
  those land the samples validate and seed but do not run; PROFILES.md tables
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
      representative models `claude-sonnet-5-5` for `coder` and `reviewer`
      and `claude-opus-5-5` for `rescue` and `planner` (decision 0124);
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
    - `descriptions`: per workflow, the bundled top-level `description`. The
      live export's descriptions name the live profiles and routing (a
      DeepSeek or GLM doer, a Sonnet rescue, a Sonnet second judge), which
      the bundle does not have, so each bundled description is written in the
      table in terms of roles (`coder`, `rescue`, `judge`) and, for ARB-fix,
      says that an R3 pass with one eligible judge family gets that family's
      review and then stops with a decision request (0109, 0110);
  - `Generate(exportDir, libDir string, t Table) (map[string][]byte, error)`
    returns every generated file, keyed by its path relative to `samples/`:
    - `<wf>/workflow.json`: the export's manifest with each `model_profile`
      replaced by its role, each `map` literal rewritten, each listed route
      rewritten, and its top-level `description` replaced by the table's; formatting stable (two-space indent, trailing newline);
    - every other file in `<exportDir>/<wf>/`, byte for byte;
    - `<wf>/PROFILES.md`: generated, a header saying it is generated by
      `make arb-samples` and must not be edited, and the alias table
      `| alias | kind | backend | model | ... |` in the format
      `samples/sample_harness_test.go`'s `profileTable` parses, one row per
      role the workflow uses, with the representative model;
    - `_lib/arb/<file>`: every `@lib/arb/<file>` the bundled workflows
      reference, in workflow.json and in their prompt files (each prompt
      starts with `@lib/arb/preamble.md`), plus, transitively, every sibling a
      lib script reaches: sourced (`. "$HERE/<file>"`, e.g. `trust.sh`), run
      (`sh "$HERE/<file>"`, e.g. `risk.sh`, `tamper-gate.sh`), or named
      through a variable (`RUNNER="$HERE/gate-container.sh"`), byte for byte
      from `libDir`.
  - `Generate` returns an error (and nothing) when: a `model_profile` has no
    role; a family literal in the export has no `literals` entry; a `literals`
    entry names a node or pointer that does not hold that literal; a `routes`
    entry's node or live value does not match the export; a
    referenced lib file is missing.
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
  3. no bundled workflow names an `ARB-` profile; every `model_profile` is a
     role in the table;
  4. routes: the bundled ARB-fix's `pick-judge2` has `defaultOutput` `none`
     and its `elig-rescue` sends `rescued` = `yes` to `ok`; every other
     conditional in every bundled workflow equals the export's; the export is
     unchanged (`pick-judge2` default `sonnet`, `elig-rescue` → `block`);
  4b. executed R3 route: walking the bundled ARB-fix graph from `elig-tier`,
     evaluating each conditional with the engine's own condition evaluation
     and following edges, for an R3 pass (`gates.tier` = `R3`, no judge
     required, review verdict approve) that is fresh (`rescued` = `no`),
     rescued (`rescued` = `yes`) and of unknown history (entered through
     `hist-unknown`), visits `review` and ends at `end-no-judge2` in all
     three cases, and never visits `review2-sonnet`;
  4c. lib closure, independent of `Generate`: the test's own expected list of
     `_lib/arb` files (`finalize-pr.sh`, `gates.sh`, `halt-check.sh`,
     `init.sh`, `judge-verdict.sh`, `mark.sh`, `preamble.md`,
     `repro-check.sh`, `slice-check.sh`, `docs-check.sh`, `review-export.sh`,
     `trust.sh`, `risk.sh`, `tamper-gate.sh`, `gate-container.sh`, and any
     further file the doer finds a bundled script reaching, added with the
     line that reaches it) equals the files under `samples/_lib/arb/`;
  4d. descriptions: every bundled workflow.json's top-level `description`
     equals the table's entry for it, and none names `DeepSeek`, `GLM`,
     `Sonnet` or an `ARB-` profile (case-insensitive); the export's
     descriptions are unchanged;
  5. table errors: a copy of the table with one profile removed, one literal
     entry removed, one literal pointer pointing at the wrong value, and one route
     entry whose live value does not match each
     make `Generate` return an error.
- [ ] Confirm it fails.
- [ ] Write `internal/arbgen` (with unit tests in that package for the literal
  rewrite and the lib closure) and `internal/arbgen/table.json`, built from the
  export as merged on main.
- [ ] Add a test in `cmd/arbgen` and see it fail first: the command, pointed at
  a temporary copy of `samples/` that holds a stale extra file under
  `ARB-fix/` and `_lib/arb/` and a changed file in another sample, writes
  every generated file, removes both stale files, and leaves the other sample
  untouched.
- [ ] Write `cmd/arbgen` (its logic in a function the test calls), add
  `arb-samples` to the Makefile, run `make arb-samples`, commit the generated
  files.
- [ ] Before generating any sample, add
  `cmd/arbitron/arb_samples_seed_test.go` and see it fail: boot the in-process
  `cmd/arbitron` composition root (as the other boot tests in that package do)
  with `samples.seed` on and `samples.sourcedir` set to the real `samples/`
  tree, so seeding runs exactly as `main` wires it (revision stamper, mutation
  coordinator, registry, file checker and profile checker all live); assert
  each of the four ARB-* workflows is published in the shared scope and every
  `_lib/arb` file from 4c lands in the shared library byte for byte.
- [ ] Add the bundled judge nodes to `judgePairings` in `samples/family_test.go`
  (each judge node with its doer nodes, as the live graph pairs them), so
  `TestJudgeFamilyDiffersFromDoer` checks them; do not change any other test.
- [ ] Add one paragraph to `samples/_lib/README.md`: `_lib/arb` is generated by
  `make arb-samples` from `scripts/arb/lib`, never edited here.
- [ ] `go test ./internal/arbgen/ ./cmd/arbgen/ ./samples/ ./cmd/arbitron/` passes.
