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
names, unless the project already has them:

```sh
mkdir -p docs/state/orchestrator/journal docs/state/orchestrator/arbitron-export
mkdir -p docs/decision-requests docs/decisions
```

Add the status page, the in-flight list, the epics record and the decision
requests page as short starting files, so that the folders are committed.

## Project lib

Write the `@lib` scripts that the project's extensions need, such as its test
gate, risk map and tamper wrapper. Keep their source in the repository with
tests, and change them through pull requests. Look first, then write each file
to your private library:

```sh
arb workflow files list @lib
arb workflow files write @lib <path> --file <local-file>
```

## Starter workflows

Ask which ARB workflows the project will run. Copy only those from the Arbitron
repository's `samples/` directory, with the files each one uses, and adapt them
to the project's gate and paths. The ARB workflows also use the library that
the Arbitron repository's `scripts/arb/install-lib.sh` installs; preview it with
`--dry-run` first. For each workflow:

```sh
arb workflow create --file samples/<name>/workflow.json
arb workflow files write <name> <path> --file <local-file>
arb workflow list
```

The final list confirms that each chosen workflow is there.

## Connections and profiles

```sh
arb connection list
arb profile list
```

Compare the roles the chosen workflows name with these lists. A profile whose
connection does not exist is defined but not runnable. Add each missing
connection with the provider's endpoint URL, reading the key from standard input
or `ARB_API_KEY`:

```sh
arb connection create <name> --provider <provider> --base-url <url> --api-key-file -
```

Add any missing profile with `arb profile create`. Then validate each workflow
and report every profile that is still not runnable, with what it needs:

```sh
arb workflow validate <name>
```

Judges must be from a different model family than the doer, so the runnable
profiles need to span at least two families.

## Redaction check

Copy [redaction-check.sh](redaction-check.sh), which ships beside this file, to
`scripts/ops/redaction-check.sh` in the project and keep it executable. Keep the
denylist of private names outside the repository, as the script's header says.
Run it once over the ledger:

```sh
git ls-files -z --cached --others --exclude-standard -- docs/state docs/decision-requests docs/decisions |
  xargs -0 scripts/ops/redaction-check.sh --files
```

Later checks of a change pass the project's own ledger paths after `--`:

```sh
scripts/ops/redaction-check.sh --diff <base> -- <ledger-path>...
```

Report the findings, and fix them before anything is published.
