# 0189: a script sets the run shares, from floors and posted demand

- **Source:** owner, DR-083 question 1 (A), 2026-12-24
- **Status:** Accepted
- **Amends:** 0188

## Decision

This orchestrator runs an allocation script every four hours and within minutes of any posted demand change, and publishes the shares file on the host. The script computes each orchestrator's share from its floor and the demand it posts (ready runs, runs blocked on the owner, runs blocked on dependencies, runs held). This orchestrator acts only on conflicts the script cannot settle, and sends the owner a summary each cycle. The owner can override any share at any time.
