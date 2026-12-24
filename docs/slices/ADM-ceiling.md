---
slice: ADM-ceiling
title: ARB admission's ceiling comes from the host shares file, not a fixed 8
root_test: tests/arb/arb-admission.bats:the ceiling is the shares file arb_total when fresh and 8 otherwise
entry_point: scripts/arb/lib/arb-admission.sh
scope_paths: [scripts/arb/lib/arb-admission.sh, tests/arb/arb-admission.bats, scripts/arb/README.md, docs/slices/ADM-ceiling.md]
depends_on: []
produces: []
consumes: []
---

# ADM-ceiling

`scripts/arb/lib/arb-admission.sh` admits only when count + new <=
`min(8, --limit)` (decision 0137). The same `LIM` is used by `--reserve`
and `--restore`. Decision 0188 raised ARB's total to 12, and decisions
0189-0192 made run shares dynamic. The host allocator writes `shares.json`
in the trusted root (`$TR`, beside `arb-admission.json`), with the integer
`arb_total` holding ARB's current total. The fixed 8 silently clips every
caller's `--limit 12`. Two launchers that trusted the exit code started
runs despite refusal. Exit 0 with `admitted: false` is the correct refusal
response and stays as it is.

Build this slice on main through ARB-slice, using the Bats root and path
entry point supported by decisions 0116 and 0120. The allocator already
supplies the file on the host. This slice reads it on the admission path,
and the tests supply their own files under the suite's isolated trusted
root. The host file stays on the host (0192).

## Task 1: the ceiling is the shares file's arb_total when fresh, else 8

All tests and the title-only rename are written in the red step, in one
test commit before any change to the script.

- [ ] Write the failing root test `tests/arb/arb-admission.bats:the ceiling is the shares file arb_total when fresh and 8 otherwise`
  using the suite's `reserve_slice`, `adm` and `j` helpers. Define it as
  one plain `@test` block, closed by `}` at column zero. Use
  `$ARB_TRUSTED_ROOT` from `setup()` as the test's `TR`. Write
  `$TR/shares.json` with `arb_total` 12 (a JSON number) and `computed_at`
  set to the current `date -u +%Y-%m-%dT%H:%M:%SZ`. With `--limit 12`,
  admit eleven single reservations using `adm --reserve --workflow ARB-fix`
  and tokens `h-1` through `h-11`. Assert exit 0 and `admitted: true` for each. After
  the tenth, use `reserve_slice` with a fresh token and limit 10 to assert
  exit 0, `admitted: false`, `.count` 10 and `.limit` 10, then admit the
  eleventh single reservation. For the twelfth, execute the entry point
  directly in the root test body with
  `run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/arb-admission.sh" --reserve --workflow ARB-fix --token h-12 --limit 12`.
  Assert exit 0, `admitted: true`, `.count` 11 and `.limit` 12. Use a
  thirteenth distinct token and assert exit 0, `admitted: false`,
  `.count` 12 and `.limit` 12. With `--limit 10`, assert refusal with
  `.limit` 10. Rewrite `shares.json` with the same total and a UTC
  `computed_at` 13 hours ago, then assert a reservation with `--limit 12`
  exits 0 with `admitted: false`, `.count` 12 and `.limit` 8. The record
  still holds all twelve reservations.

  Exercise the shared ceiling on `--restore` in the same test. Use the
  suite's `inst` and `vars` helpers to provide a failed `ARB-fix` run with
  a new token, keeping the twelve reservations held. Set a fresh total
  of 20 and call `adm --restore` for that run with `--limit 20`. Require
  exit 0, `restored: true`, `admitted: true`, `.count` 12 and `.limit`
  20. This proves the retry path also uses the current file.
- [ ] In the same test commit, add `tests/arb/arb-admission.bats:a missing or unreadable or out of range shares file falls back to 8`.
  For each of the following, call `adm --reserve --workflow ARB-fix` with
  `--limit 12` and a distinct token, and assert exit 0 and numeric `.limit`
  equal to 8. Replace or remove the file between cases. Use the same UTC
  format for each fresh `computed_at` as in the root. Capture the current
  UTC time, derive from that same time the timestamps 12 hours and 12
  hours plus one second earlier, then pin the suite clock with `clock`
  at the captured current time.
  - No file, `not json`, two concatenated valid JSON objects, a directory
    at the file path, or a symlink to a separate valid fresh file with
    total 12.
  - Fresh JSON with `arb_total` equal to the string `"12"`, the number
    0, 21, or 12.5.
  - JSON `{"arb_total": 12}` (no `computed_at`), or JSON with total 12
    and an unparseable `computed_at`, including an impossible calendar
    date. Also check total 12 with the timestamp 12 hours plus one second
    earlier.
  - A valid fresh regular file with total 12 but a read error. Use the
    suite's existing jq-stub pattern, failing only the jq invocation that
    reads `$TR/shares.json`, leaving all record and report reads real.
    Have the stub emit 12 and exit nonzero to prove the exit status is
    checked. Remove the stub after the assertion.

  Finish with a regular file with total 12 and `computed_at` exactly 12
  hours earlier, and a new reservation reporting `.limit` 12, proving
  the inclusive freshness boundary and that the read-error and invalid-file
  cases exercised a real file-dependent rule. This control makes the
  test fail on the original fixed ceiling as well. Also check the lower
  endpoint of the permitted range with a fresh total 1 and `--limit 12`,
  requiring `.limit` 1 and refusal when the existing count is above it.
- [ ] ARB-ALLOW delete-test tests/arb/arb-admission.bats:the limit is min(8, --limit)
- [ ] Rename `the limit is min(8, --limit)` to `the limit is min(8, --limit) without a shares file`.
  The authorization above is for the title change because the tamper gate
  keys Bats tests by file and title. Keep its body and all assertions
  intact. Leave `eight ARB runs fit and a ninth is refused (decision 0137)`
  as it is. Neither test creates a shares file.
- [ ] Run `bats tests/arb/arb-admission.bats` and observe the two new tests
  fail on the fixed 8 (the root's ninth admission and the fallback test's
  fresh-file control). Every other test must pass. Commit the test changes
  together before editing the script.
- [ ] In `arb-admission.sh`, compute the ceiling once after the trusted root
  has been resolved, under the existing admission lock. Default to 8
  (0137). Read `$TR/shares.json` with jq once when it is a regular file
  and is not a symlink. Use its `arb_total` only if the file parses as
  one JSON object, `arb_total` is a JSON number that is an integer in
  the inclusive range 1 to 20, and `computed_at` parses as UTC and is at
  most 12 hours old. Use the script's existing UTC timestamp convention
  and compare against the current UTC time from the script clock
  (`date -u +%s`, 12 hours = 43200 seconds).
  Treat a missing file, wrong file type, read or parse error, missing
  field, or invalid field as the fallback 8. Check jq's exit status as
  well as its result before using the parsed ceiling. The shares read
  must never fail the admission command. Replace the existing `LIM`
  calculation with `min(ceiling, --limit)` at the shared capacity check,
  so both reserve and restore use it. Keep the refusal exit code, sweep
  and release rules, replay handling, review pairing and the server-count
  rule (the larger of the live record and best-effort active ARB-* server
  count). A lower ceiling only stops new admissions (0188, 0191).
  Update both header comments referring to `min(8, --limit)` and the
  admission line in `scripts/arb/README.md` to describe this rule, the
  fresh-file criteria and fallback, citing decisions 0137, 0188 and 0191.
- [ ] Run `bats --tap --filter '^the ceiling is the shares file arb_total when fresh and 8 otherwise$' tests/arb/arb-admission.bats` to prove the approved root alone. Run `bats tests/arb/arb-admission.bats` and `shellcheck scripts/arb/lib/arb-admission.sh` and see both pass.
