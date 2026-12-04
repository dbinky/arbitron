# ARB-canary: the canary set against a candidate build

Status: draft for cross-family review. Parent design: [ARB workflows](2026-11-30-arb-workflows-design.md) §§9, 9a, 9b. Canary set: [`test/canary/`](../../test/canary/README.md).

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
| `caller` | `ARB-workflow` or `epic-final`: selects the trusted policy below |

Image, caches and limits are operator settings on the script node, not
inputs. The node sets the dev tools image, the read-only Go and npm cache
roots (build stage only), the memory, CPU and process limits, and the
deadline.

**The policy** is trusted, not an input: `<trusted root>/canary-policy.json`,
installed from `main`. For each caller it lists two things: the required
scenarios, and any authorized skip with its reason. Until open question 2 is
answered, `restart` is an authorized skip, with the reason "the orphan
defect (decision 0003)".

## What is trusted

| Piece | Source |
|---|---|
| The runner (`test/canary/run.sh`), the supervisor, the scenario workflows | `main`, installed by `install-lib.sh` as one pinned tree, `<trusted root>/canary/<main sha>/`, from a verified `main` commit; the evidence records that revision |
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

   The host extracts the candidate's `samples/` tree from the pinned commit
   in the trusted repository (`git archive`), never from the build's
   writable copy.
3. **The run's network and identities.** Each run has its own internal
   network, with no gateway, no route to the host's services or other runs,
   and no external egress. Three identities take part:
   - **Server container** (candidate, unprivileged user C, all capabilities
     dropped, no new privileges). It gets only the validated binary and
     samples (read-only) and a fresh scratch home: its own database,
     workspace root, master key and local auth mode, seeded from the
     candidate `samples/` tree, with no CLI logins, no caches, no host home,
     no credentials and no engine socket. The server listens on the
     private network address, which is the runner's base URL. Its own
     scripts call back through a server-local loopback URL, which the
     runner passes as `--callback-url`.
   - **Supervisor** (trusted, from the pinned tree, user S). It runs in the
     server container's process namespace as a separate container, so it
     shares no file system with the server. It holds only the capability to
     signal user C's processes and to read their process table entries. It
     starts the server and checks that a server process owns the tested
     listening socket, by the socket's inode in that process's descriptors.
     On a restart request it kills and reaps the server process only,
     leaving its child scripts alive (the server-only crash the scenario
     tests). It then starts a new server on the same address, database and
     callback URL, and checks the listener owner again. It writes one
     attestation per restart, with the old and new process ids and the
     listener evidence before and after, to a control socket in a
     directory only user S can open. That directory is shared with the
     runner container and never mounted into the server container, so the
     candidate can neither forge an attestation nor stop the supervisor.
   - **Runner container** (trusted, the pinned runner, user S, its own
     process and file namespaces). It reaches the server only through its
     API on the private network, and the supervisor only through the
     control socket. Its results go to a host directory no candidate
     container mounts.

   The runner's restart scenario needs one change: `--supervisor <socket>`.
   It is an explicit opt-in that only a dedicated scratch server may use.
   It replaces the loopback-URL guard and the runner's own `ss` and
   `kill -0` checks with the supervisor's attestations. The runtime image
   provides the tools the supervisor uses (`ss`, `procps`).
4. **Validate** (`ARB-workflow` only, before any canary scenario, as the
   parent design orders it). A trusted script computes the set to validate
   from the candidate diff:
   - every changed bundled workflow;
   - for each changed or deleted shared-library path, every bundled
     workflow that references it.

   The scratch server was seeded fresh from the candidate `samples/` tree,
   so its effective library is exactly the candidate's, deletions included.
   `workflow_validate` must report every workflow in the set valid. The
   complete result is recorded, including an empty set. A missing result
   is a failure. The scripts gate (`gates.sh`) has already run on the
   candidate in `ARB-workflow` before this run starts.
5. **Canary.** The runner runs the trusted set against the server, with the
   restart scenario driven through the supervisor.
6. **Report** (host script). The host checks the report against the
   caller's policy:
   - exactly the expected scenario names, each with a valid status;
   - every required scenario passed;
   - a skip is accepted only where the policy authorizes it, and its reason
     is recorded;
   - the summary's `pass` agrees with the runner's exit status.

   Anything missing or unauthorized fails closed. The host then writes the
   evidence, `evidence/<run_id>/canary/<commit>.json`, outside every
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
- `run.sh`: `--supervisor`, and an install-and-validate step for named
  workflows;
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

## Open questions (decision requests)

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

