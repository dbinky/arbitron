# Pruning pilot 01: `tests/arb/epic-plans.bats`

**Status: stage 1 done (9b). The new suite, the merges and the faults are written.
Every test in the batch still exists. Still to come: the evidence runs
(`shell-prune.sh check` and `faults`), then the commit that removes the batch.**

Rules: decisions [0211](../../../decisions/0211-tests-are-pruned-only-on-evidence.md) and
[0212](../../../decisions/0212-one-test-per-distinct-behavior.md), and
Part B of [the design](../../../designs/2026-12-31-test-suite-size-and-frequency.md).
Test numbers below are positions in the suite of 91 tests, before the new tests were
added (commit `6ae9d994`).

| `epic-plans.bats` | Tests | Runs of `epic-plans.sh`, recorded |
|---|---|---|
| Before | 91 | 245 |
| Added: merges A, B and J, and five tests of full runs | 8 | 32 |
| In the batch (`remove.txt`) | 29 | 137 |
| To remove in the end: the batch without 7 and 38 | 27 | 130 |
| After the removal | 72 | 147 |
| After the removal, if 18 stays too | 73 | 154 |

`plan-strict.bats` is new: 10 tests, 139 cases. 29 protected tests are left out of
the batch.

**Test 7 stays.** It is in `remove.txt` for the evidence runs only; the removal commit
leaves it out. It is the only test where a round follows a round that passed as a
whole, so it checks something distinct.

**Test 38 stays too.** It touches a protected category: one of its cases
repeats `scope_paths` with `.github/` added, so it is about what a slice may write.
Like 7, it is in `remove.txt` for the evidence runs only, and the removal commit leaves it out. The same
case is in `plan-strict.bats` ("scope_paths twice").

**Test 18 may be protected.** One of the bodies in "a malformed index is a reject" is a
path escape (`"../S01"`), so it can be read as a security test. Merge B holds the same
body with the same assertions. The owner is asked about 18 by name; it stays in
`remove.txt` for the evidence runs.

## What this says about the suite

- There is little plain duplication. Tests that look like copies usually differ
  in data that a small fault can tell apart (see "Looked like duplicates").
- The cost is inside the tests. The 91 tests run
  `epic-plans.sh` 245 times. In about 110 of those runs the plan is refused
  by `plan-strict.pl`, which could be driven directly. Test 49 alone makes 35
  runs and took 50 s in one run on a busy machine. Ten direct runs of
  `plan-strict.pl` took 0.7 s in total.
- So merging saves only the fixture setup of each merged test. Moving the parser
  cases down a level saves far more, so the owner chose that (plan, Task 9b).

## Groups

| Behavior checked | Tests | Count |
|---|---|---|
| The result, its record and the bytes checked | 1, 2, 5, 35 | 4 |
| Several rounds in one run | 7, 8 | 2 |
| Halts and what they block | 10, 11, 12, 41 | 4 |
| The work tree, the plans directory and the index agree | 6, 9, 13–17, 30, 31, 36, 37 | 11 |
| What `index.json` may hold | 18–21 | 4 |
| Crafted trees and path lookup | 22–29 | 8 |
| Limits on size and work | 32–34, 39, 40, 42–47, 50, 58 | 13 |
| Front matter and encoding are read exactly | 38, 54–56 | 4 |
| The Markdown allowed in a plan's body | 48, 49, 51–53 | 5 |
| Names, producers and `slice-check`'s own violations | 3, 4, 59–64 | 8 |
| The dependency graph | 65, 66 | 2 |
| What a slice's scope may cover | 57, 67–74, 80, 88 | 11 |
| The contract flag | 75–79 | 5 |
| Attempt slugs and branches | 81–84 | 4 |
| Arguments and trusted input | 85–87, 89–91 | 6 |

## What moved to `plan-strict.bats`

The parser's cases now run `plan-strict.pl` directly. All 109 plans that the 20
tests below build are built there too, byte for byte once S01's own fields are
replaced by S02's (compared by script). One, `contract: maybe`, was in both 76 and
77 and is kept once.

Each refusal checks the exact rule and part of the detail, so a case cannot pass
because something else refused its plan. Each accepted plan checks every field read.

| New test in `plan-strict.bats` | Old tests | Cases refused | Accepted |
|---|---|---|---|
| a good plan is read whole: every field, exactly | none; this suite's root test | 0 | 3 |
| front matter is read exactly or refused | 38, 54, and the unknown key of 39 | 26 | 1 |
| every field, and the front matter as a whole, is bounded | the rest of 39, 46, 58 | 15 | 3 |
| contract is bare true or false, once; anything else breaks the contract rule | 76, 77, 78 | 10 | 0 |
| a plan that is not clean UTF-8 is refused, saying which | 55, 56, and a new NUL case | 4 | 0 |
| too many task headings, checkboxes or halt lines are refused | 40, 43 | 4 | 3 |
| a step or halt line that is too long, or too much step text, is refused | 41 (first half), 45, 50 | 5 | 4 |
| a task or step inside a fence is refused, and a fence closes only as Markdown closes it | 51, 52 | 8 | 2 |
| a checkbox is exactly [ ], [x] or [n/a]; a bracket that is no link is refused | 53 | 9 | 1 |
| a step that Markdown could hide or read otherwise is refused | 48, 49 | 39 | 2 |

**A gap this closed.** The over-long values of 39 and 58 were meant to check the limit
of each field, but they are so long that the 16 KiB limit on the front matter refuses them
first. Those cases are kept, with their real reason. New cases, each one over a
field's limit, check the field limits.

Two more kinds of case are new: a value exactly at each limit is accepted, and the
refusals no old test reached (no slice id, `root_test` or `scope_paths`; an unclosed
list; a list with too many items; a stray line; no opening or closing `---`; a NUL
byte). No full run of `epic-plans.sh` has ever sent a NUL byte, before this batch or
now; `slice-check.bats` and `plan-progress.bats` test the later guards against one.

## What stays in full runs

The old tests also proved things about `epic-plans.sh`. Five new tests in
`epic-plans.bats` keep them:

| New test | Keeps |
|---|---|
| plans the strict reader refuses are each reported, and slice-check runs on none | From all 20: exit 0, `reject`, and a slice, rule and detail for each refusal; good plans beside them do not save the epic; no evidence is written (39, 40, 41, 45, 46). One plan is exactly 2 MiB, the largest allowed, and is refused only for its last line, number 30,016 and over 1.7 MB long (39, 40, 41, 45, 58). Another has 300 KB of front matter (39, 46, 58). Corrected in the same run, the plans pass (41, 48, 49, 52, 53, 54) |
| a plan refused only for its contract rejects the epic by that rule alone | 76, 77 and 78: no `format` refusal beside it |
| the strict reader gets the bytes of every plan as committed | 13 plans, each refused only for the bytes of one line: control characters (38, 49, 54), a no-break space and quotes (54, 76), bad UTF-8 and a noncharacter (55, 56), leading spaces (48) and a backslash (49). Each was seen to pass when those bytes were changed on the way |
| plans in every form the strict reader allows pass slice-check, read the same | The passing plans of 48, 49, 51, 52, 53 and 54, as six slices of one epic. `slice-check.sh` has its own reader, so the parser's answer alone does not settle these |
| a halt line of 455 characters halts, its text cut to 300 | The second half of 41, unchanged |

That the parser reads the committed bytes and not the work tree is proved by 35, a
protected test: its checkout has carriage returns, which the parser refuses.

These candidates stay as they are: 42, 44 and 47 (limits `epic-plans.sh` applies
itself), 75 and 79 (the contract flag in the result), and 57 and 73 (protected).

## What the full runs are given, compared

Three reviews each found a property of the old inputs that no staying full run had. So
all 277 runs of the suite (the 91 old tests and the 8 new ones) were recorded: every
plan and index at HEAD, the arguments and the result. A script then compared what the
27 tests to be removed give `epic-plans.sh` with what the 72 staying ones give it:

- for plans the reader accepts, plans it refuses, and plans it never gets to: bytes,
  lines, longest and last line, front matter bytes, non-ASCII bytes, counts of tasks,
  checkboxes and halts, each control and non-ASCII character, and each kind of markup;
- number of plans, bytes of the index and of all plans, file modes and names;
- which plan is refused (first, last, between; alone or with others) and by which rule;
- rounds in a run, each pair of results that follow each other, each violation's text.

The comparison led to the 300 KB of front matter and to most of the bytes in the last
test above. This is all that only a removed test still reaches:

| Only in a removed test | Why no full run keeps it |
|---|---|
| Refused plans with 40 tasks, 602 checkboxes or 40 halt lines (40), 36,000 non-ASCII bytes (50), an em space (43) | Only the reader counts these, and `plan-strict.bats` has the same plans. `epic-plans.sh` passes the file on and reads only the answer. 42 stays and sends 14 plans with 32 halt lines and 37,760 non-ASCII bytes each through the reader |
| Refused plans of 270 bytes, with 14 lines or a 3-byte last line (49) | Nothing has a lower limit. Accepted plans in staying runs are almost as small: 280 bytes, 15 lines, a 3-byte last line |
| Headings, fences, tables, HTML, quotes, `+` bullets and other markup in a refused plan (48, 49, 52) | Same as the first row. The staying run of every allowed form sends fences, links, quotes and lists in accepted plans |
| 22 of the reader's details (40, 41, 43, 45, 48-50, 52, 54, 76) | `epic-plans.sh` copies the detail without reading it. Staying runs send others, the longest one, with its quotes and brackets, among them |
| The last plan alone refused, for its contract (54) | 38 stays and has the last plan alone, for `format`; the contract test has the first alone. The rule and the position are read by the same two `jq` lines, which treat every plan alike |
| A `contract` result after a `contract` or `format` one, `format` after `contract`, a pass after `format` alone (41, 48, 49, 52-54, 76-78) | A round keeps nothing of the one before but its record and snapshot. That a refused run can pass is kept, after both rules at once |
| 35 rounds in one run (49) | The index table has 18, and 83 has seven that reach `slice-check.sh`. Nothing counts rounds |

Were 38 removed too, no staying run would have the last plan alone refused. That is
another reason to keep it.

## Test 7, first proposed for removal, stays

**7, "a later correction round in the same run re-checks unchanged plans".** It
checks a commit, adds a plan, and checks again in the same run; both rounds must
pass.

- *Only it does this:* no other test runs a round after one that passed as a whole; the
  rounds before a pass in J, 72 and 83 are all rejects. So **it stays**.
- *What others also check:* merge J's last round corrects S02, adds S03 to the index,
  leaves S01 unchanged after S01 already passed, and must pass. 72 does the same with
  S02 unchanged, including its dependency snapshot. 83 runs seven rounds on one commit.
  That is why its seven patches are caught by other tests too.

## Faults

81 patches, each one small mistake. Every one applies, passes a syntax check of the
patched script, and was tried in a throwaway clone against a few tests only. Every
test named below was seen to fail; unpatched, they all pass. (For test 7's patches,
1, 8, 72 and 83 were seen to fail when the batch was chosen, before the new tests
were written.) The full runs of `faults` will show the rest.

The batch tests named for each patch come from those trial runs of single tests. They are
not in the output of `faults`, which reports only the kept tests that caught a patch.

### Test 7

| Patch in `faults/` | Guard or exit path broken | Kept tests that caught it |
|---|---|---|
| `snapshot-path-changes-every-round` | the snapshot path is stable for a run | J, 72 |
| `old-snapshot-not-cleared` | the last round's snapshot is deleted | 72, 83 |
| `same-plan-at-same-path-conflicts` | recorded bytes conflict only at another path | J, 72, 83 |
| `recorded-copy-check-inverted` | a recorded copy must still match its hash | J, 72, 83 |
| `head-fetched-only-once-per-run` | every round fetches the new HEAD | J, 8, 72 |
| `no-violations-still-rejects` | no violations means a pass | J, 8, 72 |
| `result-exits-1` | a printed result exits 0 | J, 1, 83 |

The first five are the guards that matter only from the second round on. The last
two are the ordinary pass exit. Test 7 also passes through the first-round guards
(index, clean tree, ids, work limits) as every passing test does; it adds
nothing there, so they have no patch.

### The parser

New tests are named in short; all are in `plan-strict.bats`.

| Patch in `faults/` | What must hold, and does not | Batch tests that caught it | New tests that caught it |
|---|---|---|---|
| `strict-cr-breaks-contract` | a carriage return is refused by the rule `format` | 38 | front matter |
| `strict-noncharacter-diagnostics-swapped` | a noncharacter and a bad byte are told apart | 55 | UTF-8 |
| `strict-malformed-utf8-replaced` | bad UTF-8 is refused, not replaced | 55, 56 | UTF-8 |
| `strict-front-matter-unbounded` | the front matter is at most 16 KiB | 46 | bounds |
| `strict-c1-controls-allowed` | C1 controls are control characters | 54 | front matter |
| `strict-empty-block-item-skipped` | an empty block list item is refused | 54 | front matter |
| `strict-empty-slot-skipped` | an empty slot is refused | 54 | front matter |
| `strict-unknown-key-ignored` | an unknown key is refused | 39, 77 | front matter; contract |
| `strict-repeated-key-overwrites` | a repeated key is refused | 38, 76 | front matter; contract |
| `strict-repeated-contract-is-format` | a repeated contract breaks the rule `contract` | 76 | contract |
| `strict-contract-list-read-as-list` | a contract list is refused before it is read as a list | 78 | contract |
| `strict-contract-trims-any-space` | only spaces are trimmed | 54 | front matter |
| `strict-bad-contract-is-format` | a bad contract value breaks the rule `contract` | 76, 77, 78 | front matter; contract |
| `strict-list-read-as-its-first-item` | a single value may not be a list | 38 | front matter |
| `strict-name-may-start-with-a-dot` | a name does not start with a dot | 54 | front matter |
| `strict-name-of-many-parts` | a name has at most two parts | 54 | front matter |
| `strict-320-tasks` | at most 32 tasks | 40 | counts |
| `strict-5000-checkboxes` | at most 500 checkboxes | 40 | counts |
| `strict-320-halts` | at most 32 halt lines | 40, 43 | counts |
| `strict-halts-after-ascii-space-only` | halt lines after Unicode spaces count | 43 | counts |
| `strict-halt-line-unbounded` | a halt line has at most 500 characters | 41 | text length |
| `strict-step-line-unbounded` | a step line has at most 500 characters | 45 | text length |
| `strict-step-text-unbounded` | at most 32 KiB of step lines | 45, 50 | text length |
| `strict-step-text-counted-in-characters` | that limit is in bytes | 50 | text length |
| `strict-fence-not-closed-before-a-tab` | a tab may follow a closing fence | 51 | fences |
| `strict-fence-closed-by-fewer` | a closing fence is as long as the opening one | 52 | fences |
| `strict-fenced-heading-allowed` | no heading in a fence | 52 | fences |
| `strict-fenced-step-allowed` | no checkbox in a fence | 52 | fences |
| `strict-indented-fence-line-in-fence-allowed` | no indented fence line in a fence | 49 | hidden steps |
| `strict-html-allowed` | no line that opens HTML | 48 | hidden steps |
| `strict-html-comment-breaks-contract` | an HTML comment is refused by the rule `format` | 52 | fences |
| `strict-indented-code-allowed` | no indented code | 48 | fences; hidden steps |
| `strict-setext-underline-allowed` | no Setext underline of `=` | 49 | hidden steps |
| `strict-table-allowed` | no table delimiter row | 49 | hidden steps |
| `strict-nested-heading-allowed` | no heading after a marker | 49 | hidden steps |
| `strict-nested-fence-allowed` | no fence after a marker | 48, 49 | hidden steps |
| `strict-stray-backticks-allowed` | no backtick line that is not a fence | 49 | hidden steps |
| `strict-empty-heading-allowed` | no empty heading | 49 | hidden steps |
| `strict-empty-list-item-allowed` | no empty list item | 49 | hidden steps |
| `strict-box-in-any-case` | a box is lower case | 53 | checkboxes |
| `strict-link-need-not-close` | a link is complete | 53 | checkboxes; hidden steps |
| `strict-link-text-may-hold-html` | no angle bracket in link text | 49 | hidden steps |

### The wiring, and merges A, B and J

All in `epic-plans.bats`.

| Patch in `faults/` | What must hold, and does not | Batch tests that caught it | New tests that caught it |
|---|---|---|---|
| `refusal-ignored-beside-a-good-plan` | one refusal rejects the epic | 38, 40 | refusals reported; contract alone |
| `last-refusal-ignored` | the last plan in the index is checked like the others | 38 | refusals reported |
| `refusal-always-format` | the parser's rule is reported | 78 | refusals reported; contract alone |
| `refusal-detail-lost` | the parser's detail is reported | 55 | refusals reported |
| `refusal-without-its-slice` | the refused slice is named | 38 | refusals reported |
| `refusal-exits-1` | a refusal is routed, exit 0 | 58 | refusals reported; contract alone |
| `refusal-reported-after-slice-check` | `slice-check.sh` does not run after a refusal | 39, 40 | refusals reported; contract alone |
| `plan-size-limit-64-kib` | a plan up to 2 MiB reaches the reader | 39, 41, 45 | refusals reported |
| `plan-text-passed-as-an-argument` | a large plan is never a command argument | 39, 45, 58 | refusals reported |
| `carriage-returns-stripped-before-the-reader` | the reader gets the committed bytes | 38 | bytes as committed |
| `bad-utf8-dropped-before-the-reader` | the same | 55, 56 | bytes as committed |
| `noncharacters-stripped-before-the-reader` | the same | 55 | bytes as committed |
| `control-characters-stripped-before-the-reader` | the same | 54 | bytes as committed |
| `tabs-expanded-before-the-reader` | the same | 49 | bytes as committed |
| `no-break-spaces-made-plain-before-the-reader` | the same | 54 | bytes as committed |
| `lines-copied-by-the-shell-before-the-reader` | the same: leading spaces and backslashes | 48 | bytes as committed |
| `plan-size-limit-1400000` | a plan up to 2 MiB reaches the reader | 45 | refusals reported |
| `last-line-passed-as-an-argument` | a long line is never a command argument | 45 | refusals reported |
| `front-matter-passed-as-an-argument` | nor is long front matter | 39, 58 | refusals reported |
| `contract-refusal-alone-ignored` | a contract refusal needs no other beside it | 78 | contract alone |
| `refusal-sticks-for-the-run` | a refused run can be corrected | 53 | refusals reported |
| `reader-sees-only-400-lines` | the reader sees every line | 40 | refusals reported |
| `slice-check-link-read-as-box` | `slice-check.sh` does not read a link as a checkbox | 49 | every allowed form |
| `slice-check-block-list-not-read` | `slice-check.sh` reads block lists | 54 | every allowed form |
| `halt-text-not-cut` | halt text is cut to 300 characters | 41 | halt line of 455 |
| `index-and-plans-not-compared` | the index lists exactly the plan files | 14, 15 | A |
| `other-files-ignored` | nothing else is in the directory | 16 | A |
| `missing-index-not-refused` | there is an index | 36 | A |
| `index-grammar-not-enforced` | the index text has the exact grammar | 19 | B |
| `index-epic-not-compared` | the index names this epic | 18 | B |
| `every-plan-is-a-dependency` | `slice-check.sh` sees only the dependencies' plans | 59, 60 | J |
| `qualified-entry-point-not-checked` | a qualified entry point is looked up too | 60 | J |

Not every refusal can have a patch that a batch test catches. A field's own limit is
hidden from the old tests by the 16 KiB limit (above). A tab in the slice id is also
refused as an id. Reading the work tree instead of the commit is caught by 35, not
by the batch.

## Looked like duplicates, but differ

37 and 62 stay. The cases of 56, 60 and 78 are kept in the new tests. 37, 56 and 78
were judged with a fault, tried the same way. The one for 37 is not in `faults/`,
because no test in the batch catches it.

| Test | Near-copy of | How it differs |
|---|---|---|
| 37, a slice id that differs from its index entry | 8, a plan copied to the wrong id | Comparing ids by prefix accepts `S02-other` for `S02`. 37 caught it; 8 did not. |
| 56, a plan that is not valid UTF-8 | 55, the noncharacter diagnostic | Only 56 checks that the rule is `format`. Changing the rule was caught by 56 alone. The new suite checks the rule. |
| 78, a malformed contract list | 76, a contract flag that is not true or false | Deleting the early contract check was caught by 78 alone of 75–79. The new suite keeps its cases. |
| 62, a consumed name from an undeclared sibling | 4, a name defined only in a test file | By reading: 62 is the only one that looks up a consumed name without a package, a separate branch in `slice-check.sh`. |
| 60, a qualified entry point | 59, an undeclared entry point | By reading: only 60 splits a qualified entry point. Merge J keeps it. |

Test 4 (and parts of 62 and 64) repeats rules that `tests/arb/slice-check.bats`
checks directly. This batch does not use that suite as evidence, so they stay.

## Merges in `epic-plans.bats`

| | Tests | Now | Cases |
|---|---|---|---|
| A | 14, 15, 16, 36 | the plans directory must hold exactly the index and the plans it lists | 5: listed plan missing; unlisted plan; `notes.txt`; a subdirectory; no index |
| B | 18, 19 | an index that is not exactly this epic and its distinct slice ids is a reject | 18: the 7 and 11 bodies as they were |
| J | 59, 60 | an entry point only an undeclared sibling produces is a reject; declared, it passes | 2 rejects, `Registry` and `runner.Registry`, whose detail for S02 says "entry_point is not produced"; then 59's declared round, with a slice added, which passes in the same run |

Each case checks exit status 0 and verdict `reject`, A and B also that the rule is
exactly `index`. That is the stricter set where the old tests differed. A table
reports every failing case. In A, each case starts from the kickoff commit's plans.
Merges C to I and K of the first proposal became tests of `plan-strict.bats`.

## Protected tests, left out

| Why | Tests |
|---|---|
| This suite's root test, driving `scripts/arb/lib/epic-plans.sh` | 1 |
| Incident wording ("cannot poison a later round"); no record number is given | 8 |
| Security: crafted commits, symlinks, and checking the committed bytes | 17, 22–26, 28–31, 35 |
| Authorization: what a slice may write, including `.github/` | 57, 67–74, 80, 86–88 and 38, which is in `remove.txt` but stays |
| Authorization and trusted input: free variables, the epic branch, the init output | 5, 89, 91 |

No title or comment in the suite names a decision, record or pull request.

Reading only, these protected tests look like near-copies. Removing any needs the
owner's approval by name, and none is proposed here:

- 67 (outside the epic scope) repeats 72, which also checks the detail.
- 68 (covering sibling plans) has four scopes that are all among 69's six; 69 also
  checks the detail. Only the epic scope differs.
- 87 (never glob-expanded) repeats the `adapter/*` case of 86, except that a
  matching file exists.
- 22 (duplicate index entry) is refused by the same ordering check as 28.
- 31 (control character in a name) is a further case of 16, now in merge A.

## Still to come

1. `check` and `faults` at the commit that holds all of this, both with
   `--with tests/arb/plan-strict.bats`. The parser is Perl, which `check` does not
   trace, so its patches are the only evidence for the moved cases.
2. This record gets the SHA and the results of those runs.
3. A commit that only removes 27 tests: those in `remove.txt` without 7 and 38, and
   without 18 if the owner says so.
4. Suite times before and after, for the report to the owner.
