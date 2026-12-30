<img src="../images/arbitron-mark.svg" width="56" align="right" alt="Arbitron">

# Installing Arbitron

Arbitron ships as a **single self-contained binary** with two subcommands —
`arbitron serve` (the orchestration server + dashboard) and `arbitron mcp` (the
MCP server). The binary builds with `CGO_ENABLED=0`, uses pure-Go SQLite, and
embeds the dashboard SPA. Core workflow saving and execution do not require a browser;
rendered workflow auto-arrangement has the additional runtime prerequisite below.
Every release also ships `arb`, a separate command-line client for the REST
API, which the installer puts next to the server (see
[The `arb` command-line client](#the-arb-command-line-client)).

The only external tools the installer resolves are for the **agent features**
(the `claude-cli` provider path): `node`, the `claude` CLI, `git`, and `gh`
(`opencode` is optional). An **API-key-only** deployment (the `anthropic`
provider) needs none of them — the installer skips the whole toolchain. See the
master design's
[Background section](../superpowers/specs/2026-06-05-installers-design.md#background-what-is-actually-being-installed)
for the full rationale.

## One-line install

| Platform | Command |
|---|---|
| macOS / Linux | `curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh \| bash` |

The script detects your OS/arch, asks whether you want a **Local** (per-user) or
**Shared** (system-wide) install, resolves dependencies, runs a short
plain-language Q&A, downloads and **checksum-verifies** the server binary and
the `arb` CLI, writes the config and secrets, registers a reboot-persistent
service, health-checks it, and prints a summary.

### Pin a version

By default the script installs the **latest** release. Pin a specific version
with `ARBITRON_VERSION`:

```bash
curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh | ARBITRON_VERSION=1.2.3 bash
```

Set the variable on `bash`, as shown, not before `curl`: only the right-hand
process runs the installer, so a pin placed on `curl` never reaches it.

Check what is installed with `arbitron version` (prints version + commit + build
date).

## Unattended (non-interactive) install

Both installers run without a human at the keyboard, for CI and fleet
provisioning. The two scripts use **different** override models.

### macOS / Linux (`install.sh`)

Every interactive prompt resolves a matching **`ARBITRON_<VAR>`** environment
variable *before* it would read from the terminal. Set the variables for the
answers you want; any you leave unset fall back to the printed default. This
gives you full control over a Local *or* Shared unattended install.

> **Invoke it as a file, not a pipe.** `curl … | bash` puts the script on
> stdin, which the prompts would otherwise consume. Download first, then run:
>
> ```bash
> curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh -o install.sh
> ARBITRON_INSTALL_TYPE=local \
> ARBITRON_LLM_ACCESS=api-key ARBITRON_API_KEY=sk-ant-... \
> ARBITRON_SKIP_PERMS=no ARBITRON_SKIP_CLAUDE_LOGIN=1 \
>   bash install.sh
> ```

The interactive `claude /login` step is **auto-skipped** whenever stdin is not a
TTY (or set `ARBITRON_SKIP_CLAUDE_LOGIN=1` explicitly); authenticate later with
`claude /login`.

**Common variables (Local and Shared)**

| Variable | Prompt | Default | Notes |
|---|---|---|---|
| `ARBITRON_INSTALL_TYPE` | Install type | `shared` if root on Linux, else `local` | `local` \| `shared` (macOS is local-only) |
| `ARBITRON_ACTION` | Existing-install action | `upgrade` if installed, else `fresh` | `fresh` \| `upgrade` \| `reconfigure` \| `uninstall` |
| `ARBITRON_VERSION` | — | latest release | Pin a release, e.g. `1.2.3` |
| `ARBITRON_PORT` | Dashboard / bind port | `8080` | |
| `ARBITRON_LLM_ACCESS` | LLM access | `subscription` | `subscription` \| `api-key` |
| `ARBITRON_API_KEY` | Anthropic API key | — | Required in `api-key` mode (secret) |
| `ARBITRON_SKIP_PERMS` | Skip agent permissions | `no` | `yes` enables `--dangerously-skip-permissions` (see [security.md](security.md#dangerously-skip-permissions)) |
| `ARBITRON_DATA_DIR` | Data location | `~/.arbitron/data` (local), `/var/lib/arbitron` (shared) | |
| `ARBITRON_INSTALL_OPENCODE` | Install opencode backend | `no` | `yes` \| `no` |
| `ARBITRON_BOOTSTRAP_BREW` | Install Homebrew if missing (macOS) | prompt | `yes` \| `no` |
| `ARBITRON_SKIP_CLAUDE_LOGIN` | — | unset | `1` skips the interactive `claude /login` |

**Shared-server variables (`ARBITRON_INSTALL_TYPE=shared`)**

| Variable | Prompt | Default | Notes |
|---|---|---|---|
| `ARBITRON_BIND_HOST` | Bind host | `0.0.0.0` | |
| `ARBITRON_AUTH_MODEL` | Auth model | `edge-local` | `edge-local` \| `oidc` |
| `ARBITRON_OIDC_ISSUER` | OIDC issuer URL | — | OIDC mode |
| `ARBITRON_OIDC_CLIENT_ID` | OIDC client ID | — | OIDC mode |
| `ARBITRON_OIDC_CLIENT_SECRET` | OIDC client secret | — | OIDC mode (secret → `arbitron.env`) |
| `ARBITRON_PUBLIC_BASE_URL` | Public base URL | — | OIDC mode; redirect derives as `<url>/auth/callback` |
| `ARBITRON_OIDC_BOOTSTRAP_ADMINS` | Bootstrap admins | — | OIDC mode |
| `ARBITRON_OIDC_REDIRECT` | Redirect URL | derived | Override the derived callback |
| `ARBITRON_RBAC` | Enable RBAC | `no` | `yes` exposes the next three |
| `ARBITRON_RBAC_GROUP_CLAIM` | Group claim | `groups` | |
| `ARBITRON_RBAC_DEFAULT_GROUP` | Default group | `default` | |
| `ARBITRON_RBAC_LEADS` | Department leads | — | `dept=a,b;dept2=c` |
| `ARBITRON_TLS_MODEL` | TLS model | — | `tunnel` \| `direct` \| `autocert` (see [tunnels-and-tls.md](tunnels-and-tls.md)) |
| `ARBITRON_TLS_CERT` / `ARBITRON_TLS_KEY` | Cert / key paths | — | `direct` mode |
| `ARBITRON_AUTOCERT_DOMAIN` / `ARBITRON_AUTOCERT_CACHEDIR` | Autocert domain / cache | — | `autocert` mode (forces port 443) |
| `ARBITRON_SVC_USER` | Service account name | `arbitron` | |
| `ARBITRON_MASTER_KEY` | — | generated | Provide to reuse an existing key; otherwise generated silently |

**Uninstall (`ARBITRON_ACTION=uninstall`)**

| Variable | Prompt | Default |
|---|---|---|
| `ARBITRON_REMOVE_DATA` | Also remove all data (irreversible) | `no` |
| `ARBITRON_REMOVE_ACCOUNT` | Also remove the service account (shared) | `no` |

**CI / advanced knobs:** `ARBITRON_REPO` (fork), `ARBITRON_VERIFY_SIGNATURE=1`
(require a cosign signature), `ARBITRON_HEALTH_RETRIES` / `ARBITRON_HEALTH_SLEEP`
(post-install health-check tuning), `ARBITRON_CLAUDE_PATH` (pre-resolved `claude`
binary), `ARBITRON_PKG_SUDO`.

## The `arb` command-line client

`arb` is the recommended way for agents, scripts and people at a terminal to
drive a running Arbitron server. It talks only to the REST API and prints JSON.
`arb commands --json` lists the supported operations; token management remains
MCP/REST-only, and streaming uses the watch commands below.
The MCP server stays fully supported for MCP clients; `arb` sits beside it.

### Install

The installer puts `arb` next to `arbitron`:

| Install | Path |
|---|---|
| macOS / Linux local | `~/.arbitron/bin/arb` |
| Linux shared | `/usr/local/bin/arb` (`0755 root:root`) |

Both binaries come from the same release and are checked against the same
signed `SHA256SUMS` (artifacts `arbitron_<version>_<os>_<arch>` and
`arb_<version>_<os>_<arch>`). If either download or checksum fails, neither
binary is replaced. Upgrade and uninstall handle both. `arb version` prints the
CLI's version, commit and build date, and the server's version when the server
is reachable.

### Choosing the server

Requests go to the first of:

1. `--server <url>`
2. the `ARB_SERVER` environment variable
3. `server` in `$XDG_CONFIG_HOME/arb/config.yaml` (or `~/.config/arb/config.yaml`
   when `XDG_CONFIG_HOME` is unset)
4. `http://localhost:8080`

A server behind a private certificate authority needs `--ca-cert <file>`,
`ARB_CA_CERT`, or `ca_cert` in the same config file. There is no option to
skip certificate verification. The config file holds only `server` and
`ca_cert`, and `arb` never writes it. Version 1 targets local mode; if
`ARB_TOKEN` is set, it is sent as a bearer token.

### Output and scripting contract

- **Success:** the server's JSON on stdout — indented on a terminal, compact
  when piped. Pipe it to `jq`.
- **`--table`:** a plain table for people. Its columns are not a contract.
- **`--quiet`:** create and trigger commands print only the new identifier,
  for example `arb instance trigger <workflow> --quiet`.
- **Errors:** one JSON object on stderr, for example
  `{"error":{"code":"NOT_FOUND","message":"instance not found","status":404}}`.
- **Inputs:** documents and file contents come from `--file <path>` or
  `--file -` (stdin); trigger inputs from `--input key=value` and
  `--inputs-json '<json>'`. Secrets only come from files, stdin or the
  environment (`--api-key-file -`, `ARB_API_KEY`), never from a flag value.
- **Lists:** `--limit` and `--offset` pass straight through; there is no
  automatic paging.
- **Discovery:** `arb commands --json` describes every command (path,
  positionals, flags, inputs) without contacting the server.

### Exit codes

| Exit | Meaning |
|---|---|
| 0 | Success; a watched run completed; `system watch` was interrupted |
| 1 | Unexpected error, unparseable response, or unsupported server version |
| 2 | Invalid usage; no request was sent |
| 3 | Not found (404) |
| 4 | Not authorized (401, 403) |
| 5 | Request rejected (400, 409, 422, other 4xx); `workflow check-refs` found references |
| 6 | Server unreachable, a 5xx, or a live stream lost after three reconnection attempts |
| 7 | The watched run, or the run behind an interactive turn, failed or was cancelled |
| 8 | `--timeout` expired |
| 130 | Ctrl-C during `instance watch` or a waiting `interactive send`; the run or turn continues on the server |

### Watching runs

```bash
arb instance watch <instance-id> --timeout 30m
arb instance watch <instance-id> --subtree
arb system watch
```

Each output line is one JSON event. Lines that `arb` adds itself have the
types `arb.state` (a snapshot of the run) and `arb.reconnecting`. The watch
ends when the run ends: exit 0 when it completes, 7 when it fails or is
cancelled. With `--subtree`, child runs' events are included, but only the
watched run ends the watch. If the connection drops, `arb` reconnects up to
three times (after 1 s, 2 s and 4 s) and re-reads the run, so a run that ended
during the gap is still reported; events sent during the gap are not replayed.
`system watch` streams every event you are allowed to see until you press
Ctrl-C.

### Interactive steps

```bash
arb interactive send <instance-id> "Summarise the findings"
arb interactive send <instance-id> "Looks good" --no-wait
arb interactive history <instance-id>
```

By default the send waits and prints the completed turn as JSON — the
assistant's reply, or the step's result when the conversation finishes — then
exits 0. `--no-wait` returns as soon as the server accepts the message.
`--timeout` bounds the wait (exit 8); the turn keeps going on the server, and
`arb` never resends a message after a connection failure.

### Recovering an interrupted unpublish

If `arb workflow unpublish <published-name>` fails while removing the final
registry row, the shared files and publication are already gone. Retrying
unpublish returns `NOT_FOUND`, while publishing under that name still returns
`CONFLICT`. After resolving the storage error, an admin can run
`arb workflow delete <published-name>` to remove the remaining registry entry.
The private source and run history are preserved, the cleanup records a
`workflow.delete` audit event, and the published name can then be reused.

### Checking workflows for retired references

`arb workflow check-refs` reads your workflows and both `@lib` scopes and
prints one JSON finding per line for every reference to an MCP tool or field
that the arb CLI release removed or changed. It writes nothing. Exit 0 means the scope it
reports as JSON on stderr (your private and visible shared content, not other
users' private content) was fully scanned and is clean; exit 5 means there are
findings to fix. Findings are based on the embedded release rules; this is not
a general workflow validator.

## Browser for workflow auto-arrangement

Rendered layout review needs a local **Chrome or Chromium** executable, including
when running `arbitron mcp` without an open dashboard. Install it on the server
host; the installers do not install a browser. Arbitron auto-detects standard
Chrome/Chromium locations, or configure an explicit executable:

```yaml
layout:
  browserpath: /usr/bin/chromium
  browsernosandbox: false
  artifactdir: /var/lib/arbitron/layout-artifacts
```

The equivalent environment variables are `ARBITRON_LAYOUT_BROWSERPATH`,
`ARBITRON_LAYOUT_BROWSERNOSANDBOX`, and `ARBITRON_LAYOUT_ARTIFACTDIR`.

**macOS:** the full `Google Chrome.app` registers with the Dock on every launch,
even headless, so a server arranging workflows makes the Dock flicker. Use the
Chrome for Testing headless shell instead, which has no Dock icon. Install it
(for example `npx @puppeteer/browsers install chrome-headless-shell@stable`) and
point `layout.browserpath` (or `ARBITRON_LAYOUT_BROWSERPATH`) at the **absolute**
path of its `chrome-headless-shell` executable. Auto-detection prefers a
`chrome-headless-shell` found on the server's `PATH` over `Chrome.app`, but nothing
puts it there by default, and an absolute path keeps the server from executing
whatever binary of that name a writable `PATH` directory happens to hold.
The artifact directory defaults to `layout-artifacts` beside `database.path`;
the service account needs permission to write overview and tile PNG evidence there.
Captures are written owner-only (directories `0700`, files `0600`) because
screenshots show workflow text. They are review inputs, not an archive: a
discarded or replaced capture is deleted at once, a revision keeps at most its
selected capture until a newer save supersedes it, and startup removes leftover
captures that no stored result references once they are older than two hours.
The age threshold means several processes can share one data directory.

**Sandbox.** Keep Chromium's sandbox enabled (`browsernosandbox: false`, the
default) on hosts and in containers. The browser always starts with a minimal
environment (no `ARBITRON_MASTER_KEY` or provider API keys), but without the
sandbox a compromised renderer runs as the arbitron service user, with access to
the database, workflow files and any credentials mounted into the container
(for example `claude-config` and `gh-config`). Arbitron logs a startup warning
whenever the sandbox is disabled.

- **`docker compose` (supported):** `docker-compose.yaml` sets
  `ARBITRON_LAYOUT_BROWSERNOSANDBOX=false` and loads
  `docker/seccomp-chromium.json` with `security_opt: seccomp=...`. The profile is
  Docker's default profile plus `clone`, `unshare`, `setns` and `chroot`,
  which Chromium's unprivileged user-namespace sandbox needs. The container gets
  no added capabilities. If your host kernel disables unprivileged user
  namespaces (`kernel.unprivileged_userns_clone=0`, `user.max_user_namespaces=0`,
  or an AppArmor userns restriction), arrangement fails at the `rendering`
  stage. Allow user namespaces, or accept the fallback below.
- **Bare `docker run` (fallback):** the image sets
  `ARBITRON_LAYOUT_BROWSERNOSANDBOX=true` only so that a plain `docker run` works
  under Docker's default seccomp profile, which blocks the sandbox. The container
  is then the only isolation boundary around the renderer. To keep the sandbox,
  run with `--security-opt seccomp=docker/seccomp-chromium.json -e
  ARBITRON_LAYOUT_BROWSERNOSANDBOX=false`. Rendering in a separate restricted
  container is planned but not yet available.

A missing browser logs a boot warning but does **not** prevent startup or saving
workflows. Arrangement fails visibly at the `rendering` stage, retains the saved
positions, and remains retryable after installing/configuring the browser. A build
missing `render.html` instead fails startup; rebuild embedded assets with `make ui`.
For development, `make test-render` requires a real browser and fails rather than
skips when none is available; `make test-all` includes that gate.

## Mutation hardening (the `harden` sample): sandbox prerequisite

The `harden` stage runs repository-controlled code (a project-local mutation tool
and the repository's own tests), so it runs it only inside a per-run sandbox with
a credential-free environment, a restricted filesystem and no route off the host.
The sandbox is **bubblewrap on Linux** and **`sandbox-exec` on macOS** (built in).
On Linux install `bubblewrap` (`apt install bubblewrap`, `apk add bubblewrap`; the
container image already includes it) and leave unprivileged user namespaces
enabled. Without a usable sandbox `harden` **refuses to run** (`no isolation
available`) rather than falling back to an unisolated run. Details and the
operator settings are in [samples/harden/README.md](../../samples/harden/README.md).

## Codex backend (optional, user-provided)

The **codex** agent backend lets agent nodes (`agent_call`, `interactive_agent`)
run on OpenAI's Codex CLI driving your **ChatGPT subscription** instead of
claude-cli or opencode. It is **not** installed by `install.sh`
— codex is a **user-provided prerequisite** you set up once on the host. (This is
the only backend the installer does not manage; claude-cli and opencode are
handled by the toolchain step above.)

To use it:

1. **Install the Codex CLI** on the host (per OpenAI's instructions). Arbitron
   targets **codex-cli 0.137.0+** and resolves the `codex` binary from `PATH`
   and the standard install dirs.
2. **Sign in:** run `codex login` and complete **Sign in with ChatGPT** so a
   valid subscription session is written to `~/.codex` (or `$CODEX_HOME`). The
   engine sets **no `OPENAI_API_KEY`** — the on-disk session is codex's only
   credential surface.
3. **Point a profile at it:** set a profile's `backend: "codex"` and a codex
   `model:`. The backend axis is independent of the provider/connection.
   The bundled `judge` and `second-judge` defaults use `backend: codex` and
   follow the `openai`/`sol` tier.

Arbitron surfaces a **readiness check** on `system_config` (HTTP
`GET /system/config` and the MCP `system_config` tool) reporting
`ready` / `not-installed` / `not-logged-in` for the codex backend, so an
unusable backend is caught **before** a run rather than failing mid-mission.

> **Security — `--dangerously-bypass-approvals-and-sandbox`.** The codex backend
> runs `codex exec --dangerously-bypass-approvals-and-sandbox`, which bypasses
> both approvals and codex's own sandbox — the same fully-open posture as
> claude-cli's `--dangerously-skip-permissions` and opencode's allow-all. On
> model-influenced prompts this is **RCE-equivalent**, accepted only for
> **local, single-user, unattended** use where every prompt input is trusted,
> and contained solely by the OS/container the agent runs in. See
> [the agent security model](../agent-security-model.md) for the full posture
> and the container boundary that is the real isolation surface.

> **Scope.** codex is **subscription-only and agent-tier only**. API-key OpenAI
> access (and chat-tier use) remains available via the **opencode** backend.

## Default profiles

The default model profiles are bundled in the binary instead of being written
into `config.yaml`. Each bundled alias is created once, by alias: a profile
that already has the alias is never overwritten, an alias you define in
`config.yaml` wins over the bundled one, and a default you delete stays deleted
(decisions 0068, 0070 and 0071).

Every bundled profile follows a tier rather than naming a fixed model, so it
resolves to the newest eligible model of that tier when the server prepares it.
The two judges, `judge` and `second-judge`, follow `openai`/`sol` on the Codex
backend; every other profile follows an Anthropic tier. On the stock
configuration (`llm.defaultagentbackend: claude-code`) the Anthropic-following
profiles run on the Claude Code login. On a deployment that sets another default agent backend, `default-agent`,
`interviewer` and `reviewer` follow that setting, while `coder`, `planner`,
`rescue` and `toil` stay on Claude Code, because they follow Anthropic models.

| Alias | Kind | Follows | What it is for | Tools it is meant to use |
|---|---|---|---|---|
| `default-chat` | chat | `anthropic`/`sonnet` | general-purpose chat alias, named explicitly as `model_profile` | — |
| `default-agent` | agent | `anthropic`/`sonnet` | general-purpose agent alias, named explicitly as `model_profile` | — |
| `assessor` | chat | `anthropic`/`sonnet` | assessing a work item | — |
| `interviewer` | agent | `anthropic`/`opus` | gathering requirements from a person | Read, Write, Grep, Glob, Bash |
| `planner` | agent | `anthropic`/`opus` | writing the plan for a piece of work | Read, Write, Grep, Glob, Bash |
| `reviewer` | agent | `anthropic`/`sonnet` | reviewing a change | Read, Grep, Glob, `Bash(gh:*)`, `Bash(git:*)` |
| `coder` | agent | `anthropic`/`sonnet` | implementing a task (the doer) | Read, Write, Edit, Grep, Glob, Bash |
| `rescue` | agent | `anthropic`/`opus` | a stronger doer for a task that struck out twice | Read, Write, Edit, Grep, Glob, Bash |
| `toil` | agent | `anthropic`/`haiku` | small mechanical jobs | Read, Edit, Grep, Glob, Bash |
| `judge` | agent | `openai`/`sol` | judging work from a doer-family model | Read, Write, Grep, Glob, Bash |
| `second-judge` | agent | `openai`/`sol` | a second review by a judge | Read, Write, Grep, Glob, Bash |

The tools column lists the tools each profile is meant to use.

**The judge profiles** run on your ChatGPT subscription through the Codex
backend, so they need the Codex CLI installed and signed in (`codex login`); see
[Codex backend](#codex-backend-optional-user-provided). Both follow
`openai`/`sol`
([decision 0072](../decisions/0072-the-codex-route-is-discovered-so-openai-defaults-follow-a-tier.md)),
with the default context window. `judge` uses high effort and `second-judge`
medium. Until an eligible model can be prepared, for example before Codex is
signed in, a judge stays pending and the server retries it.

Chat and agent workflow nodes have no implicit default profile: they require an
explicit `model_profile`, so an author names the alias they want, for example
`model_profile: default-chat`.

The [decision 0068](../decisions/0068-bundled-workflows-name-role-aliases.md)
roles map to the aliases as follows:

| 0068 role | Alias | Family |
|---|---|---|
| planner | `planner` | doer family (Anthropic) |
| doer | `coder` | doer family |
| rescue | `rescue` | doer family |
| interviewer | `interviewer` | doer family |
| toil | `toil` | doer family (0069: doers and toil on one) |
| judge | `judge` | judge family (OpenAI) |
| second-judge | `second-judge` | judge family |

`reviewer`, `assessor`, `default-chat` and `default-agent` are the generic
aliases kept for existing installs and for workflows that name them (decision
0073). `reviewer` is a doer-family reviewer, never a judge.

The defaults name two model families
([decision 0069](../decisions/0069-default-profiles-name-two-families.md)).
`judge` and `second-judge` share the judge family, so together they supply only
one eligible judge family for the panel rule that needs distinct families.

**Upgrading.** At the first boot of this release an upgraded install is offered
every legacy default alias it lacks, including one deleted before this release
([decision 0073](../decisions/0073-an-upgrade-offers-only-the-legacy-defaults-it-lacks.md)).
A legacy default that still has its profile is recorded as offered and is never
overwritten. From that boot on, a deleted default stays deleted (decision
0071). The full upgrade rules, including what happens to a default an earlier
release left pending, are in [upgrading.md](upgrading.md).

### Checking that a workflow's profiles can run

```bash
arb workflow validate <workflow>
```

Validation reads local state only. It runs no login check, provider call or
catalog fetch, so it reports what the server already knows about each profile
the workflow names.

- **`PROFILE_NOT_RUNNABLE`** means the profile is *defined, not runnable*: the
  server has its definition (a bundled default, or your own entry in
  `config.yaml`) but has not yet resolved a model of the named family for it.
  Sign in to that vendor (for the bundled defaults, `anthropic` is the Claude
  Code login and `openai`, used by `judge` and `second-judge`, is
  `codex login`) or add a connection for it. The finding clears, with no
  restart, once the server has created the profile.
- **`UNKNOWN_CONNECTION`**, "profile `<alias>` needs a connection named
  `<connection>`", means the profile names a connection that does not exist.
  Add a connection with exactly that name, or change the profile.
- **`UNKNOWN_PROFILE`** means no profile has that alias, stored or waiting to
  be created. A default you deleted is reported this way.

### Workflows that need two model families

A workflow whose name starts with `ARB-` needs a judge from a second model
family. While the install's runnable profiles span exactly one family, starting
any such workflow is refused with "needs a judge from a second family; add a
connection for one". This includes `ARB-` workflows that name no model profile,
and private copies that keep the prefix. Add a connection for a second model
family and a profile that resolves to one of its models; a connection alone
supplies no family. Among the bundled defaults, `judge` and `second-judge` follow
OpenAI and the rest follow Anthropic, so on an install signed in only to Claude
Code, running `codex login` (with the Codex CLI installed) is another way to
supply the second family: the check clears once a judge profile has been
created.

An ordinary stage pipeline, whose name does not start with `ARB-`, is not
refused: if its profiles resolve on one family it can run with that family.

## Workspace expiry

Each run has a workspace directory under `<workspace.path>/instances/`.
Completed runs remove theirs. `arbitron serve` also deletes the workspaces
that ended runs leave behind. **This is on by default.**

```yaml
workspace:
  retentiondays: 7   # 0 turns expiry off
```

Add the key to the `workspace:` section of `config.yaml`, or set
`ARBITRON_WORKSPACE_RETENTIONDAYS`. It takes a whole number of days from `0`
to `36500`; the default is `7`. Any other value stops startup. It is read at
startup, so restart the server after a change. Running `install.sh` again to
reconfigure keeps a value you set, and stops without changing the file if it
cannot read it.

**What expires.** Workspaces of failed, cancelled and leftover completed runs.
Runs linked by spawning form one tree: parents, children and siblings. Every
run in the tree must be over, and none may have changed for the retention
period. A paused,
waiting, queued or running run anywhere in the tree keeps all of it. Paused
runs never expire. Only the workspace directory is deleted. Run records,
traces and files outside the workspace are kept.

**Notice first.** The first sweep that finds something to delete deletes
nothing. It raises one notification with the number of workspaces, their size,
the oldest run and the date deletion starts. Admins see it, and it goes to
Teams if that is set up. Deletion starts **3 days** later. After that,
workspaces are deleted as they reach the limit, with a log line and no further
notification. A shorter limit, or turning expiry on again after `0`, brings a
new notice and a new 3-day wait. A longer limit does not.

The Teams channel may reach people who are not admins. The warning it receives
names the workflow of the oldest run and that run's short id.

**Retry and rerun.** All runs of an expired tree are marked at once, before
any directory is deleted, including runs that have no directory. Only failed
runs can be retried, and one marked as expired no longer can. The request is refused with `WORKSPACE_EXPIRED` (HTTP
409): "workspace expired; use rerun". A cancelled or completed run, expired or
not, gets the usual error for a run that is not failed.
Rerun works as before and makes a new run with its own workspace. Raising the
limit or turning expiry off does not bring a deleted workspace back.

**When it runs.** Shortly after startup, then every hour. It does not run
while the maintenance hold (`queue.holdflagpath`) is raised. A deletion already
under way finishes, and until then the hold report (`GET /api/v1/system/hold`)
is not quiet. `arbitron mcp` over stdio never runs it.

**Directories with no run.** A directory named like a run id, at least 24
hours old, that matches no run in this database is **only logged**, with a
count and total size. Arbitron never deletes it: another server, or this one
on a different database, may own it. Check and remove such directories by
hand.

---

## Pick your scenario

| | Scenario | OS / class | Script | Privilege |
|---|---|---|---|---|
| **a** | [macOS local](#a-macos-local) | macOS, single user | `install.sh` | no sudo |
| **b** | [Linux local](#b-linux-local) | Linux, single user | `install.sh` | no sudo |
| **c** | [Linux shared server](#c-linux-shared-server) | Linux, multi-user | `install.sh` | **sudo / root** |

macOS is **local-only** (there is no Shared path). On Linux the script defaults
to Shared when run as root, Local otherwise.

After install, see:

- [Upgrade / reconfigure / uninstall](upgrading.md) — including the
  **forward-only migration** caveat.
- [Security notes](security.md) — skip-permissions, local-mode exposure,
  secrets, and download verification.
- [Tunnels & TLS](tunnels-and-tls.md) — exposing a shared server publicly.

---

## a) macOS local

```bash
curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh | bash
```

User-level, loopback-only, no sudo. The service is a launchd LaunchAgent that
starts at login and is kept alive.

**Layout**

| | Path |
|---|---|
| Binary | `~/.arbitron/bin/arbitron` |
| CLI | `~/.arbitron/bin/arb` |
| Config | `~/.arbitron/config.yaml` |
| Data / DB | `~/.arbitron/data/` (`arbitron.db`) |
| Workspaces | `~/.arbitron/workspaces/` |
| Logs | `~/.arbitron/logs/` |
| Secrets env | `~/.arbitron/arbitron.env` (mode `0600`) |
| Service | launchd LaunchAgent `~/Library/LaunchAgents/dev.arbitron.plist` |
| Auth | `local` / loopback bind (`127.0.0.1`) |

**Config questions asked**

1. **Dashboard port** (default `8080`).
2. **LLM access** — `subscription` (runs `claude /login`) or `api-key` (paste an
   Anthropic key).
3. **Enable unattended agent tools (skip permissions)?** — the
   `--dangerously-skip-permissions` question, shown with its RCE-equivalent
   warning. Default **No**. See [security.md](security.md#dangerously-skip-permissions).
4. **Data location** (default `~/.arbitron/data`).

For subscription mode the installer then launches `claude /login` interactively
(`CLAUDE_CONFIG_DIR` lives under the data dir).

**Resulting service & summary**

The plist runs a small wrapper that sources `arbitron.env` (keeping the master
key out of the plist) then execs `arbitron serve --config ~/.arbitron/config.yaml`.
The summary prints:

```text
Arbitron is ready.
  Dashboard: http://127.0.0.1:8080
  Service:   launchd agent dev.arbitron (launchctl)
  Logs:      ~/.arbitron/logs
  Config:    ~/.arbitron/config.yaml
```

---

## b) Linux local

```bash
curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh | bash
```

Per-user, loopback-only, no sudo. The service is a **systemd `--user` unit** with
**linger** enabled so it starts at boot without an interactive login. (When run
on Linux, choose `local` at the install-type prompt — it is the default unless
you are root.)

**Layout**

| | Path |
|---|---|
| Binary | `~/.arbitron/bin/arbitron` |
| CLI | `~/.arbitron/bin/arb` |
| Config | `~/.arbitron/config.yaml` |
| Data / DB | `~/.arbitron/data/` (`arbitron.db`) |
| Workspaces | `~/.arbitron/workspaces/` |
| Logs | `~/.arbitron/logs/` |
| Secrets env | `~/.arbitron/arbitron.env` (mode `0600`) |
| Service | systemd `--user` unit `~/.config/systemd/user/arbitron.service` (+ linger) |
| Auth | `local` / loopback bind (`127.0.0.1`) |

**Config questions asked** — identical to macOS local (port, LLM access,
skip-permissions with the RCE warning, data location).

**Resulting service & summary**

The unit runs `arbitron serve --config ~/.arbitron/config.yaml` with
`EnvironmentFile=~/.arbitron/arbitron.env`. The summary prints:

```text
Arbitron is ready.
  Dashboard: http://127.0.0.1:8080
  Service:   systemd --user unit arbitron (systemctl --user)
  Logs:      ~/.arbitron/logs
  Config:    ~/.arbitron/config.yaml
```

---

## c) Linux shared server

```bash
curl -fsSL https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh | bash
```

Run as **root** (or via `sudo`); choose **shared** at the install-type prompt
(it is the default when running as root). The shared path is system-wide, runs
under a dedicated **`arbitron`** service account, and supports multi-user auth
and public TLS exposure.

**Layout**

| | Path |
|---|---|
| Binary | `/usr/local/bin/arbitron` (`0755 root:root`) |
| CLI | `/usr/local/bin/arb` (`0755 root:root`) |
| Config | `/etc/arbitron/config.yaml` (`0644 root:root`, **secret-free**) |
| Data / DB | `/var/lib/arbitron/` (`0750`, owned by the service account) — `arbitron.db` |
| Workspaces | `/var/lib/arbitron/workspaces/` |
| Logs | `/var/log/arbitron/` (or journald) |
| Secrets env | `/etc/arbitron/arbitron.env` (`0600 root:arbitron`, via systemd `EnvironmentFile=`) |
| Service | systemd **system** unit `/etc/systemd/system/arbitron.service` |
| Run as | dedicated `arbitron` account |
| Auth | `edge+local` **or** OIDC `org` mode |

**Config questions asked** (canonical shared order)

1. **Bind host** (default `0.0.0.0`) and **bind port** (default `8080`).
2. **Auth model** — `edge-local` (edge auth + local mode: the installer **forces
   a loopback bind** so Arbitron is reachable only via your authenticated
   tunnel/proxy) or `oidc` (OIDC org mode).
3. **If OIDC:** issuer URL, client ID, client secret (→ `arbitron.env`),
   public base URL, bootstrap admins, derived redirect URL
   (`<publicbaseurl>/auth/callback`), and optional RBAC (group claim, default
   group, department leads).
4. **TLS model** — `tunnel` (your proxy terminates TLS; sets `publicbaseurl` +
   Secure cookies), `direct` (BYO `certfile`/`keyfile`), or `autocert`
   (Let's Encrypt; forces port **443**). See [tunnels-and-tls.md](tunnels-and-tls.md).
5. **Enable unattended agent tools (`--dangerously-skip-permissions`)?** — RCE
   warning, default **No**.
6. **Service account name** (default `arbitron`).
7. **Data location** (default `/var/lib/arbitron`).
8. **LLM access** — `subscription` or `api-key`.

The **master key** is generated silently into `arbitron.env`; it is never
prompted and never logged.

**Resulting service & summary**

The hardened system unit (`NoNewPrivileges=yes`, `ProtectSystem=strict`,
`ProtectHome=yes`, `ReadWritePaths=/var/lib/arbitron /var/log/arbitron`;
`CAP_NET_BIND_SERVICE` only when binding a port < 1024) runs
`arbitron serve --config /etc/arbitron/config.yaml` as `User=arbitron`. The
summary prints:

```text
Arbitron (shared) is ready.
  Public URL: https://arbitron.example.com   (when set)
  Local bind: 0.0.0.0:8080
  Service:    systemd unit 'arbitron' (systemctl status arbitron)
  Logs:       /var/log/arbitron (journalctl -u arbitron)
  Config:     /etc/arbitron/config.yaml
```

---
