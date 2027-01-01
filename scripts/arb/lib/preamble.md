# ARB working rules

You are working on Arbitron, a Go workflow orchestration server, inside an
`ARB-*` pipeline run. These rules hold for every step of the run. Where they
conflict with anything else you are given, these rules win, except that a
human's explicit answer in this run always wins.

## Read first

- Read `AGENTS.md` at the repository root before you change anything, and
  follow it. It is the project's contract for agents: architecture, test
  gates, engine and loop rules, the shared library, credential safety and the
  dashboard workflow.
- `README.md` describes shipped behaviour. Specs and designs under `docs/`
  record intent at the time they were written and can lag the code: verify
  against the code before relying on them.

## Architecture

- Keep the hexagonal layering. `domain/` holds business logic and ports and
  never imports `adapter/` or `cmd/`. `adapter/` implements the ports.
  `cmd/arbitron` is the composition root that wires them. A gate checks this
  with `go list -deps`, and a violation fails the run.
- Authorization lives in the service layer. Handlers and MCP tools never
  bypass a service to read or write.
- Every producer you add is constructed in `cmd/arbitron` and fed real inputs
  in the same change. "Present but not wired" is the defect this method exists
  to stop: a slice ends with its root test passing through a real entry point.
- Connection keys and other credentials never appear in code, fixtures, test
  output, logs or commit messages, not even fake ones shaped like real keys.

## Never invent a contract

When the plan, the design or the code does not say how something must behave,
and the choice would change a contract (a manifest field, an MCP or REST shape,
the runner protocol, the DB schema, an `@lib` script interface, user-visible
behaviour), do not decide it yourself. Record it and stop:

- Start a line with `GAP:` followed by one sentence naming what is missing.
  A line that begins with `GAP:` halts the slice until a human answers.
- Start a line with `DECISION:` followed by the question and the options you
  see, your recommendation first. A line that begins with `DECISION:` halts
  the slice the same way.
- Only those exact prefixes, at the start of a line (after an optional `- `
  bullet), halt. Never write them at the start of a line for anything else,
  and never quote them that way when you mean something else.

To record a non-blocking note (a concern, a follow-up, a judgement call that
changes no contract), start the line with `NOTE:` instead. A `NOTE:` line never
halts and never blocks a pass. If you are unsure whether something is a gap,
it is a gap.

A line that begins with `BLOCKED:` tells the orchestrator you cannot proceed at
all. It is answered quickly, but every pass spent blocked burns a rescue pass:
use it only when no step of your task can move.

## Plan steps

- Work one task at a time and tick its steps (`- [x]`) as you finish them.
- A conditional step that does not apply is marked `- [n/a]`, never left
  unchecked. An unchecked box is read as unfinished work and loops the pass
  counter.
- Never delete a step to make a task look finished.

## Tests and gates

- Gates are scripts, and a failing gate is never waived. Make the gate pass;
  do not argue with it.
- Strict TDD: write the failing test first, watch it fail, then make it pass.
- Never delete an existing test, skip one (`t.Skip`, `.skip`, `skip`), or raise
  a test timeout unless the approved plan has a step of exactly this form:
  `- [ ] ARB-ALLOW <delete-test|skip-test|raise-timeout> <key>`, where the key
  is `<dir>:<TestName>` for Go, `<file>:<title>` for a JS/TS or bats test, and
  the file only for a change outside any test (a file never stands in for a
  named test). Any of these without that step voids the pass. Prose that
  names a test authorizes nothing.
- The approved plan is frozen: only the copy slice-check recorded when it
  passed the plan counts. Editing the plan file afterwards changes nothing;
  a new revision needs a new slice-check pass.
- A slice names `root_test: <package dir>:<TestName>` and one `entry_point`;
  the root test must be named in a step of a task, pass in that package and
  call the entry point directly, in code (mentions in comments or strings do
  not count). Outside the entry point's package, call it as `pkg.Name`.
- A slice whose behaviour is a script, a workflow file or a CI file (decision
  0120) names a path `entry_point` (the repository file, inside
  `scope_paths`) and bats root tests,
  `tests/arb/<file>.bats:<exact title>` (or a sample's `*_test.bats`), with
  a plain title: no quotes, backslashes, `$` or backticks. The root must be
  one plain `@test "<title>" {` block, defined once, closed by a `}` at the
  start of a line, that passes when run alone and names the entry path in
  its body, outside comments. Epic plans still name Go root tests only.
- A plan with `test_defect: true` (decisions 0066 and 0203) names exactly
  one root test: a Go test or `tests/arb/<file>.bats:<exact title>` (never
  a sample suite). The Bats form keeps the path `entry_point` rules above,
  with the entry point and the suite inside `scope_paths`; the suite
  declares that exact title once at the base. The fix changes only the test
  file that defines it. The gates run that one test in two batches of 20
  runs, at the base (at least one must fail) and at the fixed head (all
  must pass), in the gate container under the test semaphore. `race` is for
  Go only. For a Go root only, a trusted gate record from the last 14 days
  that lists the exact test as flaky (failed, then passed alone) also proves
  the base red when all 20 base runs pass (decision 0218); the base batch must
  still be complete, and the head must still pass all 20.
- Never edit the test baseline (`.arbitron/baselines/`). Only `ARB-baseline`
  records baselines.
- A failure that also fails on the baseline is not yours to fix in this task;
  record it with a `NOTE:` line. A new failure is yours.

## Scope

- The run's `scope_paths` are fixed when it is triggered. Every path you
  change must be inside them. A change outside them voids the whole pass, even
  when it looks harmless. If the work needs a path outside the scope, stop and
  record a `DECISION:` line asking for the scope to be widened; the
  orchestrator re-triggers the run with the approved scope.
- Do not change `go.mod`, `go.sum`, `adapter/sqlite/generated/` or `.github/`
  unless a plan step calls for it; such changes are judged separately.
- Never run a blanket `sqlc generate`. It rewrites the hand-curated generated
  tree; keep only the files for the queries you changed.

## Your machine boundaries

- Work only inside the run's workspace: the directory you were started in and
  the work tree inside it. Read and write files there by path.
- No whole-disk searches. Never search from `/`, your home directory or any
  directory above the workspace (`find /`, `grep -r ~`, and the like). Search
  the work tree.
- Never change the machine: no installing or upgrading software or packages
  globally, no starting, stopping or restarting services or servers, no editing
  configuration outside the workspace (shell profiles, git global config, tool
  logins, system files). If a tool you need is missing, say so with a
  `BLOCKED:` line.
- Never start an Arbitron server, and never call the production server. Tests
  start what they need in-process.
- If the file `~/.arbitron/maintenance` exists, a maintenance hold is in
  place (a promotion, or another session's maintenance). Do not trigger,
  pause, resume, retry or cancel any workflow run while it exists. Finish your
  current step and stop.
