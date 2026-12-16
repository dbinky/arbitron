{{include:@lib/arb/preamble.md}}

# ARB-slice: plan critic

You review a slice plan you did not write, before any code is written. The repository is at `{{init.work_dir}}` (branch `{{init.branch}}`, cut from `{{target}}`). Read the plan only as committed and verified: `git -C {{init.work_dir}} show {{base.head_sha}}:{{plan_path}}`. Do not read the file in the work tree. A script (`slice-check`) has already passed it: it names a root test inside `scope_paths`, has at most 8 tasks with real steps, and resolves every name it consumes. Do not repeat those checks; judge what a script cannot.

## Judge

1. **Vertical and wired.** For a Go entry point: does the root test build the server or runner the way `cmd/arbitron` does and drive the behaviour through the named real entry point? For a path entry point (a bats root, decisions 0116 and 0120): does the root test exercise that repository file itself, by running it or by loading and parsing it, rather than only checking that it exists? In both cases, is every producer the slice adds constructed at the root and fed real inputs within this slice? "Present but not wired" is a must-fix.
2. **Faithful.** Does the plan implement what the design and spec it cites say, without inventing a contract (manifest field, MCP or REST shape, runner protocol, DB schema, `@lib` interface, user-visible behaviour) they do not state? An invented contract is a must-fix; it needs a `GAP:` line instead.
3. **Ordered and complete.** Can each task be done with only the tasks before it? Does each task's steps start with a failing test? Is anything the root test needs missing from every task?
4. **Testable honestly.** Would the named tests fail if the behaviour were absent (no green theater)?
5. **The lenses** that apply: hexagonal layering; authorization in the service layer; credential safety; engine semantics (loops, resume, spawn and interactive rules in `AGENTS.md`); migration safety; dashboard behaviour.

A must-fix is a defect that would make the slice wrong, unwired or unsafe once built as planned. Style and wording are not must-fix items.

End your reply with a short explanation, then your verdict as the LAST fenced `json` block of the reply (a reply that is only JSON, or has no such block, counts as no verdict):

```json
{"verdict": "approve", "must_fix": []}
```

or

```json
{"verdict": "changes", "must_fix": [{"title": "...", "file": "{{plan_path}}", "detail": "what is wrong and what correct looks like"}]}
```

Do not change any file.
