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
   another user.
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
11. **Wiring evidence differs by language, and assumes a fallible doer
    (decision 0034).**
    - Go: the check is textual. It proves that the root test's body contains a
      call-shaped use of the entry point, outside comments and strings. It
      cannot prove that the call runs; dead code would satisfy it.
    - Vitest (decision 0033): the gate reruns the root alone with the plan's
      `entry_module` declaration probed, and wiring needs a passing case
      during which that declaration ran (its beforeEach hooks or callback,
      in its only attempt; a retried or concurrent case gives no evidence).
      The probe, the runner and the reporter are the gate's own copies, but
      they run inside the branch's Vitest and config. Code written to forge a hit (calling the recorder
      by name, or rewriting the gate's files at run time) is outside the
      threat model; a reserved-name scan refuses the obvious spellings, and
      the cross-family judge reviews the rest.
    - A Vitest reproduction counts a failure only with a stack frame in the
      case's own callback, among the errors the case had when its callback
      ended, and only in a case that a complete base run shows absent or
      passing.
    - What a root reads is judged on its own run (exactly that file, run
      alone at HEAD, its setup files included), whole: every module that run
      loads is in scope, and every non-script module or data import (?raw,
      ?url, ?inline) in it is frozen between red and kept, whoever imports
      it. Nothing depends on telling test code from production code. A
      script module the run loads is code under test: a change to it cannot
      be told apart from a fix by any script, so the judge reviews it. The
      gate's own config, runner and reporter, and the run's virtual entry,
      are never the repository's modules.
    - Where the evidence cannot be established, the check fails closed
      rather than guess (decision 0034):
      - attempts come from the gate's runner log and Vitest's own retry and
        repeat counts; an unreadable log, or any sign of a retry, leaves the
        case with no single-attempt evidence;
      - a case in a concurrent suite, at any depth, is concurrent;
      - an assertion-count failure (`expect.assertions`,
        `expect.hasAssertions`) is never the body's;
      - a base case that was retried, duplicated, skipped, todo or an
        expected failure (`it.fails`), a base run whose cases disagree with
        Vitest's own report, or a root present at base that collected no
        case, leaves the base unknown; so does a case that failed at base and
        is gone now (a renamed `describe`), and a commit that deletes or moves
        a dashboard test file is refused; so is a case that did not pass at
        base (unverified, skipped, todo) and is gone now (from the full suite
        or from the root's own run), and any Vitest root beside another
        modified or deleted file Vitest could collect (a dashboard test file,
        or any `*.test.*`/`*.spec.*` under `dashboard/`, or any `testdata/`
        or `fixtures/` file there: a table's rows), whether or not the root
        existed at base; so is a case that
        failed at base and passes now in either HEAD run beside a failure
        under another title (a table row renumbered), any credited failure
        beside a base title that proved nothing (a duplicate or a retry,
        renamed or reordered), and, with more
        than one root, any root whose base run did not pass whole. A case that passed at base
        and is gone now is not refused: rewriting a passing test to fail is
        a reproduction;
      - a case counts as new only if it fails in its own body both in the
        full suite and when the root runs alone at HEAD (the base run is the
        root alone, so like is compared with like); kept needs every case of
        each red root to pass in both, since a reused title cannot say which
        failure it names;
      - a per-root run (base, alone, probe) with a case of any other file is
        no evidence of that root (a repository hook can widen the include);
      - the probed entry must be the committed source under its id (a test
        plugin's stub fails the run);
      - `tsc` runs with `--noCheck false`, so a listed file is a checked one;
      - the run of the root alone collects that file from the dashboard root
        (a repository `test.dir` never redirects it) and gives no valid
        record, or records no case, or a case from any other absolute path:
        unknown; a script it
        loaded outside `dashboard/src` (which the scan never reads), anything
        it resolved outside `dashboard/` other than `node_modules`, and any
        module it loaded that the scan flags for a glob, a computed import, a
        filesystem read, Node's own module loader (`createRequire`, or
        `require` of anything but fs, `import x = require(...)` included) or
        a cleanup hook, refuse red;
      - what the repository's own config reads, probes or lists while it is
        evaluated, or while one of its plugins' `apply` or config hooks
        (`config`, `configResolved`, `configureVitest`) runs, is recorded: a
        file read, probed (a script path included) or copied from is an
        input, frozen with everything under it; a directory listing is
        refused as outside; a raw import whose importer is virtual still
        counts;
      - kept needs HEAD evidence taken for this plan (its hash) with a valid
        record of every Vitest root run alone, and refuses anything those
        runs resolved outside `dashboard/`, as red does;
      - any symbolic link under `dashboard/` refuses red and kept, since Vite
        resolves links before the graph records a path;
      - a red record without its inputs is never kept.
    - What remains, for a fallible doer:
      - the module graph is the run's: an input loaded only on a path the run
        did not take, or read by a dependency under `node_modules`, is not
        frozen; nor is a script the repository config reads as data (module
        loading reads scripts the same way, so script reads are not
        recorded), nor a file a plugin reads through fs in a later hook
        (`transform`, `load`, `buildStart`) rather than as a module;
      - a root new since base has no base cases: a failing test copied (not
        moved) from another file into it counts as new;
      - wiring credits a probe hit to the case running when it fires: an
        entry call that teardown defers (a debounced save scheduled in
        `afterEach`) and that fires during the next sequential case is
        credited to that case;
      - the assertion-count check reads Vitest's two messages; a custom error
        that reads the same is treated the same (fail closed);
      - the cost of the whole-run freeze: a fix that has to change a
        stylesheet or other data module the root's run loads is refused
        (not kept), and goes to the judge or the owner;
      - the scan's flags are textual: a filesystem read reached through an
        alias it does not know escapes them, and the judge reviews the rest.

12. **The secrets gate is pattern-based.** It catches the credential shapes
    that leak in practice, not every encoding of one.
13. **A baseline is shared by every run on the same base.** The first recorder
    wins. A flaky failure recorded at the base excuses that failure for all of
    those runs. Replacing a baseline is an operator action (`--replace`), and
    a record may only be made for the init base or the target tip.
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
    - a tab inside a value truncates it;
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
19. **`arb_load_plan` reads the approval record with `jq`, which accepts a
    stream of documents.** A record file holding a rejection followed by a
    matching pass would be read as a pass. Records are written only by
    slice-check, under the trusted root, so forging one needs the access
    entry 1 already covers. Requiring exactly one object is a `trust.sh`
    change and ships with entry 18's.
