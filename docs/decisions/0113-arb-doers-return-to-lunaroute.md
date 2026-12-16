# 0113: ARB doers return to LunaRoute (supersedes 0104)

- **Source:** the owner's own words, 2026-12-15, given in the method session and relayed to the books: "Wait, I must have misunderstood what you were asking me, because I *definitely* want toil done on LunaRoute. I'm sorry. We're doing fine with our gpt tokens right now, but I still want to do as much as possible with LR."
- **Status:** Accepted
- **Supersedes:** 0104 (DR-041)

## Decision

The live ARB-docfix, ARB-fix, ARB-review and ARB-slice return to their routing before 0104: LunaRoute doers (DeepSeek, GLM), Claude and GPT judges, rescue enabled. The 120-minute Go test limit and doubled gate timeouts made during 0104 stay. Runs already in flight finish on the snapshot they started with.

## Consequences

- LunaRoute lanes are again the throughput limit, so a saturated lane fails a doer; the orchestrator retries within the existing rules and raises a decision request if the same failure repeats.
- The ARB run cap and slot split stay with the orchestrator inside the owner's cap (DR-046 question 2 is still open).
- Future work, not to be built now, recorded in the owner's words: "better handling of lunaroute lane error retries and ... model fail over. So a node configured to do GLM on LR can fail N times and then get picked up by deepseek on LR. And then that could fail X times and get picked up by sonnet. Make profiles more robust. However - future functionality, let's not worry about that now." It is the next update to arbitron and remote runners after the current goals.
