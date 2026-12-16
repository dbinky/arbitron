# 0117: ARB-LR-doer runs GLM on LunaRoute until DeepSeek flash passes an ARB-smoke

- **Source:** DR-048, question 1 (answered 1A, 2026-12-15, given in the method session as "take defaults on all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** the ARB-LR-doer profile (ARB-docfix's doer and ARB-review's fixer); record 0113

## Decision

ARB-LR-doer's model is glm-5.3, the ARB-slice doer's model, on LunaRoute through pi. ARB-docfix records the doer family as glm. The orchestrator moves it back to deepseek-4.1-flash after one passing ARB-smoke on that model, and journals it.

## Consequences

GLM carries both doer loads, so its lanes saturate sooner. ARB-review's panel logic still labels its fixer deepseek, so a DeepSeek judge sits out that fixer's work: stricter, never weaker.
