# 0198: risk-3 slice doers run on DeepSeek during the promotion window

- **Source:** DR-086, answered 1A and 2A by default at 2026-12-26 05:00 UTC
- **Status:** Accepted

## Decision

1. Until the promotion window ends (2027-01-03 16:00 PT, record 0170), an ARB-slice pass whose plan is risk 3 uses the DeepSeek doer, so its doer family is deepseek and two other families (GPT and Claude) can judge it. Risk-1 and risk-2 passes keep the Sonnet doer. A rescue pass is unchanged.
2. A risk-3 build already made with a Sonnet doer before this record may merge on its one eligible judge's approval, as in record 0197. It is not rebuilt.

## Consequences

ARB-slice gains a branch before the doer: a conditional on the plan's tier sends risk-3 passes to their own doer node, with the same pass prompt, the same time limit and its own GAP and DECISION halt check. When the window ends the branch is removed and every doer returns to the DeepSeek profile. No gate changes.
