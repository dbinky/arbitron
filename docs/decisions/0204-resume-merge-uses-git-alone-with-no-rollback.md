# 0204: the resume merge is computed inside git, with no rollback code

- **Source:** DR-093, answered 1A by the owner on 2026-12-29
- **Status:** Accepted

## Decision

The record 0201 slice is revised a third time. When init resumes a work branch:

1. It refuses to merge into a work tree with uncommitted or untracked changes; it halts with a decision request.
2. It computes the merge entirely inside git, outside the work tree (`git merge-tree` writing a new commit), under the neutral setup from the previous revision.
3. Only when that merge is clean does it move the branch to the new commit and check it out. A conflict leaves the branch and work tree untouched, and halts with a decision request.

The hand-written backup and rollback code in `init.sh`, and its tests, are deleted. Nothing needs restoring because nothing is changed until git has decided.

## Consequences

The slice gets one more plan revision, build and review. The review's earlier findings about rollback (symbolic links, failed removals, partial ref updates) no longer apply, because the code they were about is gone. Until the slice lands, resumed branches are caught up by hand, and the journal says so.
