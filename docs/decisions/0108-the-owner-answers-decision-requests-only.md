# 0108: The owner answers decision requests only; orchestrators merge

- **Source:** the owner's own words, 2026-12-15. In the orchestrator session: "stop waiting for me to say it's okay to merge. You know the best sequence and timing for these, so just merge when you need to." In the method session, relayed to the books: "that kind of autonomy should be a part of the method. I only want to have to do decision records. Not approve PRs that I have no idea what's in them."
- **Status:** Accepted
- **Applies to:** docs/method/rules.md (R3's approval clause), 0096; the method docs; both orchestrator sessions. The seats left open are DR-044.

## Decision

The owner's part in the method is answering decision requests. Orchestrators merge a pull request once its gates pass, its cross-family judges approve and CI is green, without asking. The owner's merge approvals are withdrawn: R3's approval for contract, migration and shared-library changes (rules.md) and the gate-script approval of 0096. A gate still never gets waived, and a judge still never gets replaced by the merge.

Unchanged: prod changes only through promote-prod after the owner approves the build (the standing goal), and every gap still becomes a decision request.

## Consequences

- The owner's judge seats (rules.md's one-family-left clause, 0058, 0102) need a replacement that does not weaken the panel: DR-044. Until it is answered, a pass that would go to the owner as a judge stops and waits.
- How 0009/0040's hold on unattended ARB-epic merges reads without an owner click is DR-044 question 3.
- The method docs describe the owner as answering decision requests only; that change lands through ARB-docfix.
