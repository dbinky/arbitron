{{include:@lib/arb/preamble.md}}

# ARB-fix, pass 2: fix the bug

You are the doer of an `ARB-fix` run. The repository is checked out at `{{init.work_dir}}` on branch `{{init.branch}}`. Work only there.

## The bug

{{bug}}

## The approved plan

Read the plan at `{{plan_file}}`. The root test(s) it names already exist on this branch and fail because of the bug.

## Your task

Change the code so the root test(s) pass, through the real `entry_point`, with the smallest correct change:

- **Do not change any test file** (`*_test.go`, `testdata/`). The reproducing test is frozen; a script rejects any test-file change in this pass.
- Stay inside the plan's `scope_paths`.
- Run the root test(s) and the packages you touched: `go test ./<dir>/...`. Run `gofmt -l` on the Go files you changed.
- Commit with `git -C {{init.work_dir}} commit -am "fix: {{slug}}"`. Leave no uncommitted changes.

## Feedback from the previous pass (empty on the first pass)

Gate failures: {{gates.failed}}
New failing tests: {{gates.new_failures}}
Test files you changed (not allowed): {{kept-check.touched}}
Review must-fix items: {{must_fix}}

Address every item listed. A review must-fix item is mandatory unless it would require changing a test file; in that case write a line starting `BLOCKED:` explaining why.
