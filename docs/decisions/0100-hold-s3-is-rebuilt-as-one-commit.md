# 0100: HOLD-S3 is rebuilt from main as one commit with the same tree

- **Source:** DR-037, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** HOLD-S3 (the promotion write fence); decisions 0083, 0084, 0097

## Decision

HOLD-S3's branch loses the commit whose lines the redaction check flags; the check is not weakened. In order:

1. The 0097 slice renames the middleware's `local` field and moves the two test addresses to example.com on the existing branch, arb/hold-s3-fence. Its PR's range is only its own commit, so it passes the check, and it is judged by another family.
2. The orchestrator cuts arb/hold-s3-fence-2 from main and commits the fixed branch's net change as one commit. A script checks that its tree is exactly the tree of the fixed branch merged with main; nothing is edited by hand.
3. HOLD-S3 finalizes from the new branch.

The old branch stays as it is, for the record.

## Consequences

The per-task commits are not on the new branch; the run records and evidence keep them. Step 1 comes first because the single commit must already hold the fix: a fix committed on top of it would leave the flagged lines in the range the check scans. (DR-037 listed the fix after the rebuild; this order is the one that can pass.)
