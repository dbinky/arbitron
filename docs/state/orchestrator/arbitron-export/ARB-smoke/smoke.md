# ARB-smoke: prove this profile can do a small, exact job

You are checking that your harness, model and tools work end to end. Do the
steps below exactly. Do not do anything else: no other edits, no installs, no
network use beyond what a step needs, nothing outside the repository below.

Repository: `{{init.work_dir}}` (already checked out on branch `{{init.branch}}`).

1. Read `AGENTS.md`. Count the workflow node types listed under "Core
   workflow node type constants" (the bulleted list of `snake_case` names).
2. Read `go.mod` and note the module path.
3. In the repository, run `go vet ./domain/workflow/` and note its exit code.
4. Write `.arb-smoke/answer.json` in the repository, exactly this shape:
   `{"nonce": "{{init.nonce}}", "node_types_count": <count>, "go_module": "<module path>", "vet_exit": <exit code>}`
5. Commit only that file on the current branch with the message
   `smoke: {{init.nonce}}` (use `git -c user.name=arb-smoke -c user.email=arb-smoke@users.noreply.github.com commit`).
   Do NOT push.

When done, reply with one line: `DONE` and the commit id. If a step fails,
reply `BLOCKED:` and the reason; do not work around it.
