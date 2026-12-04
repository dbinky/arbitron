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
same server (stage 5).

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
| `validate_workflows` | for `ARB-workflow`: the bundled workflow names whose candidate definitions must validate (empty otherwise) |
| `restart` | `required` (default) or `skip`; see open question 2 |

Image, caches and limits are operator settings on the script node, not
inputs. The node sets the dev tools image, the read-only Go and npm cache
roots (build stage only), the memory, CPU and process limits, and the
deadline.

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
2. **Build** (gate container). Build the server binary, with the dashboard
   embedded, from the snapshot. The usual gate rules apply: no network and
   read-only caches. A build failure ends the run `build_failed`. The
   container may write only to an artifact directory. The host validates
   that directory before anything else uses it: only the expected files
   (the binary, plus the candidate `samples/` tree, copied from the
   snapshot by the host), all regular files, and no links followed or
   kept.
3. **Server container** (candidate). It runs as an unprivileged user, and
   gets nothing else:
   - the validated artifacts, read-only;
   - a fresh scratch home with its own database, workspace root, master key
     and local auth mode, seeded from the candidate `samples/` tree, with no
     CLI logins;
   - no build caches, no host home, no credentials, no engine socket, no
     host networking, and no route out.

   A trusted **supervisor** from the pinned tree is its entry process. It
   starts the server on a loopback-reachable port of a private network that
   only this run's two containers share. On a restart request it kills and
   reaps the server process only, leaving its child scripts alive (the
   server-only crash the scenario tests). It then starts a new server on the
   same port, database and callback URL. It reports the old and new process
   ids, and the proof that the old one was reaped, on a channel only the
   runner reads.
4. **Runner container** (trusted). It runs the pinned runner, under a
   different user from the server, in its own process and file namespaces,
   so the candidate can neither signal it nor write its state. It runs the
   trusted set against the server, with the restart scenario driven
   through the supervisor's channel. Its results go to a host directory the
   server container never mounts.

   The runner needs one change for this: a `--supervisor` mode that accepts
   the supervisor's attested process ids in place of its own `ss` and
   `kill -0` checks, because those cannot see across containers.
5. **Validate** (`ARB-workflow` only, runner container). For each name in
   `validate_workflows`, the runner installs the candidate's definition and
   its `@lib` references into the scratch server. `workflow_validate` must
   report it valid. The result is part of the verdict.
6. **Report** (host script). The host checks the summary:
   - exactly the expected scenario names, each with a valid status;
   - the summary's `pass` agrees with the runner's exit status.

   It then writes the evidence, `evidence/<run_id>/canary/<commit>.json`,
   outside every candidate mount. The evidence holds the summary, the
   pinned `main` revision of the trusted tree, the commit, and the
   validation results. The outcome is `pass` only when every required
   scenario passed and every validation passed.

Both containers have mandatory memory, CPU and process limits. The deadline
covers the whole run: on timeout or cancellation the host kills and removes
both containers and the network, and the run ends `timeout`.

**Changes this needs in existing pieces:**
- `gate-container.sh`: an artifact output directory with host validation,
  mandatory limits, a deadline that tears the container down, and a
  two-container mode on a private network;
- `run.sh`: `--supervisor`, and an install-and-validate step for named
  workflows;
- `install-lib.sh`: the pinned canary tree;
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
- current `main`: `pass` (with `restart` required only once the orphan
  defect below is fixed; until then the smoke runs with `restart = skip`
  and says so);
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
   defect first (an `ARB-fix` run), and require `restart` in every
   ARB-canary after that. Until the fix, runs use `restart = skip` and the
   evidence says so. The alternative is to require it now, which fails
   every candidate until the fix lands.
3. **The assurance a pass gives.** Recommendation: a regression check
   through the REST interface, as stated under Scope, because the code is
   reviewed before it merges. The alternative is a check that a deceptive
   binary cannot pass. That would need verification outside the server's
   own answers, such as the database read by a trusted tool after the run.
   It is a larger project.

