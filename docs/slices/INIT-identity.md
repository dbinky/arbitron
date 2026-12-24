---
slice: INIT-identity
title: ARB work trees commit with the identity in the trusted root, not the host's global one
root_test: tests/arb/init.bats:the work tree commits with the trusted root git identity
entry_point: scripts/arb/lib/init.sh
scope_paths: [scripts/arb/lib/init.sh, tests/arb/init.bats, scripts/arb/README.md, docs/slices/INIT-identity.md]
produces: []
consumes: []
---

# INIT-identity

Decision 0194 sets a repo-local GitHub noreply identity for ARB commits, so
commits made by agents, red-test steps and bookkeeping use the identity
intended for publication. The owner supplies the identity on the host in
`$TR/git-identity.json`, where `TR` is resolved by `arb_trusted_root` in
`scripts/arb/lib/trust.sh`. Its JSON object has the fields `name` and `email`.
The public scripts name no actual account.

`init.sh` creates a clone at `<workspace>/src` and a linked worktree at
`<workspace>/work`, or reuses the existing worktree. Setting the clone's
local Git configuration covers commits in the linked worktree as well.
Apply the identity after either init path has established the clone and
worktree, before emitting the existing stdout object. The existing
clone, branch resume, worktree reuse, base and head calculation, and
trusted-fetch rules continue to apply.

This slice targets `main` and runs through ARB-slice under decisions 0116
and 0120. ARB-fix's red gate accepts only Go root tests. The root here
runs the repository script itself in one plain Bats test block. The three
implementation paths are those in the brief. The plan path is included
for checkbox updates required by `slice-check.sh` and `plan-progress.sh`.

## Task 1: init sets the clone's identity from the trusted root

Write both new tests in the red step, in one test commit before changing
`init.sh`. Keep the suite's existing setup and helpers. All fixtures,
including the identity record and any symlink target, are under the test's
temporary directory (`T`), with `ARB_TRUSTED_ROOT="$T/trusted"` as in the
existing setup.

- [ ] Write the failing root test `tests/arb/init.bats:the work tree commits with the trusted root git identity`
  as one `@test` block with that exact plain title and a closing `}` at
  column zero. Make the temporary trusted root and write its
  `git-identity.json` as
  `{"name":"arb test","email":"1+arb-test@users.noreply.github.com"}`.
  Run the actual init script for a new branch, naming the repository path
  in the root test's own body: use
  `run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/init.sh"`
  with the suite's input fixture. Assert exit 0 and `resumed == false`;
  take `work_dir` and `src_dir` from the returned JSON. After the seed
  repository has been created, unset the four `GIT_AUTHOR_*` and
  `GIT_COMMITTER_*` name/email variables exported by `arb_setup`, and
  unset `EMAIL`, `GIT_CONFIG_COUNT` and `GIT_CONFIG_PARAMETERS`. Keep the
  suite's global/system config isolation for both init invocations. Make a real
  `git commit --allow-empty` in `work_dir`, with
  `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1` (use
  `-c user.useConfigOnly=true` to disable Git's guessed identity).
  Assert the commit succeeds and
  `git log -1 --format='%an|%ae|%cn|%ce'` equals
  `arb test|1+arb-test@users.noreply.github.com|arb test|1+arb-test@users.noreply.github.com`.
  Remove the two local identity keys from `src_dir` before the second
  init, so the resume assertion proves that init reapplies the identity.
  Run the same init invocation on the same workspace and branch; assert
  exit 0, `resumed == true` and `reused_worktree == true`, and make a
  second real commit with the same isolated Git settings. Assert the
  same four-field identity on that second commit.
- [ ] In the same test commit, add `tests/arb/init.bats:without a valid trusted root identity init leaves git identity alone`
  with an independent fresh workspace for each of: no file, `not json`,
  `{"name":"x"}`, `{"name":"","email":"a@b"}`, an email with a newline
  (including a trailing newline in the decoded value), and a symlink to
  a valid file. Also cover an empty email, non-string name or email, a
  name containing a newline, NUL in either decoded value, and emails
  with zero or two `@` characters, a directory in place of the file,
  and multiple JSON values in the file. Create or replace the fixture before
  each invocation and use the existing `init` helper. For each case,
  assert init succeeds, then separately run
  `git -C "$src_dir" config --local user.email` and the equivalent for
  `user.name`; each must exit 1 with empty output. Set both local keys to
  synthetic sentinel values, resume the same worktree with that invalid
  or absent identity record, and assert init succeeds and both sentinel
  values are preserved. This also checks that invalid input on reuse
  does not erase or partially replace an existing identity.
- [ ] Run `bats tests/arb/init.bats` against the unchanged script. See the
  first new test fail at the real commit or its identity assertion and
  every other test pass. Commit both tests together (with the completed
  plan step boxes) before changing production code.
- [ ] In `scripts/arb/lib/init.sh`, add the identity setup once after the
  clone/reuse branches converge and before the final stdout JSON. Use
  `arb_trusted_root` to resolve `TR` for fresh clones too, and retain the
  reuse path's existing trusted-root checks. Treat a root that cannot be
  resolved or overlaps the workspace as unavailable for optional identity
  setup; keep the existing exit rules of init. Read
  `$TR/git-identity.json` once with `jq`, only when it is a regular file
  and not a symlink. Accept one JSON object whose `name` and `email` are
  both non-empty strings without newlines or NUL and whose `email`
  contains exactly one `@`. Validate both decoded strings in jq before
  shell extraction (command substitution would discard trailing newlines
  or NUL). Hold the validated JSON in memory for extraction, without
  reopening the file. When valid, set both clone-local keys with
  `git -C "$SRC" config --local user.name` and `user.email` (using the
  existing `gx` wrapper, `--replace-all` to set a single value for each
  key, quoted values and option termination as needed).
  For missing, unreadable, symlinked or invalid records, leave both keys
  alone. Guard the optional read, extraction and Git config writes against
  failure under `set -eu`, so identity setup never fails init or adds
  anything to its stdout; do not print the trusted identity. No global
  Git settings, trusted-repo settings or other scripts are changed.
  Document this optional clone-local setup in the `init.sh` header and
  in `scripts/arb/README.md`'s init table line.
- [ ] Run `bats tests/arb/init.bats` and
  `shellcheck scripts/arb/lib/init.sh`; both must pass. Run the root alone
  with `bats --tap --filter '^the work tree commits with the trusted root git identity$' tests/arb/init.bats`
  and require its single passing result, as the wiring gate does.
