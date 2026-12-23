# 0172: test-defect repeats can run under the race detector

- **Source:** owner, in session, 2026-12-23
- **Status:** Accepted
- **Applies to:** `@lib/arb` slice-check.sh and gates.sh repeat mode; ARB-fix test-defect plans (0066)

## Decision

A test_defect plan may set `race: true` in its front matter. Repeat mode then runs the root test's 20 base and 20 head repeats with `-race`. Without the field, nothing changes.

**Why:** a test that fails only under the race detector can't be proven in test-defect mode today. Repeat mode runs without `-race`, while the race gate's isolated reruns use it. On 2026-12-23, two test-defect runs ended "not reproduced" (20 of 20 passes) for a test that fails alone under `-race` at the same base.

**Options not taken:**
- Always mirroring the race gate would double the cost of every repeat.
- Running these fixes as ordinary ARB-fix runs would drop the rule that only the test's own file may change.

**Built as:** an ARB-plan, then an ARB-slice (plan GATES-repeat-race). It follows #316 because both touch gates.sh.
