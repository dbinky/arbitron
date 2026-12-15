# The Arbitron Method: goal-orchestrated development as "how you use Arbitron"

**Status:** In progress since 2026-12-14, alongside the remote-runners epic (not after it). Steps 1-6 of §9 are being built; see §10 for what existed when the work started.
**Written:** 2026-12-01
**Scope:**
- the **method**: goal-orchestrated, multi-model development on Arbitron, written up as Arbitron's own docs and shown in the open on Arbitron itself, ledger included
- a **Claude Code plugin** shipped from this repo: skills, commands, an orchestrator agent and a maintenance hook
- two front-door skills: **`ideate`** (one feature, ends in an idea doc and a goal) and **`charter`** (a whole product or multi-increment initiative, ends in a charter tree and a goal)
- a **separate Go CLI** that can fully replace the MCP server, with a browser-approved login
- **default profiles** created at startup so the bundled workflows run on a fresh install
- the `ARB-*` workflows shipped in `samples/` next to the existing pipelines
- a **redaction check** for everything published from the ledger

**Explicitly out of scope (for now):**
- engine features that replace the method's conventions (per-project run caps, a first-class drain mode, decision requests and the ledger as objects). The method states these as rules the orchestrator follows; the engine can absorb them later (§7)
- extracting shared `common-*` workflows (§5.4)
- harnesses other than Claude Code as the orchestrator. The CLI makes the workflows harness-neutral; packaging the orchestrator for other harnesses comes later

---

## 1. Why this exists

Arbitron is being built, and other products are being built on it, with the same loop: a long-lived Claude Code session runs under a `/goal`, dispatches Arbitron workflows, judges every pass with a model from a different family than the one that did the work, gates on scripts rather than opinions, escalates gaps to the owner as decision requests, and keeps a written ledger of all of it. It works: whole product phases, dozens of slices each, have landed through it.

None of the pieces is new. `/goal` is a built-in Claude Code command; Ralph loops, Claude-plus-Codex orchestrators, cross-vendor review and cheap-doer/strong-judge routing are all in public use. What isn't commonly described is the assembly:

- a goal orchestrator driving a **durable workflow server** (resumable graphs, pause and drain, run caps, several projects on one server) rather than loops inside one session;
- an orchestrator that **answers interactive design steps on the owner's behalf strictly from a product record**, and raises a decision request when the record doesn't settle the question;
- **decisions that propagate**: each answer becomes a decision record and is written into every document downstream of it;
- **gates that resist gaming**: tamper gates on tests and contracts, baseline-relative test gates, evidence packs, so cross-model review is a second line, not the only one.

Today that assembly lives in one project's private methodology doc, a pile of long prompts and the owner's head. This idea makes it the documented, installable way to use Arbitron, and shows it working on Arbitron's own development with the full ledger in this repo.

## 2. What exists today (grounding)

- **Bundled workflows.** `samples/` ships the stage pipelines (`ideate`, `spec`, `design`, `plan`, `implement`, `harden`, `ralph-loop`, `pr-review`, `feature-pipeline`, `legacy-feature-pipeline`), `commit-review` and `harness-update`, and the shared `_lib`. They are seeded at boot (`domain/samples/seeder.go:49`), and `_lib` files are seeded per file, create-if-absent (`domain/samples/seeder_lib.go:25`).
- **Profile seeding.** Profiles still come only from `profiles` in `config.yaml` (`adapter/config/profiles.go:16`), and still seed once per database: the first seed writes the `profile_seed_state` marker, and the marker is set as soon as any profile exists (`adapter/sqlite/profile_seed.go:16-34`). The shipped config defines seven following defaults: `default-chat`, `default-agent`, `assessor`, `interviewer`, `reviewer`, `coder` and `planner` (`adapter/config/loader.go:138-144`). The config shape still has no effort or context-window fields (`domain/config/config.go:126-145`), so a rich profile can't be seeded. A fresh install still has no profiles many bundled workflows name; `samples/ideate/PROFILES.md` documents them by hand.
- **Control surfaces.** The MCP server exposes 80 tool names (`adapter/mcp/tools_*.go`), one of them conditional: `schedule_run_now` registers only when a firer is wired (`adapter/mcp/tools_schedule.go:73-76`). The `arb` CLI now ships as a separate REST-only client at parity with MCP, with local mode only in version 1 (`cmd/arb/main.go`; [`arbitron-cli.md`](arbitron-cli.md); [install guide](../install/README.md#the-arb-command-line-client)). The `arbitron` binary is still the server and admin entry point (`serve`, `mcp`, `connection`, `version`: `cmd/arbitron/main.go:192-226`); it is not a client for a running server.
- **Redaction check and ledger.** The redaction check exists as `scripts/ops/redaction-check.sh`; CI runs it on bookkeeping PRs (`.github/workflows/books.yml:24-87`), and the denylist lives outside the repo. The ledger is in place under `docs/state/orchestrator/` (`STATUS.md`, `inflight.md`, `journal/`), with `docs/state/epics.md`, `docs/decision-requests/` and `docs/decisions/`.
- **Tokens.** API tokens are minted with `token_create` / `token_list` / `token_revoke` (`adapter/mcp/tools_token.go:45`). The remote-runners design adds runner keys as a separate kind that never grants REST or MCP access (`docs/ideas/remote-runners.md` §11).
- **The ARB design.** `docs/designs/2026-11-30-arb-workflows-design.md` defines the `ARB-*` catalogue, gates, model routing, escalation, the orchestrator's cycle and ledger, promotion to prod and the bootstrap order. This idea packages and generalises it; it does not replace it.

## 3. The idea

"How you use Arbitron" becomes a method with three parts:

1. **Docs** that explain the method on its own terms.
2. **A plugin** that installs it into Claude Code: you ideate or charter in the REPL, the skill writes the record and hands you a goal, and the goal plus Arbitron take it from there.
3. **The product pieces** that make a fresh install able to run it: default profiles, the `ARB-*` reference workflows, and a CLI so any harness or script can drive the server.

Arbitron's own development is the worked example, in the open: its charter-level docs, idea docs, designs, decision requests, decision records, epics, orchestrator status and journal all live in this repo.

## 4. Proposal

### 4.1 The method docs

`docs/method/` (name open), written for someone adopting the method, not for one project:

- **The cycle:** read state → check runs → act → dispatch → write the books → sleep, plus the hourly watch.
- **Roles:** the owner (only approver), the orchestrator (dispatches, answers from the record, never invents a rule), doers, judges.
- **The rules:** doer ≠ judge by model family; gates are scripts; tamper gates on tests and contracts; baseline-relative test gates; risk tiers decide review depth; two strikes to a rescue model; evidence packs prove "done".
- **Decision requests and records:** the page format, the one-line answer form, and the two-part close (a record, plus every downstream doc updated).
- **Operating a shared server:** per-project run shares by prefix, the maintenance flag and pause protocol, promotion only through a script.
- **The ledger:** what lives where (§4.6), and the redaction rule.
- **Project extension points:** each project adds its own pieces (toolchain, gate commands, asset pipeline, review lenses) in its own methodology doc that defers to the shared one.

### 4.2 Two front doors: `ideate` and `charter`

Both end the same way: they write the record, then print **"Type this as your goal statement:"** followed by the goal. (A skill can't start `/goal` itself; it's a built-in command. The owner types or pastes it, ideally in a fresh orchestrator session so the brainstorming context doesn't ride along.)

**`ideate`: one feature in an existing product.**
- Brainstorm in the REPL. On "make it happen", write the idea doc (the format of `docs/ideas/*`: scope and non-scope, grounding with `file:line`, proposal, tensions, decisions locked, non-goals, open questions with defaults, sequencing) and print the goal.
- The goal's unit is **one epic**: an `ARB-epic`-style run cuts the idea into slices and lands them.
- The orchestrator answers questions from the existing product record (spec or charter) plus the idea doc.

**`charter`: a new product, or an initiative of several shippable increments.**
It builds a **charter tree**, which is what lets the orchestrator answer hundreds of product questions on the owner's behalf over weeks without inventing anything:

- **Charter (one page):** the pitch; why it exists and what success means; goals, non-goals and **anti-goals** (failure even if it "works"); the MVP as a short narrative plus a checklist; the increments table; open product questions, each with **who decides, needed-by and a default** to proceed on.
- **One doc per increment:** outcome; a **Done when** list the owner can check; what it adds, per phase; **not in this increment** (naming where each deferred thing lands); and **if we must cut**, an ordered cut list.
- **One doc per phase:** the behaviour in plain rules, system detail (commands, events, state, formats), Done when, a cut line, and open questions with defaults.
- **A methodology doc** for the project, separate from the product record: how this project works, deferring to the shared method and adding the project's extension points. Product docs say nothing about pipelines, tests or tooling.
- **Precedence:** charter > increment docs > phase docs for product; the methodology doc for process; decision records are history, and their outcomes are written into the product docs as plain rules.

The goal's unit is **the whole charter**: each phase becomes an epic, the increments land in order, and each increment's Done-when list is checked off with evidence.

**Where the line is.** Use `charter` when any of these holds; otherwise `ideate`:
- there is no existing product record to answer questions from;
- the work needs **more than one shippable increment** (if it needs sequenced releases, it needs a cut order and per-increment Done-when lists);
- the orchestrator will face **taste or product-rule questions** over weeks (if the answers would be invented without a charter, it needs one).

`ideate` checks this as it goes and offers to switch when the idea outgrows one epic. A charter's phase docs replace idea docs as epic inputs. Arbitron itself has a product spec, so its features (remote runners, this idea) are idea docs.

### 4.3 The plugin

Shipped from this repo so it is versioned with the server (skills never name MCP tools or CLI commands the server doesn't have). Contents:

| Piece | What it does |
|---|---|
| `ideate` skill | §4.2 |
| `charter` skill | §4.2 |
| `goal` skill | Writes a goal statement for any objective: goal, rules, stop conditions, done-when, project extension points. Used by `ideate` and `charter`, and on its own |
| `catch-me-up` skill | Reads the ledger, memory and open PRs, then reports where a project stands and the next actions |
| `decision-request` skill | Writes a DR page in the standard format and closes an answered one (record + downstream doc updates) |
| `answer-for-owner` skill | The protocol for answering an interactive workflow step on the owner's behalf: cite the record, mark provisional answers, escalate what the record doesn't settle |
| `pause` skill | The maintenance flag and pause protocol: pause, drain, act, resume exactly what was paused, reconcile |
| `adopt` skill | Sets the method up in a repo: methodology doc from a template, ledger folders, a project `@lib`, starter workflows from `samples/`, the redaction check |
| Orchestrator agent | The cycle and its rules, as an agent definition |
| Maintenance hook | Blocks workflow triggers, resumes, retries and cancels while the maintenance flag exists |
| Connection | The `arb` CLI (§4.4) by default, with the Arbitron MCP server as fallback |

### 4.4 The CLI

> **Superseded by [`arbitron-cli.md`](arbitron-cli.md)** (2026-12-03), which is now the source of truth: the binary is `arb`, it uses REST only, REST is brought to parity with MCP, and version 1 targets local mode only. The text below is the original direction.

> **Using it today:** `arb` ships with every release. See [The `arb` command-line client](../install/README.md#the-arb-command-line-client) for install, server selection, output and exit codes.

A separate Go binary (name open, e.g. `arb`), distinct from the `arbitron` server binary, that can do everything the MCP server does:

- **Talks to the REST API only**, with a user token. Never the database, so authorization stays in the service layer. REST gaps found along the way are filled in the services, not worked around.
- **A parity test** fails when an MCP tool has no CLI command, so the two never drift.
- **Why:** MCP tool schemas cost every session context whether used or not; a CLI costs nothing until called. It works the same from Claude Code, Codex, pi or opencode, and `@lib` scripts and gates can call it directly.
- **Login (direction, details at build time):** an `az login` / `gh auth login` style **device flow**. `arb login` prints a URL and a short code; the owner approves it in the dashboard, where they are already signed in; the CLI stores a scoped, revocable user token in the OS keychain (file with mode 0600 as the fallback). The tokens appear and are revoked on the same dashboard screen as runner keys, but they are a different kind: runner keys never grant REST or MCP. Local mode can log in over loopback without a code. Edge mode, which breaks loopback tokens today, needs its own answer (§8).
- The same device flow could also enrol runners, which would cut the friction of minting and copying runner keys.

### 4.5 Default profiles

- **A bundled list of default profiles**, each named by role (planner, doer, judge, second-judge, rescue, interviewer, toil) and carrying model family, backend, effort and context window, so a bundled workflow names roles, not one install's aliases (decision 0068). The live `ARB-*` workflows keep today's aliases until the remote-runners epic is merged and promoted; until then the build maps each to its role through a checked-in table.
- **Two families by default** (decision 0069): doers and toil on one family, judges on the other, so a judge is never the doer's family out of the box.
- **Each default follows a provider tier** (decision 0070), with effort and context window set per role, so none goes stale between releases. The OpenAI family follows its tiers once model catalog discovery covers the codex backend (decision 0072); until then its defaults wait, or name a fixed model if codex cannot list its models without a model call.
- **Each default alias is offered once, at the first startup of the release that ships it; existing profiles are never overwritten, and a default an admin deleted is not offered again (decision 0071).** A new release that adds a sample therefore adds its profiles on existing installs once the release that bundles those aliases ships, since samples and their profiles can arrive through separate slices: an existing install is offered each newly bundled alias it has never been offered there, while any existing profile with the same alias is preserved. One exception (decision 0073): at the first startup of the release that brings the bundled list, an upgraded install is offered every legacy default it lacks, even one deleted before the upgrade; deleting it again is permanent.
- **Connections can't be defaulted**: they need credentials. A default profile whose connection doesn't exist yet is "defined, not runnable", and validation and the dashboard say exactly what's missing ("profile `doer` needs a connection named `…`"). The `adopt` skill walks through adding connections.
- The config file stays an override layer: an alias defined in `config.yaml` wins over the bundled default.

### 4.6 Samples and the ledger

- **`samples/`** carries the `ARB-*` workflows (the reference implementation of the method) next to the existing pipelines, seeded the same way.
- **The ledger lives in this repo**, as the ARB design describes: `docs/state/orchestrator/` (status, in-flight runs, the daily journal), `docs/state/epics.md`, `docs/decision-requests/` and `docs/decisions/`. Ideas, specs, designs and plans stay where they are under `docs/`.
- **Redaction check:** a script that every bookkeeping PR and CI run must pass. It fails on secrets and credential-shaped strings, webhook URLs, IP addresses, host and machine names, home-directory paths, and a configurable list of names that must never appear (private projects, other people). The list itself lives outside the repo.
- Ledger noise (self-merged bookkeeping PRs on `main`) is accepted for now.

## 5. Design tensions and gotchas

1. **Public by default.** The journal records sessions answered on the owner's behalf and every operational mishap. That is the point, and it is also why the redaction check is mandatory rather than advice. Anything about other people, other projects or the network is out, always.
2. **Skills can't start a goal.** `/goal` is typed by the owner. The handoff is a printed goal statement; a later version could launch a fresh orchestrator session with it, once it's confirmed that a new session accepts `/goal` as its first message.
3. **Two front doors that drift.** `ideate` (skill, in the REPL) and the `ideate` sample workflow (unattended) must produce the same idea-doc format, or goals can't consume both. One template, used by both.
4. **Generalising too early.** The `ARB-*` set is the second project-specific workflow set, and the first one isn't public. Shared `common-*` workflows wait until ARB has run its first epic and the differences are written down; the cheapest shared tier (`@lib` scripts) comes first, workflows last.
5. **The CLI's auth across modes.** Local, multi-user and edge modes authenticate differently today. A device flow fits multi-user; local can use loopback; edge is unsolved.
6. **Default profiles vs. the seed marker.** Today's seed runs once per database (`adapter/sqlite/profile_seed.go:16`). Per-alias create-if-absent defaults are a different mechanism; the two must not fight (a deleted default stays deleted, with its own marker per alias: decision 0071). One exception (§4.5, decision 0073): the first startup of the release that brings the bundled list offers an upgraded install every legacy default it lacks, even one deleted before the upgrade, and deleting it again is permanent.
7. **Harness lock-in.** The orchestrator is Claude Code (for `/goal`, skills and hooks); the workflows are not. The method docs should stay harness-neutral so the orchestrator can be repackaged later.

## 6. Decisions locked

- **Everything is shown in the open:** the method, the ledger, the history of Arbitron's own development. It is Arbitron's contribution as much as the code is.
- **Private projects stay out entirely.** No records, names or specifics of other products built on Arbitron appear in this repo.
- **Secrets and network details are always redacted**, enforced by a script.
- **`ideate` ends with "Type this as your goal statement:"** plus the goal. No automatic launch in the first version.
- **A `charter` front door exists** for products and multi-increment initiatives (§4.2).
- **The CLI is a separate Go binary** that can fully replace the MCP server.
- **Default profiles are created at startup** from a bundled list.
- **`ARB-*` ships in `samples/`** next to the existing pipelines.
- **The first release states the conventions in the method's text**; engine features that enforce them come later.
- **Ledger noise is accepted** for now.

## 7. Non-goals (for now)

- **Per-project run caps, a first-class drain mode, decision requests and the ledger as engine objects.** The method covers them as rules; building them in is a later roadmap.
- **`common-*` workflows** (§5.4).
- **Packaging the orchestrator for harnesses other than Claude Code.**
- **Rewriting public git history** to remove names that appeared before this idea.

## 8. Open questions

| Question | Who decides | Default |
|---|---|---|
| Name of the method, its docs folder and the plugin | Owner | "The Arbitron Method", `docs/method/`, plugin `arbitron` |
| Name of the CLI binary | Owner | `arb` |
| CLI auth in edge mode | Design at build time | Device flow behind the edge's own login |
| Should the CLI ship before the plugin, so skills use it from day one? | Owner | Settled in practice: the plugin shipped first, and its three shipped skills now use `arb` by default; the remaining §4.3 skills are still to build |
| A deleted default profile: stays deleted, or comes back? | Owner | Decided: stays deleted, per-alias marker (decision 0071); one exception (§4.5, decision 0073): the first startup of the release that brings the bundled list offers an upgraded install a lacking legacy default once, even if deleted before the upgrade, and deleting it again is permanent |
| Do bookkeeping PRs get squashed daily? | Owner | No, accepted for now |
| Can `ideate`/`charter` later launch the orchestrator session themselves? | Owner, after a spike | No; print the goal |

## 9. Suggested sequencing

Steps 1-6 run alongside the remote-runners epic, in this order:

1. **Redaction check** and the ledger layout, so everything after it is published safely.
2. **Method docs**, drafted from the ARB design and the remote-runners run as the worked example.
3. **Default profiles** (bundled list, per-alias seeding, "not runnable" reporting), so a fresh install can run the samples.
4. **`ARB-*` into `samples/`**, with their profiles in the default list.
5. **The plugin**: `goal`, `catch-me-up`, `ideate` and `charter` first; then `decision-request`, `answer-for-owner`, `pause`, `adopt`, the orchestrator agent and the hook.
6. **The CLI**: the CLI itself has shipped (§4.4) with REST parity and local-mode support, and the three shipped plugin skills already use it by default; what remains of this step is org-mode login and the other auth work in [`arbitron-cli.md`](arbitron-cli.md) §10. The rest of the plugin is step 5.
7. **A first outside adoption**, ideally a fresh repo set up with `adopt`, to find what only made sense on Arbitron. Then revisit `common-*`.

## 10. Audit at the start of the work (2026-12-14)

| Piece | What exists | Gap | §9 step |
|---|---|---|---|
| Redaction check | `scripts/ops/redaction-check.sh`, run by CI on bookkeeping PRs (`.github/workflows/books.yml`); the denylist lives outside the repo | none for Arbitron itself; it lives under `scripts/ops`, so `adopt` needs a portable copy | 1, 5 |
| Ledger layout | as §4.6 describes (`docs/state/orchestrator/`, `docs/state/epics.md`, `docs/decision-requests/`, `docs/decisions/`) | none | 1 |
| Method docs | none (`docs/method/` does not exist) | all of §4.1 | 2 |
| Default profiles | seven generic following defaults (`adapter/config/loader.go:138-144`), seeded once per database | 10 of the 12 bundled `workflow.json` files name aliases no default provides (for example `pr-review` needs eight, `ralph-loop` nine); `feature-pipeline` names none itself but its children do, so 11 of the 12 samples cannot run on a fresh install. There is no per-alias create-if-absent seeding, no role-named list and no "defined, not runnable" reporting (§4.5, §5.6) | 3 |
| `ARB-*` in `samples/` | not shipped; the live workflows are mirrored under `docs/state/orchestrator/arbitron-export/` and their scripts under `scripts/arb/lib` | generate `samples/` from those two sources with a drift test, so `samples/` never becomes a second source | 4 |
| Plugin | `plugin/plugin.json`, `plugin/mcp/arbitron.json` (wired to `arbitron mcp`) and three skills (`workflow-authoring`, `workflow-running`, `workflow-scheduling`) that call `arb` by default | every §4.3 piece | 5 |
| CLI | `arb` shipped (local mode only; `cmd/arb`, `adapter/arbcli`, `adapter/restclient`) | the plugin's three shipped skills already use it by default; org-mode login is later (`arbitron-cli.md` §10) | 6 |

## Appendix: related

- [ARB workflows design](../designs/2026-11-30-arb-workflows-design.md) (PR #15): the catalogue, gates, routing, orchestration and promotion this idea packages.
- [Remote runners](remote-runners.md): runner keys (§11), which the CLI's tokens sit beside on the same dashboard screen.
- `samples/ideate/`: the unattended ideation workflow whose idea-doc format the `ideate` skill shares.
- `samples/_lib/idea-doc-skeleton.md`: the idea-doc skeleton both front doors should share.
