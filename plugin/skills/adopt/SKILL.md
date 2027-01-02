---
name: adopt
description: Set up the Arbitron Method in a repository that is starting to use it, from the server check to the redaction check
---

# Adopt

Use this skill to set the method up in a repository. It leaves the project with
a methodology doc, the ledger folders, a project `@lib`, starter workflows,
working connections and profiles, and the redaction check.

Adoption is single-host: the Arbitron server, the `arb` CLI, the
project checkout and the agent doers are all on the same machine, with `arb`
pointed at that server. Remote or multi-host adoption is out of scope: if that is the
setup, say so and stop before making changes.

## When to use

Use `adopt` when a repository is starting the method and has no methodology doc
or ledger yet. To write the product record itself, use the `charter` skill.

What a project supplies is defined in
[extensions.md](https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md),
and the ledger in
[ledger.md](https://github.com/dbinky/arbitron/blob/main/docs/method/ledger.md).

## The rule for server changes

Change nothing on a server without saying what you will change first. Before
any command that creates, updates or deletes something there, tell the owner
the server, the command and the names it touches, and wait for agreement. Never
overwrite an existing workflow, library file, connection or profile without
naming it. Never put an API key in a flag value, a file in the repository or
the chat.

Work through the seven steps in order.

## Check the server

Confirm with the owner that the server runs in local auth mode. Export its root
URL as `ARB_SERVER` for the whole adoption: numeric loopback HTTP with an
explicit port and no API suffix, which is what the ARB scripts require.

```sh
export ARB_SERVER=http://127.0.0.1:<port>
arb version
arb workflow list
```

Use this setting throughout, with no other server override, and run the
installer and every `arb` command as the same identity: the run owner's.
Everything is installed and checked on this host. Confirm that the server
version is reported and that the list is returned, and tell the owner which
server this is and what it already holds. If a command fails, stop and report
the error.

## Methodology doc

Copy [methodology-template.md](methodology-template.md), which ships beside this
file, into the project's docs (ask the owner where). Fill in every section with
the owner, one question at a time. Do not invent an answer: record what is
unsettled as an open question.

## Ledger

Create the folders that
[ledger.md](https://github.com/dbinky/arbitron/blob/main/docs/method/ledger.md)
names, each with a short starting file, because Git does not track an empty
folder. Existing files are left as they are:

```sh
mkdir -p docs/state/orchestrator/journal docs/state/orchestrator/arbitron-export
mkdir -p docs/decision-requests docs/decisions
for f in docs/state/orchestrator/STATUS.md docs/state/orchestrator/inflight.md \
  docs/state/orchestrator/journal/README.md \
  docs/state/orchestrator/arbitron-export/README.md \
  docs/state/epics.md docs/decision-requests/README.md docs/decisions/README.md; do
  [ -e "$f" ] || printf '# %s\n' "$(basename "$f" .md)" > "$f"
done
```

Then give each new file a sentence saying what it holds, and commit them.

## Project lib

First install the bundled library. From an up-to-date Arbitron source checkout
(the trusted tools come from its `main` branch), preview the install, say what
it will write, and after agreement run it:

```sh
sh scripts/arb/install-lib.sh --base-url "$ARB_SERVER" --dry-run
sh scripts/arb/install-lib.sh --base-url "$ARB_SERVER"
```

It sets up the trusted tools and the API address on this host and writes the
bundled files to the run owner's private `@lib/arb/`. Then verify, with the
same `ARB_SERVER`. The trusted tools must include `redaction-check.sh`,
`tamper-gate.sh` and `docs-paths.sh`:

```sh
ls -l "${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}/bin"
arb workflow files read @lib <path> --scope private
```

Read every bundled file that way, as `arb/<file>`, and compare the returned
`content` with its source. This fails on a missing or different file:

```sh
(for f in scripts/arb/lib/*; do
  arb workflow files read @lib "arb/${f##*/}" --scope private |
    jq -j .content | cmp - "$f" || { echo "missing or different: $f"; exit 1; }
done)
```

If the install or the verification fails, stop: write nothing further.

Only then write the project's own `@lib` scripts, the ones its extensions need,
such as its test gate, risk map and tamper wrapper. Keep their source in the
project repository with tests, and change them through pull requests. They go
under `@lib/<project>/`, where `<project>` is not `arb`.
Reserve `@lib/arb/` for the bundled files. Look first, then write each file:

```sh
arb workflow files list @lib
arb workflow files write @lib <project>/<path> --scope private --file <local-file>
```

Verify each one the same way, reading `<project>/<path>` with `--scope private`
and comparing its `content` with the local file. Use the run owner's private
library for all of this: never write to the shared scope, and never verify with
an effective read, which could find a shared file.

## Starter workflows

Ask which ARB workflows the project will run. Name every adopted copy
`ARB-<project>-<role>`, for example `ARB-myproj-fix` (or `ARB-<project>-fix`).
`ARB-` stays at the start, so that the server's second model family rule and
run admission still apply; the project counts its own `ARB-<project>-` prefix,
as in
[shared-server.md](https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md).
Names are unique across the server, so see what exists:

```sh
arb workflow list
```

For each selected workflow, copy its manifest locally from the Arbitron
repository's `samples/<sample>/workflow.json`, remove its original
top-level `id` (leave the node ids intact) and set the adopted name. The server then
assigns a new workflow id:

```sh
jq 'del(.id) | .name = "<name>"' samples/<sample>/workflow.json > <manifest.json>
arb workflow create --file <manifest.json>
```

Go on only when the create succeeded. If it failed, stop and report the error,
and upload nothing: writing to a name that is already taken could overwrite
another workflow's files.

Copy the workflow's supporting files:

```sh
arb workflow files write <name> <path> --file <local-file>
```

Then customise the copy for the project's gate and paths. Its own library files
are referenced under `@lib/<project>/`, bundled files stay under `@lib/arb/`,
and references between adopted workflows use their adopted names. The bundled
scripts call one another from their own directory, so a project that changes
one of them, such as the gate or the risk map, keeps a copy of all of
`scripts/arb/lib/` under `<project>/` and points every `@lib/arb/` reference
there.

Editing the file changes nothing on the server. Apply the edited manifest, then
validate that copy:

```sh
arb workflow update <name> --file <manifest.json>
arb workflow validate <name>
```

Report the validation findings and resolve those that can be resolved now.
Profiles that are not yet runnable are handled, and validated again, in the
next step.

## Connections and profiles

```sh
arb connection list
arb profile list
```

Before creating anything, validate each newly named workflow:

```sh
arb workflow validate <name>
```

`arb profile list` leaves out default profiles that are still pending, so a role
missing from it is not always absent. Go by the findings:

- `UNKNOWN_CONNECTION`: the profile is defined and needs the named connection.
  Add that connection; do not create a replacement profile.
- `PROFILE_NOT_RUNNABLE`: the profile is defined but no model could be resolved.
  Sign in to the named vendor or add a connection for it; do not create a
  replacement profile.
- `UNKNOWN_PROFILE`: no definition exists. Only then create the profile, with
  `arb profile create`.

Add each missing connection with the provider's endpoint URL, reading the key
from standard input or `ARB_API_KEY`:

```sh
arb connection create <name> --provider <provider> --base-url <url> --api-key-file -
```

Then validate the same workflows again with the same command, and report every
profile that is still not runnable, with what it needs.

Judges must be from a different model family than the doer, so the runnable
profiles need to span at least two families.

## Redaction check

Copy [redaction-check.sh](redaction-check.sh), which ships beside this file, to
`scripts/ops/redaction-check.sh` in the project and keep it executable.

The check needs a denylist of private names, kept outside the repository. On
this host, select the location the checker reads by default:

```sh
if [ -n "${ARB_REDACT_DENYLIST:-}" ]; then
  denylist="$ARB_REDACT_DENYLIST"
elif [ -r /etc/arbitron/redaction-denylist ]; then
  denylist=/etc/arbitron/redaction-denylist
else
  denylist="$HOME/.arbitron/redaction-denylist"
fi
```

Before scanning, have the owner write the project's private names at that path,
one per line, keeping any existing entries. The path must be
outside the checkout. If it is inside the checkout or cannot be written, stop and report it;
do not choose another location.

```sh
mkdir -p "$(dirname "$denylist")" && touch "$denylist"
```

Both scans name that list with `--denylist` and pass `--require-denylist`, so
they fail when it is missing. Run them from the project checkout. First scan the
current ledger files:

```sh
git ls-files -z --cached --others --exclude-standard -- docs/state docs/decision-requests docs/decisions |
  xargs -0 scripts/ops/redaction-check.sh --require-denylist --denylist "$denylist" --files
```

Then, once the ledger is committed, scan its outgoing commits from the
publication base, with the project's own ledger paths after `--`:

```sh
scripts/ops/redaction-check.sh --require-denylist --denylist "$denylist" --diff <base> --head <head> -- <ledger-path>...
```

Both must pass before anything is published, and adoption is not complete until
they do. Scan a pull request's title and body before publishing them too, with
`--stdin <label>` and the same `--require-denylist --denylist "$denylist"`.
Report the findings and fix them.
