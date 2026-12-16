# 0054: ARB-slice's doer is GLM

- **Source:** the owner, 2026-12-09, after a third DeepSeek doer failure on ARB-slice that day (HOLD-S3 task 4, a turn failure after the limit was raised to two hours)
- **Status:** Accepted
- **Applies to:** ARB-slice (live manifest and export)

## Decision

ARB-slice's default doer is `glm-5.3` on the pi backend (profile `ARB-LR-doer-glm`, effort max), replacing DeepSeek. The doer family recorded for the tamper judge is `glm`. The rescue doer (Sonnet), the plan critic and the tamper judge (GPT) are unchanged. ARB-review keeps excluding DeepSeek as an author family, since branches already carry DeepSeek commits; no GLM judge exists.

## Consequences

Every ARB-slice pass is still judged by another family. The `ARB-LR-doer` (DeepSeek) profile stays for any other use.
