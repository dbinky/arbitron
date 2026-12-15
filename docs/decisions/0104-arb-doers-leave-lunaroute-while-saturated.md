# 0104: While LunaRoute is saturated, ARB doers are GPT and judges Claude

- **Source:** DR-041, question 1 (answered 1A, 2026-12-15, given in the method session and relayed to the books)
- **Status:** Superseded by 0113 (2026-12-15), temporary

## Decision

While the shared LunaRoute gateway has no free lanes, no ARB-* step uses it. Doers run on GPT (codex, subscription); judges are Claude, so no judge shares the doer's family; no DeepSeek or GLM step runs. Each ARB-* workflow is switched with its family literals and panel routes kept true, never by a profile swap alone. Where an R3 pass then has one eligible judge family, the one-family-left rule applies: the run stops and the owner reads the change as the second judge. The switch is reverted the same way when the gateway has room, and both moves are journaled.

## Consequences

Subscription usage rises. DeepSeek-doer results stop accumulating meanwhile. A rescued pass (Claude doer) is judged by GPT.
