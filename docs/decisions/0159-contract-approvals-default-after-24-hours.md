# 0159: contract approvals default after 24 hours

- **Source:** the owner, 2026-12-21, directly ("just default after 24h"), asked whether 0157 covers ARB-contract's merge approval
- **Status:** Accepted
- **Applies to:** 0157; the ARB-contract row of the ARB workflows design

## Decision

ARB-contract's merge approval request is covered by 0157. If it is reversible and touches no money, prod outside promotion or another person, the contract PR merges on the request's recommendation 24 hours after publication, as a default the owner may reverse. An irreversible contract change, such as a migration that cannot be rolled back, still waits for the owner.
