# ARB script library: residual risks

These are the risks we know about and chose not to close now. Each entry says
why. The trust model is in `lib/trust.sh` and in `README.md`.

## Trust root and records

1. **The trusted root is protected only by its location and file
   permissions.** It is outside every workspace and set to mode 700. An agent
   that runs as the same OS user, with a sandbox that allows writes outside
   its workspace, could still forge a record there. The scripts cannot close
   this. It belongs to the agent sandbox, which confines writes to
   `{{workspace}}`, and to deployment, which can run the script nodes as
   another user. The same holds for a running gate's working files under
   `TMPDIR`: a process that can write another gate's files there can change its
   result. Since decision 0166 a pass forged or changed in either way can be
   given to any later run that asks for the same check of the same commit.
2. **A slice object can name any approved plan record of its own run.**
   Records are kept per run, not per slice node. A doer who can plant a
   variable could therefore point the gates at a different plan that
   slice-check also passed in the same run and on the same base. It cannot
   point them at an unapproved plan or at another run's plan. Closing this
   needs the engine to vouch for which node produced a value.
3. **`plans_dir` is untrusted input to rule 3.** A forged dependency plan in
   the workspace can satisfy the "producers first" rule. Slice-check is a
   structural check on one plan. Approving the plan itself is the planner's
   and reviewer's job.

## Judge

4. **Judge rulings are trusted as an LLM verdict.** The rulings are trusted by
   design (see `README.md`). The two families come from manifest arguments,
   and nothing checks them against the profiles that actually ran. That would
   need engine metadata the scripts do not get.

## Git and execution

5. **Fetching from the work tree runs `git upload-pack` in a repository a doer
   controls.** That is how `arb_sync` fetches. Repository config cannot set
   the dangerous hooks (`uploadpack.packObjectsHook` is honoured only from
   protected config), and no credentials take part. Still, it is git
   server-side code reading attacker-shaped data. The alternative, a copy
   made without git, would lose the integrity checks git gives.
6. **A reused worktree is still read by a few local git commands.**
   `init.sh` uses `rev-parse`, `symbolic-ref` and `remote get-url` to decide
   whether to reuse it. These run with hooks and fsmonitor disabled. They have
   no network access and no credentials, and fetches go to the trusted repo.
7. **`--shared-gate @target` runs the target branch's
   `samples/_lib/tamper-gate.sh` on the host.** The decision accepts this:
   write access to the target is already trusted. The default is the copy in
   `<trusted root>/bin`.
8. **The host and custom runners are honoured only with `ARB_TEST_MODE=1`.**
   The container runner's isolation (no network, dropped capabilities, no
   credentials) has not been exercised against a real engine in CI. Its
   argument building is unit-tested with a stub.

## Gates

9. **The dashboard toolchain is branch-chosen.** The lock file comes from the
   branch, and `tsc`, `vitest` and `vite` load branch config by design. They
   run only in the container, and each on a fresh snapshot.
   `npm ci --ignore-scripts` means a package that needs an install script
   (a native binary, for example) will not work. A tool that writes inside a
   package directory fails against the read-only dependencies. Tool caches can
   still be written into the writable `node_modules` link directory.
   - Not yet tested in a real container with vite and vitest.
10. **The timeout check is a heuristic.** It reads numbers on lines that
    mention a timeout or deadline. These escape it:
    - a value defined elsewhere (a constant in another file, an environment
      variable, a config import);
    - a JS test whose end the scan cannot see.

    Settings outside any test are keyed by file.
11. **The wiring check is textual.** It proves that the root test's body
    contains a call-shaped use of the entry point, outside comments and
    strings. It cannot prove that the call runs; dead code would satisfy it.
    For a bats root (decision 0120) it proves that the root's one plain
    block names the entry path as a word outside comments (quoting is
    tracked roughly), and that the root, run alone, reported exactly one
    passing result. Naming is not running: `: scripts/x.sh` satisfies it.
    The block check is a strict text rule, not a shell parser: it refuses
    what it cannot read plainly (a "}" word, a function definition or an
    @test line inside the body, a hand-written test_* function, a control
    byte), and a shell construct it does not know may still slip past.
    The result is only as honest as the suite: suite code that writes a
    forged result to bats' fd 3 and then `exec`s past bats' exit trap
    reports a pass it did not earn. A Go test that prints a forged
    test2json line has the same power. Both are deliberate, visible edits
    to a test file, which the tamper gate and the cross-family review read.
12. **The secrets gate is pattern-based.** It catches the credential shapes
    that leak in practice, not every encoding of one.
13. **A baseline is shared by every run on the same base.** The first recorder
    wins. A flaky failure recorded at the base excuses that failure for all of
    those runs. Replacing a baseline is an operator action (`--replace`), and
    a record may only be made for the init base or the target tip.
    A reused pass (decision 0166) is likewise shared: a suite that passed by
    luck once is not run again for the same check of the same commit. These
    are not part of what must match: the host's own tools (git, jq, perl), its
    kernel and the engine daemon, the host user's and group's ids, `TMPDIR`'s
    path, the date, git settings passed in the environment (`GIT_CONFIG_COUNT`),
    and the contents of the module and npm caches.
14. **Non-slice runs cannot pass.** The tamper gate needs an approved plan,
    and wiring is never skippable at finalize. This fails closed. An ARB flow
    without slices would need its own contract.

15. **Slice-check is not built for hostile plans.** A front-matter value of
    over about 128 KiB (a slice id, a dependency name) reaches a command
    argument and aborts the check (E2BIG). It fails closed: the node errors and
    nothing is approved. Plans are written by the designer or the owner, not by
    a doer, and a doer's later edits to the plan are judged by `plan-progress.sh`
    against the approved copy.
    The parser's other known gaps:
    - a tab inside a value truncates it (a `root_test` or `entry_point`
      included);
    - a repeated key overwrites the earlier one;
    - a list-valued slice id is read as its first item;
    - an entry point produced by any sibling plan in `plans_dir` is accepted,
      declared dependency or not;
    - a task or a root-test mention inside a fenced code block (or an HTML
      comment) counts, and a heading line inside a fence ends a task;
    - an entry point or consumed name with an empty qualifier (`.Name`) is
      read as `Name`;
    - an uppercase `[X]` counts as a step, and a marker longer than four
      characters is not seen at all;
    - a scope entry `risk.sh` cannot read (`.`, `..`) makes the check fail
      rather than reject.

    Under `ARB-epic`, where the plans come from the kickoff agent,
    `epic-plans.sh` closes these before slice-check runs. `plan-strict.pl`
    refuses any plan the parser would read lossily, and any plan that would
    cost it unbounded work. It also refuses any task, step or heading inside
    a fence, any HTML comment, any checkbox that is not exact, and any name
    that is not `Identifier` or `pkg.Identifier`. `epic-plans.sh` bounds the
    epic's total lookup work and gives each slice-check only the slice's own
    dependencies as `plans_dir`. Outside `ARB-epic` (a single `ARB-slice`
    plan, written by the designer or the owner) the gaps remain.
    Hardening the parser itself is a slice-check change of its own.
16. **A plan record is keyed by content within one run.** Two concurrent checks
    of the same bytes at two paths could both pass before either record is
    written. A run's nodes execute one at a time and no ARB workflow uses
    `parallel_group`, so this cannot happen today; a workflow that runs
    slice-check in parallel must lock first.

17. **SHA-256 repositories are refused, not supported.** `arb_sync` creates
    the trusted repository in git's default object format, SHA-1, so fetching
    a SHA-256 work tree fails and every script exits 1 before deciding
    anything. Some argument checks also accept 64-digit ids. That is
    fail-closed, and no ARB target can be SHA-256 today, because GitHub does
    not host SHA-256 repositories. Supporting them means creating the trusted
    repository in the source's object format, read from trusted metadata.
18. **`arb_sha256` loses the hasher's exit status.** It pipes the hasher
    through `cut`, so a hasher that prints a digest and then fails is read as
    success. The hasher is a host tool, outside any doer's reach, and a
    digest must still equal an expected value to pass. Scripts that need it
    also check the digest's shape. The fix is in `trust.sh` and touches every
    gate, so it ships as its own change.
19. **A stored baseline is reused whatever time limit recorded it.** Baselines
    are keyed by commit alone, so one recorded under an older (shorter) race
    limit can still excuse a head failure after the limit changes; stored
    race baselines are cleared once when this change is installed, and
    recording each baseline's limit and environment ships separately.
20. **A teardown failure and a test failure in one race run look like one
    failure.** go test exits 1 for both, so when a test also failed, a
    TestMain teardown that fails without a panic, a fatal error or a signal
    is indistinguishable from that test's failure. A baseline that fails
    the same test can then excuse both. A re-run (isolate) runs TestMain
    again and earns nothing unless its package passes, so a consistent
    teardown failure still fails the gate; an intermittent one may not.
21. **An unsharded package's tests are taken as go test reports them.** A
    TestMain that never calls `m.Run` passes the package with no tests, as
    in the ordinary go-tests gate. Sharded packages are checked against the
    names their source declares; unsharded ones (and the go-tests gate) are
    not, which would need the same source scan for every package.
22. **The race shard scanner reads ASCII declarations only.** A sharded
    package's declared names come from a textual scan of the files `go list
    -race` names. A declaration it does not read falls back to an unsharded
    run when it starts a line or follows `func` on a line, but a non-ASCII
    test name after a block comment on the same line (`/* note */ func
    TestÜber(t *testing.T)`, which gofmt keeps) is neither declared nor
    noticed. That test then runs only in the catch-all, where a TestMain
    that stops early (`-failfast`) could skip it unseen. Closing this needs
    Go's own parser for the declarations.
23. **The per-task gate can miss a break; the full gate does not.** It picks Go
    packages by imports, and by what test files name (decision 0166, item 2).
    It cannot see:
    - a test that reads a file under `docs/`. The decision exempts `docs/`, and
      some tests do read there (`adapter/apiparity`, `test/lunaroute` and
      `samples`, for example);
    - a test that reaches other Go code without naming it: by a path built from
      pieces (`filepath.Join("..", "alone")`), by a bare directory name below its
      own (`"alone"`), by walking directories, or through a helper outside its
      test files;
    - a test that inspects another package's tests (`go list -deps -test`, or
      reading its `_test.go` files), when the change reaches that package only
      through those tests. No test in the repository did so when this was
      written; searching for those names too would raise the median from 15
      packages to about 24.

    Of the shell suites it picks those that lead to a changed file by name, and
    only files under `samples/`, `scripts/` and `tests/` count. It cannot see:
    - a file a suite uses by a directory or a glob, or by a name built in a way
      other than `<prefix>-$VAR.sh` (quoted or not), when another suite does name that file.
      (`traps.bats` and `install-lib.bats` read scripts by glob; they run for
      every change under `scripts/`);
    - a suite that compares a script with what a document or a comment says of
      it, and does not name the script;
    - a suite that reads other files, such as the plugin's or a workflow's, when
      a script changes with them. Before, any script change ran every suite.

    Such a break shows at the full gate before review, which costs a pass. A part
    run is never a pass, so it cannot reach a pull request.
