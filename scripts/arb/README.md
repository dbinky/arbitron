# ARB script library (`@lib/arb`)

The deterministic scripts behind the ARB workflows. Sources live in `lib/`,
tests in `tests/arb/` (`make test-arb`). `install-lib.sh` installs them into
the run owner's private `@lib/arb/` and installs the trusted tools (below).

| Script | Role |
|---|---|
| `init.sh` | creates or resumes the work branch; its output is the run's trusted identity |
| `risk.sh` | classifies paths into tiers R1–R3 |
| `slice-check.sh` | checks a slice plan and records the approved copy |
| `tamper-gate.sh` | the shared tamper gate plus ARB's own rules |
| `gates.sh` | every deterministic gate on one commit; writes the evidence |
| `gate-container.sh` | the throwaway container `gates.sh` runs branch code in, under the seccomp profile `gate-seccomp.json` beside it (a byte copy of `deploy/dev/seccomp-dev.json`; missing means no container) |
| `finalize-pr.sh` | pushes the evidenced commit and opens or updates the PR |
| `mark.sh` | the pass marker |
| `plan-progress.sh` | the next open task of the approved plan at HEAD; refuses a plan edited beyond its boxes |
| `arb-start-check.sh` | ARB-slice's start binding: fresh branch, required merges on the base, the plan the epic approved |
| `epic-plans.sh` | ARB-epic's plan check: index against plans, slice-check on each, epic rules (deps DAG, scope, attempt slugs), halts |
| `plan-strict.pl` | the strict plan reader `epic-plans.sh` runs before slice-check: lossless front matter, bounded work, fences and checkboxes held exactly |
| `epic-dispatch.sh` | ARB-epic's dispatcher, the only writer of an epic's `state.json`; `--approve` pins a checked, critic-approved commit as the next plans generation; `--cycle` (in `epic-cycle.sh`) runs one cycle: requests, reconciliation against the engine and GitHub, at most one merge or start, and the result. `--merges owner` (required: `owner` or `auto`) sends no merge and reports eligible PRs; an attended orchestrator session merges them (decisions 0009, 0111) |
| `epic-publish.sh` | ARB-epic's Stage 4: `--plans` publishes the approved plans commit from the epic's trusted repo to `arb/<epic>-plans-g<n>` and opens or adopts the PR into the epic branch |
| `arb-admission.sh` | the shared admission record for every `ARB-*` run: `--reserve` (capacity `min(8, limit)`, a slice start also reserves its review), `--sweep` (the one automatic release rule, and the hourly watch's report), `--restore` and `--release` for the orchestrator |
| `trust.sh` | the trust boundary, sourced by the others |

## Trust model

The header of `lib/trust.sh` has the full statement. In short:

- **Trusted:** script arguments (the manifest), the init node's output, and
  files under the trusted root (`${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}`),
  which only script nodes write. Everything a doer can influence is untrusted:
  the work tree and its git metadata, workspace files, agent outputs and free
  variables.
- **Approvals are records, not variables.** `slice-check.sh` reads a plan once
  and writes that copy and its verdict to
  `evidence/<run_id>/plan/<sha256>.{md,json}`. The gates, the tamper gate and
  finalize trust a plan only through that record, and only when it records a
  pass.
- **Trusted tools come from main.** `finalize-pr.sh` runs only
  `<trusted root>/bin/redaction-check.sh`, and `tamper-gate.sh` defaults to
  `<trusted root>/bin/tamper-gate.sh`. `install-lib.sh` copies both from
  `main`, with `docs-paths.sh`, the docs-only classifier CI uses. A missing
  scanner refuses the push.
- **The server's own API.** `install-lib.sh` records `<base-url>/api/v1` as
  `<trusted root>/api-url` when the base URL is loopback. Scripts that read
  the engine (`trust.sh` `arb_api_url`, `arb_api_get`) use only that address.
  The server runs in local auth mode, so no token is involved.
- **Branch code runs on snapshots.** Each gate gets a fresh copy of one
  commit, run in the gate container. Evidence and baselines stay outside it.

## Gate result cache

A gate that passed on a commit is not run again for the same inputs:
`gates.sh` keeps each pass of build, go-tests, race, dashboard,
embedded-dist and scripts in `ARB_GATE_CACHE` (default
`<trusted root>/gate-cache`, `off` to disable), keyed by the head and base
commits, the tier, the gate scripts, the environment (runner, seccomp
profile, pinned image id, cache paths, limits) and each gate's own inputs
(limits, baseline, named tests, raced packages). Every key part is hashed
from a file written with a checked status, by a hash command whose status is
checked; any failure means no reuse. An entry holds the gate's logs: every
log a pass of that gate leaves on that commit (including `npm-ci.log`, the
Go stderr logs, `vet.log`, `shellcheck.log` and `sh-tests.log` where they
apply). A cached go-tests or race pass is not taken on trust: its `go test`
log is parsed and judged again against this run's `go list` (or raced
packages) and this run's baseline. A pass with a flaky test is never kept.
Failures are never cached. A reused gate says so (`reused: true`, and a
`reused` list in the summary), and its logs are copied into this run's logs
for the secrets gate. The race baseline at a base is always raced at the
base.

`ARB_GATE_FRESH=1` is one authoritative run from scratch: no cache entry is
read or written, and the base's baselines are recorded privately for the run
(the stored ones are neither read nor changed, and the secrets gate takes
test-name exemptions only from them). A gate that fails moves the head's
generation on and removes every cached pass of that gate at the head; a run
that began before that never publishes a pass afterwards.

Go's test results are never reused: every `go test` runs with `-count=1`.
With the container runner, the gate image must resolve to an image id
(`docker`/`podman image inspect`); every container of the run starts from
that id, and an image that cannot be pinned exits 2.

The cache root must be a dedicated directory: a plain absolute path with no
control character, through no symbolic link, physically outside the
workspace and work tree, not holding the trusted root, and new, empty or
marked by `gates.sh` (`.arb-cache`). Everything in it must be this user's,
writable by no one else, and no symbolic link; anything else exits 2.
`gates.sh` makes everything there under umask 077. Only directories named
by a full commit id are pruned.

## Go test time limits

`gates.sh` gives every `go test` one `-timeout`: `ARB_RACE_TEST_TIMEOUT`
(default `300m`) for each run with `-race` (the race baseline at the base,
the head's race suite and its re-runs), `ARB_GO_TEST_TIMEOUT` (default `30m`)
for every other run. Both must be `0` or a Go duration of at most `1000h`
(no sign, a fraction of at most 9 digits); a set but empty value, or anything
else, exits 2 before any gate runs.

## The tamper judge

`gates.sh --record-judge` writes the judge's rulings to the evidence, with
the doer's and the judge's model families taken from manifest arguments.
`finalize-pr.sh` accepts the ruling only when all of these hold:

- it covers exactly the findings that were judged;
- every judgeable finding has a legitimate ruling;
- the two families differ.

The judge's content is trusted as an LLM verdict, by design. A judge can clear
judgeable findings or void a pass. It can never waive a failing script gate or
a forced void.

Risks we know about and have not closed are listed in `RESIDUAL-RISKS.md`.
