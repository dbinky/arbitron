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
| `--restart-cmd CMD` | Opt in to the restart scenario. `CMD` must restart the server under test and return. |
| `--out FILE` | Write the JSON summary here instead of stdout. Progress goes to stderr. |
| `--timeout SECS` | Per-wait limit (terminal state, node reached, health after restart). Default 300. |

Environment: `CANARY_POLL_INTERVAL` (default 2s) and `CANARY_SETTLE_SECONDS`
(default 8s, the wait after an early resume before re-reading the trace).

Exit status is 0 only when every scenario that ran passed; 2 is a usage
error. Skipped scenarios do not fail the run.

## What it does

For each scenario the runner installs its workflows from `workflows/`
idempotently (`GET /workflows/{name}`, then `PUT` when it exists or `POST`
when not), uploads every other file in the folder through
`PUT /workflows/{name}/files/{path}`, and requires
`POST /workflows/{name}/validate` to report `valid: true`. It then triggers
the run, polls `GET /instances/{id}` to a terminal state, and checks the
variables and `GET /instances/{id}/trace`.

The runner only creates, updates and triggers workflows named `ARB-canary-*`.
It never deletes anything and never restarts a server itself.

| Scenario | Workflow(s) | Checks |
|---|---|---|
| `nodes` | `ARB-canary-nodes` | script → transform → conditional → `parallel_group` (two branch tasks, `results` gather). Run once per branch (`path=left`, `path=right`): the right branch runs and the other does not, the script's output reaches the transform, both task results come back through `{{fan.byKey.<key>.result...}}`. |
| `loop` | `ARB-canary-loop` | Back-edge loop: a script increments a counter, a conditional exits at 3. The body runs exactly 3 times and the workspace ledger has 3 lines. |
| `spawn` | `ARB-canary-spawn`, `ARB-canary-spawn-child` | `spawn_workflow` in both modes with fully mapped `inputs` and no `model_profile`. The awaited child's result is read through `{{spawn-wait.childOutput...}}`, its first trace record shows every input `mapped` (so no LLM prepared inputs), and the fire-and-forget child completes with its own mapped inputs. |
| `pause` | `ARB-canary-pause` | Two runs. **Hold:** pause during a slow script, let the script finish, check the run stays paused and the next node has not run, then resume. **Early resume:** pause and resume while the script is still running. Both must complete with every node in the trace exactly once and a 3-line ledger. |
| `llm` (opt-in) | `ARB-canary-llm` | One `llm_call` on the given profile returns a non-empty reply. The committed manifest holds the placeholder `CANARY_PROFILE`; the runner substitutes the alias before installing. |
| `restart` (opt-in) | `ARB-canary-restart` | Triggers a run with a 30s script, runs `--restart-cmd`, waits for `/api/v1/health`. Startup crash recovery marks runs that were running as `failed`; the runner requires that state, retries the run and requires it to complete with the downstream node run once and a 3-line ledger (an orphaned or duplicated step would add a line). |

Workflow scripts are POSIX `sh`, take the instance workspace as an argument,
and write only inside it.

## Summary

```json
{
  "server": "http://127.0.0.1:9090",
  "build": null,
  "started_at": "2026-12-01T00:00:00Z",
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
serving fixture JSON. It needs no server.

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
