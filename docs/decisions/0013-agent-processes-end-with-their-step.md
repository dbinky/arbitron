# 0013: An agent step's processes end with the step

- **Source:** DR-003, question 1 (answered 1A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** the engine's process adapters; every ARB workflow's judge

## Context

Every pass is judged by a model of another family. An agent's process group is killed only when its step is cancelled or times out, not when it ends normally, and a process can leave its group. A doer can therefore leave a background process running after its turn, and while the judge works that process can rewrite files the judge reads, including its instruction files and the exported copy of the change. A misled judge can approve a commit it should not.

## Decision

Each agent step runs in its own control group (Linux cgroup v2), created before the harness starts so that every descendant is inside it, with no way to move out. When the step ends, the engine kills the whole group and waits until it is empty before the next step starts.

## Consequences

- The process adapters and the server's service setup change: the server needs a delegated cgroup subtree, which systemd provides. Built through an ARB run.
- Linux only. On macOS, the development platform, a step falls back to killing its process group, which a process that leaves the group escapes.
- A step can no longer leave background jobs running.
- Together with [0014](0014-judges-start-in-a-prepared-directory.md), this closes the residual DR-003 recorded.
