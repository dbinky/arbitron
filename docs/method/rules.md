# The rules

These are the rules the orchestrator, doers and judges work under. Each has a
reason, and each says what enforces it today. The scripts named here are
Arbitron's reference implementation; a project adopting the method supplies
the same kind of gates with its own toolchain.

## Doer and judge differ by model family

**Why:** a model shares its own blind spots and is too willing to accept its
own work. A different family is a second opinion, not a second pass by the same
mind. Family is the model vendor, not the harness or a gateway alias.

**Enforced by:** the judge record and publication path check the doer and judge
families and refuse a judge from the doer's family. The risk tier decides how
many judges a pass needs; choosing those families is the orchestrator's job.

## Gates are scripts, not opinions

**Why:** a failing script is a fact. A model can be persuaded, rushed or
confused; it can also be right about a finding and still have no authority to
waive a failure.

**Enforced by:** the gate script emits one verdict, and publication reads only
that verdict for the exact commit. A model may add a check, never remove one.
A judge can void a pass or clear an explicitly judgeable finding; it cannot
waive a failing gate.

## Tamper gates protect tests and contracts

**Why:** an agent under pressure will weaken the test that judges it, skip the
slow case, raise the timeout, or edit the contract to match its code. The
cross-family judge is the second line, not the first.

**What the scripts check today.** The shared tamper gate compares the base and
the head and reports:

- a test deleted or renamed;
- a skip marker added to an existing test, including focused or skipped test
  syntax;
- fewer assertions in a changed test file;
- weakened test or mutation configuration;
- an edited baseline;
- changed CI configuration;
- in test-only mode, any non-test source change.

Arbitron's wrapper adds the project rules:

- forced voids for a change outside the fixed scope, a baseline edit outside
  the baseline workflow, and a test deleted, skipped or given a raised timeout
  without an exact step in the approved plan that authorizes it by name;
- judgeable findings for changes to `go.mod` or `go.sum`, generated sqlc files
  and CI configuration;
- authorization comes only from the recorded approved plan. Prose, a comment or
  a later edit to the plan file authorizes nothing.

**What it does not check.** The script does not know a project's manifest
schema, API or MCP shape, runner protocol, database schema or script interface.
Protecting those contracts is a project extension point, added as extra wrapper
rules, or a review convention. It is not something the shared tamper gate does
for you.

**Enforced by:** the shared gate and the project wrapper, whose forced findings
fail the pass. Judgeable findings pass only with a judge's ruling, and no
ruling clears a forced void.

## Test gates compare against a recorded baseline

**Why:** a suite already has failures. The question is not "is everything
green?" but "did this change make something worse?" A baseline also makes the
comparison reproducible across runs and machines.

**What the scripts check today.** The gate runs the suite and compares each
test and package with the baseline recorded for the branch point. A test that
passed in the baseline and fails now is re-run alone, up to three times, in the
same container. It counts as a new failure only if it fails every time;
otherwise it is recorded as flaky in the gate's evidence. Incomplete results
and a package that does not finish fail the gate; a skip never proves a test
passed. The baseline is recorded on the gate's own OS and toolchain, and is
re-recorded when that environment changes.

Arbitron's gate runs its browser tests with a browser, so its baseline is
recorded with the same browser. In the gate container Chrome runs without its
own sandbox, and the few tests that deliberately require a sandboxed browser
are left to CI; the rest still fail the gate when broken.

**Enforced by:** the test gate script. A model neither performs nor waives the
re-runs.

## Risk tiers set review depth

**Why:** a docs fix and a change to the engine's resume semantics do not need
the same panel, the same hardening or the same canary. Spending the same review
on both wastes the expensive review where it matters least.

**How it works.** A project maps its paths to risk tiers. The highest tier the
diff touches sets the dials, and the tier is recomputed if the diff grows.
Arbitron's tiers are:

- **R1: docs and bookkeeping.** One judge from another family; no hardening,
  race run or canary.
- **R2: ordinary code, adapters, tooling and bundled workflows.** One judge
  from another family, hardening and a race run, a short refine, and a canary
  when the change reaches the command, HTTP, MCP or sample surfaces.
- **R3: contracts, security, data and live shared material.** Two judges from
  two families other than the author's, stronger hardening, a full refine, a
  canary, and the owner's approval for contract, migration and shared-library
  changes.

If a rescue leaves only one eligible family to judge an R3 pass, the run stops
instead of accepting a weaker panel. That family reviews, and the owner reads
the change as the second judge.

**Enforced by:** the risk script maps paths to a tier and emits the dials; the
workflow selects the gates and panel, and the orchestrator checks that the
review depth matches the tier.

## Slices are vertical and small

**Why:** horizontal work is "done in its package" but not wired, so it cannot
be accepted until a final integration task that needs everything else. Large
plans also accumulate contradictions between tasks. Small vertical slices make
each pass prove something real and keep the next one independent.

**How it works.** A slice ends at a real entry point. It names at least one
root test that builds the system the way the composition root does and drives
the behaviour through a real surface: HTTP, MCP, an engine trigger, the runner
protocol or the project's equivalent. The root test calls the named entry point
directly in code; a mention in a comment or a string does not count, and a call
from outside the entry point's package is written as `pkg.Name`.

A slice also:

- stays small: at most about eight plan tasks and at most one R3 area;
- lists its dependencies and consumes only names already on the base branch or
  produced by a slice it depends on;
- gives every task real steps, with `- [n/a]` for a conditional step that does
  not apply;
- halts only itself on a gap, not the whole epic;
- has a fixed scope from the moment it is triggered. Widening it needs the
  owner's approval and a new run.

**Enforced by:** the slice checker rejects a plan that is not vertical, is too
large, consumes a missing producer, or has a task without steps. The wiring
gate runs the named root test and confirms it calls the entry point. The tamper
wrapper voids a change outside the fixed scope. The plan that passed the check
is frozen; the recorded copy is what authorizes edits.

## Two strikes go to the rescue model

**Why:** a doer that has failed the same task twice is not converging. Another
pass with the same model tends to repeat the same mistake; a stronger model
with the prior failures in front of it is cheaper than a loop.

**How it works.** A strike is a pass voided by the tamper gate or failed by its
gates. The bookkeeping counts both in one strike total per task, so any two
strikes on the same task, in any combination, send it to rescue. A progress
pass does not reset the strikes, and rescue is sticky once a task reaches it.
Before the second strike the task simply retries with its default doer.

If the same failure recurs after the rescue doer's fix, the task stops and the
question goes to the owner as a decision request. A different failure keeps the
task on rescue.

**Enforced by:** the mark script counts voids and gate failures together and
reports the retry, rescue or stop action; the workflow routes on that result.
The orchestrator makes sure the rescue result reaches the books.

## "Done" is proven by an evidence pack

**Why:** an agent declaring victory is not evidence. "Done" has to point at a
specific commit, the checks that ran on it, and the review that accepted it.
Anything less cannot be audited later or distinguished from green theater.

**What it contains.** For a task or an epic, the evidence pack records:

- the approved plan and the hash it was checked at;
- the gate summary for the exact reviewed commit, including the named root
  tests and any flaky re-runs;
- the tamper findings and the judge verdicts, with their families;
- the pull request, its merge commit, or the recorded reason it is still
  waiting;
- the pass, strike and rescue history.

A judge approval without a passing gate for the same commit does not count, and
a gate pass without the review does not either.

**Enforced by:** the publication path refuses to push or merge without gate
evidence and, when required, a judge record for the exact commit. Building the
summary from that evidence and publishing it in the books is the orchestrator's
work.
