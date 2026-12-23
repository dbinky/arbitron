# 0167: bundled ralph and legacy lanes run on two families

- **Source:** DR-077, question 1 (answered 1A, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** the bundled ralph-loop and legacy-feature-pipeline samples; the METHOD-S3 slice

## Decision

In the bundled copies, every lane is an Anthropic doer judged on OpenAI: the doer is `coder` and the approvers are `judge` and `second-judge`. The vendor rotation and the planner/implementer family split are dropped from the bundled copies. The progress assessors keep their bookkeeping role, and the replan critic stays on OpenAI, opposite the bundled planner. Prompts and PROFILES.md say so. Both samples run on a fresh two-family install. No judge runs on the family of the work it judges. Copies already installed are unchanged.
