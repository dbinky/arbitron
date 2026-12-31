# Pruning pilot 01: `tests/arb/epic-plans.bats`

**Status: stage 1 (choosing). The evidence runs, `shell-prune.sh check` and
`faults`, are still to come. Nothing has been removed or merged yet.**

Rules: decisions [0211](../../../decisions/0211-tests-are-pruned-only-on-evidence.md) and
[0212](../../../decisions/0212-one-test-per-distinct-behavior.md), and
Part B of [the design](../../../designs/2026-12-31-test-suite-size-and-frequency.md).
Test numbers below are positions in the suite as it stands at this commit.

| | Tests |
|---|---|
| In the suite | 91 |
| Protected, not touched | 29 |
| Planned plain removals | 1 |
| In proposed merges | 25, becoming 11 |
| Staying as they are, not protected | 36 |
| After the merges, then the removal | 76 |

## What this says about the suite

- There is little plain duplication. Tests that look like copies usually differ
  in data that a small fault can tell apart (see "Looked like duplicates").
- The cost is inside the tests. Counted by hand, the 91 tests run
  `epic-plans.sh` about 245 times. In about 110 of those runs the plan is refused
  by `plan-strict.pl`, which could be driven directly. Test 49 alone makes 35
  runs and took 50 s in one run on a busy machine. Ten direct runs of
  `plan-strict.pl` took 0.7 s in total.
- So merging saves only the fixture setup of each merged test. Moving the parser
  cases down a level would save far more time (see "Beyond this batch").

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

Near-copies, and which test stays, are in the next three sections. A group not
mentioned there has none.

## Planned removal

**7, "a later correction round in the same run re-checks unchanged plans".** It
checks a commit, adds a plan, and checks again in the same run; both rounds must
pass.

- *Still checked by:* 59 ("an entry point produced only by an undeclared sibling is
  a reject"). Its second round corrects S02, leaves S01 unchanged after S01 already
  passed, and must pass. 72 ("epic-scope containment is by path component, not raw
  prefix") does the same with S02 unchanged, including its dependency snapshot. 83
  runs seven rounds on one commit.
- *Assertions only it makes:* none. Exit status 0 on a pass is asserted by 1, and
  after several rounds by 83.
- *Doubt:* 59 and 72 reach this behavior on the way to their own point, so no test
  would carry its name. If the reviewer wants a named test, this one should stay,
  and the batch is then merges only. If it goes, 59 deserves a comment saying that
  its second round also proves this.

Merge J below must keep 59's second, passing round, in the same run.

## Faults

Each patch is one small mistake. Every one was tried in a throwaway clone on a few
tests only, unpatched first (all passed). "Caught by" lists tests seen to fail.
The full runs in stage 2 will show the rest.

| Patch in `faults/` | Guard or exit path broken | Planned removal that caught it | Staying tests that caught it |
|---|---|---|---|
| `snapshot-path-changes-every-round` | the snapshot path is stable for a run | 7 | 59, 72 |
| `old-snapshot-not-cleared` | the last round's snapshot is deleted | 7 | 72, 83 |
| `same-plan-at-same-path-conflicts` | recorded bytes conflict only at another path | 7 | 59, 72, 83 |
| `recorded-copy-check-inverted` | a recorded copy must still match its hash | 7 | 59, 72, 83 |
| `head-fetched-only-once-per-run` | every round fetches the new HEAD | 7 | 8, 59, 72 |
| `no-violations-still-rejects` | no violations means a pass | 7 | 8, 59, 72 |
| `result-exits-1` | a printed result exits 0 | 7 | 1, 83 |

The first five are the guards that matter only from the second round on. The last
two are the ordinary pass exit. Test 7 also passes through the first-round guards
(index, clean tree, ids, work limits) as every passing test does; it adds
nothing there, so they have no patch.

## Looked like duplicates, but stay

Each was judged with a fault, tried the same way. These faults are not in
`faults/`, because no planned removal catches them.

| Test | Near-copy of | Why it stays |
|---|---|---|
| 37, a slice id that differs from its index entry | 8, a plan copied to the wrong id | Comparing ids by prefix accepts `S02-other` for `S02`. 37 caught it; 8 did not. |
| 56, a plan that is not valid UTF-8 | 55, the noncharacter diagnostic | Only 56 checks that the rule is `format`. Changing the rule was caught by 56 alone. Merge H moves the assertion. |
| 78, a malformed contract list | 76, a contract flag that is not true or false | Deleting the early contract check was caught by 78 alone of 75–79. Merge K keeps its cases. |
| 62, a consumed name from an undeclared sibling | 4, a name defined only in a test file | By reading: 62 is the only one that looks up a consumed name without a package, a separate branch in `slice-check.sh`. |
| 60, a qualified entry point | 59, an undeclared entry point | By reading: only 60 splits a qualified entry point. Merge J keeps it. |

Test 4 (and parts of 62 and 64) repeats rules that `tests/arb/slice-check.bats`
checks directly. The tool compares one suite with itself, so it cannot show that
such a test is safe to remove. They stay.

## Proposed merges

None is made yet. They change the suite, so they need their own commit, before the
evidence runs. 0211 applies to merges too, so each also needs faults for the
guards its tests exercise; those are not written yet.

In every merge, each case keeps a name that is printed on failure, starts from the
kickoff commit's files, and makes all the listed assertions. Where the old tests
asserted different things, the table makes the stricter set. All also assert exit
status 0 and verdict `reject` unless the case is marked as passing.

| | Tests | Becomes | Cases and assertions |
|---|---|---|---|
| A | 14, 15, 16, 36 | the plans directory and the index must match | 5: listed plan missing; unlisted plan; `notes.txt`; a subdirectory; no index. Violations are exactly `index`. |
| B | 18, 19 | an index that is not exactly the expected object | 18: the 7 and 11 bodies as they are. Exactly `index`. |
| C | 38, 54 | front matter is read exactly or refused | 17 rejects: 5 and 12 edits of S02. S02 carries the expected rule: `contract` for the no-break space after `true`, `format` for the rest. Then 54's passing plan, with `depends_on` read as `S01`. |
| D | 39, 58 | every field is bounded before `slice-check` runs | 5: the 4 edits, and the 300,000-character dependency. Includes `format`; `no_evidence`. |
| E | 40, 43 | too many tasks, checkboxes or halt lines | 4: the 3 bodies, and 33 halt lines indented with em spaces. Includes `format`; `no_evidence`. |
| F | 45, 50 | too much step text | 4: the 3 bodies, and 30 lines of three-byte characters. Includes `format`; `no_evidence`. |
| G | 48, 49 | work hidden by Markdown | 39 rejects: 5 and 34 bodies, through `hide`. Includes `format`. Then both passing bodies. |
| H | 55, 56 | a plan's encoding | 3: noncharacter; bad byte in prose; bad byte in a `GAP:` line. Includes `format`, and the first detail names the noncharacter or says "not valid UTF-8". |
| I | 51, 52 | fences | 8 rejects, including `format`. Then two passing bodies: the plain fence, and the closing line with a trailing tab. |
| J | 59, 60 | an entry point only an undeclared sibling produces | 2 rejects: `Registry`, `runner.Registry`. S02's detail says "entry_point is not produced". Then 59's declared round, which passes in the same run. |
| K | 76, 77, 78 | the rule a bad contract line breaks | 10: the 6 lines, the 3 lists, and `subcontract: true`. Exactly `contract`, or exactly `format` for `subcontract`. `contract: maybe`, in both 76 and 77, is kept once. |

Together 25 tests become 11. In G, a failure early in the table hides the later
cases, as it does in 49 today; collecting failures before asserting would fix that.

## Protected tests, left out

| Why | Tests |
|---|---|
| This suite's root test, driving `scripts/arb/lib/epic-plans.sh` | 1 |
| Incident wording ("cannot poison a later round"); no record number is given | 8 |
| Security: crafted commits, symlinks, and checking the committed bytes | 17, 22–26, 28–31, 35 |
| Authorization: what a slice may write, including `.github/` | 57, 67–74, 80, 86–88 |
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
- 31 (control character in a name) is a further case of 16.

## Beyond this batch

The parser cases (in 38–41, 43, 45, 46, 48–50, 52–58, 73 and 76–78) could run
`plan-strict.pl` directly, keeping one case through `epic-plans.sh` to prove that a
refusal is routed and that `slice-check` never runs. That is the change that would
shorten this suite. It needs its own design: `shell-prune.sh` traces only `sh`, so
the parser's lines are proved by faults alone, and 57 and 73 are protected.
