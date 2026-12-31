---
slice: RACE-limit-120m
title: Default race test limit of 120 minutes per package
root_test: tests/arb/gates.bats:race: ARB_RACE_TEST_TIMEOUT defaults to 120m
entry_point: scripts/arb/lib/gates.sh
scope_paths: [scripts/arb/lib/gates.sh, scripts/arb/README.md, tests/arb/gates.bats, samples/_lib/arb/gates.sh, docs/slices/RACE-limit-120m.md]
depends_on: []
produces: []
consumes: []
---

# RACE-limit-120m

Implement [record 0203](../decisions/0203-bats-test-defects-and-a-120-minute-race-limit.md)
item 2 on `main`, after the BATS-test-defect slice (item 1) merges. The
outer gates use the trusted target library (0096), and the Bats root
executes the proposed script (0116, 0120). The slice is R2 with no R3 areas:
[record 0206](../decisions/0206-a-generated-lib-copy-takes-its-source-rating.md)
assigns the generated library copy its paired source's rating, implemented
on main by RISK-generated-lib-copy.

The default `ARB_RACE_TEST_TIMEOUT` becomes `120m` for every `go test`
invocation with `-race`, including baseline, head, isolated re-runs and
race-enabled repeats. The existing `go_test` helper supplies that limit.
Preserve the explicit environment override, duration validation and the
ordinary `ARB_GO_TEST_TIMEOUT` default of `30m`. Record 0203 item 2 also
authorizes updating the two existing tests that pin the old default.

## Task 1: Default race runs to 120 minutes

- [ ] In `tests/arb/gates.bats` rename the existing default-limit test to `tests/arb/gates.bats:race: ARB_RACE_TEST_TIMEOUT defaults to 120m`. Define it once as a plain `@test "race: ARB_RACE_TEST_TIMEOUT defaults to 120m" {` block with its closing brace at column zero. Retain its fixture setup, unset both timeout variables, record Go arguments and replace `gates` in the root body with the direct invocation used by the adjacent override test:
  `run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2" "${@:3}"' _ "$(snap)" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/gates.sh" --init-key init --slice-key slice --shared-gate "$SHARED"`.
  Keep the status assertion and change `timeouts_ok 300m 30m` to `timeouts_ok 120m 30m`, requiring the new limit at base, head and race re-run and the existing ordinary limit at base and head.
- [ ] Rename the existing repeat test to `repeat: the race limit defaults to 120m and a bad one stops before any run`. Change its `-timeout 300m -race` argument count assertion to expect `120m` in all 20 runs. Retain its invalid-value refusal and no-run/no-evidence assertions.
- [ ] ARB-ALLOW delete-test tests/arb/gates.bats:race: ARB_RACE_TEST_TIMEOUT defaults to 300m
- [ ] ARB-ALLOW delete-test tests/arb/gates.bats:repeat: the race limit defaults to 300m and a bad one stops before any run

  These exact allowances cover the two title changes authorized by record
  0203 item 2, since tamper checks the old titles by name. Retain both
  tests and their coverage with the updated expectations.

- [ ] Run `bats --filter '^race: ARB_RACE_TEST_TIMEOUT defaults to 120m$' tests/arb/gates.bats` and `bats --filter '^repeat: the race limit defaults to 120m and a bad one stops before any run$' tests/arb/gates.bats` separately. Observe both fail on the old `300m` default before changing the script.
- [ ] In `scripts/arb/lib/gates.sh` change `RACE_TIMEOUT="${ARB_RACE_TEST_TIMEOUT-300m}"` to `RACE_TIMEOUT="${ARB_RACE_TEST_TIMEOUT-120m}"` and update the TIME LIMITS comment to `120m`. Update the corresponding default in `scripts/arb/README.md` under Go test time limits. Keep the override and all other gate logic intact.
- [ ] Run both renamed tests alone again using the exact filters above and require each to pass. Run `bats tests/arb/gates.bats`, including the existing explicit-override and invalid-duration tests.
- [ ] Run `make arb-samples` at the repository root per record 0206. Require the only generated diff to be `samples/_lib/arb/gates.sh` and verify it is byte-identical to `scripts/arb/lib/gates.sh` with `cmp`.
- [ ] Run `go test ./samples/ -run TestARBSamples_Root` and require it to pass.
- [ ] Tick the completed steps and commit the source, README, two test updates, regenerated copy and plan progress together. Verify the committed diff contains only the five declared scope paths and pass the normal ARB-slice gates.
