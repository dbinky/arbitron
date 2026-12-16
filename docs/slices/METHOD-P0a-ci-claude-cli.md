---
slice: METHOD-P0a-ci-claude-cli
title: CI's test job has the Claude Code CLI the dev tools image pins
root_test: cmd/arbitron:TestCIClaudeCLI_Root
entry_point: TestCIClaudeCLI_Root
scope_paths: [cmd/arbitron/, .github/workflows/layout.yml, docs/slices/METHOD-P0a-ci-claude-cli.md]
produces: [TestCIClaudeCLI_Root]
consumes: []
---

# METHOD-P0a-ci-claude-cli

METHOD-P0's root test runs Claude Code's own plugin loader,
`claude plugin validate --json`, which needs no login. The gate's dev tools
image ships the `claude` CLI (`deploy/dev/Dockerfile`, `CLAUDE_CODE_VERSION`),
but the `test` job in `.github/workflows/layout.yml` installs only Go, Node and
Chrome, so in CI that test would fail. This slice installs the same pinned
`claude` CLI in that job, so CI and the gate run the same loader. It changes
nothing else in CI and adds no credential: `validate` makes no network call to
a model and reads no login.

It is kept apart from METHOD-P0 so that only this small CI change is R3.
METHOD-P0 merges after it.

The scope names `cmd/arbitron/` because the root test lives in that package,
next to `layout_build_test.go`, which already reads `layout.yml` the same way;
the only file this slice writes there is `cmd/arbitron/ci_claude_cli_test.go`.

## Task 1: Install the pinned claude CLI in CI's test job

- [ ] Add `cmd/arbitron:TestCIClaudeCLI_Root` in
  `cmd/arbitron/ci_claude_cli_test.go`. It reads files only, relative to the
  package (`../../`), and asserts:
  1. `deploy/dev/Dockerfile` has exactly one `ARG CLAUDE_CODE_VERSION=<v>` with
     `<v>` a semver;
  2. in `.github/workflows/layout.yml`, parsed as YAML, the `test` job has
     exactly one step whose `run` is
     `npm install -g @anthropic-ai/claude-code@<v>` with that same `<v>`, and
     it comes after the job's `actions/setup-node` step and before the first
     step that runs `go test` or `make`;
  3. no step of that job sets an environment variable or `with` key whose name
     contains `ANTHROPIC`, `CLAUDE` or `TOKEN` (the CLI gets no credential).
- [ ] Run `go test ./cmd/arbitron/ -run TestCIClaudeCLI_Root -count=1` and
  confirm it fails on item 2.
- [ ] Add the step to the `test` job right after its `actions/setup-node` step:
  `- name: Install the Claude Code CLI (pinned as in deploy/dev/Dockerfile)`
  with `run: npm install -g @anthropic-ai/claude-code@2.1.333`.
- [ ] Run `go test ./cmd/arbitron/ -run 'TestCIClaudeCLI_Root|TestLayoutBuild_' -count=1`;
  it passes.
