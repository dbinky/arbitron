---
slice: METHOD-P0a-ci-claude-cli
title: CI's test job has the Claude Code CLI the dev tools image pins, and proves it runs
root_test: tests/arb/claude-cli-check.bats:a pinned claude that validates the fixture passes with credentials stripped
entry_point: scripts/ci/claude-cli-check.sh
scope_paths: [cmd/arbitron/, scripts/ci/, tests/ci/, tests/arb/claude-cli-check.bats, .github/workflows/layout.yml, docs/slices/METHOD-P0a-ci-claude-cli.md]
produces: [scripts/ci/claude-cli-check.sh]
consumes: []
---

# METHOD-P0a-ci-claude-cli

METHOD-P0's root test runs Claude Code's own plugin loader,
`claude plugin validate --json`, which needs no login. The gate's dev tools
image ships the `claude` CLI (`deploy/dev/Dockerfile`, `ARG
CLAUDE_CODE_VERSION`), but the `test` job in `.github/workflows/layout.yml` has
no step that installs it. This slice installs the same pinned CLI in
that job and proves, inside the job, before `make test-gate`, that the `claude`
on PATH is the pinned version and can validate a plugin with an isolated home
and no credentials. It adds no credential to CI.

It is kept apart from METHOD-P0 so that METHOD-P0 stays a plugin-only change.
METHOD-P0 merges after it.

The entry point is a repository path, the new script
`scripts/ci/claude-cli-check.sh`. Decision 0120 (with 0116) lets a slice name a
file it produces as its entry point, provided the root test is a bats test
that names that exact path and runs it. This slice runs only after the 0120
gate change is merged and live. CI's `test` job runs the script in its own
step, after the CLI is installed and before the step that runs
`make test-gate`, so the proof with the real CLI comes before the gate starts.
The Makefile is not changed.

The root test is a bats test in `tests/arb/claude-cli-check.bats`, which
`make test-arb` (part of `make test-gate`) already runs with `bats tests/arb`.
That suite is stubbed by design ("no Go, Node, Docker, gh or server needed"),
so every test in it runs the real script without the real CLI: the root and
the other cases against a stub `claude`, and the missing-CLI case with no
`claude` on its PATH at all. The real CLI is exercised by the CI step itself, and a Go test,
`cmd/arbitron:TestCIClaudeCLI_Wiring`, proves that step exists in the right
place. It lives next to `layout_build_test.go`, which already reads
`layout.yml` the same way; the only file this slice writes in `cmd/arbitron/`
is `cmd/arbitron/ci_claude_cli_test.go`.

## The check

`scripts/ci/claude-cli-check.sh` (POSIX sh, `set -eu`), run from the
repository root:

1. reads the pin: exactly one line `ARG CLAUDE_CODE_VERSION=<v>` in
   `deploy/dev/Dockerfile`, `<v>` a semver; otherwise it fails naming the file;
2. resolves `claude` on PATH (`command -v`); missing → fails with
   "claude CLI not on PATH; install @anthropic-ai/claude-code@<v>";
3. runs `claude --version` under the same isolated environment as step 4
   (`env -i PATH="$PATH" HOME="<new empty temporary directory>"`); its first
   field must equal `<v>`; otherwise fails naming both versions;
4. runs `claude plugin validate --json tests/ci/fixtures/minimal-plugin` under
   `env -i PATH="$PATH" HOME="<new empty temporary directory>"` (so no login,
   no config and no `ANTHROPIC_*` or `CLAUDE_*` variable reaches it), with a
   timeout of 120 seconds; the output must parse as JSON with `success` true
   and `.provides.skills` equal to `["ci-fixture:hello"]`; a non-zero exit, a
   timeout, unparsable output or any other value fails, quoting the output;
5. prints `claude-cli-check: ok <v>` and exits 0.

The fixture `tests/ci/fixtures/minimal-plugin/` holds
`.claude-plugin/plugin.json` (`{"name": "ci-fixture", "version": "0.0.1",
"description": "CI fixture", "author": {"name": "arbitron"}}`) and
`skills/hello/SKILL.md` (front matter `name: hello`, `description: CI fixture
skill`, and one line of body).

## Task 1: The check, red then green

- [ ] Add `tests/arb/claude-cli-check.bats` (`load helpers`, `setup` calls
  `arb_setup`). A helper sets `REPO` to the repository root
  (`$BATS_TEST_DIRNAME/../..`), reads the pin `<v>` from
  `deploy/dev/Dockerfile` with `sed`, resolves `timeout` on the original PATH
  first (`to="$(command -v timeout)"`, failing if it is missing), then calls
  `isolate_path` and links the resolved executable into the isolated PATH
  (`ln -sf "$to" "$T/bin/timeout"`; `link_tool` cannot, since it looks the
  tool up on the PATH `isolate_path` has already narrowed), and `cd`s to
  `$REPO`. Its tests:
  1. the root test,
     `tests/arb/claude-cli-check.bats:a pinned claude that validates the fixture passes with credentials stripped`:
     it stubs `claude` so that, on both branches, it first exits 3 if any
     environment variable whose name starts with `ANTHROPIC_` or `CLAUDE_`
     is set or `HOME` names a directory that is not empty; then `--version`
     prints `<v> (Claude Code)` and `plugin validate --json <dir>`
     prints `{"success": true, "provides": {"skills":
     ["ci-fixture:hello"]}}`; it exports `ANTHROPIC_API_KEY=x` and
     `CLAUDE_CODE_OAUTH_TOKEN=x`; it runs
     `run sh "$REPO/scripts/ci/claude-cli-check.sh"` and asserts exit 0, that
     the last line of output is `claude-cli-check: ok <v>`, and that
     `calls claude` includes `plugin validate --json
     tests/ci/fixtures/minimal-plugin`;
  2. `claude missing names the pinned version`: no `claude` stub → non-zero
     exit, output names `<v>`;
  3. `a claude of another version fails naming both versions`: the stub prints
     `0.0.0 (Claude Code)` → non-zero exit, output names `<v>` and `0.0.0`;
  4. `a failing plugin validate fails the check`: the stub prints `<v>` and
     exits 1 for `plugin validate` → non-zero exit, and `calls claude`
     includes `plugin validate --json tests/ci/fixtures/minimal-plugin` (the
     script reached the validator, so a missing script cannot pass this test);
  5. `a wrong skill inventory fails the check`: the stub prints `<v>` and, for
     `plugin validate`, `{"success": true, "provides": {"skills": []}}` →
     non-zero exit, and `calls claude` includes
     `plugin validate --json tests/ci/fixtures/minimal-plugin`;
  6. `output that is not JSON fails the check`: the stub prints `<v>` and, for
     `plugin validate`, `not json` → non-zero exit, output quotes `not json`.

  Every test title is plain ASCII with no quote, backslash, `$` or backtick.
- [ ] Add `cmd/arbitron:TestCIClaudeCLI_Wiring` in
  `cmd/arbitron/ci_claude_cli_test.go`. It reads `.github/workflows/layout.yml`
  as YAML (as `layout_build_test.go` does) and the pin from
  `deploy/dev/Dockerfile`, and asserts that the `test` job has, in this order:
  the `actions/setup-node` step; exactly one step whose `run` is
  `npm install -g @anthropic-ai/claude-code@<pin>`; exactly one step whose
  `run` is `sh scripts/ci/claude-cli-check.sh`; and then the step that runs
  `make test-gate`. No step of that job sets an `env` or `with` key containing
  `ANTHROPIC`, `CLAUDE` or `TOKEN`.
- [ ] Run `bats tests/arb/claude-cli-check.bats` and
  `go test ./cmd/arbitron/ -run TestCIClaudeCLI_Wiring -count=1`; confirm every
  bats test and the Go test fail (the script, the fixture and the CI steps do
  not exist yet).
- [ ] Write `scripts/ci/claude-cli-check.sh` and the fixture as described in
  "The check".
- [ ] In `.github/workflows/layout.yml`, add to the `test` job, right after
  `Set up Node`: `- name: Install the Claude Code CLI (pinned as in
  deploy/dev/Dockerfile)` with `run: npm install -g
  @anthropic-ai/claude-code@2.1.333`, then, right after it, `- name: Check
  the Claude Code CLI` with `run: sh scripts/ci/claude-cli-check.sh`. Both
  come before the step that runs `make test-gate`.
- [ ] Run the root test alone, `tests/arb/claude-cli-check.bats:a pinned claude that validates the fixture passes with credentials stripped`
  (`bats --filter` on its title), and see it pass.
- [ ] Run `bats tests/arb/claude-cli-check.bats`,
  `go test ./cmd/arbitron/ -run 'TestCIClaudeCLI_Wiring|TestLayoutBuild_' -count=1`,
  `shellcheck scripts/ci/claude-cli-check.sh` and, where the pinned CLI is
  installed, `sh scripts/ci/claude-cli-check.sh`; all pass.
