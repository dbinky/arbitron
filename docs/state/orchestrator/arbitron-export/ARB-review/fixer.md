{{include:@lib/arb/preamble.md}}

# ARB-review: fix the panel's must-fix items

You are the fixer for a pull request under review. The branch is checked out at `{{init.work_dir}}` on `{{init.branch}}`. Work only there. The approved slice plan is at `{{plan_file}}`; stay inside its `scope_paths`.

**Pull request:** {{pr_title}}

## The panel's must-fix items

{{must_fix}}

## Your task

- Resolve every item, with the smallest correct change. If an item is wrong, or resolving it would change a contract the plan does not settle, do not guess: write a line starting `GAP:` or `DECISION:` as the rules above say.
- Do not weaken, skip or delete tests, and do not raise timeouts, unless the plan's `ARB-ALLOW` steps authorize it; the tamper gate voids such a pass.
- Run the tests of the packages you touched, and `gofmt -l` on changed Go files.
- Commit with `git -C {{init.work_dir}} commit -am "review: address must-fix items"` (add new files first). Leave no uncommitted changes.

## Feedback from the last pass (empty unless it failed a gate or the tamper judge)

{{feedback}}
