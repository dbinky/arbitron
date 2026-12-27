# ralph-loop model roles

`workflow.json` references these bundled default roles by alias. A fresh
install seeds them, so there is no profile to create.

| alias | kind | backend | model | used by |
|-------|------|---------|-------|---------|
| coder | agent | claude-code | claude-sonnet-5-5 | baseline-tests, refine-single-1, refine-single-2, refine-paired |
| planner | agent | claude-code | claude-opus-5-5 | seed-ralph |
| judge | agent | codex | gpt-6.2-sol | critique-seed, critique-replan, assess-single-1, assess-paired, tamper-judge-codex |
| second-judge | agent | codex | gpt-6.2-sol | assess-single-2, tamper-judge-opus |
| assessor | chat | claude-cli | claude-sonnet-5-5 | refine-assess |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `coder` follows Anthropic Sonnet, `planner` follows Anthropic Opus, `judge` follows OpenAI Sol, `second-judge` follows OpenAI Sol, `assessor` follows Anthropic Sonnet. The models above are
examples of those tiers, not pins. `(inherit)` on an agent role takes the
deployment's `llm.defaultagentbackend`. The chat role `assessor` does not: with
no backend or connection of its own, it runs through `claude-cli` (the Claude Code
login) whatever the agent backend is.

## Prerequisites

Log in to Claude Code (`claude`) and Codex (`codex login`) on the server.

## The rule the lineup encodes

**The family that writes never certifies.** Every refiner is on the Anthropic
family and every approval comes from OpenAI. The two single-system reviews ask
different questions of the same area, and both approvers share the same OpenAI
family:

| lane | refines | approves |
|------|---------|----------|
| single review 1 (wiring lens) | `coder`, Anthropic | `judge`, OpenAI |
| single review 2 (failure lens) | `coder`, Anthropic | `second-judge`, OpenAI |
| paired integration seam | `coder`, Anthropic | `judge`, OpenAI |

Routing by which box is outstanding also means a withheld approval naturally
sends the same row back to the same refiner next pass, with no extra bookkeeping.

The seed from `planner` is critiqued by `judge`, on a fresh run by
`critique-seed` and on an opt-in resumed run by `critique-replan`.

The family of each role is the vendor of its `model`, not its backend (spec
§3.4): `claude-*` is Anthropic, `gpt-*` is OpenAI. The family test reads it from
the `model` column above, so there is no family column to drift.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A run started by a
  parent pipeline keeps the models it resolved at spawn time, even if a profile
  is edited while it runs.

## Tamper judges

Every pass crosses a deterministic tamper gate before its progress is scored.
When the gate finds judgeable changes (a deleted test, a skip marker, a loosened
config), a judge rules on each finding. **The judge is the opposite family to the
pass's doer**, for the same reason the approver is. `judge-pick` routes by lens:

| pass (`select-work.next_kind`) | doer | judge |
|---|---|---|
| `single_1` (wiring lens) | `coder`, Anthropic | `tamper-judge-codex` (`judge`), OpenAI |
| `single_2` (failure lens) | `coder`, Anthropic | `tamper-judge-opus` (`second-judge`), OpenAI |
| `paired` | `coder`, Anthropic | `tamper-judge-codex` (`judge`), OpenAI |

The node ids are graph identifiers only. A new lane or a doer swapped across
families must update `judge-pick` and the `judgePairings` table in
`samples/family_test.go` together.

## Tracking-file contract

The loop is a runtime contract across four files, and the scripts and templates
all assume it. `seed-ralph` must write every one of them:

| artifact | holds |
|---|---|
| `RALPH.md` | the charter plus three role blocks: `## Role: single-review-1`, `## Role: single-review-2`, `## Role: paired-review` |
| `docs/reference/focus-areas.md` | single-system reviews ONLY |
| `docs/reference/paired-reviews.md` | paired seams — a separate file |
| `docs/reference/gaps-identified.md` | gaps, with a `Won't Fix` section |

`select-work.sh`, `count-review-plan.sh`, `record-pass-commit.sh` and
`verify-ralph-seed.sh` all read that layout, and `verify-ralph-seed.sh` greps for
the three role headings by name. Collapsing the paired table back into
`focus-areas.md` validates clean and then silently skips every paired review:
`select-work` fails soft with `next_kind=none`, the router takes its default exit
and the run opens a PR having done only the singles.
