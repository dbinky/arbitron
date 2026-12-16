---
slice: JUDGE-S2-agent-start-dir
title: An agent step on claude-code, codex or pi starts in its startDir; opencode refuses one
root_test: domain/engine:TestAgentCallStartDir_Root
entry_point: Execute
scope_paths: [domain/engine/, adapter/claudecli/agent_adapter.go, adapter/claudecli/shared.go, adapter/claudecli/start_dir_test.go, adapter/codex/provider.go, adapter/codex/args.go, adapter/codex/start_dir_test.go, adapter/codex/start_dir_lunaroute_test.go, adapter/opencode/provider.go, adapter/opencode/start_dir_test.go, adapter/pi/provider.go, adapter/pi/start_dir_test.go, adapter/provider/lunaroute_start_dir_test.go, docs/slices/JUDGE-S2-agent-start-dir.md]
produces: [ResolveStartDir, CheckStartDir, ErrStartDirUnsupported]
consumes: [StartDir, ValidStartDir, AgentCallExecutor, AgentMission, WorkDirFromVars, RunAgent]
depends_on: [JUDGE-S1-start-dir-contract]
---

# JUDGE-S2-agent-start-dir

Run with `plans_dir_path: docs/slices`, so its dependency on JUDGE-S1 resolves.

Second of two slices carrying out decision 0014 (decision 0090 schedules it
before ARB-epic). JUDGE-S1 added `startDir` to `agent_call` nodes; this slice
makes an agent step start there.

ARB judges run on claude-code (Opus, Sonnet), codex (GPT) and pi (DeepSeek
through LunaRoute), so those three start in a start directory, on every
route, LunaRoute included. The LunaRoute wrapper
(`adapter/provider/lunaroute_agent.go`) passes the mission to the codex or
pi adapter it wraps, unchanged, so it needs no change; a test pins that.
No ARB profile runs on opencode, so opencode refuses a mission that has
one, before anything is launched or probed: a start directory that is
ignored would quietly start an agent where the doer worked.

What a start directory protects against, and what it does not: a harness
reads instruction files from the directory it starts in and that
directory's parents. A start directory isolates the judge only if the script
that prepares it keeps it and every parent up to the workspace free of
instruction files and outside any git checkout, and keeps the change under
review beside it (never a symlink from it into the change). That is the
preparing script's job, in the ARB workflows' wiring after this merges, and
so is the live check that each harness reads the change beside it without
loading its instructions. Neither is in this slice. For that follow-up, two
requirements this slice does not meet on its own: what the judge reads
beside its start directory comes from the run's trusted export of the
change, never from the doer's checkout (decision 0014), and the wiring lands
in the ARB workflows before ARB-epic, as the engine option does (DR-033,
decision 0090).

## Contract

- `AgentMission.StartDir string` (`domain/engine/ports.go`): an absolute
  path, or empty. `WorkDir` keeps its meaning and its checks.
- `ResolveStartDir(workDir, startDir string) (string, error)`
  (`domain/engine`): "" for an empty `startDir`; otherwise
  `workflow.ValidStartDir(startDir)` must pass (run time repeats save-time
  rules, since saves do not validate them), then `CheckStartDir(workDir,
  filepath.Join(workDir, startDir))`, returning its path.
- `CheckStartDir(workDir, startDir string) (string, error)` (`domain/engine`):
  both non-empty and absolute; both resolved with `filepath.EvalSymlinks`;
  the resolved start directory strictly inside the resolved workspace by
  path components (`filepath.Rel` neither `.` nor `..` nor beginning with
  `../`), and a directory. Returns the resolved start directory. A lexical
  prefix test is wrong: `/ws-other` is not inside `/ws`.
- `AgentCallExecutor.Execute` sets `mission.StartDir` from
  `ResolveStartDir(workspace, node.Config.StartDir)`. On error the node fails
  with an error naming the node and the provider is not called. There is no
  fallback to the workspace.
- claude-code (`adapter/claudecli/agent_adapter.go`): with `StartDir` set,
  `CheckStartDir(mission.WorkDir, mission.StartDir)` runs after the existing
  `validateWorkDir(mission.WorkDir)` (unchanged) and before any process
  starts; the run spec's `Dir` is the checked start directory; argv and env
  are unchanged (no new flags: the agent path already runs with permission
  bypass, and the operating system, not the cwd, is its boundary).
- codex (`adapter/codex/provider.go`, `args.go`): with `StartDir` set,
  `CheckStartDir` runs after the existing empty-`WorkDir` guard, through the
  existing local-error path on LunaRoute launches (no reveal, no probe); both
  `--cd` and the run spec's `Dir` are the checked start directory, on the
  subscription and the LunaRoute branch alike. Nothing else changes.
- pi (`adapter/pi/provider.go`): with `StartDir` set, `CheckStartDir` runs
  right after the existing empty-`WorkDir` guard, through the same
  `p.localError("workspace", ...)` path, so on LunaRoute it fails before the
  preflight, the launch preparation (no reveal) and the version probe; the
  run spec's `Dir` is the checked start directory. argv and env are
  unchanged.
- The LunaRoute wrapper: unchanged. It hands the mission, `StartDir`
  included, to its inner adapter. The route a LunaRoute judge takes is the
  factory's wrapper around the concrete codex or pi adapter (the existing
  `TestFactory_AgentProviderFor_WrapsLunaRouteOnly` pins the wrapping); this
  slice pins the other two links: the wrapper forwards `StartDir`, and each
  adapter's LunaRoute branch honours it.
- opencode: a mission with `StartDir` set returns
  `engine.ErrStartDirUnsupported` (wrapped with the backend name) before any
  credential reveal, version probe or process launch.
- With `StartDir` empty, every adapter's argv, env and working directory are
  what they are today: no existing test is edited, and all of them pass.

## Covered, and not covered

Covered: `AgentMission.StartDir`, `ResolveStartDir`, `CheckStartDir`,
`ErrStartDirUnsupported`, the executor, the four agent adapters
(claude-code, codex, pi, opencode), and the LunaRoute wrapper's
forwarding.

Not covered, and not to be changed: `interactive_agent` and chat paths;
`adapter/*/env.go` and credential code; the ARB workflows, the preparing
script, and the live harness check; decision 0013's control groups.

## Task 1: The engine

- [ ] Write `domain/engine:TestAgentCallStartDir_Root` in
  `domain/engine/executor_agent_start_dir_test.go`. Each subtest builds a
  real temporary workspace, a recording fake `AgentProvider`, and calls
  `executor.Execute(...)` directly in the subtest body (not through a
  helper). No `startDir`: `StartDir == ""`, `WorkDir` the workspace.
  `startDir: "judge"` with `<ws>/judge` a directory: `StartDir` the resolved
  absolute path, `WorkDir` unchanged. Each of these fails the node with an
  error naming it and records no provider call, each with the directory it
  names present, so only the literal rules can refuse it: `{{x}}` (a real
  directory of that name), `./judge` and `a/../judge` (with `judge` present),
  then `judge` missing, `judge` a regular file, `judge` a
  symlink to a directory outside the workspace, `judge` a symlink to the
  workspace itself, and `a/judge` where `a` is a symlink outside the
  workspace.
- [ ] Write `TestCheckStartDir` beside it: refused for empty or relative
  `workDir` or `startDir`, the workspace itself, a sibling sharing its prefix
  (`<tmp>/ws-other` for `<tmp>/ws`), a missing path, a regular file, and an
  intermediate symlink escaping; accepted, returning the resolved path, for a
  direct child, a nested child, and a workspace reached through a symlinked
  alias.
- [ ] Confirm both fail, then add `StartDir`, `ResolveStartDir`,
  `CheckStartDir`, `ErrStartDirUnsupported`, and the `Execute` change.
- [ ] Run `go test ./domain/... -count=1` and `gofmt -l domain`.

## Task 2: claude-code and codex

- [ ] In `adapter/claudecli/start_dir_test.go` and
  `adapter/codex/start_dir_test.go`, with the existing fake runners: with a
  valid `StartDir`, the recorded run spec's `Dir` is the resolved start
  directory, and the argv and env equal those of the same mission without
  `StartDir` except, for codex only, the `--cd` value, which is the resolved
  start directory (on the subscription and the LunaRoute branch). A
  `StartDir` outside `WorkDir`, equal to it, sharing its prefix, or missing
  is refused with no runner call; on a codex LunaRoute binding it is also
  refused. Each adapter test also covers, on a real temporary tree, an
  intermediate symlink escaping `WorkDir` and a regular file (both refused,
  no runner call), and an in-workspace symlink to a directory, whose
  resolved target is the run spec's `Dir` (and, for codex, `--cd`). For
  claude-code, an invalid `WorkDir` is still refused by `validateWorkDir`
  first.
- [ ] In `adapter/codex/start_dir_lunaroute_test.go`, a new recording runner
  built on `multiRunner` and the rollout fixtures (the existing
  `lrSinkRunner`, which pins `Dir`, is not used or edited): on a LunaRoute
  binding, `Dir` and `--cd` are the resolved start directory, and the env
  equals that of the same mission without `StartDir` after normalizing only
  the generated private `CODEX_HOME` (its isolation and cleanup assertions
  kept). An invalid start directory returns an error with
  `errors.Is(err, provider.ErrLunaRouteLocalFailure)`, with zero runner
  calls, zero `RevealKey` calls and no probe.
- [ ] Confirm they fail, implement, and run
  `go test ./adapter/claudecli/ ./adapter/codex/ -count=1`.

## Task 3: pi, the LunaRoute route, and opencode's refusal

- [ ] In `adapter/pi/start_dir_test.go`, with the existing fake runner: on
  the direct route and on a LunaRoute binding, a valid `StartDir` makes the
  recorded run spec's `Dir` the resolved start directory, with argv and env
  equal to those of the same mission without `StartDir`. A `StartDir`
  outside `WorkDir`, equal to it, sharing its prefix, missing, a regular
  file, or reached through an intermediate symlink escaping `WorkDir` is
  refused with no runner call; on the LunaRoute binding the refusal satisfies
  `errors.Is(err, provider.ErrLunaRouteLocalFailure)` with zero `RevealKey`
  calls (a counting callback) and no version probe. An in-workspace symlink
  to a directory runs with its resolved target as `Dir`.
- [ ] In `adapter/provider/lunaroute_start_dir_test.go`: the LunaRoute
  wrapper built by `wrapLunaRouteAgent` around a recording inner
  `engine.AgentProvider`, on a binding whose preflight passes, hands the
  inner provider a mission whose `StartDir` and `WorkDir` equal the ones it
  was given.
- [ ] In `adapter/opencode/start_dir_test.go`: a mission with `StartDir` set,
  on a binding with a key whose `RevealKey` callback counts its calls,
  returns an error matching `errors.Is(err, engine.ErrStartDirUnsupported)`
  with zero `RevealKey` calls, no runner call and no version probe.
  Existing tests are not edited.
- [ ] Confirm the pi and opencode tests fail (the wrapper test may pass at
  once: it pins forwarding that must not regress), implement, and run
  `go test ./adapter/opencode/ ./adapter/pi/ ./adapter/provider/ -count=1` and
  `gofmt -l adapter`.
