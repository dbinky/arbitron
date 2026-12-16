# What a project supplies

The method's rules are the same in every project. The toolchain is not. A
project supplies the pieces below with its own tools, and records them in one
methodology doc that defers to the method. Product docs stay about the product:
they say nothing about pipelines, tests or tooling.

## Its risk-tier path map

A map from repository paths to risk tiers, and the dials each tier sets: how
many judges, how much hardening, and whether a race run or a canary is needed.
The highest tier the change touches sets the
depth, and the tier is recomputed if the change grows. See
[rules.md](rules.md#risk-tiers-set-review-depth).

Arbitron's map is [`scripts/arb/lib/risk.sh`](../../scripts/arb/lib/risk.sh):
an areas table where the first matching row wins, an unlisted path is treated
as the conservative middle tier, and bookkeeping-only changes are the lowest
tier.

## Its test gate and baseline

The command or commands that run the suite, and a baseline recorded at the
branch point that a change is compared with. "Is it green?" is the wrong
question; "did this change make something worse?" is the one a baseline
answers, and a recorded baseline makes that answer reproducible across
machines. [rules.md](rules.md) states what the comparison does: a test that
passed at the baseline and fails now is re-run alone, a limited number of
times, and only a complete, consistent run in which the test records a pass
counts as flaky. The baseline is re-recorded by the baseline workflow, on the
gate's own operating system and toolchain, and never edited by a change under
review.

Arbitron's gate is [`scripts/arb/lib/gates.sh`](../../scripts/arb/lib/gates.sh),
and its baseline is recorded by the
[ARB-baseline](../state/orchestrator/arbitron-export/ARB-baseline/workflow.json)
workflow, exported here like the other live workflows.

## Its tamper rules for its own contracts

The shared tamper gate protects tests and known configuration in every project.
It does not know a project's manifest schema, its REST or MCP shapes, its
runner protocol, its database schema or its `@lib` script interfaces; those are
the project's own contracts. Protecting them is an extension point:
[rules.md](rules.md) describes both what the shared gate checks and what it
does not check.

A project adds its own wrapper rules on top, each with the same properties: a
finding that fails the pass outright, a finding a judge may rule on, and an
authorization that only the recorded approved plan can give, keyed exactly.
Prose, a comment or a later edit to the plan authorizes nothing, and a
`- [n/a]` step authorizes nothing.

Arbitron's wrapper is
[`scripts/arb/lib/tamper-gate.sh`](../../scripts/arb/lib/tamper-gate.sh).

## Its root-test convention and entry points

What a real entry point is in that project, and how a root test is named and
driven: the package and test name, the surface it goes through, and how a call
from another package is written. A slice ends at a real entry point. For a Go
entry point the root test calls it directly in code — a mention in a comment
or a string does not count. For a slice whose behaviour is a file (a skill, a
script or a CI step) the entry point is that file's repository path, and a
bats root test names the path outside comments and exercises the file by
running it or by loading and parsing it. See
[rules.md](rules.md#slices-are-vertical-and-small).

Arbitron's slice checker is
[`scripts/arb/lib/slice-check.sh`](../../scripts/arb/lib/slice-check.sh). It
reads a plan's front matter for `root_test`, `entry_point`, `scope_paths`,
`depends_on`, `produces` and `consumes`, checks the plan for size, verticality
and steps, and records the checked copy that later authorizes edits.

## Its profiles and model families

Which roles its workflows name, which model aliases fill those roles, and which
families those aliases belong to. Bundled workflows name roles, not one
install's aliases, so an adopter points the method at their own models by
editing a short list of profiles. A judge must never be the doer's family, so
the defaults have to span at least two families.

Arbitron's defaults are recorded in
[decisions 0068 to 0071](../decisions/0068-bundled-workflows-name-role-aliases.md),
and they say, in order: bundled workflows name role aliases (planner, doer,
judge, second-judge, rescue, interviewer, toil) rather than one install's
aliases; the defaults name two families, doers and toil on one and judges on
the other, and a role whose family has no working login or connection is
"defined, not runnable" with validation saying exactly what to add; each
default follows a provider tier rather than pinning a fixed model version, so
none goes stale between releases, and a provider whose models cannot be
discovered without a model call is the stated exception, naming a fixed model
([decision 0072](../decisions/0072-the-codex-route-is-discovered-so-openai-defaults-follow-a-tier.md));
and a default an adopter deletes stays deleted, recorded by a per-alias marker,
with one exception: the first startup of the release that brings the bundled
list offers an upgraded install every legacy default it lacks once, even one
deleted before the upgrade, and deleting it again is permanent
([decision 0073](../decisions/0073-an-upgrade-offers-only-the-legacy-defaults-it-lacks.md)).

## Its product record

The documents the orchestrator answers questions from, and cites when it
answers on the owner's behalf: a charter, a spec, designs, idea docs and
answered decisions. This is the piece that decides whether the method works. If
the record cannot answer ordinary product questions, the orchestrator either
invents a rule or raises a decision request every cycle.

A project with no product record needs one before the method pays off:
[README.md](README.md) lists that among the conditions.

Arbitron's product record is its specs and designs under
[docs/specs](../specs/) and [docs/designs](../designs/); its features are idea
docs under [docs/ideas](../ideas/).
