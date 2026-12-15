# 0073: An upgrade offers only the legacy defaults it lacks

- **Source:** DR-025, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** the bundled default profile list on an upgraded database (decisions 0068, 0071); METHOD-S1

## Decision

On upgrade, a legacy default alias (`default-chat`, `default-agent`, `assessor`, `interviewer`, `planner`, `reviewer`, `coder`) counts as already offered only when a profile with that alias exists. It is recorded as offered and never overwritten. A missing legacy alias is offered once, at the first boot of the release that brings the bundled list, and recorded then. The existing one-time seed marker (migration 034) is not taken as proof that any alias was offered.

## Consequences

Every upgraded install ends up with the full default set. A default the user deleted before upgrading comes back once; deleting it again is permanent, under decision 0071. After release, each install's per-alias record is durable, so the rule cannot be revised for installs that have already booted it. METHOD-S1's upgrade contract, its migration test and upgrade subtest, and the install docs follow this rule.
