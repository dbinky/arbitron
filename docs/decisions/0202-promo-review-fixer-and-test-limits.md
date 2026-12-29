# 0202: risk-3 review fixes run on DeepSeek during the promotion window; CI and race time limits

- **Source:** DR-091, answered 1A, 2A, 3A and 4A by the owner on 2026-12-27
- **Status:** Accepted; item 4 superseded by record 0203 (120 minutes)

## Decision

1. Until the promotion window ends (record 0170), when ARB-review needs a fix on a risk-3 change, the fixer runs on the DeepSeek profile, as record 0198 does for risk-3 doers. GPT and Claude both stay eligible to judge the fixed head. Risk-1 and risk-2 reviews keep the window's Sonnet fixer. The branch is removed when the window ends.
2. The one risk-3 PR already fixed by Sonnet during review, whose only change after review is a help string, merges on GPT's approval of the fixed head once CI passes on that head.
3. CI's per-package `go test` limit rises from 30 to 60 minutes, so `cmd/arbitron` stops failing at the limit on a loaded host.
4. The gates' race runs get a 60-minute limit per package (it was 300 minutes), so a hung package fails within the hour with a goroutine dump that the doer sees.

## Consequences

Item 1 is a change to the ARB-review workflow. Items 3 and 4 change the Makefile and `@lib/arb` gates and are built by an ARB run on main. The orchestrator stops checking gates for idle shards by hand once item 4 is live.
