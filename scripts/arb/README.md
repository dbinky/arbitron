# ARB script library (`@lib/arb`)

The deterministic scripts behind the ARB workflows. Sources live in `lib/`,
tests in `tests/arb/` (`make test-arb`). `install-lib.sh` installs them into
the run owner's private `@lib/arb/` and installs the trusted tools (below).

| Script | Role |
|---|---|
| `init.sh` | creates or resumes the work branch; its output is the run's trusted identity; sets the clone's local git identity from `<trusted root>/git-identity.json` when that file is valid; a resumed branch (fresh clone or reused work tree) merges its target first (see "Resuming a work branch" below) |
| `risk.sh` | classifies paths into tiers R1–R3 |
| `slice-check.sh` | checks a slice plan and records the approved copy |
| `tamper-gate.sh` | the shared tamper gate plus ARB's own rules |
| `gates.sh` | every deterministic gate on one commit; writes the evidence |
| `gate-container.sh` | the throwaway container `gates.sh` runs branch code in, under the seccomp profile `gate-seccomp.json` beside it (a byte copy of `deploy/dev/seccomp-dev.json`; missing means no container) |
| `gate-reaper.sh` | removes gate containers whose runner is gone (see "Gate containers" below) |
| `shell-suites.sh` | which shell suites a change can reach, for the per-task gate (see "The per-task gate" below) |
| `finalize-pr.sh` | pushes the evidenced commit and opens or updates the PR |
| `mark.sh` | the pass marker |
| `plan-progress.sh` | the next open task of the approved plan at HEAD; refuses a plan edited beyond its boxes |
| `arb-start-check.sh` | ARB-slice's start binding: fresh branch, required merges on the base, the plan the epic approved |
| `epic-plans.sh` | ARB-epic's plan check: index against plans, slice-check on each, epic rules (deps DAG, scope, attempt slugs), halts |
| `plan-strict.pl` | the strict plan reader `epic-plans.sh` runs before slice-check: lossless front matter, bounded work, fences and checkboxes held exactly |
| `epic-dispatch.sh` | ARB-epic's dispatcher, the only writer of an epic's `state.json`; `--approve` pins a checked, critic-approved commit as the next plans generation; `--cycle` (in `epic-cycle.sh`) runs one cycle: requests, reconciliation against the engine and GitHub, at most one merge or start, and the result. `--merges owner` (required: `owner` or `auto`) sends no merge and reports eligible PRs; an attended orchestrator session merges them (decisions 0009, 0111) |
| `epic-publish.sh` | ARB-epic's Stage 4: `--plans` publishes the approved plans commit from the epic's trusted repo to `arb/<epic>-plans-g<n>` and opens or adopts the PR into the epic branch |
| `arb-admission.sh` | the shared admission record for every `ARB-*` run: `--reserve` (capacity `min(ceiling, limit)`, where the ceiling is `arb_total` from the trusted root's `shares.json` when that is a regular file (not a symlink) holding one JSON object with an integer `arb_total` from 1 to 20 and a UTC `computed_at` within the preceding 12 hours (never in the future), and otherwise 8, including on any read error (decisions 0137, 0188, 0191); a lower ceiling only stops new admissions; a slice start also reserves its review), `--sweep` (the one automatic release rule, and the hourly watch's report), `--restore` and `--release` for the orchestrator |
| `trust.sh` | the trust boundary, sourced by the others |

## Resuming a work branch

Before it reuses or replaces an existing work tree, `init.sh` refuses a detached
HEAD, an existing merge in progress, and any staged, unstaged or untracked change
(ignored paths apart), including inside an initialized submodule, whether or not
a merge is needed (record 0204). Nothing is fetched, replaced or written. Index
flags and stale stat data do not hide an edit; submodules are inspected through a
clean view, and unsafe or failed submodule inspection fails closed.

On both resume paths `init.sh` merges the fetched target into `arb/<slug>`
before it reports success (decision 0201). A fresh clone uses its own
`origin/<target>`. A reused work tree never fetches: the trusted repo fetches the
target and hands the objects over as a local pack. If the branch already holds
the target tip, nothing changes; otherwise there is one merge commit, with the
old head and the target tip as its parents. `base_sha` is the merge-base with
that target (its tip after a merge), `head_sha` the head after init, and
`merged_target` is true only when this run made the merge commit.

A reused work tree's config, attributes and index are under a doer's control, so
none of them decides the merge:

- **Decision.** `git merge-tree` runs in a private scratch repository that holds
  only the two histories, with its own config and an empty attribute source.
  Filters, merge drivers, attributes (tracked ones included) and rename settings
  therefore do not apply. A conflict names the target and paths on stderr and
  nothing is touched; nothing resolves it automatically.
- **Identity.** A merge commit needs a configured work-tree `user.name` and
  `user.email` (the trusted root's record is written there when valid). The
  environment, global and system config and git's guesses do not count.
- **Publication (record 0205).** `git checkout --no-overwrite-ignore --detach`
  checks the verified merge out, so an ignored file is never overwritten. Then
  `git update-ref` moves the branch with the old head as its expected value, and
  `git symbolic-ref` reattaches HEAD with no second checkout.
- **No rollback.** A failure or interruption leaves git's state as it is,
  possibly detached or dirty, and the next run refuses it.

Each of these failures exits 1 with no output and a reason on stderr, which halts
the run for a decision. No hook, signer, fetch or transport runs. Init also
exits 1 when a merge is already in progress, or when the git directory or its
HEAD, refs, objects, index or reflog would lead a write outside the workspace
(symbolic links included).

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

## Reusing a pass

A full gate run that asks for exactly what an earlier full run passed gets that
pass instead of running the suites again (decision 0166, item 1). This is the
usual case when `ARB-review` gates the commit `ARB-slice` has just passed.

- **What must match:** both commits, the bytes of every gate script (the shared
  tamper gate included), the container image's id, the effective tier, the named
  tests, every limit, the approved plan apart from ticked task boxes, and the
  parts of the baseline a pass depends on.
- **Who writes it:** only `gates.sh`, from its own completed container run with
  verdict `pass`, to `<trusted root>/reuse/<head>/`. A part (`--only`) run never
  stores or takes one. Any doubt means a normal run, and stderr says why
  (`gates: no reuse: ...`).
- **How to tell:** the summary has `reused_from`, the run that did the work. The
  suite logs are in that run's evidence. A run that gates the same commit again
  and is given its own pass no longer has them.
- **After an update of the library:** a full run needs every gate script beside
  `gates.sh`. While one is missing (`shell-suites.sh`, in a library from before
  it), full runs work but neither store nor take a pass, and per-task runs run
  every shell suite. Running `install-lib.sh` ends both.
- **What is not carried over:** judge rulings and `--repeat` evidence. A run
  with `judge_required` needs its own ruling, as after a fresh gate.
- **To force a fresh run** of a commit, delete `<trusted root>/reuse/<head>/`.
  A damaged record there is never used and never replaced, so the same check
  runs in full every time until the directory is deleted.

## The per-task gate

ARB-slice gates each task with every gate but wiring (`gates-part`). That call,
known by its exact arguments (a slice key and that `--only` list), tests only
what the task can have changed (decision 0166, item 2). Every other call, the
full gate included, runs as before.

- **Go tests:** the packages of the changed Go files, every package that depends
  on one of them (its tests count), and every package with a test file that
  names a changed file, or a package whose code the change reaches. Judging,
  re-runs and the baseline are those of the full gate.
- **No race suite.** The `race` gate is skipped with the reason `part_gate`: it
  is left to the full gate.
- **The whole suite runs on any doubt:** a changed path that is not a Go file of
  a listed package (`go.mod`, `go.sum`, a top-level `*.md`, any file tests may
  read), anything in `testdata`, `scripts/`, `samples/` or `deploy/`, an
  embedded file, a package that is gone at the head, a symlink or submodule in
  the tree, a named test, or a package list that failed or does not add up.
- **Documents:** files under `docs/` select nothing, but for Go files, `go.mod`,
  `go.sum` and `go.work`. A change of documents alone skips `go-tests` with
  `no_go_change`.
- **Shell suites** (`shell-suites.sh`): of the suites the `scripts` gate runs,
  those that reach a changed file under `samples/`, `scripts/` or `tests/`. A
  file reaches another when its text holds the other's name (`mutate-$L.sh`
  counts for `mutate-go.sh`), directly or through other files; documents, Go
  files and comments are not followed. A change under `scripts/` also runs
  `traps.bats` and `install-lib.bats`, which read scripts by glob.
- **Every shell suite runs on any doubt:** a changed path that no suite reaches
  or that is gone, `tests/arb/helpers.bash`, a file bats loads by itself
  (`setup_suite.bash`, `load.bash`), a script of the gate itself, a symlink, a
  changed path that is not UTF-8, a suite whose name has other characters than
  `A-Za-z0-9._/-`, or a selector that fails or is not installed. A changed file
  that only other test targets read (`tests/ops`, `tests/deploy`,
  `tests/install`, `tests/release`, `tests/canary`, Go files in `samples/`) adds
  nothing.
- **How to tell:** the `scripts` detail lists the suites selected, or why all
  ran. The `go-tests` detail lists what was selected and why; when results are
  incomplete, also which packages reported.
- **Never a pass:** the verdict is `partial` or `fail`, also when the whole suite
  ran. Only the full gate's evidence can be published.

## Go test time limits

`gates.sh` gives every `go test` one `-timeout`: `ARB_RACE_TEST_TIMEOUT`
(default `120m`) for each run with `-race` (the race baseline at the base,
the head's race suite and its re-runs), `ARB_GO_TEST_TIMEOUT` (default `30m`)
for every other run. Both must be `0` or a Go duration of at most `1000h`
(no sign, a fraction of at most 9 digits); a set but empty value, or anything
else, exits 2 before any gate runs.

## Test-defect plans

A plan with `test_defect: true` fixes a defect in its one root test: a Go test
or `tests/arb/<file>.bats:<exact title>` (decisions 0066 and 0203). It changes
only the test file that defines it. `gates.sh --repeat` proves the fix with two
batches of 20 runs of that test alone, in the gate container under the test
semaphore: at the base at least one run must fail, and at the fixed head all 20
must pass.

For a Go root only, a flake that shows under suite load also counts (decision
0218). When the base batch is complete and all 20 runs pass, `repro-check.sh`
still judges the base red if a trusted gate recorded that exact test as flaky
(failed, then passed alone) within the last 14 days. The record is a gate
`summary.json` under the trusted root, of any run and commit, written by the
gate container and not reused; its `flaky` entry is `<module>/<dir> <Name>`,
with ` (race)` added for a `race: true` plan. The red verdict says which proof
it used (`evidence: "repeat"` or `"gate_record"`). Everything else is
unchanged: both batches must still run and be complete, the base must be the
base, and the fixed head must pass 20 of 20. A Bats root still needs a failing
base run.

A Bats root follows the ordinary Bats rules: a plain title, a path
`entry_point`, and both the entry point and the suite inside `scope_paths`. The
suite must be a regular file that declares the exact title once at the base; at
the fixed head its root must be one valid plain block. A sample suite cannot be
a test-defect root. Epic plans still name Go root tests only, and ordinary
reproductions keep their own root rules.

`race` is for Go only. For a failure that only the race detector shows, add
`race: true` to the front matter (a bare boolean, only beside
`test_defect: true`). All 40 runs then use `-race` and
`ARB_RACE_TEST_TIMEOUT` instead of `ARB_GO_TEST_TIMEOUT`, and `repeat.json`
records `"race": true`. A Bats plan declares no `race` at all. The mode comes
only from the approved plan record.

## Race shards

A large package's `-race` run is split by test name. Two variables tune it
(both read by `gates.sh`; anything but an integer in range exits 2):

- `ARB_RACE_SHARDS` (default `5`, `1` to `99`; `1` never shards): the number
  of shards. Shards `1` to `N-1` run `go test -race -run '^(A|B|...)$'` on
  their names; the last is a catch-all, `-skip '^(the others' names)$'`, which
  runs its own names and the examples.
- `ARB_RACE_SHARD_MIN_TESTS` (default `200`, `1` to `99999`): the fewest
  declared top-level tests that make a package sharded.

The names come from the package's `_test.go` source at that commit, never
from running it, and a name's shard is a hash of the name alone, so adding a
test moves no other. The files scanned are the ones go itself builds for the
race run: `go list -race` of `TestGoFiles` and `XTestGoFiles`, in the gate
container, so a test in a build-constrained or GOOS-suffixed file is declared
exactly when it runs. A `TestMain` is allowed: every declared name, the
catch-all's included, must report exactly one result, so a TestMain that
stops tests early (`-failfast`, no `m.Run`) fails the gate. A package runs
unsharded when `go list` fails or names a file that is not a regular file in
the tree, when a name is declared twice (an internal and an external test),
or when a Test/Fuzz function (or a TestMain) is declared in any form but
gofmt's one-line ASCII declaration. Every race run, sharded or not, must be clean
evidence before any baseline or re-run can excuse a failure: an exit status
other than 0 or 1, a malformed line, a `panic:`, `fatal error:`,
`*** Test killed` or `signal:` line (or that text anywhere in the package's
own output, after a line the binary left unfinished), an unfinished or ambiguous repeated
test, or a package failure no test explains fails the race gate outright.
Each declared name must have exactly one result, in its own shard, and
every scheduled run must give exactly one record before the results merge.

## Gate containers

`gate-container.sh` starts each container with `--cidfile` and three labels:
`arb.gate.pid` (the runner's pid), `arb.gate.start` (its start time from
`/proc/<pid>/stat`) and `arb.gate.pidns` (its pid namespace). When the runner
is signalled (TERM, HUP; `gates.sh` sends TERM) or the engine client dies,
its EXIT trap removes the container by that id (`docker rm -f`, which works
on a created container as on a running one), up to three tries, every engine
call bounded by `timeout`. There is no watcher process and `setsid` is not needed.

A SIGKILL of the whole process group (an Arbitron cancel) runs no trap.
`gate-reaper.sh` covers that: it removes every container labelled
`arb.gate.pid` whose runner (pid and start time, in the reaper's own pid
namespace) is shown to be gone (no such process, a zombie, or another start
time), and never touches a live runner's container; a runner it cannot read
is left alone and reported. It also removes a container whose id came after
its runner stopped waiting for it.
`gates.sh` runs it before its first gate. Also run it every minute, as the
user the gates run as, for example from cron:

```
* * * * * sh <lib>/gate-reaper.sh
```

or from a systemd user timer with `OnCalendar=minutely`. It needs Linux
(`/proc`) and `timeout`, and reads `ARB_GATE_ENGINE` as the runner does.

**Requirement:** run the reaper as the same user as the gates. It is not
supported with `/proc` mounted `hidepid` (other than `0`) against other
users' runners: a live runner it cannot see looks dead. It refuses to act
(exit 1, nothing removed, a message on stderr) unless its check of
`/proc/mounts` succeeds in showing `/proc` without `hidepid`.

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
