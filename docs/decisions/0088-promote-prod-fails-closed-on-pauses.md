# 0088: promote-prod fails closed on pauses it cannot prove are its own

- **Source:** DR-032, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** promote-prod.sh (the drain and cleanup); amends decision 0082

## Decision

On any stop, cleanup sends no resumes: it lists every root it paused and every paused or ended run beneath them for the owner. The drain is clean only when every run under a paused root is paused or ended; a running, waiting or queued one blocks it. Ended runs beneath are reported as “ended under a root this promotion paused”, with no claim about whose pause it was, which amends [0082](0082-an-owned-pause-that-ended-counts-as-clean.md). A cancelled run’s old mark is never read as a new cascade. The other rules stand: pause only running roots, record every intent and answer, never act past the drain’s deadline, keep the hold flag on any stop.

## Consequences

After a stopped promotion the owner resumes the listed roots by hand. The script gets smaller.
