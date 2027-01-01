# Pruning pilot 01: `tests/arb/epic-plans.bats`

**Status: done. 27 tests are removed from `epic-plans.bats`: 26 in commit `23fef390`, and
test 18 in commit `c0545f34`, approved by the owner. `check` and
`faults` both exited 0 at `5807f6db`, the last commit with every test of the batch.**

Rules: decisions [0211](../../../decisions/0211-tests-are-pruned-only-on-evidence.md) and
[0212](../../../decisions/0212-one-test-per-distinct-behavior.md), and
Part B of [the design](../../../designs/2026-12-31-test-suite-size-and-frequency.md).
Test numbers below are positions in the suite of 91 tests, before the new tests were
added (commit `6ae9d994`).

| `epic-plans.bats` | Tests | Runs of `epic-plans.sh`, recorded |
|---|---|---|
| Before | 91 | 245 |
| Added: merges A, B and J, and four tests of full runs | 7 | 43 |
| In the batch (`remove.txt`) | 29 | 137 |
| Removed: the batch without 7 and 38 | 27 | 130 |
| After the removal | 71 | 158 |

`plan-strict.bats` is new: 11 tests, 144 cases, kept in `plan-cases.bash`. 29 protected
tests are left out of the batch.

**Test 7 stays.** It is in `remove.txt` for the evidence runs only; the removal commit
left it in the suite. It is the only test where a round follows a round that passed as a
whole and passes too, so it checks something distinct.

**Test 38 stays too.** It touches a protected category: one of its cases
repeats `scope_paths` with `.github/` added, so it is about what a slice may write.
Like 7, it is in `remove.txt` for the evidence runs only, and was not removed. The same
case is in `plan-strict.bats` ("scope_paths twice").

**Test 18 is removed, with the owner's approval by name, given on 2027-01-01** (decision
0211). One of the bodies in "a malformed index is a reject" is a path escape (`"../S01"`),
so it can be read as a security test, and the first removal left it in. Merge B holds its
seven bodies with the same three checks (exit status 0, verdict `reject`, rule `index`).
`epic-plans.sh`, `plan-strict.pl`, `slice-check.sh` and `plan-strict.bats` have not changed
since the evidence runs. `trust.sh`, which `epic-plans.sh` sources, and `helpers.bash` have,
through other work, and the evidence runs were not repeated after that. Both suites pass
with the test removed.

## Evidence

Both runs judged commit `5807f6db755f39dd75bea0c814c615e50bf42c9f`, in a clean clone:

```
scripts/ops/shell-prune.sh check --with tests/arb/plan-strict.bats \
  tests/arb/epic-plans.bats docs/evidence/pruning/01-epic-plans/remove.txt
scripts/ops/shell-prune.sh faults --with tests/arb/plan-strict.bats \
  tests/arb/epic-plans.bats docs/evidence/pruning/01-epic-plans/remove.txt \
  docs/evidence/pruning/01-epic-plans/faults
```

| Run | Exit | Time | Result |
|---|---|---|---|
| `check` | 0 | 1,610 s | `lost_lines` and `untraced` are empty |
| `faults` | 0 | 9,924 s | 94 patches; `lost`, `not_caught_before`, `not_caught_by_batch`, `unproven` and `incomplete` are empty |

The parser is Perl, which `check` does not trace, so for the moved cases the patches
alone are the evidence.

The runs judged all 29 tests of `remove.txt` as removed. Keeping two of them can only keep
more behavior. A script compared the suite before and after the removal commit: exactly the
26 titles are gone, and the other 72 tests, `setup` and the helpers are unchanged, byte for
byte. The later removal of test 18 deletes that one `@test` block and nothing else in the
suite; no comment or helper belonged only to it.

## What the pilot showed

| | Before | After | |
|---|---|---|---|
| Tests | 91 | 82: 71 in `epic-plans.bats`, 11 in `plan-strict.bats` | 9 fewer |
| Full runs of `epic-plans.sh` | 245 | 158 | 87 fewer |
| Lines of test code | 1,192 | 1,453: 1,035, 98, and 320 in `plan-cases.bash` | 261 more |
| CPU time, mean of two runs (earlier version, see below) | 286.3 s | 230.0 s | 56.3 s less (20%) |
| Wall time, mean of two runs (the same) | 271.8 s | 213.3 s | 58.5 s less (22%) |

The gain is time, not size. There is more test code than before, and few tests fewer. What it
bought besides is a stricter check: the parser's rules are compared exactly, its
details reach the report unchanged, and every plan of its tables also goes through the full script.

**The times were measured on an earlier version of the new suites,** before the last round of
fixes, and on a loaded machine. They were not measured again. That round changed the plans,
one merge and some comparisons, and added no test and no full run. The four runs were
alternated in one sitting, each serial. "Old" is the suite at `13052701`, "new" both suites of
that earlier version after the removal of the 26, so with test 18 still in; the scripts they
test are the same. Every test
passed and none was skipped.

| Run | Suite | CPU time (user + system) | Wall time | Load before, after |
|---|---|---|---|---|
| 1 | old | 295.4 s (109.1 + 186.2) | 292.8 s | 36.25, 43.41 |
| 2 | new | 235.4 s (90.3 + 145.0) | 224.2 s | 43.41, 21.62 |
| 3 | old | 277.1 s (105.3 + 171.9) | 250.8 s | 21.62, 17.67 |
| 4 | new | 224.6 s (87.3 + 137.3) | 202.5 s | 17.67, 14.61 |

**What it cost.** Three complete rounds of evidence, since a round no longer counted once
reviews changed the suites: 8,175 s and 9,039 s (together 4.8 hours), then 11,534 s (3.2
hours) for the one above. That is 8 hours of machine time, not counting runs stopped halfway
or the rounds of fixes and reviews. Review after review found a property of the old inputs
that the new tests had lost, even after the whole set of plans went through the full script.
That set takes about 24 s of CPU time in each run of the suite, which the saving above already
pays for.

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

The parser's cases now run `plan-strict.pl` directly, and all of them also go through
`epic-plans.sh` (next section). The plans are tables in `tests/arb/plan-cases.bash`, which
both suites load, so a case added there is in both. All 109 plans that the 20
tests below build to try the parser are built there too, byte for byte (compared by script).
One, `contract: maybe`, was in both 76 and 77 and is kept once. Not in the tables is the
good S02 that the suite's setup commits beside them; "one refused plan" still runs it.

**The parts of a plan agree as they did.** An earlier version gave every plan S02's front
matter. That broke relations between the parts of a plan, which a script then listed over the
109 plans, old against new:

| Relation in the old plans | Plans that had lost it |
|---|---|
| the lines the case is about name the plan's own root test | 44 |
| they name its entry point, which is also the name it produces | 44 |
| the plan's id is its entry in the index (in the full runs) | 109 |
| `scope_paths` holds the plan's own file (in the full runs) | 109 |

So a parser that let a line off for naming the plan's root test passed every new test. Now
body cases start from S01's plan and front matter cases from S02's, as before, and in the
full runs each case is built with the id of the slice it is sent as. The script finds none
of these relations lost. One is new: three of the front matter cases depend on S01 and are
also sent as S01.

Each refusal checks the exact rule, but only part of the detail, so a case cannot pass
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
| a large plan is read to its last byte | 39, 40, 45, 58, made stricter | 5 | 0 |

**A gap this closed.** The over-long values of 39 and 58 were meant to check the limit
of each field, but they are so long that the 16 KiB limit on the front matter refuses them
first. Those cases are kept, with their real reason. New cases, each one over a
field's limit, check the field limits.

Two more kinds of case are new: a value exactly at each limit is accepted, and the
refusals no old test reached (no slice id, `root_test` or `scope_paths`; an unclosed
list; a list with too many items; a stray line; no opening or closing `---`; a NUL
byte).

## What stays in full runs

The contract of `epic-plans.sh` for this step: **each committed plan reaches
`plan-strict.pl` byte for byte, and its rule and detail reach the report unchanged, for
every refused plan, in index order, and for no accepted one.** Earlier versions of this
batch kept sampled runs, and each of four reviews found a plan property that the samples
lacked. Now every case of `plan-cases.bash` goes through the full script, so there is no
sample to choose.

Four new tests in `epic-plans.bats` keep what the old ones proved about the script:

| New test | Keeps |
|---|---|
| every plan of the strict reader's tables is read as committed and reported as read; corrected in place, all pass | All 144 plans, refused and accepted, in nine rounds of one run, 16 slices a round. In each round: exit 0, `reject`, no slices, no evidence; the violations are, as JSON, what `plan-strict.pl`, run directly on the same files, says of each, so its details reach the report unchanged; and the reader was called once for each plan, in order, each time with the bytes of its committed blob, recorded on the way in. Every round has the same ids, so a slice is refused for one thing after another. A tenth round corrects all 16 in place, and all are `ready` |
| one refused plan rejects the epic, by either rule, first or last in the index, after a round that passed | What a batch cannot show: one refusal alone, `format` or `contract`, as the first and as the last plan, compared in the same way |
| plans in every form the strict reader allows pass slice-check, read the same | The passing plans of 48, 49, 51, 52, 53 and 54, as six slices of one epic. `slice-check.sh` has its own reader, so the parser's answer alone does not settle these |
| a halt line of 455 characters halts, its text cut to 300 | The second half of 41, unchanged |

That the parser reads the committed bytes and not the work tree is proved by 35, a
protected test: its checkout has carriage returns, which the parser refuses.

These candidates stay as they are: 42, 44 and 47 (limits `epic-plans.sh` applies
itself), 75 and 79 (the contract flag in the result), and 57 and 73 (protected).

### What this replaced

| Dropped sample | Now |
|---|---|
| "plans the strict reader refuses are each reported...": four refused plans, one of 2 MiB, one with 300 KB of front matter | The tables have a fault beyond 1.5 MB, one after a line of 1.5 MB, one on the last of 30,000 lines, one in the last byte of 2 MiB, a step line of over 1.9 MB in a plan of 2 MiB, and the 300 KB of front matter. The correction had dropped the refused plans from the index; now they are corrected under their own ids |
| "the strict reader gets the bytes of every plan as committed": 13 plans, only their ids compared | All plans, with rule, detail and the bytes themselves |
| "a plan refused only for its contract rejects the epic by that rule alone" | One of the four cases of one refused plan |

Every patch those three caught was tried again and is still caught.

### What the batch form still cannot show

- More than 16 refusals in one report, though an index may list 64 plans.
- The correction of each single plan. Most plans are followed by the next case under the
  same id, and only the last one under each id by a good plan.
- Anything remembered from one run to another: all rounds are one run.
- Whether a case is judged rightly. The batch takes the reader's own word, so that the
  two agree is all it shows; `plan-strict.bats` has the expected answers: the exact rule, a
  part of the detail (a change of wording outside that part passes), and the exact
  line number of an early fault in the front matter and in the body, and of three late ones.
- What `slice-check.sh` makes of an accepted plan. The test of every allowed form does that.
- That the bytes come from the commit and not the work tree. Test 35 does that.

The recording works by a `perl` on PATH that copies what `plan-strict.pl` is given. If the
script came to start its reader otherwise, the test would fail, not pass unseen.

## Test 7, first proposed for removal, stays

**7, "a later correction round in the same run re-checks unchanged plans".** It
checks a commit, adds a plan, and checks again in the same run; both rounds must
pass.

- *Only it does this:* in no other test does a passing round follow one that passed as a
  whole. The rounds before a pass in J, 72 and 83 are all rejects, and after the pass in
  "one refused plan" come only rejects. So **it stays**.
- *What others also check:* merge J's last round corrects S02, leaves the index and S01
  unchanged, and must pass. In 72 a later round leaves S02 unchanged, its dependency
  snapshot included. 83 runs seven rounds on one commit.
  That is why its seven patches are caught by other tests too.

## Faults

94 patches in `faults/`, each one small mistake. Every one applies, passes a syntax check of the
patched script, and was tried in a throwaway clone against a few tests only. Every
test named below was seen to fail; unpatched, they all pass. (For test 7's patches,
1, 8, 72 and 83 were seen to fail when the batch was chosen, before the new tests
were written.) The full run of `faults` confirmed each of them.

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
| `strict-line-naming-the-root-test-allowed` | a line is judged though it names the plan's root test | 45, 48, 49 | text length; hidden steps |
| `strict-line-naming-the-entry-point-allowed` | the same for the entry point | 45, 48, 49 | text length; hidden steps |
| `strict-link-text-may-hold-html` | no angle bracket in link text | 49 | hidden steps |

### The wiring, and merges A, B and J

All in `epic-plans.bats`.

| Patch in `faults/` | What must hold, and does not | Batch tests that caught it | New tests that caught it |
|---|---|---|---|
| `refusal-ignored-beside-a-good-plan` | one refusal rejects the epic | 38, 40 | all plans; one refused |
| `last-refusal-ignored` | the last plan in the index is checked like the others | 38 | all plans; one refused |
| `refusal-always-format` | the parser's rule is reported | 78 | all plans; one refused |
| `refusal-detail-lost` | the parser's detail is reported | 55 | all plans; one refused |
| `refusal-without-its-slice` | the refused slice is named | 38 | all plans; one refused |
| `refusal-exits-1` | a refusal is routed, exit 0 | 58 | all plans; one refused |
| `refusal-reported-after-slice-check` | `slice-check.sh` does not run after a refusal | 39, 40 | all plans; one refused |
| `plan-size-limit-64-kib` | a plan up to 2 MiB reaches the reader | 39, 41, 45 | all plans |
| `plan-text-passed-as-an-argument` | a large plan is never a command argument | 39, 45, 58 | all plans |
| `carriage-returns-stripped-before-the-reader` | the reader gets the committed bytes | 38 | all plans |
| `bad-utf8-dropped-before-the-reader` | the same | 55, 56 | all plans |
| `noncharacters-stripped-before-the-reader` | the same | 55 | all plans |
| `control-characters-stripped-before-the-reader` | the same | 54 | all plans |
| `tabs-expanded-before-the-reader` | the same | 49 | all plans |
| `no-break-spaces-made-plain-before-the-reader` | the same | 54 | all plans |
| `lines-copied-by-the-shell-before-the-reader` | the same: leading spaces and backslashes | 48 | all plans |
| `plan-size-limit-1400000` | a plan up to 2 MiB reaches the reader | 45 | all plans |
| `last-line-passed-as-an-argument` | a long line is never a command argument | 45 | all plans |
| `front-matter-passed-as-an-argument` | nor is long front matter | 39, 58 | all plans |
| `contract-refusal-alone-ignored` | a contract refusal needs no other beside it | 78 | one refused |
| `refusal-sticks-for-the-run` | a refused run can be corrected | 53 | all plans |
| `reader-sees-only-400-lines` | the reader sees every line | 40 | all plans |
| `html-comments-dropped-before-the-reader` | the reader gets the committed bytes | 52 | all plans |
| `fences-dropped-before-the-reader` | the same | 49, 52 | all plans |
| `encoding-refusals-reported-as-one` | the parser's detail is reported as it is | 55 | all plans |
| `refusal-detail-shortened` | the same | 55 | all plans |
| `refusal-detail-in-lower-case` | the same | 55 | all plans |
| `refusals-keyed-by-slice` | the report's violations are an array | 55 | all plans; one refused |
| `contract-refusals-printed-as-a-string` | that array is not a string holding JSON, for the rule `contract` | 76, 77, 78 | one refused |
| `refusals-printed-as-a-string` | the same for either rule | 39, 40, 43, 45, 46, 48, 49, 52, 76, 77, 78 | all plans; one refused |
| `refusal-remembered-per-slice` | nothing of a refusal is kept for the next round | 41, 48, 49, 52-55, 77 | all plans; one refused |
| `slice-check-link-read-as-box` | `slice-check.sh` does not read a link as a checkbox | 49 | every allowed form |
| `slice-check-block-list-not-read` | `slice-check.sh` reads block lists | 54 | every allowed form |
| `halt-text-not-cut` | halt text is cut to 300 characters | 41 | halt line of 455 |
| `index-and-plans-not-compared` | the index lists exactly the plan files | 14, 15 | A |
| `other-files-ignored` | nothing else is in the directory | 16 | A |
| `missing-index-not-refused` | there is an index | 36 | A |
| `index-grammar-not-enforced` | the index text has the exact grammar | 19 | B |
| `index-epic-not-compared` | the index names this epic | 18 | B |
| `dependencies-remembered-by-index` | a round reads the dependencies again, though the index is unchanged | 59 | J |
| `entry-point-lookup-remembered-by-name` | a round looks the producer up again, though the entry point is unchanged | 59 | J |
| `every-plan-is-a-dependency` | `slice-check.sh` sees only the dependencies' plans | 59, 60 | J |
| `qualified-entry-point-not-checked` | a qualified entry point is looked up too | 60 | J |

"All plans" is the test of every plan of the tables, "one refused" the one of a single
refusal.

Four more patches are in `faults-beyond-the-batch/`, since `faults` refuses a patch that
no test of the batch catches, and the old tests never caught these. The test of all plans,
or `plan-strict.bats` where the table says so, does:

| Patch | What must hold, and does not |
|---|---|
| `reader-sees-only-1-mib` | the reader gets a plan to its last byte |
| `refusals-in-another-order` | refusals are reported in index order |
| `strict-body-line-one-early` | the line number of a fault in the body (caught by `plan-strict.bats`) |
| `strict-front-matter-line-one-early` | the same in the front matter (the same) |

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
| J | 59, 60 | an entry point only an undeclared sibling produces is a reject; declared, it passes | 2 rejects, `runner.Registry` and `Registry`, whose detail for S02 says "entry_point is not produced"; then 59's declared round, with the index and the entry point unchanged, which passes in the same run |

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
