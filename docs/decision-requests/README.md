# Decision requests

A decision request (DR) asks the owner a question the docs don't answer. Each
is one self-contained HTML page here, named
`DR-<nnn>-<project>-<decision-name>.html`: the three-digit number, the
project (`arbitron`), and a short kebab-case name for the decision, for
example `DR-023-arbitron-default-profiles.html`. A bare number says nothing
about the page, so every page carries its name. That file is the source:
the private artifact used for answering is published from it, after the
redaction check, and the page stays here, public, once merged.
[`index.html`](index.html) lists them all.

## The page

Start from [`_template.html`](_template.html). Every page has:

- **A header** with the Arbitron mark, the DR number, the title, and status
  chips: open or answered (with the answer and links to its records), when it
  was opened, where the gap was found, whether it is reversible, and what it
  blocks.
- **A summary**: the decision, the recommendation, and what happens if no
  answer comes. For a reversible request, that is the time its default takes
  effect (24 hours after publication) and the options it takes; an
  irreversible request, or one about money, prod outside promotion or another
  person, says it
  waits for the owner.
- **Background**, only as much as the choice needs, linking the evidence.
- **One card per question**: the question, why it matters, and its options as
  selectable cards (letter, name, what happens, cost, reversibility). The
  recommended option is badged and preselected. Each card also has an
  optional note field.
- **Other, last on every question**: after the real options comes one more,
  *Other: see note*, with the next letter (C after A and B). It means none of
  the above; the question's note says what to do instead, and the page will
  not copy the answer until that note is filled in.
- **The answer panel**: a live answer line, an optional note on the whole
  request, and a copy button.

An answered page preselects the answer given, not the recommendation.

## The answer line

The line is what the owner pastes back, and the page builds it as options
are picked and notes typed:

```text
Answers to DR-002: 1A, 2B, 3A
Note 2: keep the old path for one release
Note: ask again after Phase 4
```

The first line is the contract (design §12): `Answers to DR-NNN:` (the number
only, never the file name) then
`<question><letter>` pairs, comma-separated, in question order. Note lines
follow only when a note was typed. An Other answer is its letter plus its note:

```text
Answers to DR-040: 1C, 2A
Note 1: neither; keep the current behaviour and log it
```

The record for an Other answer states the owner's note as the decision.

## Style

Polyglot Intelligence: bright pastels on black, from the logo's four colours.
Each question takes the next colour in turn (violet, sky, mint, amber).
Type is Space Grotesk for display, Inter for text and JetBrains Mono for the
answer line. Pages work without the web fonts, need no other assets, and
use no external scripts.

## Rules

- Public: every page passes `scripts/ops/redaction-check.sh`, so it holds no
  secrets, hosts, addresses, home paths, other people or other projects.
- Closing a DR takes a decision record per question in `docs/decisions/` and
  every affected document updated to state the outcome. The page then gets
  its answered chip, and the index its new state.
