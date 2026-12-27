---
slice: CI-test-timeout
title: CI per-package go test limit rises from 30 to 60 minutes (record 0202 item 3)
root_test: tests/arb/ci-test-timeout.bats:the CI go test run gives each package sixty minutes
entry_point: scripts/ops/go-test-rerun.sh
scope_paths: [Makefile, scripts/ops/go-test-rerun.sh, cmd/arbitron/layout_build_test.go, tests/arb/ci-test-timeout.bats, docs/slices/CI-test-timeout.md]
depends_on: []
produces: []
consumes: []
---

# CI-test-timeout

Record 0202 item 3 (DR-091, answer 3A) raises the CI per-package Go test
limit after `cmd/arbitron` twice reached its 30-minute limit on a loaded host.
The `test` job in `.github/workflows/layout.yml` already allows 240 minutes
(record 0126) and runs `make test-gate`. That target includes
`test-go-fresh-ui`, whose recipe passes `-timeout 30m ./...` to
`scripts/ops/go-test-rerun.sh`. The script forwards the timeout to both its
initial Go run and any isolated re-runs (record 0128).

This is an R2 ARB-slice targeting `main`, with no prerequisite slices. Under
records 0116 and 0120, the root test reads the real script command line via
`make -n` on the CI target. The entry path is in scope to satisfy
`slice-check.sh`; the script itself is unchanged. The new Bats file is
already covered by `make test-arb` and the ARB scripts gate through their
existing `tests/arb` suite discovery.

The CI recipe becomes `scripts/ops/go-test-rerun.sh -timeout 60m ./...`.
The local `test` target keeps `go test -timeout 30m ./...`. The browser
`test-render` target keeps its 90-minute limit, and the workflow file and its
240-minute job limit remain unchanged. Record 0202 item 4 (the ARB race
limit) belongs to a separate change. The fresh-assets prerequisite and all
other Makefile recipes and wiring stay intact.

## Task 1: Give each package sixty minutes in the CI Go run

- [x] Write the failing root test `tests/arb/ci-test-timeout.bats:the CI go test run gives each package sixty minutes` in the new Bats suite. Use `#!/usr/bin/env bats` and `bats_require_minimum_version 1.5.0` at the top of the suite. Define the root once as `@test "the CI go test run gives each package sixty minutes" {` with its closing `}` at column zero. From the repository root (`cd "$BATS_TEST_DIRNAME/../.."`), use `run --separate-stderr make --no-print-directory -n -o check-ui-fresh test-go-fresh-ui`. Assert exit 0 with `[ "$status" -eq 0 ]`. In the root's own body, use `set -- scripts/ops/go-test-rerun.sh -timeout 60m ./...` followed by `grep -Fxq -- "$*" <<< "$output"` to require the exact recipe line. Assert `[[ "$output" != *"-timeout 30m"* ]]`. The unquoted entry path in the `set --` command is a whole word that the wiring gate's `bats_names_path` check recognizes, and the exact-line assertion checks the actual Makefile recipe. The dry run omits the freshness prerequisite and starts no Go tests or UI build.
- [x] In the same new file add `tests/arb/ci-test-timeout.bats:the local test target keeps its thirty minute limit` as a plain `@test` block. From the repository root, use `run --separate-stderr make --no-print-directory -n test`. Assert exit 0 and that stdout is exactly `go test -timeout 30m ./...`.
- [x] Run `bats --tap tests/arb/ci-test-timeout.bats` before changing either the Makefile or the existing Go test. Observe the CI root fail on the expected 60-minute recipe assertion, with `-timeout 30m` emitted by Make, and the local-target test pass. Commit the new Bats suite and completed plan steps together before editing the recipe or Go anchor.
- [ ] ARB-ALLOW raise-timeout Makefile
- [ ] ARB-ALLOW raise-timeout cmd/arbitron:TestLayoutBuild_MakeAllRequiresFreshAssetsAndBrowser

  Tamper allowance under record 0202 item 3. The file-keyed allowance covers
  only the CI recipe's 30m to 60m increase. The test-keyed allowance covers
  the matching literal in the existing Go test because the tamper scanner
  counts timeout literals inside test bodies. The change to that anchor is
  expected; its freshness and ordering assertions remain intact. No test is
  removed or skipped, and no other timeout is raised.

- [ ] In `Makefile`, change only the recipe of `test-go-fresh-ui` from `scripts/ops/go-test-rerun.sh -timeout 30m ./...` to `scripts/ops/go-test-rerun.sh -timeout 60m ./...`.
- [ ] In `cmd/arbitron/layout_build_test.go`, inside `TestLayoutBuild_MakeAllRequiresFreshAssetsAndBrowser`, update only the `strings.Index` anchor from `scripts/ops/go-test-rerun.sh -timeout 30m ./...` to `scripts/ops/go-test-rerun.sh -timeout 60m ./...`. Keep the local `make test` assertion (`go test -timeout 30m ./...`) and every other line of the file unchanged.
- [ ] Run `bats --tap --filter '^the CI go test run gives each package sixty minutes$' tests/arb/ci-test-timeout.bats`. Require exit 0 and the two TAP lines `1..1` and `ok 1 the CI go test run gives each package sixty minutes`, as the wiring gate requires. Run `bats tests/arb/ci-test-timeout.bats` and `go test ./cmd/arbitron/ -run '^TestLayoutBuild_' -count=1`; both pass. Check the diff for the two single-literal changes, the new two-test suite and the plan's progress boxes. The ARB gate nodes run the full and race suites (record 0196).
