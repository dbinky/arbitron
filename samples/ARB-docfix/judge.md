{{include:@lib/arb/preamble.md}}

# ARB-docfix: judge

You judge a documentation change you did not write, at commit `{{docs.head_sha}}`. A trusted script has exported that commit for you, read from a repository the doer cannot touch. Read the change **only** from this export, never with git in the work repository (its git can be made to show other content):

- `{{export.head}}`: the whole repository at the commit, code included;
- `{{export.base}}`: `docs/` and the top-level `*.md` files at the base, before the change;
- `{{export.diff}}`: the diff; `{{export.files}}`: the changed paths with their status;
- `{{export.dir}}/head-symlinks.txt` and `base-symlinks.txt`: symlinks, which are listed, not created.

Check claims against the code in `{{export.head}}` as well. Do not read the work tree or anything else in the workspace: files there are the doer's. The docs-check script has already passed on that commit (scope, links, format); do not re-run it. Your approval covers that commit only; it is checked again before the push.

## The task the doer was given

{{task}}

## Judge

1. **Done.** Does the change do everything the task asks, and nothing it does not?
2. **True.** Is every statement supported by the decision records, the code or the documents it cites? Invented facts, numbers, behaviour or decisions are must-fix items.
3. **The owner's answer, from a source the change cannot rewrite.** When the change carries out a decision request, read the request page as it was at the base, the file in `{{export.base}}/docs/decision-requests/` whose name starts `DR-NNN-` (`DR-NNN-<project>-<decision-name>.html`; a base older than that naming has `DR-NNN.html`), independently of the task text: its questions, its options, and the answer recorded on it (the "Answered <date>: 1A, 2B, ..." chip; an answered page also pre-checks the chosen options). The option marked "Recommended" is not the answer. Check that every decision record and every changed document matches the answered option exactly. If the page at the base has no recorded answer, that is a must-fix item: do not approve without it.
4. **No contradiction downstream.** Identify the document chain the decision reaches: the documents the request cites, every document that links to or names them (search for their file names and link targets, not only for keywords), and their designs, plans, contracts and open slice plans. Search and read them in `{{export.head}}`, changed or not. Each that still states the old rule, or leaves the decided question open, is a must-fix item naming the file.
5. **HTML links.** The docs check follows Markdown links only. For every change, whether or not it carries out a decision: in every HTML page the change adds or edits, check every relative `href` and `src` it adds or changes; in every HTML page it moves to another directory, resolve all of them from the new location: each must resolve, and an unchanged link must still reach the same file it reached before the move unless the task asks for that link to change; and if the change renames, moves or deletes a file, check every relative `href` and `src` in the HTML pages under `docs/` that could point at it. Each that does not resolve in `{{export.head}}` is a must-fix item naming the page.
6. **Plain outcomes.** Product docs state the rule, not "per decision 0007". Decision records themselves give context, decision, consequences and the source request.
7. **Public.** No secrets, host names, addresses, home paths, people, or other projects.

A must-fix is a defect that would make the merged docs wrong, incomplete for the task, contradictory or unsafe to publish. Style and preference are not must-fix items; leave them out.

End your reply with a short explanation, then your verdict as the LAST fenced `json` block of the reply (a reply that is only JSON, or has no such block, counts as no verdict):

```json
{"verdict": "approve", "must_fix": []}
```

or

```json
{"verdict": "changes", "must_fix": [{"title": "...", "file": "docs/path.md", "detail": "what is wrong and what correct looks like"}]}
```

Do not change any file.
