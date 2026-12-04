# ARB-canary: the canary set against a candidate build

Status: merged as a draft on the owner's decision (2026-12-04), with the review findings below still open. Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §§9, 9a, 9b. Canary set: [`test/canary/`](../../test/canary/README.md).

## Why

The canary set proves that a built server still does what the pipelines
depend on: every node type, loops, spawns, pause and resume, a restart in the
middle of a run, and later a remote-runner dispatch. Today it runs only
against dev, after a merge to `main`. ARB-canary runs it against a candidate
before a merge:
- the epic branch before the final epic PR;
- a bundled workflow change in `ARB-workflow`.

It never touches prod or dev.

## Scope

One run builds one pinned commit of an admitted repository and starts a
scratch server from that build. It runs the trusted canary set against that
server, stops it, and reports. The commit may be untrusted (an unmerged
branch), so the build and the server run only in gate containers (DR-001).
For `ARB-workflow` it also validates the changed bundled workflows on the
same server, before the canary scenarios (stage 4).

**What a pass proves.** A pass shows the build behaved correctly through
its REST interface in the tested scenarios. It is a regression check on
code that is reviewed before it merges, not a defence against a deliberately
deceptive binary: a hostile server can answer the runner with whatever the
runner expects. Open question 3 asks whether that is the assurance the
owner wants.

**Current coverage.** The set today has `nodes`, `loop`, `spawn` and `pause`
by default. `llm` and `restart` are opt-in. It does not yet cover every node
type or an interactive turn, which the parent design lists. Dev's scheduled
canary (`arbdev.sh`) passes neither `--with-llm` nor a restart command, so
on dev both are skipped. Growing the set is separate work; this note runs
whatever the trusted set holds.

Candidate-authored scenarios are out of scope. A branch's new scenarios run
here only after they merge to `main` and join the trusted set.

## Inputs

| Input | Meaning |
|---|---|
| `repo_url` | must be an admitted repository (the trusted root's allowlist: this repository) |
| `ref`, `commit` | the branch, and the full SHA pinned on it; the run checks the commit is on the ref |
| (none for the caller) | the caller is not an input. The init script reads the parent instance's workflow name from the engine through `trust.sh`'s trusted reads: `ARB-workflow`, or `ARB-epic` for the epic's final PR. Anything else is `bad_input`. The caller selects the trusted policy below |

Image, caches and limits are operator settings on the script node, not
inputs. The node sets the dev tools image, the read-only Go and npm cache
roots (build stage only), the memory, CPU and process limits, and the
deadline.

**The policy** is trusted, not an input: `<trusted root>/canary-policy.json`,
installed from `main`. Each run is bound to one policy revision, recorded
in the evidence. For each caller the policy gives three things:
- the scenarios to run, and therefore the runner's flags (`--supervisor`
  only when `restart` is required, `--with-llm` only when `llm` is
  required);
- the expected result for every scenario;
- each authorized skip and its reason.

The installed policy follows the owner's answers to open questions 1 and 2.
Until they are answered, it installs each question's "if no answer" default:
- `restart`: not run, an authorized skip with the reason "the orphan
  defect (decision 0003)";
- `llm`: not run, an authorized skip with the reason "offline (open
  question 1)". When the policy requires `llm`, it also names the profile
  alias that `--with-llm` takes.

The assurance a pass gives follows open question 3. Until it is answered,
the evidence states the recommended reading: a regression check through
the REST interface.

## What is trusted

| Piece | Source |
|---|---|
| The runner (`test/canary/run.sh`), the supervisor, the scenario workflows | `main`, installed by `install-lib.sh` as one pinned tree, `<trusted root>/canary/<main sha>/`, from a verified `main` commit; the evidence records that revision |
| The host scripts: init, input selection, artifact collection, gate invocation, report check and verdict writer | `main`, installed by `install-lib.sh` into the trusted root from the resolved, verified commit. They are never taken from the private `@lib/arb` upload, which reads a working directory. That path is a named change |
| The binary, its embedded dashboard, and the candidate's `samples/` tree | the candidate (untrusted) |

So a branch cannot change the canaries it is judged by.

## Stages

1. **Init** (script). Clone the admitted repository and confirm `commit` is
   on `ref`. Snapshot the commit outside the workspace (no `.git`), as
   `gates.sh` does.
2. **Build** (gate container). The container builds from a disposable,
   writable copy of the snapshot. That scratch copy covers dashboard
   dependencies, generated assets and the Go cache, and is deleted
   afterwards. The binary is the only thing handed off: the host copies it
   from a fixed path in the scratch copy, as a regular file within a size
   bound. The usual gate rules apply: no network, read-only caches, and
   bounded disk for the scratch copy, the artifact and the logs. The
   deadline and teardown cover this container too. A build failure ends the
   run `build_failed`.

   **Collection.** The build container is stopped before collection. The
   host opens the binary's fixed path component by component without
   following links, so it never resolves outside the scratch copy. It
   requires a regular file within the size bound, copies it into a
   host-owned directory, and then deletes the scratch copy.

   **Samples.** The host extracts the candidate's `samples/` tree from the
   pinned commit in the trusted repository, blob by blob (`git ls-tree -r`
   and `git cat-file`). It does not use `git archive`, which honours
   candidate `export-ignore` and `export-subst` attributes. It never copies
   from the build's copy. Only regular files and directories are accepted, every
   path must stay inside the tree, and the total size is bounded. A link
   or any other entry type fails the run `bad_input`. Both handoffs stay
   apart from the trusted tools and the evidence.
3. **The run's network and identities.** Each run has its own internal
   network, with no gateway, no route to the host's services or other runs,
   and no external egress. Two containers take part:
   - **The server container** holds the candidate under a trusted
     supervisor:
     - **The supervisor** is a trusted binary from the pinned tree (mounted
       read-only). It is the container's first process, running as user S,
       and it reaps orphans, so it lives across any server kill. The
       existing gate invocation, which adds its own init process, drops
       every capability and runs the image's unprivileged default user,
       cannot host it. `gate-container.sh` gets a runtime mode for this:
       - no inserted init; the supervisor is the entry point;
       - the container starts with only `SETUID`, `SETGID`, `KILL` and
         `SYS_PTRACE`, under a user namespace and `no-new-privileges`;
       - the supervisor keeps those as ambient capabilities while it runs
         as S, and gives the server none.

       The runtime smoke test proves that S can start, signal and inspect
       C under these restrictions. It keeps
       only the capabilities it needs:
       - switching to user C;
       - signalling C's processes;
       - reading C's descriptors, to verify which process owns a socket.
     - **The server** runs as user C. The supervisor starts every server
       generation through `setpriv` as C, with an empty capability set and
       no new privileges, in the container's own mount, network and
       resource limits. The server never runs as S.
     - **Listening.** The server listens on the container's wildcard
       address, which the network restrictions above make safe. The runner
       uses the private-network address as its base URL. The server's own
       scripts use the loopback callback URL. Both must answer after a
       restart too.
     - **Restart.** On a restart request, the supervisor first checks,
       from inside the server's network namespace, that the current server
       process owns the listening socket (the socket's inode in that
       process's descriptors). It then kills that process only and reaps
       it. Its child scripts are reparented to the supervisor and left
       running: the server-only crash the scenario tests. It starts the
       next generation on the same address, database and callback URL, and
       checks the listener owner again.
     - **Attestation.** It writes one attestation per restart, with the old
       and new process ids and the listener evidence, to a control socket
       in a directory owned by S with mode 0700. User C cannot open that
       directory, and the supervisor's files are read-only, so the
       candidate can neither forge an attestation nor stop the supervisor.
     - **Scratch home.** The validated binary and samples are mounted
       read-only. The scratch home is fresh: its own database, workspace
       root, master key and local auth mode, seeded from the candidate
       `samples/`, with no CLI logins. There are no caches, no host home,
       no credentials and no engine socket.
   - **The runner container** is trusted. It runs the pinned runner as user
     S, in its own process and file namespaces. It reaches the server only
     through the API on the private network, and the supervisor only
     through the control directory, shared from a host volume that is
     mounted into the server container only at the supervisor's 0700 path.
     Its results go to a host directory no candidate process can reach.

   The runner's restart scenario needs one change: `--supervisor <socket>`.
   It is an explicit opt-in that only a dedicated scratch server may use.
   It replaces the loopback-URL guard and the runner's own `ss` and
   `kill -0` checks with the supervisor's attestations. The runtime image
   provides the supervisor's tools (`setpriv`, `ss`, `procps`).
4. **Validate** (`ARB-workflow` only). The parent design's order is
   validation, then the scripts gate, then the canary, all for the pinned
   commit the PR will carry, and this run does all three in that order. A
   trusted script computes the set to validate from the diff between the
   merge-base of the commit with `main` and the commit:
   - every changed or added bundled workflow;
   - every bundled workflow that reaches a changed or deleted
     shared-library path, directly or through transitive includes and
     `@lib` references;
   - for a deleted workflow, nothing to validate. Instead, the check is
     that no remaining bundled workflow names it as a spawn target or
     includes from it.

   The scratch server was seeded fresh from the candidate `samples/` tree.
   Its boot log treats seeding errors as warnings and carries on, so after
   boot the host checks completeness, through the REST API, before any
   validation. Every bundled workflow and every shared-library file in the
   extracted tree must be present, with the same content hash, and nothing
   else. A difference fails the run `seed_incomplete`. Only then is the
   effective library exactly the candidate's, deletions included.
   `workflow_validate` must report every workflow in the set valid. The
   complete result is recorded, including an empty set; a missing result
   is a failure.
4a. **Scripts gate** (`ARB-workflow` only). `gates.sh` judges the clean
   work tree HEAD named by a trusted init record, so the init script makes
   a fresh checkout of exactly the pinned commit inside the workspace, and
   writes that record as `init.sh` would. `trust.sh` checks the checkout's
   HEAD against the pinned commit, as for any gate run. The gate summary
   for that commit must pass, and it is part of the verdict.
5. **Canary.** The runner runs the scenarios the policy selects, with the
   flags the policy selects. The restart scenario, when required, is driven
   through the supervisor.
6. **Report** (host script). The host checks the report against the
   caller's policy:
   - exactly the expected scenario names, each with a valid status;
   - every required scenario passed;
   - every scenario has the result the policy expects;
   - a skip is accepted only where the policy authorizes it, and its reason
     is recorded;
   - the summary's `pass` agrees with the runner's exit status.

   Anything missing or unauthorized fails closed. The host then writes the
   evidence, `evidence/<run_id>/canary/<commit>.json`, with every restart
   attestation the supervisor issued, outside every
   candidate mount. It holds:
   - the summary;
   - the policy applied;
   - the pinned `main` revision of the trusted tree;
   - the commit;
   - the validation results.

Every container has mandatory memory, CPU, process and disk limits. The
deadline covers the whole run: on timeout or cancellation the host kills and
removes every container and the network, and the run ends `timeout`.

**Changes this needs in existing pieces:**
- `gate-container.sh`:
  - a disposable build copy with a single bounded artifact;
  - mandatory limits, including disk;
  - a deadline that tears everything down;
  - the run network and the three-identity runtime;
- `run.sh`:
  - `--supervisor`;
  - an install-and-validate step for named workflows;
  - for each scenario the policy disables, a `skipped` row whose detail is
    the policy's reason, so no expected row is ever missing;
- `install-lib.sh`: the pinned canary tree and `canary-policy.json`;
- the scratch-server seeding: a samples path from the validated artifacts.

## Outcomes

`pass`, `fail` (a required scenario or a validation failed), `build_failed`,
`timeout`, `bad_input` (the commit is not on `ref`, or the repository is not
admitted).

These are evidence about one candidate commit. They are separate from the
dev canary cycles that a promotion requires (§§9a and 9b), which run
against the verified `main` artifact and are not replaced by this.

## The LLM scenario

The parent design allows one cheap real LunaRoute call as the scratch
server's only network. A key handed to an untrusted binary could be reused
for any number of calls, and a capped key plus a host allowlist does not
enforce a budget of one call. Any network exception would need a trusted
proxy outside the candidate: it holds the key, admits one host, and counts
calls. Until question 1 is answered, `llm` is skipped and the scratch server
has no network.

## Smoke test

Three runs:
- current `main`: `pass`, with `restart` as the policy's authorized skip
  until the orphan defect below is fixed, recorded in the evidence;
- a scratch commit that breaks the loop node's back-edge: `fail`, with the
  loop scenario named;
- a scratch commit that deletes a trusted scenario from its own tree: the
  pinned set still runs it, and the run passes.

**Known defect.** When only the server process dies, its gated script child
survives and can repeat its side effect after a retry (decision 0003). The
restart scenario fails on that today. The supervisor deliberately keeps
server-only crash semantics rather than tearing the container down, which
would hide the defect.

## Questions decided (DR-005)

The owner answered these on 2026-12-04: 5A, 6A, 7A (records 0019 to 0021). Each recommendation below is now the decision.

1. **The LLM call from an untrusted build.** Recommendation: offline. `llm`
   stays skipped in ARB-canary until a trusted metering proxy exists, and a
   real call is tested only on dev, where it is opt-in and not yet enabled.
   The alternative is to build that proxy now.
2. **The restart scenario and the orphan defect.** Recommendation: fix the
   defect first (an `ARB-fix` run), then remove the authorized skip from
   the policy so `restart` is required for every caller. Until the fix, the
   skip is authorized and recorded. The alternative is to require it now, which fails
   every candidate until the fix lands.
3. **The assurance a pass gives.** Recommendation: a regression check
   through the REST interface, as stated under Scope, because the code is
   reviewed before it merges. The alternative is a check that a deceptive
   binary cannot pass. That would need verification outside the server's
   own answers, such as the database read by a trusted tool after the run.
   It is a larger project.

## Open review findings (carried to implementation)

The last cross-family review (GPT, round 5) left these open. The owner chose to merge the note as a draft and carry them into the implementation. Each one is a required test or check in the implementation PRs, and is settled there or raised as a decision request:

1. **Inputs / What is trusted.** An engine read establishes the parent run's recorded workflow name. The name alone does not establish that the run came from the operator-installed ARB workflow. A same-named workflow in another scope could select the epic policy and bypass workflow validation and the scripts gate. Suggested fix: Bind caller selection to the engine-recorded parent link and the admitted workflow identity and revision. Reject missing or unrecognized provenance before selecting a policy.
2. **Stage 4 / Validate.** The literal extracted-tree hash check fails on a clean seed. SampleSource deliberately omits dot entries and test files, including tracked tests under samples/_lib, and parses workflow.json into a manifest that the seeder publishes. The current REST routes also lack an inventory of the effective library, so reading expected paths cannot establish that there are no extras. Separately, the validation handler uses live profile and connection checkers, while shipped samples reference aliases that a fresh scratch home does not necessarily have. Suggested fix: Compare against the expected installed inventory, with canonical manifest comparison and byte checks for shipped files. Name the trusted inventory surface or identify it as required work, and specify the credential-free profile and connection metadata needed for validation. Keep seed discrepancies fail-closed.
3. **Stage 4a / Stage 6.** trust.sh resolves the checkout HEAD and verifies its relationship to the target base. It does not compare that HEAD with a separately pinned candidate SHA. The note also leaves the gate record out of the evidence fields and does not bind the validation diff and accepted gate record to the same base. Suggested fix: Check the full, non-partial container gate record from this invocation against the canary run ID, pinned head and the same base used for validation. Require it before running scenarios and retain or link it in the final evidence.
4. **Stage 3 / Stage 5.** The trusted scenario source does not by itself isolate the installed scenarios. run.sh can reuse an existing workflow name, updates the manifest, and uploads its own files without clearing other files. The scratch server is already seeded from candidate samples, and the design does not require a collision-free canary namespace. The split container layout also requires the runner to receive the loopback callback explicitly because its callback otherwise defaults to the private-network base URL. Suggested fix: Require a fresh, collision-checked namespace for the trusted scenario workflows and their spawn targets. Run with an explicit loopback callback and a lock scoped to the scratch endpoint. Preserve the dedicated-server opt-in and sole-running-instance guard for supervisor restarts.
5. **Stage 3 / Stage 6.** The supervisor's 0700 directory protects access by pathname. It does not protect any control descriptors inherited by the candidate process. The evidence contract also saves whatever attestations exist without explicitly requiring a matching attestation for a reported restart pass. Suggested fix: Require a sanitized candidate launch with no inherited control handles, and verify that boundary in the runtime smoke test. Accept a restart pass only with a supervisor attestation bound to the request and the tested listener, covering the old process reaped and the replacement serving the same endpoint. Fail on missing or mismatched evidence.
6. **The LLM scenario / Open questions.** The policy names an alias, but an alias alone cannot enable the existing runner on a fresh server. The proxy alternative leaves unspecified how that alias resolves and which network path is enabled. The offline default and other omitted scenarios also depart from the parent catalogue and should be visible as coverage exceptions. Suggested fix: Keep the offline default explicit. If the owner approves the proxy, require a trusted scratch profile and connection bound only to the metering proxy, with a single upstream request per run, no candidate-held provider key and no other egress. Record the approved catalogue exceptions and their scope in policy and evidence.
