# arb CLI rollout runbook

This runbook deploys the arb CLI release to every Arbitron server without
breaking a workflow, a `@lib` script or an agent instruction that still relies
on the old MCP behaviour. The release ships in two cuts:

1. **Phases 1–4** (additive): the `arb` CLI, `arb workflow check-refs`,
   `arb instance watch`, `arb system watch` and the REST routes behind them. MCP
   response convergence and tool removal wait for phase 5. The owner's approved
   pre-split repairs are already active: credential-bearing settings catalog
   URLs are redacted, invalid trigger priorities are rejected consistently,
   and notification reads without identity fail closed (local mode always
   supplies the local admin). These are the documented exceptions to additive
   compatibility, recorded in `docs/reference/mcp-response-changes.md`.
2. **Phase 5**: MCP tool results use the REST JSON shapes, MCP errors carry the
   REST error code, `interactive_send_message` returns the completed reply, and
   the four event-subscription tools are removed. The full list is in
   `docs/reference/mcp-response-changes.md`.

Every server gets a **Before check** after cut 1 and an **After check** after
cut 2. The release is done on a server only when its After check is clean and every Before finding is repaired or dispositioned. Shipping these documents does not perform the rollout.

## Rules for the whole rollout

- **Never commit a server address.** Name servers "server A", "server B", … in
  the order you roll out. Keep the mapping from label to real server outside
  the repository. Nothing you commit (PR text, runbook edits, findings) may
  contain a hostname, IP address, port, URL or a person's name.
- **Supply the server at run time.** Pass it with `--server` on each `arb`
  command or set `ARB_SERVER` in the shell you run the commands from. Put the
  token in `ARB_TOKEN`; never type it on the command line. Do not write either
  into a file inside the repository.
- **Record the scan identity as a role** ("local-mode admin", "service token"),
  never as a user name.
- **Keep scan output outside the repository.** The commands below write to
  `$HOME/arb-rollout/<label>/`.

## Operator obligations (H1–H7)

These are the operator's steps for the rollout. Test servers, generated docs and synthetic fixtures do not perform them.

- H1: keep the private server inventory (labels server A, server B, … mapped outside the repository); the scan identity on each local-mode server is the local-mode admin, whose visible scope is complete coverage (DEP-SCAN-SCOPE).
- H2: merge/deploy phases 1–4 and install the CLI.
- H3: run every before scan and record/triage the actual findings.
- H4: apply authorized loaded-content repairs; assess private shadowing and shared live reads; obtain owner decisions if behavior or permissions would change. Required production validation remains open until the actual repair is known.
- H5: merge/deploy phase 5 after all prerequisite gates are satisfied.
- H6: run every after scan and verify complete authorized scope and dispositions.
- H7: tag/publish and link or paste `docs/reference/mcp-response-changes.md` into the release body. The release workflow does not attach it automatically.

A live vendor call, new production fixture or credential needed to validate an actual repair is an additional operator input: record it in the PR and do not substitute synthetic proof for it.

## 1. Cut and deploy phases 1–4

The last commit of phase 4 carries the trailer `Split-Point: arb-cli phase 1-4`.
Cut the first PR from it:

```bash
set -e -o pipefail
SPLIT=$(git log --grep='Split-Point: arb-cli' --format=%H -n 1)
test -n "$SPLIT"
git log -1 --format='%H %s' "$SPLIT"
git switch -c arb-cli-phases-1-4 "$SPLIT"
git push -u origin arb-cli-phases-1-4
```

Open the PR from `arb-cli-phases-1-4`. It must contain no phase-5 commit:
`git log --oneline "$SPLIT"..arb-cli-phases-1-4` prints nothing. Fill the
"arb CLI rollout" section of `.github/pull_request_template.md` as you go.
Merge it and deploy it to every server. Install `arb` on the machine you run
the checks from.

## 2. Before check (each server, after cut 1)

The scope report names the server address and your private workflow and library
inventory, so keep the evidence readable only by you. Set `umask 077` first,
make the directory `0700` even if it already exists, and tighten any file left
by an earlier run (shell redirection into an existing file keeps its old mode).
For server A (repeat for each label):

```bash
umask 077
OUT="$HOME/arb-rollout/server-A"
mkdir -p "$OUT"
chmod 700 "$OUT"
find "$OUT" -type f -exec chmod 600 {} +
if arb workflow check-refs >"$OUT/before-findings.ndjson" 2>"$OUT/before-stderr.ndjson"; then
  scan_exit=0
else
  scan_exit=$?
fi
printf 'exit %s\n' "$scan_exit" | tee "$OUT/before-exit.txt"
jq -r '.kind + " " + .confidence' "$OUT/before-findings.ndjson" | sort | uniq -c
jq -c 'select(.checkRefs) | .checkRefs | {complete, filesScanned, findings, library, workflows: (.workflows | length)}' "$OUT/before-stderr.ndjson"
jq -r 'select(.error) | .error.code' "$OUT/before-stderr.ndjson"
stat -c '%a %n' "$OUT" "$OUT"/*   # expect 700 for the directory, 600 for every file
```

stderr holds JSON lines. After a complete scan it holds the **scope report**, a
`checkRefs` object: `complete` (`true`), `workflows` (each scanned workflow's
`name`, `scope` and `files` count), `library` (`private` and `shared` file
counts), `filesScanned`, `findings`, `rules` and `coverage` (the DEP-SCAN-SCOPE
boundary). With findings it also holds an error object with code `FINDINGS`.
A scan that failed prints an error object and **no** scope report. The report's
`server` field holds the real server address: keep it in `$OUT` and never copy
it into the PR.

Read the result:

| Exit | Meaning |
|---|---|
| `0` | No findings. Confirm stdout was empty and the scope report is present with `complete` true, and that its `workflows` list matches the workflows you can see. |
| `5` with error code `FINDINGS` and a scope report | Findings: one JSON line each on stdout, with `kind` (`removed_tool`, `obsolete_field`, `changed_response`) and `confidence` (`confirmed`, `candidate`). Triage them (section 3). |
| `5` without a scope report, or anything else | The scan did not complete (a rejected read, usage, permission, unreachable server, interrupted). This is not a clean result. Fix access and run it again. |

A scan that could not read a workflow or library file, skipped part of the
scope or stopped early prints no scope report and is not a clean result,
whatever else it printed.

**Scope.** `check-refs` scans what its identity is authorized to read in local
mode: that identity's private workflows and `@lib` files plus all visible
shared content (DEP-SCAN-SCOPE: the caller-visible scope is the decided
coverage). A local-mode server has a single user, the local-mode admin, so a
complete scan under that identity covers everything. If a server ever has
several users, ask each of them to run the check under their own identity and
add a row per identity. Do not widen anyone's permissions to scan.

The scanner also reports `unscanned_rules`: wildcard compatibility rules with
no matchable token. A complete scope report proves file-read coverage, not
that every possible response consumer was recognized. Review the release
notes for these changes; do not treat zero findings as semantic validation.
Obsolete-field rules require the tool name in the same workflow/scope or
library scope (DEP-CHECK-REFS-SCOPE).

Record each server's Before row (exit, scan identity, scope complete, counts by
kind and confidence) in the PR table.

## 3. Triage and pre-deploy repairs

Repair everything you can **before** phase 5 deploys, through the normal update paths:
`arb workflow update <name> --file <manifest.json>`,
`arb workflow files write <name> <path> --file <local-file>`, and for the
library `arb workflow files write @lib <path> --scope private|shared --file <local-file>`
(writing `shared` needs admin and is audited). Never edit the database or the
workspace directory on the server.

| Finding | Repair |
|---|---|
| `removed_tool`, confirmed | The workflow or script calls an event-subscription tool, which never delivered events. Replace the call with `arb instance watch <instance-id>` (add `--subtree` for spawned runs) or `arb system watch`; in an agent prompt or skill, point the agent at those commands. |
| `obsolete_field` or `changed_response`, confirmed | The consumer reads an MCP result or error the old way. Prefer moving it to the matching `arb` command: `arb` prints the REST shape, which phase 5 does not change, so the repair works before and after the deploy. Otherwise make it accept both shapes listed in `docs/reference/mcp-response-changes.md`. |
| any, candidate | Read the finding and its scan unit: repair it as above if it is an MCP reference, or record it as "not an MCP reference" with the reason (for example, a workflow input variable sharing an old setting name). A tool named only in another file of the same workflow or library scope can produce a candidate. Record each reviewed candidate as an entry `{"kind","workflow","scope","file","tool","token","reason"}` (values copied from the finding line, `reason` non-empty) in `$OUT/dispositions.json` under `{"dispositions":[...]}` (create it under `umask 077` and `chmod 600` it, like the other evidence). `--dispositions` retires only candidates; a confirmed finding can never be recorded away. |

**Library shadowing.** A private `@lib` file with the same path shadows the
shared file for its owner: reads try private first, then shared. Repairing the
shared copy does not fix a private copy. `check-refs` reports both scopes;
repair each one it names.

**Shared live reads.** Workflows read `@lib` files when a node runs, not when
the run starts. A write to a shared `@lib` file changes the next read of every
active and future run on the server that has no private copy. Repair shared
files when no run that uses them is active (check with `arb instance list`),
then run one instance before relying on the change.

Run the Before check again after repairs and record the result.

**Disposition.** Every finding gets one of: `repaired` (what changed and with
which command), `not an MCP reference` (why), or `escalated` (escalation id).
Write it in the PR table.

**Escalate to the owner** (the workflow's owner or the release owner; record
the role, not the name) and do not decide yourself when:

- a repair would change what the workflow does, not just how it talks to
  Arbitron (for example, a script whose behaviour depended on the subscription
  tools never delivering events);
- the repair needs a permission you do not clearly have: another user's private
  workflow or library, the shared library without admin, or a scan beyond your
  identity's scope (DEP-SCAN-SCOPE);
- the fix is a product choice about the dashboard or other visible behaviour.

## 4. Deploy phase 5

Merge the phase-5 PR (the commits after the split point) only after every
server's completed Before scan is recorded and its findings are repaired or
reviewed as non-MCP references, with no unresolved owner decision. Then deploy
it to each server. MCP clients now see the changes listed in
`docs/reference/mcp-response-changes.md`. MCP stays supported; `arb` is the
default for agents and scripts.

## 5. Remaining repairs

Repair whatever could only be fixed against the new shapes, using the same
update paths and the same shadowing and live-read care as section 3.

## 6. After check (each server, after cut 2)

Use the same protection as the Before check: the After files contain the same
inventory. A new shell has its own umask, so set it again.

```bash
umask 077
OUT="$HOME/arb-rollout/server-A"
mkdir -p "$OUT"
chmod 700 "$OUT"
find "$OUT" -type f -exec chmod 600 {} +
if arb workflow check-refs >"$OUT/after-findings.ndjson" 2>"$OUT/after-stderr.ndjson"; then
  scan_exit=0
else
  scan_exit=$?
fi
printf 'exit %s\n' "$scan_exit" | tee "$OUT/after-exit.txt"
jq -r '.kind + " " + .confidence' "$OUT/after-findings.ndjson" | sort | uniq -c
jq -c 'select(.checkRefs) | .checkRefs | {complete, dispositioned, filesScanned, findings, library, workflows: (.workflows | length)}' "$OUT/after-stderr.ndjson"
stat -c '%a %n' "$OUT" "$OUT"/*   # expect 700 for the directory, 600 for every file
```

The server is done only on exit 0 with empty stdout and a scope report with
`complete` true whose `workflows` list covers every workflow the identity can
see (both `@lib` scopes are always read when the report is printed). Anything
else is not a clean result:

- exit `5` with confirmed findings: repair (section 5) and check again;
- exit `5` with only candidates you recorded as "not an MCP reference":
  run the after check again with
  `arb workflow check-refs --dispositions "$OUT/dispositions.json"`. The server
  is clean only when that run exits 0 with empty stdout and its `checkRefs`
  report shows `dispositioned` equal to the number of entries you recorded.
  A candidate you cannot classify is not a disposition: Escalate to the owner;
- any other exit, or no scope report: fix access and check again.

Record each server's After row in the PR table.

## 7. Evidence and closing the gate

Task 10's `TestCheckRefsFixture_FindsRemovedToolsInBothLibScopes` exercises the
real composition root and proves `arb workflow check-refs` finds removed tools
in both `@lib` scopes. Run the fixture checks with:

```bash
go test ./cmd/arbitron/ -run TestCheckRefsFixture -count=1
```

The seeded-samples test `TestCheckRefsFixture_RepairedSamplesAreClean` boots
a real server seeded with all 12 bundled shared workflows and their supporting
files, then copies the shared library into the private scope through REST.
Its first scan exits 0 with empty stdout, zero findings and zero dispositions;
the complete report must cover every seeded workflow identity and file and
both library scopes. Under DEP-SAMPLES-CLEAN and DEP-CHECK-REFS-SCOPE, the
samples' input variables are not findings without a reference to the
corresponding MCP tool in the same scan unit. No sample dispositions file is
needed or committed. A failed-seed control rejects an empty server as proof
of repaired samples.

Neither fixture replaces the per-server checks. The rollout gate
(DEP-ROLLOUT) stays open until the deploying PR shows
a clean After row for every server label, and every finding from every Before
row has a disposition.
