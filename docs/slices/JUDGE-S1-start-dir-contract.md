---
slice: JUDGE-S1-start-dir-contract
title: An agent_call node may name a start directory, a checked literal path inside its workspace
root_test: domain/workflow/contracttest:TestStartDirContract_Root
entry_point: Validate
scope_paths: [domain/workflow/workflow.go, domain/workflow/validation.go, domain/workflow/start_dir.go, domain/workflow/contracttest/, docs/slices/JUDGE-S1-start-dir-contract.md]
produces: [StartDir, ValidStartDir]
consumes: [NodeConfig, Validate, validateNodeConfigs]
depends_on: []
---

# JUDGE-S1-start-dir-contract

First of two slices carrying out decision 0014 (a judge starts in a directory
a script prepared), scheduled before ARB-epic by decision 0090. This slice is
the workflow contract only; JUDGE-S2-agent-start-dir makes the engine and the
agent adapters honour it. Nothing reads the field until JUDGE-S2 merges.

## Contract

- `NodeConfig.StartDir string`, JSON `startDir`, `omitempty`
  (`domain/workflow/workflow.go`). Empty means today's behaviour exactly.
- `ValidStartDir(s string) error` (`domain/workflow/start_dir.go`): nil for a
  start directory that is a relative, slash-separated literal path: not
  empty, already clean (`path.Clean(s) == s`), not `.`, no `..` component, not
  absolute, no backslash, no NUL or other control character (below 0x20, or
  0x7f), no `{{`, and no drive-letter form (`C:` followed by anything, on
  every host). Every other value is an error that quotes the value.
- `Validate` reports, through `validateNodeConfigs`: an `agent_call` node
  whose `startDir` fails `ValidStartDir`, and any node of another type with
  `startDir` set (including `interactive_agent`). Both are errors (severity
  error, never warning, so the workflow is invalid), with `NodeID` set to the
  node and the codes `start_dir_invalid` and `start_dir_not_agent_call`.
- Workflow saves today do not enforce these findings (an ordinary save does
  not run `validateNodeConfigs`, and a group save runs it but keeps only group
  findings); this slice does not change that. JUDGE-S2 enforces `ValidStartDir` again at run time for
  `agent_call` nodes, so a saved bad value there fails the node. A saved
  `startDir` on any other node type is reported by `Validate` and otherwise
  ignored: those executors do not read it.

## Covered, and not covered

Covered: the field, `ValidStartDir`, and the two `Validate` findings.
Not covered, and not to be changed: the engine and adapters (JUDGE-S2); the
save path; the dashboard; the ARB workflows.

## Task 1: The field, the check, and validation

- [ ] Write `domain/workflow/contracttest:TestStartDirContract_Root` in the new package
  (file `start_dir_test.go`, importing
  `domain/workflow`). It calls `workflow.Validate` directly in the test body
  (not through a helper) on small workflows, and `workflow.ValidStartDir`.
  `ValidStartDir` accepts `judge`, `arb/judge`, `a-b_c.d`; refuses ``, `.`,
  `..`, `/abs`, `a/../b`, `a/./b`, `a//b`, `a/`, `./a`, `a\b`, `{{x}}`,
  `a{{x}}`, `a\x00b`, `a\tb`, `a\x7fb`, `C:/judge`, `C:judge`, and `..a/..` is refused while `..a` is
  accepted (a component, not a prefix). `Validate`: an `agent_call` with
  `startDir: "judge"` has no `start_dir_*` finding; one with `"../x"` has a
  `start_dir_invalid` error (severity error) with that `NodeID`; an
  `llm_call`, an `interactive_agent` and a `script` node with
  `startDir: "judge"` each have a `start_dir_not_agent_call` error with its
  `NodeID`;
  an `agent_call` without `startDir` has none. The marshalled config of a node with it has
  exactly the key `startDir` (checked on the JSON object, not by a round
  trip), and a node without it marshals with no `startDir` key.
- [ ] Run `go test ./domain/workflow/contracttest/ -run TestStartDirContract_Root -count=1`
  and confirm it fails because the field and function do not exist.
- [ ] Add the field, `ValidStartDir`, and the two findings.
- [ ] Run `go test ./domain/workflow/... -count=1` and `gofmt -l domain/workflow`.
