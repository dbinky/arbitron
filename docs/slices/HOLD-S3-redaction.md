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

- [ ] In `adapter/http/auth_middleware.go`, rename the `AuthMiddleware`
  struct field `local` (type `*localDeps`) to `localMode`, and every use of it
  in `adapter/http/` (production and tests). Do not rename the type
  `localDeps` or anything else.
- [ ] In `adapter/http/auth_middleware_token_id_test.go`, change the two
  email addresses at the non-reserved domain to the same local part at
  `example.com`, and every assertion that names them.
- [ ] Confirm that no line in the slice's diff matches the redaction check:
  `bash scripts/ops/redaction-check.sh --require-denylist --diff <base> -- .`
  over the branch's new commit reports nothing (if the denylist is absent
  there, run it without `--require-denylist` and say so).
- [ ] The root test `cmd/arbitron:TestMaintenanceHold_WriteFence_Root`
  (`cmd/arbitron/maintenance_hold_fence_test.go`) still passes:
  `go test ./cmd/arbitron/ -run '^TestMaintenanceHold_WriteFence_Root$' -count=1`.
- [ ] Run `go test ./adapter/http/ -count=1` and `gofmt -l adapter/http`.
  No test may be weakened or removed.
