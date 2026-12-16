# 0122: LunaRoute DeepSeek steps move to GLM 5.3

- **Source:** DR-050, question 2 (answered with a note, 2026-12-15, given in the method session and relayed to the books). The owner's words: "Switch the busted Deepseek runs to GLM 5.3 on Lunaroute and see if that helps."
- **Status:** Accepted
- **Applies to:** 0113, 0117, 0118; the ARB profiles on LunaRoute

## Decision

LunaRoute-doer runs keep being dispatched (neither held nor re-routed off LunaRoute). Where an ARB step still runs DeepSeek on LunaRoute, it moves to GLM 5.3 on LunaRoute.

## Consequences

- The ARB doer profile already runs GLM 5.3 (0117), and GLM turns have failed the same way (three of four edit turns in one plan docfix, and the HOLD-S3 review's fixer), so 0119's error class is still what tells us more.
- The one ARB profile left on DeepSeek through LunaRoute is a judge, ARB-judge-deepseek. Moving it to GLM would have GLM judge work that GLM doers wrote, which the cross-family rule forbids, so it stays on DeepSeek until the owner says otherwise. Runs whose doer is not GLM (such as 0121's) use GLM in its place.
- Other projects' and generic DeepSeek profiles are not ARB's and are not changed.
