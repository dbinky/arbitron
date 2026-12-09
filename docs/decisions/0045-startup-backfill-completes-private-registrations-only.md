# 0045: The startup backfill completes private registrations only

- **Source:** DR-010, question 1 (answered 1A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** HOLD-S3-fence, task 4

## Decision

At the first clear start after a hold, the backfill completes a registration (a workflow whose name already has a registry row, with no id in its manifest) only in the private scope: it writes the registered id into that manifest. A shared manifest in that state stays as it is, as it does today; it still resolves by its registry row. First-time registration of an unregistered workflow is unchanged in both scopes.

## Consequences

One condition in the backfill. The plan's task 4 text is amended to match, and no existing test changes. The halted HOLD-S3-fence run resumes at task 4.
