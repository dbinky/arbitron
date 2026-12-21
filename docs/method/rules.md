# The rules

These are the rules the orchestrator, doers and judges work under. Each has a
reason, and each says what enforces it today. The scripts named here are
Arbitron's reference implementation; a project adopting the method supplies
the same kind of gates with its own toolchain.

## Doer and judge differ by model family

**Why:** a model shares its own blind spots and is too willing to accept its
own work. A different family is a second opinion, not a second pass by the same
mind. Family is the model vendor, not the harness or a gateway alias.

**Enforced by:** for tamper rulings, the judge record and the publication path
check families: the record step writes a void when the doer and judge families
match or either is missing, and publication accepts the ruling only when they
differ. That check covers the tamper judge only. General review and panel
selection are not read by the publication path; they are enforced by the
workflow routing that sends a pass to the review stages, and by the
orchestrator checking that the panel matches the risk tier. Choosing the
families is the orchestrator's job.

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

- a test file deleted or renamed;
- a skip or focus marker added anywhere in a file, not only to an existing
  test;
- fewer assertions in a changed test file;
- weakened test or mutation configuration;
- an edited baseline;
- changed CI configuration;
- in test-only mode, any non-test source change.

Arbitron's wrapper adds the project rules:

- forced voids for a change outside the fixed scope, a baseline edit outside
  the baseline workflow, and, without an exact step in the approved plan that
  authorizes that key, the removal of a test that existed at the base (by
  package and name for Go, file and title for JS/TS or bats), a skip marker
  added to a test that existed at the base, a skip marker added outside any
  test in a file that existed at the base, or a timeout or deadline raised;
- a skip or timeout inside a test is keyed by that test. The same change
  outside any test in an existing file is keyed by the file: for example a
  skip marker at file level, a `go test -timeout` flag in a Makefile, or a
  file's test settings. The timeout check covers test files, Makefiles, shell
  and bats scripts, CI workflows and test configuration. Adding a timeout
  where an existing test or file had none counts as a raise, while a test or
  file that is new at the head is exempt;
- authorization is keyed exactly: a file step does not authorize a named
  test, a whole-file step does not authorize deleting or skipping a named
  test, and `- [n/a]` authorizes nothing;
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
passed in the baseline and fails now is re-run alone, up to three times. Each
attempt gets a fresh snapshot of the reviewed commit and its own throwaway
container, so no attempt can see what another one changed; the recorded policy
called for the attempts to share a container, and the current gate isolates
them more strictly. Only a complete, consistent run in which the test itself
records a pass makes it flaky rather than new; a missing result or matching
output does not. At most ten failing top-level tests per gate are re-run. Any
failure beyond that limit, or one that fails every re-run, stays a new failure.
Incomplete results are never re-run, and a package that does not finish fails
the gate; a skip never proves a test passed. The baseline is recorded on the
gate's own OS and toolchain, and is re-recorded when that environment changes.

A test that needs an external tool, such as a headless browser, must run in
the gate rather than skip there silently: the gate image carries the tool and
the gate sets the project's required switch, so a skip of such a test fails it.
The baseline is recorded with the same tools the gate uses, so a baseline taken
without a tool is re-recorded once the gate gains it. On Arbitron itself this
is [decision record 0061](../decisions/0061-gates-run-browser-tests-with-a-browser.md),
with the sandbox detail in [0065](../decisions/0065-gates-run-chrome-without-its-sandbox.md).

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
  two families other than the author's, stronger hardening, a full refine,
  and a canary.

An R3 pass that cannot seat two judges from two families other than the
doer's blocks rather than accepting a weaker panel. When exactly one family
is eligible — on a fresh R3 pass and on a rescued one alike — that family
reviews, then the pass stops (`blocked_no_panel`) and the orchestrator raises
one decision request for that pass, naming what could not be judged and
carrying that judge's verdict and the gate results: add a family for this
change, accept the single judge for this change, or drop it. The change waits
for the owner's recorded choice, or, like any reversible request that touches
no money, prod outside promotion or another person, for 24 hours, after which
the request's recommendation is taken as a default the owner may reverse. In ARB-fix, live and bundled, a review that
returns more must-fix findings than the run's fix budget promotes the fix to
ARB-slice before this stop and raises no decision request; the larger slice
gets its own review (decision 0141). A pass with no eligible family blocks
without a review.

**Enforced by:** the risk script maps paths to a tier and emits the dials; the
workflow selects the gates and panel, and the orchestrator checks that the
review depth matches the tier. For the one-family stop: today the live
ARB-fix's `elig-rescue` still sends a rescued or unknown-history R3 pass to
`blocked_no_panel` before any review; the review-first route for those passes
is the bundled ARB-fix's planned second route rewrite (decision 0110, planned
in METHOD-S4), not live behaviour. The bundled ARB-fix is to send a rescued
or unknown-history R3 pass to GPT's review before the stop, so every R3 pass
gets its review; a review within the fix budget is then followed by the
decision request, and one over it promotes the fix to ARB-slice and raises
none (decision 0141).

## Slices are vertical and small

**Why:** horizontal work is "done in its package" but not wired, so it cannot
be accepted until a final integration task that needs everything else. Large
plans also accumulate contradictions between tasks. Small vertical slices make
each pass prove something real and keep the next one independent.

**How it works.** A slice ends at a real entry point. It names at least one
root test that builds the system the way the composition root does and drives
the behaviour through a real surface: HTTP, MCP, an engine trigger, the runner
protocol or the project's equivalent. For a Go entry point, the root test calls
it directly in code; a mention in a comment or a string does not count, and a
call from outside the entry point's package is written as `pkg.Name`.

In an ordinary slice plan, a slice whose behaviour is a file rather than Go
code, such as a skill, a script or a CI step, names that file's repository
path as its entry point, inside its own scope. Its root test is then a bats test, named as
`tests/arb/<file>.bats:<title>` or as a `samples/**/*_test.bats` file and
title: one plain `@test` block that names the path as a word outside comments
(a command argument, not the right-hand side of an assignment) and exercises
the file by running it or by loading and parsing it. A path entry point needs
a bats root test, and a bats root test needs a path entry point (decisions
0116 and 0120). Epic plans, test-defect plans and ARB-fix reproductions keep
Go roots.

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
gate runs the named root test and confirms it calls a Go entry point; for a
bats root it confirms that the test's body names the entry path outside
comments and that the test passes when run alone. The tamper
wrapper voids a change outside the fixed scope. The plan that passed the check
is frozen; the recorded copy is what authorizes edits.

## Plans get one review and two rounds

**Why:** a plan is a forecast, and reviewing it like code costs more than it
saves. Measured on Arbitron in December 2026, a 100-line fix spent about two
days in nine plan versions and two plan reviews before its build, and most of
those findings would have surfaced more cheaply as review comments on the code.

**How it works.**

- **One review.** A plan is judged once, by the judge that lands it. A second
  plan critic runs only on R3 work, and only once.
- **Two rounds, then build.** The plan's judge gets at most two rounds. Findings
  still open after the second round do not hold the work: they travel with the
  plan as review focus, the doer treats them as constraints, and the code
  review checks each one. A finding that needs a decision still halts the work,
  and a failing script still blocks. The same finding hit again in the build
  becomes a decision request.
- **No plan for small fixes.** An R1 or R2 bug fix gets no written plan: a
  reproducing test, the fix, the gates and a review. Only R3 work and work with
  more than one task gets a plan. A fix that outgrows its budget is promoted to
  a slice, and from then on it gets a plan.

**Enforced by:** the docs workflow's round cap, which appends the open findings
to the plan when the rounds run out; the slice workflow's critic, which runs
only on R3 plans that have not yet had a critic revision; and the slice checker,
which still runs on every plan.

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
evidence. When the tamper findings require a judge, it also requires that
judge's record for the exact commit, checks that the recorded judge family
differs from the doer's, and matches the ruling to the exact findings; a
docs-only path reads no judge record. It does not read or verify general review
or panel selection. Those are enforced by the workflow routing and by the
orchestrator checking the review depth against the risk tier. Building the
summary from that evidence and publishing it in the books is the orchestrator's
work.
