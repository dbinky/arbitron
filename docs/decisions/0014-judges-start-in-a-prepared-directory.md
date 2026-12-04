# 0014: A judge starts in a directory a script prepared

- **Source:** DR-003, question 2 (answered 2A, 2026-12-04)
- **Status:** Accepted
- **Applies to:** agent steps (a new start-directory option); every ARB workflow's judge

## Context

Agent harnesses read instruction and config files (such as `AGENTS.md`) from the directory they start in and its parents, and every agent step starts at the workspace root, where the doer also works.

## Decision

An agent step may name a start directory inside the workspace, prepared by a script. The option is validated to stay inside the workspace. For a judge, that directory holds no instruction files of its own. The change under review is beside it, not above it, so files in the commit (an `AGENTS.md`, say) are read as evidence and never loaded as instructions. The workspace itself must hold no instruction files, which the existing start-directory check keeps. Each ARB workflow's judge reads a trusted export of the change, as `ARB-docfix`'s judge already does.

## Consequences

- A small engine change, built through an ARB run.
- It closes the gap only together with [0013](0013-agent-processes-end-with-their-step.md); without it, a leftover process could still write into the prepared directory.
