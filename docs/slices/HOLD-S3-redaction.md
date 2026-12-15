---
slice: HOLD-S3-redaction
title: HOLD-S3's auth middleware field is renamed and its two test addresses use example.com
root_test: cmd/arbitron:TestMaintenanceHold_WriteFence_Root
entry_point: initDomain
scope_paths: [adapter/http/, cmd/arbitron/, docs/slices/HOLD-S3-redaction.md]
produces: []
consumes: [initDomain, AuthMiddleware, NewAuthMiddleware]
depends_on: []
---

# HOLD-S3-redaction

The redaction check flags three lines that HOLD-S3's Task 1 added: the auth middleware's field named `local`
(`adapter/http/auth_middleware.go`), whose assignment reads as a hostname, and
two test email addresses in `adapter/http/auth_middleware_token_id_test.go`
at a domain that is not reserved. This slice changes names and test data
only. No behaviour changes. It has no failing test of its own: its root test
is HOLD-S3's existing root test, which must still pass.

## Task 1: Rename the field and move the addresses

- [ ] Before any edit, run the redaction check on the three files and see it
  fail: `bash scripts/ops/redaction-check.sh --require-denylist --files
  adapter/http/auth_middleware.go adapter/http/auth_middleware_token_id_test.go
  adapter/http/auth_middleware_wiring_test.go`.
  It must report a `hostname` finding on each line that reads the
  middleware's `local` field (two in `auth_middleware.go` and two in
  `auth_middleware_wiring_test.go` today) and an `email` finding on each of
  the two test addresses. If it reports none of
  them, stop and say so: the slice's premise is wrong.
- [ ] In `adapter/http/auth_middleware.go`, rename the `AuthMiddleware`
  struct field `local` (type `*localDeps`) to `localMode`, and every use of it
  in `adapter/http/` (production and tests; today that is
  `auth_middleware.go` and the two assertions in
  `auth_middleware_wiring_test.go`). Do not rename the type `localDeps` or
  anything else. `grep -rn '\.local\b' adapter/http` must then print nothing.
- [ ] In `adapter/http/auth_middleware_token_id_test.go`, change the two
  email addresses at the non-reserved domain to the same local part at
  `example.com`, and every assertion that names them.
- [ ] Rerun the same command from the first step; it must print
  `redaction-check: clean`.
- [ ] Commit all three files together. `git diff --quiet origin/arb/hold-s3-fence HEAD --
  adapter/http/auth_middleware.go adapter/http/auth_middleware_token_id_test.go
  adapter/http/auth_middleware_wiring_test.go`
  must now exit non-zero (the committed head contains the fix; a scan of an
  empty range proves nothing), and `git status --porcelain` must print
  nothing.
- [ ] Run the check over the slice's outgoing commits against the PR target:
  `bash scripts/ops/redaction-check.sh --require-denylist --diff
  origin/arb/hold-s3-fence --head HEAD -- .`, which must be clean. Rerun it
  after any later commit in this slice. Both scans require the denylist; if
  it cannot be read, stop and say so (a scan without it is not
  verification).
- [ ] The root test `cmd/arbitron:TestMaintenanceHold_WriteFence_Root`
  (`cmd/arbitron/maintenance_hold_fence_test.go`) still passes, as a wiring
  regression check:
  `go test ./cmd/arbitron/ -run '^TestMaintenanceHold_WriteFence_Root$' -count=1`.
- [ ] Run `go test ./adapter/http/ -count=1` and `gofmt -l adapter/http`.
  No test may be weakened or removed.
