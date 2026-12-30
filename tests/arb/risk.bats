#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() { arb_setup; }

# tier_of <path>...: risk.sh over a path list; echoes the overall tier.
paths_json() { jq -nc '$ARGS.positional' --args "$@"; }
risk_paths() { run_lib risk.sh "$(jq -nc --argjson p "$(paths_json "$@")" '{paths:$p}')"; }
area_of() { risk_paths "$1"; [ "$status" -eq 0 ]; j '.paths[0].area + " " + .paths[0].tier'; }

# --- Happy path: one row of the areas table per path

@test "engine paths are R3 engine" {
  [ "$(area_of domain/engine/walk.go)" = "engine R3" ]
}

@test "identity and instance packages are R3 authz" {
  [ "$(area_of domain/identity/user.go)" = "authz R3" ]
  [ "$(area_of domain/instance/service.go)" = "authz R3" ]
}

@test "service-layer authz files in domain/workflow are R3 authz" {
  [ "$(area_of domain/workflow/service.go)" = "authz R3" ]
  [ "$(area_of domain/workflow/visibility.go)" = "authz R3" ]
  [ "$(area_of domain/workflow/scope_test.go)" = "authz R3" ]
}

@test "credential paths are R3 credentials" {
  [ "$(area_of domain/provider/connection_service.go)" = "credentials R3" ]
  [ "$(area_of domain/config/redact.go)" = "credentials R3" ]
  [ "$(area_of adapter/procenv/procenv.go)" = "credentials R3" ]
  [ "$(area_of adapter/codex/env.go)" = "credentials R3" ]
  [ "$(area_of adapter/claudecli/lunaroute_env.go)" = "credentials R3" ]
}

@test "migrations and queries are R3 db-schema" {
  [ "$(area_of adapter/sqlite/migrations/0042_x.sql)" = "db-schema R3" ]
  [ "$(area_of adapter/sqlite/queries/users.sql)" = "db-schema R3" ]
}

@test "manifest vocabulary, MCP tool schemas and the runner protocol are R3 wire-contracts" {
  [ "$(area_of domain/workflow/workflow.go)" = "wire-contracts R3" ]
  [ "$(area_of adapter/mcp/tools_workflow.go)" = "wire-contracts R3" ]
  [ "$(area_of adapter/runnerproto/frame.go)" = "wire-contracts R3" ]
}

@test "samples/_lib is R3 shared-lib, other samples are R2" {
  [ "$(area_of samples/_lib/tamper-gate.sh)" = "shared-lib R3" ]
  [ "$(area_of samples/ralph-loop/workflow.json)" = "bundled-workflows R2" ]
}

@test "R2 rows" {
  [ "$(area_of domain/queue/queue.go)" = "queue-scheduler-workspace R2" ]
  [ "$(area_of domain/schedule/cron.go)" = "queue-scheduler-workspace R2" ]
  [ "$(area_of adapter/filesystem/workspace.go)" = "queue-scheduler-workspace R2" ]
  [ "$(area_of adapter/http/server.go)" = "adapters R2" ]
  [ "$(area_of adapter/mcp/server.go)" = "adapters R2" ]
  [ "$(area_of cmd/arbitron/main.go)" = "composition-root R2" ]
  [ "$(area_of dashboard/src/App.tsx)" = "dashboard R2" ]
  [ "$(area_of adapter/dashboard/dist/index.html)" = "dashboard R2" ]
  [ "$(area_of Makefile)" = "tooling R2" ]
  [ "$(area_of .github/workflows/ci.yml)" = "tooling R2" ]
  [ "$(area_of scripts/arb/lib/risk.sh)" = "tooling R2" ]
  [ "$(area_of install.sh)" = "tooling R2" ]
}

@test "docs are R1, books are bookkeeping" {
  [ "$(area_of docs/designs/x.md)" = "docs R1" ]
  [ "$(area_of docs/state/orchestrator/STATUS.md)" = "bookkeeping bookkeeping" ]
  [ "$(area_of docs/decision-requests/DR-001.html)" = "bookkeeping bookkeeping" ]
  [ "$(area_of docs/decisions/0001-x.md)" = "bookkeeping bookkeeping" ]
}

@test "the overall tier is the highest tier touched" {
  risk_paths docs/a.md cmd/arbitron/main.go domain/engine/walk.go
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  risk_paths docs/a.md cmd/arbitron/main.go
  [ "$(j .tier)" = R2 ]
  risk_paths docs/a.md
  [ "$(j .tier)" = R1 ]
}

@test "r3_areas counts distinct R3 areas, not paths" {
  risk_paths domain/engine/a.go domain/engine/b.go adapter/sqlite/migrations/1.sql
  [ "$(j .r3_areas)" = 2 ]
  [ "$(j '.r3_area_names | join(",")')" = "db-schema,engine" ]
  [ "$(j '[.areas[] | select(.area=="engine") | .paths] | .[0]')" = 2 ]
}

# --- Tier dials (§5)

@test "R1 dials" {
  risk_paths docs/a.md
  [ "$(j '.dials | [.judges, .harden.enabled, .refine, .race, .canary, .owner_approval] | map(tostring) | join(" ")')" = "1 false none false false false" ]
}

@test "R2 dials: harden 70, short refine, race on, no canary outside the canary paths" {
  risk_paths domain/queue/q.go
  [ "$(j '.dials | [.judges, .harden.enabled, .harden.threshold, .refine, .race, .canary, .owner_approval] | map(tostring) | join(" ")')" = "1 true 70 short true false false" ]
}

@test "R2 canary turns on for cmd, adapter/http, adapter/mcp and samples" {
  for p in cmd/arbitron/main.go adapter/http/x.go adapter/mcp/server.go samples/plan/workflow.json; do
    risk_paths "$p"
    [ "$(j .tier)" = R2 ]
    [ "$(j .dials.canary)" = true ]
  done
}

@test "R3 dials: two judges, harden 80, full refine, canary on" {
  risk_paths domain/engine/a.go
  [ "$(j '.dials | [.judges, .harden.threshold, .refine, .race, .canary] | map(tostring) | join(" ")')" = "2 80 full true true" ]
  [ "$(j .dials.owner_approval)" = false ]
}

@test "owner approval for contract, migration and shared-lib changes" {
  for p in domain/workflow/workflow.go adapter/sqlite/migrations/1.sql samples/_lib/x.sh; do
    risk_paths "$p"
    [ "$(j .dials.owner_approval)" = true ]
  done
  risk_paths samples/_lib/x.sh domain/engine/a.go
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]
}

# --- Edge cases

@test "bookkeeping-only diffs are tier R1 and flagged" {
  risk_paths docs/state/epics.md docs/decisions/0001-x.md
  [ "$(j .tier)" = R1 ]
  [ "$(j .bookkeeping_only)" = true ]
  risk_paths docs/state/epics.md docs/a.md
  [ "$(j .bookkeeping_only)" = false ]
}

@test "bookkeeping paths never raise the tier" {
  risk_paths docs/state/epics.md docs/a.md
  [ "$(j .tier)" = R1 ]
}

@test "an empty path list is R1, empty, not bookkeeping-only" {
  risk_paths
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R1 ]
  [ "$(j .empty)" = true ]
  [ "$(j .bookkeeping_only)" = false ]
}

@test "unlisted paths are R2 unclassified (conservative)" {
  [ "$(area_of go.mod)" = "unclassified R2" ]
  [ "$(area_of domain/audit/audit.go)" = "unclassified R2" ]
  [ "$(area_of README.md)" = "unclassified R2" ]
}

@test "prefix matches respect path segments" {
  [ "$(area_of domain/engines/x.go)" = "unclassified R2" ]
  [ "$(area_of docs-old/x.md)" = "unclassified R2" ]
  [ "$(area_of samples/_libx/a.sh)" = "bundled-workflows R2" ]
}

@test "a leading ./ is ignored" {
  [ "$(area_of ./domain/engine/a.go)" = "engine R3" ]
}

@test "duplicate paths are listed once" {
  risk_paths docs/a.md docs/a.md
  [ "$(j '.paths | length')" = 1 ]
}

# --- Diff mode

@test "diff mode classifies base_sha..HEAD of work_dir" {
  mkrepo "$T/w"
  base="$(git -C "$T/w" rev-parse HEAD)"
  commit_file "$T/w" domain/engine/a.go 'package engine'
  commit_file "$T/w" docs/x.md 'x'
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j '[.paths[].path] | join(",")')" = "docs/x.md,domain/engine/a.go" ]
}

@test "diff mode counts both sides of a rename" {
  mkrepo "$T/w"
  commit_file "$T/w" domain/engine/a.go 'package engine // long enough content to be detected as a rename'
  base="$(git -C "$T/w" rev-parse HEAD)"
  mkdir -p "$T/w/docs"
  git -C "$T/w" mv domain/engine/a.go docs/a.go
  git -C "$T/w" commit -q -m mv
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  [ "$(j .tier)" = R3 ]
}

@test "diff mode with no changes is empty R1" {
  mkrepo "$T/w"
  base="$(git -C "$T/w" rev-parse HEAD)"
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  [ "$status" -eq 0 ]
  [ "$(j .empty)" = true ]
}

@test "paths take precedence over work_dir" {
  mkrepo "$T/w"
  run_lib risk.sh "$(jq -nc --arg w "$T/w" '{work_dir:$w, base_sha:"nope", paths:["docs/a.md"]}')"
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R1 ]
}

# --- Generated ARB library copies (decision 0206)

@test "a generated lib copy changed with its source takes the source rating" {
  mkrepo "$T/w"
  commit_file "$T/w" scripts/arb/lib/risk.sh 'echo old'
  commit_file "$T/w" samples/_lib/arb/risk.sh 'echo old'
  base="$(git -C "$T/w" rev-parse HEAD)"
  commit_file "$T/w" scripts/arb/lib/risk.sh 'echo new'
  commit_file "$T/w" samples/_lib/arb/risk.sh 'echo new'
  input="$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2"' _ "$input" "$BATS_TEST_DIRNAME/../../scripts/arb/lib/risk.sh"
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -s 'length')" = 1 ]
  [ "$(printf '%s' "$output" | jq -c '.paths')" = '[{"path":"samples/_lib/arb/risk.sh","area":"tooling","tier":"R2"},{"path":"scripts/arb/lib/risk.sh","area":"tooling","tier":"R2"}]' ]
  [ "$(printf '%s' "$output" | jq -c '.areas')" = '[{"area":"tooling","tier":"R2","paths":2}]' ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j '.r3_area_names | length')" = 0 ]
  [ "$(j .dials.owner_approval)" = false ]
  [ "$(j '.dials.owner_approval_areas | length')" = 0 ]
  [ "$(j '.dials | [.judges, .harden.enabled, .harden.threshold, .refine, .race, .canary, .owner_approval] | map(tostring) | join(" ")')" = "1 true 70 short true true false" ]
  [ "$(j '.dials.judge_rule')" = "one family other than the author's" ]
}

@test "a generated lib copy alone keeps shared lib approval" {
  mkrepo "$T/w"
  commit_file "$T/w" scripts/arb/lib/risk.sh 'echo old'
  commit_file "$T/w" samples/_lib/arb/risk.sh 'echo old'
  base="$(git -C "$T/w" rev-parse HEAD)"
  commit_file "$T/w" samples/_lib/arb/risk.sh 'echo new'
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  [ "$status" -eq 0 ]
  [ "$(j '.paths | length')" = 1 ]
  [ "$(j '.paths[0] | .path + " " + .area + " " + .tier')" = "samples/_lib/arb/risk.sh shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths samples/_lib/arb/risk.sh
  [ "$status" -eq 0 ]
  [ "$(j '.paths | length')" = 1 ]
  [ "$(j '.paths[0] | .path + " " + .area + " " + .tier')" = "samples/_lib/arb/risk.sh shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]
}

@test "path mode pairs generated copies by their full relative path" {
  risk_paths ./samples/_lib/arb/nested/x.sh samples/_lib/arb/nested/x.sh scripts/arb/lib/nested/x.sh samples/_lib/arb/nested/x.sh
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c '.paths')" = '[{"path":"samples/_lib/arb/nested/x.sh","area":"tooling","tier":"R2"},{"path":"scripts/arb/lib/nested/x.sh","area":"tooling","tier":"R2"}]' ]
  [ "$(printf '%s' "$output" | jq -c '.areas')" = '[{"area":"tooling","tier":"R2","paths":2}]' ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j '.r3_area_names | length')" = 0 ]
  [ "$(j .dials.owner_approval)" = false ]
  [ "$(j '.dials.owner_approval_areas | length')" = 0 ]
  [ "$(j .dials.canary)" = true ]

  risk_paths samples/_lib/arb/nested/x.sh scripts/arb/lib/nested/x.sh adapter/sqlite/migrations/0001_x.sql
  [ "$status" -eq 0 ]
  [ "$(j '.paths | length')" = 3 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/nested/x.sh") | .area + " " + .tier')" = "tooling R2" ]
  [ "$(j '.paths[] | select(.path == "scripts/arb/lib/nested/x.sh") | .area + " " + .tier')" = "tooling R2" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = db-schema ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = db-schema ]
}

@test "an unrelated source does not lower a generated copy rating" {
  risk_paths samples/_lib/arb/risk.sh scripts/arb/other/risk.sh
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/risk.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh.bak
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/risk.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh samples/_lib/arb/other.sh
  [ "$status" -eq 0 ]
  [ "$(j '.paths | length')" = 3 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/risk.sh") | .area + " " + .tier')" = "tooling R2" ]
  [ "$(j '.paths[] | select(.path == "scripts/arb/lib/risk.sh") | .area + " " + .tier')" = "tooling R2" ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/other.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]
}

# --- Errors

@test "stdin that is not JSON exits 2 with nothing on stdout" {
  run_lib risk.sh 'not json'
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "neither paths nor work_dir exits 2" {
  run_lib risk.sh '{}'
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "a base that is not a commit exits 2" {
  mkrepo "$T/w"
  run_lib risk.sh "$(jq -nc --arg w "$T/w" '{work_dir:$w, base_sha:"deadbeef"}')"
  [ "$status" -eq 2 ]
}

@test "work_dir that is not a repository exits 2" {
  mkdir -p "$T/plain"
  run_lib risk.sh "$(jq -nc --arg w "$T/plain" '{work_dir:$w, base_sha:"HEAD"}')"
  [ "$status" -eq 2 ]
}

@test "paths must be an array of relative strings" {
  run_lib risk.sh '{"paths":"docs/a.md"}'
  [ "$status" -eq 2 ]
  run_lib risk.sh '{"paths":[1]}'
  [ "$status" -eq 2 ]
  run_lib risk.sh '{"paths":["/etc/passwd"]}'
  [ "$status" -eq 2 ]
  run_lib risk.sh '{"paths":["../x"]}'
  [ "$status" -eq 2 ]
}

@test "stdout is exactly one JSON object" {
  risk_paths docs/a.md domain/engine/a.go
  [ "$(printf '%s' "$output" | jq -s 'length')" = 1 ]
  [ "$(printf '%s' "$output" | jq -r 'type')" = object ]
}

# --- Scope mode (PR #22 review): a scope prefix reaches every area under it

risk_scope() { run_lib risk.sh "$(jq -nc --argjson s "$(paths_json "$@")" '{scope:$s}')"; }

@test "scope: a broad domain/ prefix reaches several R3 areas" {
  risk_scope domain/
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j '.r3_area_names | join(",")')" = "authz,credentials,engine,wire-contracts" ]
}

@test "scope: a broad adapter/ prefix reaches credentials, db-schema and wire-contracts" {
  risk_scope adapter/
  [ "$(j '.r3_area_names | join(",")')" = "credentials,db-schema,wire-contracts" ]
}

@test "scope: domain/workflow/ reaches authz and wire-contracts" {
  risk_scope domain/workflow/
  [ "$(j '.r3_areas')" = 2 ]
}

@test "scope: a narrow prefix or a single file stays in its own area" {
  risk_scope adapter/runner/ cmd/arbitron/
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  risk_scope domain/workflow/workflow.go
  [ "$(j '.r3_area_names | join(",")')" = wire-contracts ]
  risk_scope domain/engine
  [ "$(j '.r3_area_names | join(",")')" = engine ]
}

@test "scope: files listed under a prefix are classified too" {
  run_lib risk.sh '{"scope":["adapter/runner/"],"files":["adapter/runner/env.go","adapter/runner/run.go"]}'
  [ "$(j '.r3_area_names | join(",")')" = credentials ]
}

@test "scope: books only is R1; files outside every scope entry are ignored" {
  run_lib risk.sh '{"scope":["docs/state/"],"files":["domain/engine/a.go"]}'
  [ "$(j .tier)" = R1 ]
  [ "$(j .r3_areas)" = 0 ]
}

@test "scope: an unsafe entry exits 2" {
  risk_scope ../x
  [ "$status" -eq 2 ]
  risk_scope /abs/
  [ "$status" -eq 2 ]
}


# --- Generated ARB library copies in scope mode (decision 0206)

@test "scope mode pairs a generated copy with its source scope" {
  for args in \
    "samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh" \
    "scripts/arb/lib/risk.sh samples/_lib/arb/risk.sh" \
    "samples/_lib/arb/risk.sh ./scripts/arb/lib/risk.sh"; do
    # shellcheck disable=SC2086
    risk_scope $args
    [ "$status" -eq 0 ]
    [ "$(j .tier)" = R2 ]
    [ "$(j .r3_areas)" = 0 ]
    [ "$(j '.r3_area_names | length')" = 0 ]
    [ "$(j '.areas | length')" = 1 ]
    [ "$(j '.areas[0] | .area + " " + .tier')" = "tooling R2" ]
    [ "$(j '.scope[] | select(.entry == "scripts/arb/lib/risk.sh") | .areas | map(.area + " " + .tier) | join(",")')" = "tooling R2" ]
    [ "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas')" = "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "scripts/arb/lib/risk.sh") | .areas')" ]
  done

  for src in scripts/arb/lib/nested/ scripts/arb/lib/nested; do
    risk_scope samples/_lib/arb/nested/x.sh "$src"
    [ "$status" -eq 0 ]
    [ "$(j .tier)" = R2 ]
    [ "$(j .r3_areas)" = 0 ]
    [ "$(j '.r3_area_names | length')" = 0 ]
    [ "$(j '.areas | length')" = 1 ]
    [ "$(j '.areas[0] | .area + " " + .tier')" = "tooling R2" ]
    [ "$(printf '%s' "$output" | jq -c --arg s "$src" '.scope[] | select(.entry == $s) | .areas')" = '[{"area":"tooling","tier":"R2"}]' ]
    [ "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "samples/_lib/arb/nested/x.sh") | .areas')" = '[{"area":"tooling","tier":"R2"}]' ]
  done

  run_lib risk.sh "$(jq -nc '{scope:["samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"],files:["samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"]}')"
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j '.r3_area_names | length')" = 0 ]
  [ "$(j '.areas | length')" = 1 ]
  [ "$(j '.areas[0] | .area + " " + .tier')" = "tooling R2" ]
  [ "$(j '.scope[] | select(.entry == "scripts/arb/lib/risk.sh") | .areas | map(.area + " " + .tier) | join(",")')" = "tooling R2" ]
  [ "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas')" = '[{"area":"tooling","tier":"R2"}]' ]
  [ "$(printf '%s' "$output" | jq 'has("dials")')" = false ]
}

@test "scope mode keeps unpaired generated copies at shared lib risk" {
  risk_scope samples/_lib/arb/risk.sh
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  run_lib risk.sh "$(jq -nc '{scope:["samples/_lib/arb/risk.sh"],files:["scripts/arb/lib/risk.sh"]}')"
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/arb/nested/x.sh scripts/arb/lib/other/
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/nested/x.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/arb/risk.sh scripts/arb/lib/risk
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/arb/risk.sh scripts/arb/lib/other.sh
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh samples/_lib/arb/other.sh
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | map(.area + " " + .tier) | join(",")')" = "tooling R2" ]
  [ "$(j '.scope[] | select(.entry == "scripts/arb/lib/risk.sh") | .areas | map(.area + " " + .tier) | join(",")')" = "tooling R2" ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/other.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh/
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/risk.sh") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]

  risk_scope samples/_lib/ scripts/arb/lib/
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
}

@test "other shared lib paths keep shared lib risk" {
  for p in samples/_lib/risk.sh samples/_lib/arbish/risk.sh; do
    risk_paths "$p" scripts/arb/lib/risk.sh
    [ "$status" -eq 0 ]
    [ "$(j '.paths[] | select(.path == "'"$p"'") | .area + " " + .tier')" = "shared-lib R3" ]
    [ "$(j .tier)" = R3 ]
    [ "$(j .r3_areas)" = 1 ]
    [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
    [ "$(j .dials.owner_approval)" = true ]
    [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

    risk_scope "$p" scripts/arb/lib/risk.sh
    [ "$status" -eq 0 ]
    [ "$(j .tier)" = R3 ]
    [ "$(j .r3_areas)" = 1 ]
    [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
    [ "$(j '.scope[] | select(.entry == "'"$p"'") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]
  done

  risk_paths samples/_lib/arb/ scripts/arb/lib/
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]

  risk_scope samples/_lib/arb/ scripts/arb/lib/
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j '.scope[] | select(.entry == "samples/_lib/arb/") | .areas | any(.area == "shared-lib" and .tier == "R3")')" = true ]
}

# --- Generated ARB library copies: unhappy paths and edges

@test "scope mode pairs generated copy directories with their covering source directories" {
  for args in \
    "samples/_lib/arb/nested/ scripts/arb/lib/nested/" \
    "samples/_lib/arb/nested/ scripts/arb/lib/nested" \
    "./samples/_lib/arb/nested/ ./scripts/arb/lib/nested/"; do
    # shellcheck disable=SC2086
    risk_scope $args
    [ "$status" -eq 0 ]
    [ "$(j .tier)" = R2 ]
    [ "$(j .r3_areas)" = 0 ]
    [ "$(j '.r3_area_names | length')" = 0 ]
    [ "$(j '.areas | length')" = 1 ]
    [ "$(j '.areas[0] | .area + " " + .tier')" = "tooling R2" ]
    [ "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "samples/_lib/arb/nested/") | .areas')" = '[{"area":"tooling","tier":"R2"}]' ]
  done

  run_lib risk.sh "$(jq -nc '{scope:["samples/_lib/arb/nested/","scripts/arb/lib/nested/"],files:["samples/_lib/arb/nested/x.sh","scripts/arb/lib/nested/x.sh"]}')"
  [ "$status" -eq 0 ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j '.areas | length')" = 1 ]
  [ "$(j '.areas[0] | .area + " " + .tier')" = "tooling R2" ]
  [ "$(printf '%s' "$output" | jq -c '.scope[] | select(.entry == "samples/_lib/arb/nested/") | .areas')" = '[{"area":"tooling","tier":"R2"}]' ]
}

@test "generated lib pairing rejects unsafe generated paths and malformed scope input" {
  for input in \
    '{"paths":["samples/_lib/arb/../risk.sh","scripts/arb/lib/risk.sh"]}' \
    '{"paths":["/samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"]}' \
    '{"scope":["samples/_lib/arb/../risk.sh","scripts/arb/lib/risk.sh"]}' \
    '{"scope":["/samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"]}' \
    '{"scope":["samples/_lib/arb\\risk.sh","scripts/arb/lib/risk.sh"]}' \
    '{"scope":"samples/_lib/arb/risk.sh"}' \
    '{"scope":null}' \
    '{"scope":["samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"],"files":"scripts/arb/lib/risk.sh"}'; do
    run_lib risk.sh "$input"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "diff mode generated lib pairing fails closed on bad refs" {
  mkrepo "$T/w"
  base="$(git -C "$T/w" rev-parse HEAD)"
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b, head:"no-such-ref"}')"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  run_lib risk.sh "$(jq -nc --arg w "$T/w" '{work_dir:$w}')"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "diff mode generated lib pairing fails closed when git fails" {
  mkrepo "$T/w"
  isolate_path
  stub git 'exit 128'
  run_lib risk.sh "$(jq -nc --arg w "$T/w" '{work_dir:$w, base_sha:"HEAD"}')"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "diff mode changing only the source leaves the copy untouched" {
  mkrepo "$T/w"
  commit_file "$T/w" scripts/arb/lib/risk.sh 'echo old'
  commit_file "$T/w" samples/_lib/arb/risk.sh 'echo old'
  base="$(git -C "$T/w" rev-parse HEAD)"
  commit_file "$T/w" scripts/arb/lib/risk.sh 'echo new'
  run_lib risk.sh "$(jq -nc --arg w "$T/w" --arg b "$base" '{work_dir:$w, base_sha:$b}')"
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c '.paths')" = '[{"path":"scripts/arb/lib/risk.sh","area":"tooling","tier":"R2"}]' ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j .dials.owner_approval)" = false ]
  [ "$(j '.dials.owner_approval_areas | length')" = 0 ]
  [ "$(j .dials.canary)" = false ]
}

@test "generated lib pairing in path mode ignores a matching scope" {
  run_lib risk.sh "$(jq -nc '{paths:["samples/_lib/arb/risk.sh"],scope:["samples/_lib/arb/risk.sh","scripts/arb/lib/risk.sh"]}')"
  [ "$status" -eq 0 ]
  [ "$(j '.paths | length')" = 1 ]
  [ "$(j '.paths[0] | .path + " " + .area + " " + .tier')" = "samples/_lib/arb/risk.sh shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j .r3_areas)" = 1 ]
  [ "$(j '.r3_area_names | join(",")')" = shared-lib ]
  [ "$(j .dials.owner_approval)" = true ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]
}

@test "generated lib pairing respects case and exact path suffixes" {
  risk_paths samples/_lib/ARB/risk.sh scripts/arb/lib/risk.sh
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/ARB/risk.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths samples/_lib/arb/risk.sh scripts/arb/lib/Risk.sh
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/risk.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths samples/_lib/arb/risk.sh scripts/arb/lib/risk.sh/
  [ "$status" -eq 0 ]
  [ "$(j '.paths[] | select(.path == "samples/_lib/arb/risk.sh") | .area + " " + .tier')" = "shared-lib R3" ]
  [ "$(j .tier)" = R3 ]
  [ "$(j '.dials.owner_approval_areas | join(",")')" = shared-lib ]

  risk_paths ./scripts/arb/lib/nested/x.sh ./samples/_lib/arb/nested/x.sh
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c '.paths')" = '[{"path":"samples/_lib/arb/nested/x.sh","area":"tooling","tier":"R2"},{"path":"scripts/arb/lib/nested/x.sh","area":"tooling","tier":"R2"}]' ]
  [ "$(j .tier)" = R2 ]
  [ "$(j .r3_areas)" = 0 ]
  [ "$(j .dials.owner_approval)" = false ]
}
