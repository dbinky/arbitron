# 0084: The reserved-domain allowance is withdrawn; test addresses use example.com

- **Source:** DR-030, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** scripts/ops/redaction-check.sh; HOLD-S3; decision 0081

## Decision

Decision [0081](0081-the-redaction-check-allows-reserved-domains-and-local-field-assignments.md) is superseded: the redaction check stays as it is on main. The same judged ARB-fix pass on HOLD-S3’s branch ([0083](0083-hold-s3-renames-its-local-field.md)) moves its two test addresses to example.com. The redaction branch is closed unmerged; its separate fix (a detector that stopped early hid the next one’s finding) goes in as its own small change.

## Consequences

No allowance a deliberate writer could use to hide text. The early-stop fix still needs its own run.
