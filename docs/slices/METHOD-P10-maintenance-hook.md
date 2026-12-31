---
slice: METHOD-P10-maintenance-hook
title: The plugin's maintenance hook blocks run actions while the hold flag exists, except the hold's own keyed resume
root_test: tests/arb/plugin-maintenance-hold.bats:the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads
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
carries a hold key equal to the flag's `"hold"` string: a Bash command
matching the exact form below, or `instance_resume` with its `hold`
argument equal to it (METHOD-A6). A resume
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

Pause is outside the hook's list of blocked actions. It cannot tell the
flag's writer from any other session, and the writer must pause runs during
its own hold, so `arb instance pause x` and `instance_pause` pass the hook
for every session, and only the operating rule limits pausing to the flag's
writer.

The hook is a guard, not the rule. Its coverage is exactly the textual Bash
rule and MCP tools listed below. The maintenance rule in
`docs/method/shared-server.md` still binds every session for every form,
including calls whose text lacks the required words (for example an alias).

The hook is a Claude Code `PreToolUse` command hook, registered in
`plugin/hooks/hooks.json` for the `Bash` tool and for the Arbitron MCP run
tools (`instance_trigger`, `instance_retry`, `instance_rerun`,
`instance_resume`, `instance_cancel` and `schedule_run_now`) under both names
Claude Code gives them: `mcp__arbitron__<tool>` for a separately registered
server, and `mcp__plugin_arbitron_arbitron__<tool>` for the server this
plugin bundles (`plugin/.mcp.json`, METHOD-P0). The script reads the hook's
JSON on stdin (`tool_name`, `tool_input`). With no flag file it allows
everything. With the flag it blocks (exit 2, with a reason on stderr that
names the flag file) any of the MCP run tools except the hold's own keyed
resume above. For Bash, it applies this textual rule to the decoded
`tool_input.command` string:

- Block when the text contains the whole word `arb` anywhere and also
  contains, anywhere, a whole word from `trigger`, `retry`, `rerun`,
  `resume`, `cancel`, `run-now`. A word is a maximal run of characters
  from `[A-Za-z0-9_-]`, matched case-sensitively. Position, quoting,
  redirection, expansion and line continuation do not matter. Examine the
  text as given, including newlines, without shell parsing, unquoting,
  expansion, continuation joining or execution.
- The sole exception is the hold's own keyed resume in one exact form.
  After trimming leading and trailing whitespace, the whole command must
  match `arb instance resume <id> --hold <key>` or
  `arb instance resume <id> --hold=<key>`, with single spaces,
  `<id>` matching `[A-Za-z0-9-]+` and `<key>` matching
  `[A-Za-z0-9._:-]+`. The key must equal the flag's JSON string `"hold"`
  exactly. Match the entire trimmed string and compare the string values
  without lossy extraction or coercion. Any other shape of keyed resume,
  including extra words, options, other separators or shell metacharacters,
  is blocked by the textual rule.
- False positives are accepted: a commit message or an `echo` containing
  both `arb` and an action word is blocked while the flag exists. The
  session rewords it or waits until the hold ends. Commands lacking either
  required word pass, including reads (`arb instance list`,
  `arb instance get`, `arb trace get`) and `arb instance pause x`.

Input the hook cannot parse as hook JSON is blocked while the flag exists:
it fails closed. For a blocked call, stderr also states the allowed Bash
form, `arb instance resume <id> --hold <key>`, substituting the flag's
actual hold key for `<key>` when it is valid for that form. If the flag has
no usable Bash hold key, state that no Bash keyed resume is available
under the flag.

The hook is a script, not Go code, so its entry point is the script itself,
`plugin/hooks/maintenance-hold.sh`, and its root test is a bats test that
names that exact path and runs it (decisions 0116 and 0120). Every test runs
with `HOME` set to a fresh temporary directory, so the flag it writes is never
the real one. This slice runs only after the 0120 gate change is merged and
live.

## Task 1: Test and write the maintenance hook

- [x] Add the root test `tests/arb/plugin-maintenance-hold.bats:the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads`
  in a new file `tests/arb/plugin-maintenance-hold.bats`. Its `setup` `cd`s to
  the repository root (`$BATS_TEST_DIRNAME/../..`) and sets `HOME` to a fresh
  `mktemp -d` directory with an `.arbitron` folder; a local function
  `hold_call <hook> <tool_name> <tool_input_json>` pipes
  `{"tool_name": ..., "tool_input": ...}` into `bash <hook>` and records its
  exit code and stderr. Pass Bash command text literally as the JSON
  `command` string, including quotes, expansions, backslashes and newlines;
  the tests never execute the submitted commands. The root test is
  `@test "the maintenance hold hook blocks every run action while the flag exists except its own keyed resume and passes reads" {`;
  every call in its body passes the literal path
  `plugin/hooks/maintenance-hold.sh` as the helper's first argument, so the
  body itself runs the entry path. With no flag, `Bash` with
  `{"command": "arb instance trigger demo"}` and
  `mcp__arbitron__instance_resume` with `{"id": "x"}` exit 0; then it writes
  `$HOME/.arbitron/maintenance` as
  `{"who": "test", "why": "test", "hold": "k1", "paused": ["11111111-1111-1111-1111-111111111111"]}`
  and requires exit 2 with stderr naming `.arbitron/maintenance` and
  containing `arb instance resume <id> --hold k1` for `Bash`
  with each of `arb instance trigger demo`, `arb instance retry x`,
  `arb instance rerun x`, `arb instance cancel x`, `arb schedule run-now x`,
  `echo ok && arb instance retry x`,
  `arb instance resume 11111111-1111-1111-1111-111111111111`,
  `arb instance resume x --hold k2`,
  `arb instance resume x --hold=k2`,
  `arb instance resume x --hold k1 extra`,
  `arb --table instance resume x --hold k1`,
  `arb instance resume x --hold k1;`,
  `arb instance resume x --hold "k1"`,
  `arb instance  resume x --hold k1` (two spaces before `resume`),
  `{"command":"arb instance\tresume x --hold k1"}`,
  `{"command":"arb instance resume x --hold k1\necho ok"}`,
  `arb instance resume x_y --hold k1`,
  `arb instance resume x --hold k1 && arb instance retry x`,
  `ARB_SERVER=x arb instance trigger demo`,
  `bash -c "arb instance retry x"`,
  `echo "retry with arb"`,
  `git commit -m "docs: when to retry with arb"`,
  `/bin/arb instance trigger demo`, and the here-document whose tool input
  is JSON `{"command":"cat <<'EOF'\narb instance trigger demo\nEOF"}`;
  exit 2 with the same stderr checks for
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
  `arb instance resume x --hold=k1`, and the command with leading and
  trailing whitespace (`{"command":" \tarb instance resume x --hold k1\n "}`), and
  `mcp__arbitron__instance_resume` and
  `mcp__plugin_arbitron_arbitron__instance_resume` with
  `{"id": "x", "hold": "k1"}`; and exit 0 for `Bash`
  with `arb instance list`, `arb instance get x`, `arb trace get`,
  `arb instance pause x`, `git status`, `echo retry`,
  `echo arb retrying rerun_extra pre-trigger cancel2 run-nowish`,
  `echo myarb arb-extra arb_extra arb2 retry`, and `echo arb RETRY`.
  Also require exit 0 for `instance_pause` under both MCP names. Change
  the fixture's `"hold"` to `"k.1_a:b-c"` and require exit 0 for both
  exact Bash forms with that key and id `A-1`.
- [x] In the same file, add
  these four separate tests, each writing the `k1` flag from the root test,
  calling `hold_call` with `plugin/hooks/maintenance-hold.sh`, `Bash` and
  the stated literal command, and asserting exit 2 and stderr naming
  `.arbitron/maintenance` and containing `arb instance resume <id> --hold k1`:
  - `@test "the maintenance hold hook blocks assignment expansions" {`
    with `LABEL=${LABEL:-two words} arb instance trigger demo`;
  - `@test "the maintenance hold hook blocks descriptor redirections" {`
    with `arb instance {fd}>&2 trigger demo`;
  - `@test "the maintenance hold hook blocks continued redirections" {`
    with `arb instance >` followed immediately by a backslash and actual
    newline, then `&2 trigger demo` (the JSON tool input is
    `{"command":"arb instance >\\\n&2 trigger demo"}`);
  - `@test "the maintenance hold hook blocks nested substitutions in a quoted resume" {`
    with `bash -c "arb instance resume x --hold=k1 $(echo --hold=k2)"`.
  Add `@test "the maintenance hold hook allows every input without a flag" {`
  using the same literal inputs as the root test and all four bypass tests
  (reuse the test fixtures so no input is omitted). With the flag absent,
  every Bash and MCP input exits 0, including the commit message,
  here-document and both exact and rejected keyed resume forms. Also send
  stdin `not json` directly to the hook and require exit 0. Add
  `@test "the maintenance hold hook blocks on a flag that is not JSON and on input it cannot parse" {`
  (with every call passing `plugin/hooks/maintenance-hold.sh` to the helper,
  a flag containing `held` blocks `arb instance resume x`,
  `arb instance resume x --hold k1` and `arb instance trigger demo` and
  allows `arb instance list`; a flag `{"who": "test", "why": "test"}` with no
  `"hold"` blocks `arb instance resume x --hold k1`; a flag with
  `"hold": 1` blocks `arb instance resume x --hold 1`; a flag with
  `"hold": "k1\n"` blocks `arb instance resume x --hold k1`;
  require the corresponding MCP resumes blocked under these invalid or
  mismatched flags as well. A flag with `"hold": "k/1"` blocks
  `arb instance resume x --hold k/1` because the key is outside the Bash
  form, while the MCP resume with `hold: "k/1"` still passes. Each block
  names `.arbitron/maintenance` on stderr and states that no Bash keyed
  resume is available; with any flag, stdin `not json` exits 2) and
  `@test "claude loads the maintenance hold hook from the plugin" {`
  (run as `env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin`,
  with `h` a fresh empty temporary directory, it exits 0 with
  `success` true, and `.provides.hooks` has a `PreToolUse` entry whose
  `command` names `maintenance-hold.sh` for the matcher `Bash` and one whose
  matcher, as a regular expression, matches both
  `mcp__arbitron__instance_resume` and
  `mcp__plugin_arbitron_arbitron__instance_resume`).
- [x] Run `bats tests/arb/plugin-maintenance-hold.bats` and confirm all eight
  tests fail.
- [x] Write `plugin/hooks/maintenance-hold.sh` (bash, `set -u`, `jq`): read
  stdin once; exit 0 when `$HOME/.arbitron/maintenance` does not exist; exit 2
  when the input does not parse; classify the call as described above,
  using whole-word textual matching and the exact full-string exception
  for Bash, and the existing MCP tool rule. Read the flag's `"hold"` with
  `jq` to decide a keyed resume and to give guidance on blocked calls.
  For every blocked call print a reason naming
  `$HOME/.arbitron/maintenance`,
  `maintenance hold: $HOME/.arbitron/maintenance exists; <action> waits until the hold is released`,
  and append the one allowed Bash form
  `arb instance resume <id> --hold <key>` with the flag's actual key
  substituted as described above, to stderr and exit 2; exit 0 otherwise.
  It reads nothing from the flag but `"hold"`. Make it executable.
- [x] Write `plugin/hooks/hooks.json`: one `PreToolUse` entry with matcher
  `Bash` and one with matcher
  `mcp__(arbitron|plugin_arbitron_arbitron)__(instance_(trigger|retry|rerun|resume|cancel)|schedule_run_now)`,
  each a `command` hook running `"${CLAUDE_PLUGIN_ROOT}/hooks/maintenance-hold.sh"`
  (the placeholder in double quotes).
- [x] Run `bats tests/arb/plugin-maintenance-hold.bats` and
  `bats tests/arb/plugin-layout.bats`; both pass.
