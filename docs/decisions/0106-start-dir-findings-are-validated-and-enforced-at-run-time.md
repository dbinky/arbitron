# 0106: Start-directory findings are reported by validation and enforced at run time

- **Source:** DR-042, question 2 (answered 2A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** decision 0105; JUDGE-S1, JUDGE-S2

## Decision

workflow_validate (and the dashboard's validation) reports both findings of 0105; saves behave as today. JUDGE-S2 checks the value again at run time and fails the node before any agent starts. JUDGE-S1's root test goes through the composed server's workflow_validate tool.

## Consequences

A workflow with a bad start directory can be saved; it fails when that node runs.
