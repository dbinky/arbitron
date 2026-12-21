---
slice: METHOD-P9-orchestrator-agent
title: The plugin's orchestrator agent carries the cycle and its rules
root_test: tests/arb/plugin-agent-orchestrator.bats:claude loads the orchestrator agent and it names the cycle the rules and the skills it drives
entry_point: plugin/agents/orchestrator.md
depends_on: [METHOD-P2-catch-me-up-skill, METHOD-P5-decision-request-skill, METHOD-P6-answer-for-owner-skill, METHOD-P7-pause-skill]
scope_paths: [plugin/agents/, tests/arb/plugin-agent-orchestrator.bats, docs/slices/METHOD-P9-orchestrator-agent.md]
produces: []
consumes: []
---

# METHOD-P9-orchestrator-agent

The idea doc (§4.3) lists an orchestrator agent: the cycle and its rules, as
an agent definition. The role is `docs/method/roles.md` ("The orchestrator"):
one long-lived session working toward the stated goal that reads the ledger,
watches runs, dispatches ready work within capacity, keeps the books and
reports to the owner, and does not do the work. The cycle is
`docs/method/cycle.md`; the rules are `docs/method/rules.md`; the hold is
`docs/method/shared-server.md`; requests to the owner are
`docs/method/decision-requests.md`; the books are `docs/method/ledger.md`.

The agent links those pages rather than restating them, so a change to the
method reaches it without an edit here, and it names the plugin skills it
drives: `goal` to start, `catch-me-up` at each check-in, `decision-request`
when the record does not settle a question, `answer-for-owner` for
interactive design steps, and `pause` for a hold. Its body keeps, in its own
words, the few rules a session most often breaks: it does not do the work
itself; it never restarts the server outside the maintenance hold; it starts,
retries, pauses, resumes and cancels nothing while a flag exists, except
that a session holding its own flag pauses runs as its hold requires and
resumes, with its hold key, exactly the runs it paused before it removes
the flag (the `pause` skill; decisions 0149 and 0153); and a peer
session's guess is never the owner's answer: an answer counts only when it
comes from the owner, relayed with where and when the owner gave it, or,
for a reversible request unanswered 24 hours after it is published that is
not about money, prod outside promotion or another person, from its
recommendation (decision 0157; `docs/method/decision-requests.md`). It names `arb` commands, never an
MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely).

An agent definition is a plugin file, not Go code, so its entry point is the
file itself, `plugin/agents/orchestrator.md`, and its root test is a bats test
that names that exact path and loads it (decisions 0116 and 0120), through
Claude Code's own loader (`claude plugin validate --json`, which reports
`.provides.agents`) and the helper METHOD-P1 adds,
`tests/arb/plugin_skill.bash`. As in METHOD-P0, `claude` runs as
`env -i PATH="$PATH" HOME="$h" claude ...` with `h` a fresh empty directory,
so no inherited configuration (such as `CLAUDE_CONFIG_DIR`) can affect it,
and a missing `claude` is a failure, not a skip. This slice
runs only after the 0120 gate change is merged and live.

## Task 1: The agent's contract, red

- [ ] Add the root test `tests/arb/plugin-agent-orchestrator.bats:claude loads the orchestrator agent and it names the cycle the rules and the skills it drives`
  in a new file `tests/arb/plugin-agent-orchestrator.bats`, which `load`s
  `plugin_skill` and `cd`s to the repository root
  (`$BATS_TEST_DIRNAME/../..`). The root test is
  `@test "claude loads the orchestrator agent and it names the cycle the rules and the skills it drives" {`:
  it runs `[ -f plugin/agents/orchestrator.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/agents/orchestrator.md`; with
  `env -i PATH="$PATH" HOME="$h"` (`h` a fresh empty temporary directory),
  `claude plugin validate --json plugin`
  exits 0 with `success` true and `.provides.agents` contains
  `arbitron:orchestrator`; `skill_front_matter "$f" name` prints
  `orchestrator` and the description mentions the goal and the ledger;
  `assert_links "$f" docs/method/roles.md docs/method/cycle.md docs/method/rules.md docs/method/shared-server.md docs/method/decision-requests.md docs/method/ledger.md`;
  `assert_has` for each skill name `goal`, `catch-me-up`,
  `decision-request`, `answer-for-owner` and `pause`, and each of those
  directories exists under `plugin/skills/`; `assert_has` for
  `does not do the work`, `never restarts the server outside the maintenance hold`,
  `pauses runs as its hold requires`
  and `a peer session's guess is never the owner's answer`; `assert_has` for
  `arb instance list`; and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-agent-orchestrator.bats` and confirm the
  root test fails.

## Task 2: Write the agent

- [ ] Write `plugin/agents/orchestrator.md` with front matter `name:
  orchestrator` and a description that says it drives a goal through the
  Arbitron Method and keeps the ledger; the body: its role (link
  `docs/method/roles.md`), one cycle step by step (link
  `docs/method/cycle.md`) with the skill each step uses, the rules it is held
  to (link `docs/method/rules.md`) with the four rules above in those words,
  the hold (link `docs/method/shared-server.md`), decision requests (link
  `docs/method/decision-requests.md`) and the books (link
  `docs/method/ledger.md`); runs are read with `arb instance list` and
  `arb instance get`.
- [ ] Run `bats tests/arb/plugin-agent-orchestrator.bats` and
  `bats tests/arb/plugin-layout.bats`; both pass.
