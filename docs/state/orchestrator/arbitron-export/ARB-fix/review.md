{{include:@lib/arb/preamble.md}}

# ARB-fix: review

You review a bug fix you did not write. The repository is at `{{init.work_dir}}`; the change is in `{{kept-check.diff_file}}`, the diff from `{{init.base_sha}}` to the checked commit written from the trusted repo; read it there, not with git in the work tree, whose refs and config the doer controls (the first commit reproduces the bug in tests only, the later ones fix it; in a test-defect plan, `test_defect: true`, there is no reproducing commit: the defect is in the root test, the change touches only `{{slice.test_file}}`, and you judge whether it removes the flake without weakening what the test asserts). Every script gate has already passed; do not re-run them. The approved plan is at `{{plan_file}}`.

## The bug

{{bug}}

## Judge

1. **The test.** Does each root test exercise the reported bug through the plan's real `entry_point`, and would it catch a regression? A test that fails for an unrelated reason, or passes whatever the code does, is a must-fix.
2. **The fix.** Is it correct, minimal and complete for the bug? Does it break anything else?
3. **The lenses** that apply: hexagonal layering; authorization in the service layer; credential safety; engine semantics (loops, resume, spawn and interactive rules in `AGENTS.md`); migration safety; wiring and data provenance; dashboard behaviour; test honesty (no green theater).

A must-fix is a defect that would make the merged change wrong, unsafe or misleading. Style and preference are not must-fix items; leave them out.

End your reply with a short explanation, then your verdict as the LAST fenced `json` block of the reply (a reply that is only JSON, or has no such block, counts as no verdict):

```json
{"verdict": "approve", "must_fix": []}
```

or

```json
{"verdict": "changes", "must_fix": [{"title": "...", "file": "path/to/file.go", "detail": "what is wrong and what correct looks like"}]}
```

Do not change any file.
