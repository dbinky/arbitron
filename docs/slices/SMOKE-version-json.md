---
slice: SMOKE-version-json
title: arbitron version --json prints machine-readable build metadata
root_test: cmd/arbitron:TestVersionJSON_Root
entry_point: newRootCmd
scope_paths: [cmd/arbitron/version.go, cmd/arbitron/version_test.go, docs/slices/SMOKE-version-json.md]
produces: [versionInfo, currentVersionInfo]
consumes: [newRootCmd, newVersionCmd, versionString]
depends_on: []
---

# SMOKE-version-json

ARB-slice smoke test on a scratch branch; never merged.

`arbitron version --json` prints one JSON object, `{"version": ..., "commit": ..., "date": ...}`, holding the same ldflags-stamped values the plain `arbitron version` line shows, followed by a newline. Without `--json` the output is unchanged. The flag belongs to the `version` subcommand only.

## Task 1: Build metadata as a value

- [ ] Add `TestCurrentVersionInfo` in `cmd/arbitron/version_test.go`: `currentVersionInfo()` returns a `versionInfo` whose `Version`, `Commit` and `Date` equal the package vars `version`, `commit` and `date`, and whose JSON encoding has exactly the keys `version`, `commit` and `date`; see it fail to compile.
- [ ] Add `type versionInfo struct` with JSON tags `version`, `commit`, `date` and `func currentVersionInfo() versionInfo` in `cmd/arbitron/version.go`; make the test pass. `versionString()` is unchanged.
- [ ] Run `go test ./cmd/arbitron/ -run 'Version'` and `gofmt -l cmd/arbitron`.

## Task 2: The --json flag through the root command

- [ ] Add the root test `cmd/arbitron:TestVersionJSON_Root` in `cmd/arbitron/version_test.go`: build the real command tree with `newRootCmd()`, capture its output, execute `version --json`, and assert the output is one JSON object whose `version`, `commit` and `date` equal the package vars and that it ends with a newline; also execute plain `version` and assert the output still equals `versionString()` plus a newline. See it fail (unknown flag).
- [ ] Add a `--json` bool flag to `newVersionCmd()` that writes `currentVersionInfo()` as JSON to the command's output stream; make the root test and every existing version test pass.
- [ ] Run `go test ./cmd/arbitron/ -run 'Version'` and `gofmt -l cmd/arbitron`.
