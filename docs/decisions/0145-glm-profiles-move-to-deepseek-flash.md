# 0145: profiles that used GLM 5.3 move to DeepSeek 4.1 Flash

- **Source:** the owner, directly, 2026-12-17
- **Status:** Accepted
- **Applies to:** 0122; the LunaRoute doer profiles

## Decision

Every profile pinned to GLM 5.3 on LunaRoute now uses DeepSeek 4.1 Flash, with its backend and effort unchanged, from 2026-12-17 onward. Running nodes are not restarted; a node started before the change finishes on GLM.

## Consequences

- ARB doers on LunaRoute are DeepSeek; ARB-slice and ARB-docfix record their doer family as deepseek, and ARB-review's panel already excludes DeepSeek for a DeepSeek author.
- DeepSeek never judges DeepSeek still holds for ARB: no ARB judge seat uses a DeepSeek profile when the doer is DeepSeek.
