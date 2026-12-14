# 0040: The trusted path runs as a separate OS user

- **Source:** DR-006, question 2 (answered 2A, 2026-12-09)
- **Status:** Accepted
- **Applies to:** `finalize-pr.sh`, the dispatcher's merge and PR edits; the prod host

## Decision

A new local user holds the trusted path's GitHub token. ARB's trusted scripts (finalize-pr, the dispatcher's merge and its PR edits) run as that user through one narrow sudo rule. ARB doers run with their GitHub configuration pointed at an empty directory and no token in their environment.

## Consequences

- A host change on prod (one user, one sudo rule), applied through promotion.
- Which credential that user holds is DR-006 question 3. Until the split lands, every ARB-epic merge waits for the owner, as 0009 requires.
