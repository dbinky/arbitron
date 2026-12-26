# 0170: the 2x usage window runs ARB doers on Sonnet 5.6 low

- **Source:** owner, in session, 2026-12-23
- **Status:** Accepted; temporary, ends 2027-01-03 16:00 PT
- **Applies to:** ARB-fix, ARB-docfix, ARB-slice, ARB-review (new runs only)

## Decision

While Anthropic's 2x usage window lasts (until 2027-01-03 16:00 PT), new ARB runs use Sonnet 5.6 at low effort for the doer and fixer roles that normally run DeepSeek on LunaRoute. The owner measured Sonnet 5.6 low as better than medium on both success and cost.

- **The family label moves with the doer** (deepseek becomes claude), so the opposite-family rule holds: GPT judges Sonnet work, and ARB-fix skips its Sonnet second judge for a Claude doer.
- **Rescues run on Opus 5.6 medium,** so a rescue is still a step up.
- **The switch is in the workflows, not the profiles.** A run keeps the manifest it started with, so runs from before the switch finish on DeepSeek and no run mixes the two.
- **Never repoint a profile's model under live runs.** Each run pins its model at start, so a pinned node fails instantly ("pinned model is incompatible with live route"). This happened once, on 2026-12-23, and was reverted.
- **A timer switches the workflows back** at the end of the window. An early switch back is a one-command toggle if the usage bar fills too fast.

LunaRoute-first (0113) resumes when the window ends.
