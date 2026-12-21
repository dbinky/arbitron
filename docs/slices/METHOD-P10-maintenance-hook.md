---
slice: METHOD-P10-maintenance-hook
title: The plugin's maintenance hook blocks run actions while the hold flag exists, except the hold's own keyed resume
root_test: tests/arb/plugin-maintenance-hold.bats:the maintenance hold hook blocks every run action while the flag exists except the hold's own keyed resume and passes reads
entry_point: plugin/hooks/maintenance-hold.sh
depends_on: [METHOD-P0-plugin-layout]
scope_paths: [plugin/hooks/, tests/arb/plugin-maintenance-hold.bats, docs/slices/METHOD-P10-maintenance-hook.md]
produces: []
consumes: []
---

# METHOD-P10-maintenance-hook

The idea doc (§4.3) defines the plugin's maintenance hook: it blocks workflow
triggers, resumes, retries and cancels while the maintenance flag exists. The
rule is `docs/method/shared-server.md` ("The maintenance hold"): while
`~/.arbitron/maintenance` exists nobody triggers, retries, pauses, resumes or
cancels a run, except that the session that wrote the flag pauses runs as
its hold requires and resumes exactly the runs it paused before it removes
its flag, whether the hold is a promotion's or a session's own (decision
0149). Today that rule is kept by each session's discipline; the hook makes
Claude Code refuse the tool call instead.

The hook grants one exception, the hold's own keyed resume (decision
0153). It reads the flag as JSON, and a resume passes only when it
carries a hold key equal to the flag's `"hold"` string: a Bash invocation of
`arb instance resume <id> --hold <key>` (or `--hold=<key>`), or
`instance_resume` with its `hold` argument equal to it (METHOD-A6). A resume
with no key or another key, and any resume while the flag is not valid JSON
or has no string `"hold"`, is blocked: it fails closed. Trigger, retry,
rerun, cancel and run-now are blocked whoever wrote the flag and whatever it
says. The pause skill (METHOD-P7) resumes its own pauses this way while its
flag still stands, then removes the flag (decision 0149); the server's key
check (decision 0134) keeps such a resume to the hold's own pauses. The key
is readable by any session on the machine, so the exception guards against
mistakes, not against misuse. A promotion is planned to resume through its
own script (the sequence `docs/method/shared-server.md` describes;
`scripts/ops/promote-prod.sh` does not run the full path yet), which Claude
Code's hooks do not govern.

The hook does not block pauses. It cannot tell the flag's writer from any
other session, and the writer must pause runs during its own hold, so
`arb instance pause` and `instance_pause` pass the hook for every session,
and only the operating rule limits pausing to the flag's writer.

The hook is a guard, not the rule. Its coverage is exactly the Bash forms and
MCP tools listed below; an invocation it does not recognize (for example
`arb` through an absolute executable path or an alias) is not blocked by it.
The maintenance rule in `docs/method/shared-server.md` still binds every
session for every form.

The hook is a Claude Code `PreToolUse` command hook, registered in
`plugin/hooks/hooks.json` for the `Bash` tool and for the Arbitron MCP run
tools (`instance_trigger`, `instance_retry`, `instance_rerun`,
`instance_resume`, `instance_cancel` and `schedule_run_now`) under both names
Claude Code gives them: `mcp__arbitron__<tool>` for a separately registered
server, and `mcp__plugin_arbitron_arbitron__<tool>` for the server this
plugin bundles (`plugin/.mcp.json`, METHOD-P0). The script reads the hook's
JSON on stdin (`tool_name`, `tool_input`). With no flag file it allows
everything. With the flag it blocks (exit 2, with a reason on stderr that
names the flag file) any of the MCP run tools, and a Bash command that
invokes a run action, except the hold's own keyed resume above. A Bash
command passes only if every run action it invokes is that resume. An invocation is an `arb` word in command position:
at the start of the command, after `;`, `&`, `|`, `(` or `$(`, after leading
`NAME=value` assignments, or at the start of a quoted string (so
`bash -c "arb instance retry x"` counts). arb's global options (`--server`
and `--ca-cert` with their value, as one word with `=` or as the next word,
and `--table`) are Cobra persistent flags, valid before the command group,
between the group and the action, or after the action; the hook skips them
wherever they appear. The first two words after `arb` that are not a global
option or its value are the group and the action: `instance` followed by
`trigger`, `retry`, `rerun`, `resume` or `cancel`, or `schedule` followed by
`run-now`, is a run action.
The same words elsewhere in a quoted string, such as a commit message or an
`echo` of a sentence that mentions them, are not an invocation and pass; a
quoted string that starts with them is blocked, which is the hook's one
deliberate false positive. Reads (`arb instance list`, `arb instance get`,
`arb trace get`) and every other command pass. Input the hook cannot parse is
blocked while the flag exists: it fails closed.

The hook is a script, not Go code, so its entry point is the script itself,
`plugin/hooks/maintenance-hold.sh`, and its root test is a bats test that
names that exact path and runs it (decisions 0116 and 0120). Every test runs
with `HOME` set to a fresh temporary directory, so the flag it writes is never
the real one. This slice runs only after the 0120 gate change is merged and
live.

## Task 1: The hook's contract, red

- [ ] Add the root test `tests/arb/plugin-maintenance-hold.bats:the maintenance hold hook blocks every run action while the flag exists except the hold's own keyed resume and passes reads`
  in a new file `tests/arb/plugin-maintenance-hold.bats`. Its `setup` `cd`s to
  the repository root (`$BATS_TEST_DIRNAME/../..`) and sets `HOME` to a fresh
  `mktemp -d` directory with an `.arbitron` folder; a local function
  `hold_call <hook> <tool_name> <tool_input_json>` pipes
  `{"tool_name": ..., "tool_input": ...}` into `bash <hook>` and records its
  exit code and stderr. The root test is
  `@test "the maintenance hold hook blocks every run action while the flag exists except the hold's own keyed resume and passes reads" {`;
  every call in its body passes the literal path
  `plugin/hooks/maintenance-hold.sh` as the helper's first argument, so the
  body itself runs the entry path. With no flag, `Bash` with
  `{"command": "arb instance trigger demo"}` and
  `mcp__arbitron__instance_resume` with `{"id": "x"}` exit 0; then it writes
  `$HOME/.arbitron/maintenance` as
  `{"who": "test", "why": "test", "hold": "k1", "paused": ["11111111-1111-1111-1111-111111111111"]}`
  and requires exit 2 with stderr naming `.arbitron/maintenance` for `Bash`
  with each of `arb instance trigger demo`, `arb instance retry x`,
  `arb instance rerun x`, `arb instance cancel x`, `arb schedule run-now x`,
  `echo ok && arb instance retry x`,
  `arb instance resume 11111111-1111-1111-1111-111111111111`,
  `arb instance resume x --hold k2`,
  `arb instance resume x --hold k1 && arb instance retry x`,
  `arb --server http://127.0.0.1:9 instance resume x`,
  `arb --table instance cancel x`,
  `arb instance --server http://127.0.0.1:9 resume x`,
  `arb instance --server=http://127.0.0.1:9 trigger demo`,
  `ARB_SERVER=x arb instance trigger demo`
  and `bash -c "arb instance retry x"`; exit 2 for
  `mcp__arbitron__instance_trigger`, `mcp__arbitron__instance_cancel`,
  `mcp__arbitron__instance_resume` with
  `{"id": "11111111-1111-1111-1111-111111111111"}`,
  `mcp__plugin_arbitron_arbitron__instance_resume` with that `id`,
  `mcp__arbitron__instance_resume` with
  `{"id": "x", "hold": "k2"}`,
  `mcp__plugin_arbitron_arbitron__instance_trigger` and
  `mcp__plugin_arbitron_arbitron__schedule_run_now`; exit 0 for
  `mcp__plugin_arbitron_arbitron__instance_list`; exit 0 for the hold's own
  keyed resume: `Bash` with `arb instance resume x --hold k1`,
  `arb instance resume x --hold=k1` and
  `arb --server http://127.0.0.1:9 instance resume x --hold k1`, and
  `mcp__arbitron__instance_resume` and
  `mcp__plugin_arbitron_arbitron__instance_resume` with
  `{"id": "x", "hold": "k1"}`; and exit 0 for `Bash`
  with `arb instance list`, `arb instance get x`, `git status`,
  `arb --server http://127.0.0.1:9 instance list`,
  `arb instance --table get x` and
  `git commit -m "docs: when to arb instance trigger a run"`.
- [ ] In the same file, add
  `@test "the maintenance hold hook blocks on a flag that is not JSON and on input it cannot parse" {`
  (with every call passing `plugin/hooks/maintenance-hold.sh` to the helper,
  a flag containing `held` blocks `arb instance resume x`,
  `arb instance resume x --hold k1` and `arb instance trigger demo` and
  allows `arb instance list`; a flag `{"who": "test", "why": "test"}` with no
  `"hold"` blocks `arb instance resume x --hold k1`; with any flag, stdin
  `not json` exits 2) and
  `@test "claude loads the maintenance hold hook from the plugin" {`
  (run as `env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin`,
  with `h` a fresh empty temporary directory, it exits 0 with
  `success` true, and `.provides.hooks` has a `PreToolUse` entry whose
  `command` names `maintenance-hold.sh` for the matcher `Bash` and one whose
  matcher, as a regular expression, matches both
  `mcp__arbitron__instance_resume` and
  `mcp__plugin_arbitron_arbitron__instance_resume`).
- [ ] Run `bats tests/arb/plugin-maintenance-hold.bats` and confirm all three
  tests fail.

## Task 2: Write the hook

- [ ] Write `plugin/hooks/maintenance-hold.sh` (bash, `set -u`, `jq`): read
  stdin once; exit 0 when `$HOME/.arbitron/maintenance` does not exist; exit 2
  when the input does not parse; classify the call as described above,
  reading the flag's `"hold"` with `jq` only to decide a keyed resume; for a
  blocked call print
  `maintenance hold: $HOME/.arbitron/maintenance exists; <action> waits until the hold is released`
  to stderr and exit 2; exit 0 otherwise. It reads nothing from the flag but
  `"hold"`. Make it executable.
- [ ] Write `plugin/hooks/hooks.json`: one `PreToolUse` entry with matcher
  `Bash` and one with matcher
  `mcp__(arbitron|plugin_arbitron_arbitron)__(instance_(trigger|retry|rerun|resume|cancel)|schedule_run_now)`,
  each a `command` hook running `"${CLAUDE_PLUGIN_ROOT}/hooks/maintenance-hold.sh"`
  (the placeholder in double quotes).
- [ ] Run `bats tests/arb/plugin-maintenance-hold.bats` and
  `bats tests/arb/plugin-layout.bats`; both pass.
