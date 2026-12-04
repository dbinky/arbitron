# ARB-canary: the canary set against a candidate build

Status: draft for cross-family review. Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §§9, 9a, 9b. Canary set: [`test/canary/`](../../test/canary/README.md).

## Why

The canary set proves that a built server still does what the pipelines
depend on: every node type, loops, spawns, pause and resume, a restart in the
middle of a run, and later a remote-runner dispatch. Today it runs only
against dev, after a merge to `main`. ARB-canary runs it against a candidate
before a merge:
- the epic branch before the final epic PR;
- a bundled workflow change in `ARB-workflow`.

It never touches prod or dev.

## Scope

One run builds one commit of `repo_url` and starts a scratch server from that
build. It runs the canary set against that server, stops it, and reports.
The commit may be untrusted (an unmerged branch), so the build and the server
run only in gate containers (DR-001).

## Inputs

| Input | Meaning |
|---|---|
| `repo_url`, `commit` | the candidate; `commit` is a full SHA |
| `ref` | the branch the commit must be on (checked, so a caller can't name an arbitrary object) |
| `extra_scenarios` | `none` (default) or `candidate`: also run the candidate's own new scenarios (below) |
| `gomodcache`, `npmcache` | as for `gates.sh` |

## What is trusted

| Piece | Source |
|---|---|
| The runner (`test/canary/run.sh`), the scratch-server harness, the scenarios that decide pass or fail | `main`, installed into the trusted root by `install-lib.sh` the same way `redaction-check.sh` and `docs-paths.sh` are |
| The binary and its embedded samples and dashboard | the candidate (untrusted) |
| Scenarios the candidate adds under `test/canary/workflows/` | the candidate (untrusted); run only with `extra_scenarios = candidate`, reported separately, and never able to replace or skip a trusted scenario |

So a branch cannot weaken the canaries it is judged by. A new scenario joins
the trusted set when it merges to `main`.

## Stages

1. **Init** (script). Clone and confirm `commit` is on `ref` in `repo_url`.
   Snapshot the commit outside the workspace (no `.git`), as `gates.sh` does.
2. **Build** (gate container). Build the server binary, with the dashboard
   embedded, from the snapshot. Building runs under the same rules as every
   gate: no network, read-only caches. A build failure ends the run
   `build_failed`.
3. **Scratch server and canaries** (one gate container). The container
   gets:
   - the built binary;
   - the trusted runner, harness and scenarios, mounted read-only;
   - a fresh temporary home with its own database, workspace root and
     master key, samples seeded at first boot, local auth mode, and no CLI
     logins;
   - no network beyond its own loopback.

   The harness starts the server on a loopback port and runs the trusted
   set. It includes the restart scenario, with the harness as the
   `--restart-cmd`, because the container is isolated. Then it runs the
   candidate's scenarios when asked, stops the server, and writes the
   summary. The container has a memory limit and a wall-clock limit, after
   which it is killed and the run ends `timeout`.
4. **Report** (script). The summary is recorded in the trusted root,
   `evidence/<run_id>/canary/<commit>.json`, with the trusted set's verdict
   and the candidate scenarios' verdict kept apart. The run's outcome is
   `pass` only when every trusted scenario that ran passed and none was
   skipped except the opt-in `llm` scenario.

## Outcomes

`pass`, `fail` (a trusted scenario failed), `build_failed`, `timeout`,
`bad_input` (the commit is not on `ref`). A candidate-scenario failure is
reported as `candidate_fail` alongside `pass`. Whether it blocks is the
caller's rule: ARB-workflow and the epic's final PR treat it as blocking.

## The LLM scenario

The parent design allows one cheap real LunaRoute call, through a dev-only
key with a small spend limit, as the scratch server's only network. Giving
that key to an untrusted binary lets the binary spend up to the limit and
send anything it can read (which, in this container, is nothing but its own
scratch state) to that endpoint. This note leaves the scenario off (`llm` is
skipped) until decision request question 1 is answered.

## Smoke test

Three runs:
- current `main`: `pass`;
- a scratch commit that breaks the loop node's back-edge: `fail`, with the
  loop scenario named;
- a scratch commit that deletes a trusted scenario from its own tree: still
  runs that scenario from the trusted set, and still passes.

## Open questions (decision requests)

1. **The LLM call from an untrusted build.** Recommendation: keep `llm` off
   in ARB-canary and rely on dev's canary, which runs the real call against
   `main` builds with dev's own logins. The alternative is a dev-only
   LunaRoute key with a hard spend cap, reachable only through an egress
   proxy that admits that one host.
2. **Where the harness comes from.** Recommendation: `main`, installed into
   the trusted root (above). The alternative, the candidate's own harness,
   is simpler but lets a branch change how it is tested.
