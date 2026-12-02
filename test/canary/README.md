# Canary set

A fixed set of end-to-end scenarios that prove a running Arbitron server
still does what the pipelines depend on. The runner talks to the server's
REST API only, so it works against any build: a scratch server started for a
candidate binary, or the dev server.

```bash
test/canary/run.sh --base-url http://127.0.0.1:9090 [--out result.json]
```

| Option | Meaning |
|---|---|
| `--base-url URL` | Server root (required). REST lives under `URL/api/v1`. |
| `--only NAME` | Run one scenario: `nodes`, `loop`, `spawn`, `pause`, `llm`, `restart` (or the full `ARB-canary-<name>`). |
| `--with-llm PROFILE` | Opt in to the real LLM call, using this chat profile alias. |
| `--restart-cmd CMD` | Opt in to the restart scenario. `CMD` must restart the server under test and return. Requires `--isolated-server`. |
| `--isolated-server` | Confirms the server is dedicated to canaries. Required with `--restart-cmd`. |
| `--out FILE` | Write the JSON summary here instead of stdout. Progress goes to stderr. |
| `--timeout SECS` | Per-wait limit (lock, terminal state, node reached, health after restart). Default 300. |
| `--lock-file PATH` | Lock that serializes canary runs. Default `$CANARY_LOCK_FILE`, else `${TMPDIR:-/tmp}/arbitron-canary.lock`. |
| `--namespace NS` | Install and run every workflow as `ARB-canary-ns-NS--<name>` (e.g. `ARB-canary-ns-t1--spawn-child`; child references renamed too), so separate callers do not share workflows. 1-20 lower-case letters and digits: with no dash in `NS`, two (namespace, workflow) pairs can never produce the same name. |
| `--callback-url URL` | The server's REST base as seen from the server's own scripts (gated steps report arrival to it). Default: `--base-url`. |

Environment: `CANARY_POLL_INTERVAL` (default 2s), `CANARY_SETTLE_SECONDS`
(default 8s: the wait before the pause runs' audit step is released, so a
duplicated step has time to write), `CANARY_RESTART_SETTLE_SECONDS` (default
30s: the same for the restart run, where an orphaned pre-restart step may
write late), `CANARY_HOLD_SECONDS` (default 5s: how long a paused run must
stay put at a node boundary), `CANARY_LOCK_FILE`, and
`CANARY_WORKFLOWS_DIR` (definitions folder; for tests).

Exit status is 0 only when every scenario that ran passed and the summary
was written; 2 is a usage error. Skipped scenarios do not fail the run.

Requirements: bash, curl, jq and `flock` (util-linux) on the machine running
the canary; `ss` too for the restart scenario. The server's scripts need
`curl` and must reach the callback URL.

## Authentication

The runner sends no credentials. The server must run in **local auth mode**
(`auth.mode: local`), where every REST call acts as the local admin. Against
a server with another auth mode the calls are rejected and every scenario
fails.

## Which server to point it at

- **A scratch server (preferred).** A throwaway server with its own
  database and workspace root, started for the build under test. Only this
  kind of server may be given `--restart-cmd ... --isolated-server`.
- **The shared dev server.** The default set is safe to run there: it only
  touches `ARB-canary-*` workflows and instances it started itself, and runs
  are serialized by the lock file (on the machine running the canary). Do
  not run the restart scenario there: startup crash recovery fails every run
  that was running, including other people's pipelines. The runner refuses
  the restart unless `GET /instances?state=running&includeDismissed=true`
  lists exactly one entry, its own run, but that is a last check, not a
  licence.
- **Never prod.**

**One host per server.** The lock only serializes runs on the machine that
holds it. Against a given server, canaries run from one host (for the dev
server: its scheduled canary timer). A second caller that must run against
the same server uses `--namespace` so its workflows and gates are separate.

## What it does

For each scenario the runner installs its workflows from `workflows/`
idempotently (`GET /workflows/{name}`, then `PUT` when it exists or `POST`
when not; a `409` on create, from a concurrent install, falls back to `PUT`).
Create and update must answer with the same workflow name. It uploads every
other file in the folder through `PUT /workflows/{name}/files/{path}` and
requires `POST /workflows/{name}/validate` to report `valid: true`. Then it
triggers the run, drives it, and checks the variables and
`GET /instances/{id}/trace`.

Every manifest's `name` is checked against the allowlist (`ARB-canary-*`,
the exact namespaced name expected) before it is sent. Every spawn target
in the bundled definition must name a bundled `ARB-canary-*` workflow; this
is checked on the original target, before the namespace rewrite, so a
foreign name cannot pass by gaining the prefix. Before every pause, resume or retry
the runner checks that the instance id
is a UUID and that `GET /instances/{id}` returns that same id running the
expected `ARB-canary-*` workflow. It never deletes anything and never
restarts a server unless given `--restart-cmd`.

**Gates.** Slow steps do not sleep for a fixed time. A gated step blocks
until the runner uploads `gates/<token>` into the step's workflow folder (the
script's own directory, which it only reads), so the runner decides exactly
when the step can finish. Before blocking, the gated script reports that it
is running by uploading `arrived/<token>` to its own workflow folder through
the server's REST API (local auth); the runner pauses or restarts only
after it has read that marker back, so the step is known to be in flight.
Tokens are unique per run. Gate and arrival files stay in the workflow
folder; they are a few bytes each.

| Scenario | Workflow(s) | Checks |
|---|---|---|
| `nodes` | `ARB-canary-nodes` | script → transform → conditional → `parallel_group` (two branch tasks, `results` gather). Run once per branch (`path=left`, `path=right`): the right branch runs and the other does not, the script's output reaches the transform, both task results come back through `{{fan.byKey.<key>.result...}}`. |
| `loop` | `ARB-canary-loop` | Back-edge loop: a script increments a counter, a conditional exits at 3. The body runs exactly 3 times and the workspace ledger has 3 lines. |
| `spawn` | `ARB-canary-spawn`, `ARB-canary-spawn-child` | `spawn_workflow` in both modes with fully mapped `inputs` and no `model_profile`. The two children must be distinct UUIDs running `ARB-canary-spawn-child`. The awaited child's result is read through `{{spawn-wait.childOutput...}}`; both `inputSources` objects must equal `{"factor":"mapped","gate":"mapped","topic":"mapped"}` (so no LLM prepared inputs). The fire-and-forget child is gated: it must still be running when the parent has completed, then completes once released. |
| `pause` | `ARB-canary-pause` | Two runs of `begin → slow (gated) → after → audit (gated) → finish`. Each pause is sent only after `slow` itself reported arrival (`arrived/<token>`), so it lands while the step is in flight. **Hold:** pause while `slow` is blocked, confirm `paused`, release `slow`, wait for it to succeed, then for the hold window confirm the run is still `paused` and `after` has not run (trace read after each state check), then resume. **Early resume:** pause, confirm `paused`, resume, confirm not paused, and only then release `slow`. In both runs `audit` is released after the settle time and must read the ledger `begin,slow,after,audit`; every node appears once in the trace. |
| `llm` (opt-in) | `ARB-canary-llm` | One `llm_call` on the given profile. Plain-text replies are stored as `{"response": "..."}`; the response must contain the token `CANARY-ACK-4729` the prompt asks for. The committed manifest holds the placeholder `CANARY_PROFILE`; the runner substitutes the alias before installing. |
| `restart` (opt-in) | `ARB-canary-restart` | Same gated shape as `pause`. Once `slow` reported arrival, the runner refuses unless its run is the only running instance, runs `--restart-cmd` (with the canary lock's descriptor closed), and checks the restart protocol below, then waits for `/api/v1/health`. Startup crash recovery marks running runs `failed` at their current node: the run must be `failed` with `failedNodeId` `slow`. The runner retries it, releases `slow` only after the retry (so its single success is the retried attempt), releases `audit` after the restart settle time (30s), and requires the ledger `begin,slow,after,audit` (an orphaned pre-restart step would add an entry). |

**Restart protocol.** The server exposes no process identity, so the
restart command must prove the restart: it prints `ARB_CANARY_OLD_PID=<pid>`
(the server before) and `ARB_CANARY_NEW_PID=<pid>` (the server after) on
stdout. The runner ties both to the server serving `--base-url`: the URL
must be loopback, the old pid must be the one `ss` showed listening on its
port before the restart, the new pid the one listening after it. It also
requires the old pid gone, the new one alive (`kill -0`) and the health
endpoint answering. The runner must therefore run on the server's host, in
its pid namespace, as a scratch-server harness does. Its stdout goes to a file, so a server it backgrounds does
not hold the runner.

Workflow scripts are POSIX `sh`, take the instance workspace as an argument,
and write only inside it.

## Summary

```json
{
  "server": "http://127.0.0.1:9090",
  "build": null,
  "started_at": "2026-12-01T00:00:00Z",
  "namespace": null,
  "scenarios": [
    {"name": "ARB-canary-loop", "status": "pass", "instance_id": "…", "duration_s": 2, "detail": ""}
  ],
  "pass": true
}
```

`status` is `pass`, `fail` or `skipped`. `build` is the `version`, `build` or
`commit` field of `/api/v1/health` when the server reports one, else `null`.
`detail` lists every failed check, or extra instance ids on a pass.

## Tests

`make test-canary` shellchecks the runner and the workflow scripts and runs
`tests/canary/run.bats`, which drives the runner against a stubbed `curl`
(and `ss`) serving fixture JSON. It needs no server.

`make test-canary-integration` runs `tests/canary/integration.bats`: it
builds `./cmd/arbitron`, starts a disposable server (temp home and
database, local auth, free loopback port) under `env -i` with only `PATH`,
`HOME` and `TMPDIR`, so no `ARBITRON_*` variable from the caller can
override the scratch config, checks the recorded pid owns the listener, and runs the restart scenario
with a restart command that SIGKILLs exactly that server process and starts
a replacement on the same database and port. Needs go, `ss` and `setsid`.

## Known failure: orphaned steps after a hard kill

`make test-canary-integration` currently fails, and the failure is a real
server gap, not a test fault. Crash recovery works (the run is `failed` at
`slow`, retry completes it), but the `slow` script started by the killed
server is not killed with it: script and agent subprocesses run in their own
process group (`Setpgid`, no parent-death signal), and startup recovery does
not reap them. The orphan keeps waiting on its gate and, once released,
writes a second ledger entry (`begin,slow,slow,after,audit`): a side effect
duplicated by the retry. A restart that kills the whole service (systemd
control group, container stop) does not show this; a kill of the server
process alone (for example by the OOM killer) does.

## TODO (not in this first set)

- **Interactive turn.** Start an `interactive_llm` or `interactive_agent`
  node, send one message through the interactive API, end the session, and
  check the run continues. Needs a stub provider or a cheap real profile.
- **Remote-runner dispatch.** Once remote runners ship: dispatch one node to
  a registered runner and check the result comes back and the run completes.
- **Stub provider coverage.** The server has no stub LLM provider yet, so
  `llm_call` (outside the opt-in scenario), `agent_call` and the interactive
  nodes are not exercised by the default set.
- **Other deterministic nodes.** `tool_call`, `timer_delay` and
  `webhook_wait` need no LLM and should join the `nodes` scenario.
