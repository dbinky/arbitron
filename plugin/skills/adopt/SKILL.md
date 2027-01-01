---
name: adopt
description: Set up the Arbitron Method in a repository that is starting to use it, from the server check to the redaction check
---

# Adopt

Use this skill to set the method up in a repository. It leaves the project with
a methodology doc, the ledger folders, a project `@lib`, starter workflows,
working connections and profiles, and the redaction check.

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

```sh
arb version
arb workflow list
```

Confirm that the server version is reported and that the list is returned.
Tell the owner which server this is and what it already holds. If either
command fails, stop and report the error.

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

Write the `@lib` scripts that the project's extensions need, such as its test
gate, risk map and tamper wrapper. Keep their source in the repository with
tests, and change them through pull requests. Keep them in a directory of the
library named for the project, `<project>/`, never `arb/`: the bundled install
under Starter workflows overwrites `@lib/arb/`. Look first, then write each file
to your private library:

```sh
arb workflow files list @lib
arb workflow files write @lib <project>/<path> --file <local-file>
```

## Starter workflows

Ask which ARB workflows the project will run. Each project copy gets its own
name, such as `ARB-<project>-fix`, because workflow names are unique across the
server and Arbitron may already have seeded the bundled ones. Every new name
must start with `ARB-`: the server applies the second model family rule and
counts runs for admission by that prefix. See what exists:

```sh
arb workflow list
```

For a workflow the server already shares, copy it, with its files, under the
new name:

```sh
arb workflow copy <name> --new-name <new-name>
```

For one the server does not have, take its manifest from the Arbitron
repository's `samples/<name>/workflow.json`. Give the copy the new name and
remove its `id`, so that the server allocates a new identity: a bundled `id`
may already belong to another copy. Then create it:

```sh
jq 'del(.id) | .name = "<new-name>"' samples/<name>/workflow.json > <manifest-file>
arb workflow create --file <manifest-file>
```

Go on only when the copy or create succeeded. If it failed, stop and report the
error, and upload nothing: writing to a name that is already taken could
overwrite another workflow's files.

Then adapt the new workflow to the project's gate and paths, including any
reference to another workflow that you renamed. For a copied workflow, first
save the output of this command as `<manifest-file>`:

```sh
arb workflow get <new-name>
```

Where the workflow should run a project script, change its `@lib/arb/`
reference to `@lib/<project>/`. The bundled scripts call one another from their
own directory, so a project that changes one of them, such as the gate or the
risk map, keeps a copy of all of `scripts/arb/lib/` under `<project>/` and
points every `@lib/arb/` reference there.

Editing the file changes nothing on the server, and uploading supporting files
does not update the manifest. Apply the edited manifest, upload the supporting
files under the new name, and confirm that the workflow is listed:

```sh
arb workflow update <new-name> --file <manifest-file>
arb workflow files write <new-name> <path> --file <local-file>
arb workflow list
```

The ARB workflows also use the library, and the trusted tools, that the
Arbitron repository's `scripts/arb/install-lib.sh` installs. The trusted tools
are written to the local disk, and gates and publication read them on the
execution host, the machine where the server runs its scripts. So run the
installer there, as the account the server runs as, from an up-to-date Arbitron
checkout (the tools come from its `main` branch). Running it on another machine,
or only previewing it, leaves the server without them. Preview it, say what it
will write, and after agreement run it for real:

```sh
sh scripts/arb/install-lib.sh --base-url http://127.0.0.1:<port> --dry-run
sh scripts/arb/install-lib.sh --base-url http://127.0.0.1:<port>
```

Then verify, still on the execution host: the first command must list
`redaction-check.sh`, `tamper-gate.sh` and `docs-paths.sh`, and the second the
`arb/` library files. Do not go on until both do:

```sh
ls -l "${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}/bin"
arb workflow files list @lib
```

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

The check needs a denylist of private names, kept outside the repository. Create
`~/.arbitron/redaction-denylist` if it does not exist, never overwriting one,
and have the owner put the names in it, one per line:

```sh
mkdir -p ~/.arbitron && touch ~/.arbitron/redaction-denylist
```

Every scan names that file with `--denylist`, because the check would otherwise
prefer `ARB_REDACT_DENYLIST` or a machine-wide list, and passes
`--require-denylist`, so it fails when the file is missing.
Adoption is not complete until the scan passes with it. Run it once over the
ledger:

```sh
git ls-files -z --cached --others --exclude-standard -- docs/state docs/decision-requests docs/decisions |
  xargs -0 scripts/ops/redaction-check.sh --denylist "$HOME/.arbitron/redaction-denylist" --require-denylist --files
```

Later checks of a change pass the project's own ledger paths after `--`:

```sh
scripts/ops/redaction-check.sh --denylist "$HOME/.arbitron/redaction-denylist" --require-denylist --diff <base> -- <ledger-path>...
```

Report the findings, and fix them before anything is published.
