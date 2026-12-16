# 0105: An agent step's start directory is a literal relative path on agent_call only

- **Source:** DR-042, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** decisions 0014, 0090; JUDGE-S1, JUDGE-S2

## Decision

`config.startDir` on agent_call nodes, omitted when unused (today's behaviour). It is a clean, relative, slash-separated literal path inside the workspace: no `..`, no absolute path, no backslash, drive letter, control character or `{{` template. An invalid value is an error with code `start_dir_invalid`; the field on any other node type, interactive_agent included, is an error with code `start_dir_not_agent_call`. Both make the workflow invalid.

## Consequences

A start directory cannot be computed from a variable; the ARB workflows use fixed names.
