# 0080: The release report is a file the promoting session books

- **Source:** DR-026, question 2 (answered 2A, 2026-12-14: the owner took the recommended answer on every open request)
- **Status:** Accepted
- **Applies to:** promote-prod.sh's release report

## Decision

After release, promote-prod.sh writes what it left for the owner (operator pauses, the backup reconciliation, children that ended while their parent was paused, and later the watch's duplicate findings) to `notify.md` under its promotion directory, records it in its journal and prints its path. The orchestrator that ran the promotion copies a redacted summary into the books journal, where the other sessions read it.

## Consequences

The report reaches other sessions at the speed of a bookkeeping PR. Nothing new is built, and no instance id leaves the host except through a redacted books entry.
