# 0175: Claude doers get a DeepSeek second judge at R3

- **Source:** owner, in session, 2026-12-24
- **Status:** Accepted; in force while ARB doers run on Claude (0170)
- **Applies to:** ARB-fix's second judge at R3

## Decision

An R3 ARB-fix needs two judges from two families, neither of them the doer's. When the doer is Claude, the second judge is DeepSeek on LunaRoute; the first judge stays GPT.

**Why:** under 0170, doers run on Sonnet, so Claude can't judge them, and GPT is already the first judge. Without a third family, every R3 fix ended blocked with no PR. A DeepSeek review is slow, about 12 minutes, but only R3 fixes need one.

With DeepSeek doers, the second judge stays Sonnet, as before.
