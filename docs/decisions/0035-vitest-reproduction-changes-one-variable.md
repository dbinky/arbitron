# 0035: A Vitest reproduction changes one variable

- **Source:** DR-012, question 1 (answered 1C, 2026-12-08)
- **Status:** Accepted
- **Supersedes:** the input-freezing and case-matching parts of [0033](0033-vitest-evidence-from-the-run.md)
- **Applies to:** ARB-fix's red and kept checks for dashboard (Vitest) roots

## Decision

Red and head may differ only in shipped code, so a flip in the root's outcome between them is caused by shipped code:

- **Red:** base..red changes only test-side files: tests, helpers, fixtures, testdata, snapshots, setup files and config. `tsc` passes, with semantic checking forced. The root runs alone three times, and each time at least one of its cases fails inside its own callback.
- **Kept:** red..head changes only shipped files, plus the generated `adapter/dashboard/dist` that the embedded-dist gate checks. The root runs alone three times, and each run exits 0 with every case passing on its first attempt.

No base run is made and no case is matched across commits. What a test reads is no longer recorded. From 0033, only these stay: the case join, a failure must come from the case's callback, and attempts are counted. Whether the test describes the reported bug stays the judge's call.

## Consequences

A fix that needs a helper or fixture change puts it in the red commit, and red must still fail. A fix that needs a Vitest config change stops as a gap. The config-phase recorder, the module-graph inputs, the static scanner, the base and alone records, donors and title rules are removed.
