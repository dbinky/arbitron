{{include:@lib/arb/preamble.md}}

# ARB-fix, pass 1: reproduce the bug

You are the doer of an `ARB-fix` run. The repository is checked out at `{{init.work_dir}}` on branch `{{init.branch}}`. Work only there.

## The bug

{{bug}}

## The approved plan

Read the plan at `{{plan_file}}`. Its front matter names the root test(s) (`root_test: <package dir>:<TestName>`), the `entry_point` the test must drive, and the `scope_paths` you may touch.

## Your task

Write the root test(s) the plan names so that they **fail on this branch because of the bug**, and only because of it:

- The test drives the plan's `entry_point` for real and asserts the correct behaviour. It fails now because the code is wrong, not because of a compile error, a missing helper, a `t.Fatal` with no condition, or an environment problem.
- Change **only test files**: `*_test.go` files and `testdata/` directories, inside the plan's scope. Do not touch any other file. Do not fix the bug in this pass.
- If an existing test encodes the buggy behaviour, update it here too, in this same pass.
- Run the root test yourself with `go test -run '^<TestName>$' ./<dir>/` and confirm it fails for the right reason.
- Commit everything with `git -C {{init.work_dir}} commit -am` (add new files first) and the message `test: reproduce {{slug}}`. Leave no uncommitted changes.

## Feedback from the previous attempt (empty on the first pass)

{{red-check.reasons}} {{red-check.non_test_files}}

If a reason is listed, fix exactly that: `non_test_change` means you changed a non-test file; `build_not_passing` means the code or tests did not compile or vet; `root_test_not_failing` or `go_tests_not_failing` means the root test passed; `root_test_not_defined` means the root test function is not in a `_test.go` file of its own package.
