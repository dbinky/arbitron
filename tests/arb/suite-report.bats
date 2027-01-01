#!/usr/bin/env bats
# scripts/ops/suite-report.py: test counts at a git ref, and the share of
# ARB-* node time spent in test gates, from a fixture repository and database.

load helpers

bats_require_minimum_version 1.5.0

setup() {
  arb_setup
  REPORT="$BATS_TEST_DIRNAME/../../scripts/ops/suite-report.py"
  R="$T/repo"
  DB="$T/arbitron.db"
  mkrepo "$R"
  commit_file "$R" a_test.go 'package m
func TestA(t *testing.T) {}
// func TestCommentedOut(t *testing.T) {}'
  commit_file "$R" pkg/deep/b_test.go 'package deep
func TestB(t *testing.T) {}'
  commit_file "$R" x.bats '@test "one" { true; }'
  # printf: bats rewrites any line of this file that starts with @test.
  commit_file "$R" tests/y.bats "$(printf '@test "%s" { true; }\n' two three)"
  # A file git treats as binary is still counted line by line.
  commit_file "$R" .gitattributes 'tests/y.bats binary'
  cd "$R"
}

# seed_db <row>...: a database with one node execution per row,
# "<workflow> <node> <started_at> <completed_at, or - for none>".
seed_db() {
  python3 -I - "$DB" "$@" <<'PY'
import sqlite3, sys

db = sqlite3.connect(sys.argv[1])
db.execute("CREATE TABLE instances (id TEXT PRIMARY KEY, workflow_name TEXT)")
db.execute("CREATE TABLE node_executions (id INTEGER PRIMARY KEY, instance_id TEXT,"
           " node_id TEXT, started_at TEXT, completed_at TEXT)")
for n, row in enumerate(sys.argv[2:]):
    workflow, node, started, completed = row.split()
    db.execute("INSERT INTO instances VALUES (?, ?)", (str(n), workflow))
    db.execute("INSERT INTO node_executions (instance_id, node_id, started_at, completed_at)"
               " VALUES (?, ?, ?, ?)", (str(n), node, started, None if completed == "-" else completed))
db.commit()
PY
}

# report <from> <to> [ref]
report() {
  run --separate-stderr "$REPORT" --ref "${3:-HEAD}" --db "$DB" --from "$1" --to "$2"
}

@test "suite-report counts tests and sums gate hours for a period" {
  local rows=(
    # In the period: its first instant (with a fraction) and its last day.
    "ARB-slice gates-full 2026-12-23T00:00:00.500Z 2026-12-23T03:00:00.500Z"
    "ARB-slice doer 2026-12-30T23:00:00Z 2026-12-31T00:00:00Z"
    # Outside it, not an ARB- workflow, or never completed.
    "ARB-slice gates 2026-12-22T23:59:59Z 2026-12-23T05:00:00Z"
    "ARB-slice gates 2026-12-31T00:00:00Z 2026-12-31T05:00:00Z"
    "ralph-loop gates 2026-12-24T00:00:00Z 2026-12-24T05:00:00Z"
    "arb-lower gates 2026-12-24T00:00:00Z 2026-12-24T05:00:00Z"
    "ARB-slice gates 2026-12-24T00:00:00Z -"
  )
  # A later period: every gate node name, and one look-alike.
  local node
  for node in gates gates-part gates-full gates-red repeat-base repeat-head gates-report; do
    rows+=("ARB-epic $node 2027-01-05T00:00:00Z 2027-01-05T01:00:00Z")
  done
  seed_db "${rows[@]}"
  # Only what the ref holds counts, not the working tree.
  printf 'func TestUncommitted(t *testing.T) {}\n' >> a_test.go
  printf '@test "uncommitted" { true; }\n' >> x.bats

  report 2026-12-23 2026-12-31
  [ "$status" -eq 0 ]
  [ "$(j .go_tests)" = 2 ]
  [ "$(j .bats_tests)" = 3 ]
  [ "$(j .gate_hours)" = 3.0 ]
  [ "$(j .arb_hours)" = 4.0 ]
  [ "$(j .gate_share)" = 0.75 ]

  report 2027-01-01 2027-02-01
  [ "$status" -eq 0 ]
  [ "$(j .gate_hours)" = 6.0 ]
  [ "$(j .arb_hours)" = 7.0 ]
  [ "$(j .gate_share)" = 0.86 ]

  # No node time at all, and a ref with no tests.
  report 2028-01-01 2028-02-01 "$(git rev-list --max-parents=0 HEAD)"
  [ "$status" -eq 0 ]
  [ "$(j .go_tests)" = 0 ]
  [ "$(j .bats_tests)" = 0 ]
  [ "$(j '.gate_hours == 0 and .arb_hours == 0 and .gate_share == 0')" = true ]
}

@test "suite-report refuses a missing database" {
  # Also the other bad inputs: <db> <from> <to> <ref>.
  seed_db
  local good="$DB" row
  echo "not a database" > "$T/junk.db"
  for row in "$T/missing.db 2026-12-23 2026-12-31 HEAD" \
    "$T/junk.db 2026-12-23 2026-12-31 HEAD" \
    "$good 2026-13-01 2026-12-31 HEAD" \
    "$good 2026-12-23 20261231 HEAD" \
    "$good 2026-12-23 2026-12-31 no-such-ref"; do
    set -- $row
    DB="$1"
    report "$2" "$3" "$4"
    echo "$row: status $status, stdout '$output', stderr '$stderr'"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
    [ "${#stderr_lines[@]}" -eq 1 ]
  done
  [ ! -e "$T/missing.db" ]
}

@test "suite-report leaves the database unchanged" {
  seed_db "ARB-slice gates 2026-12-24T00:00:00Z 2026-12-24T01:00:00Z"
  local before
  before="$(sha256_of "$DB")"
  report 2026-12-23 2026-12-31
  [ "$status" -eq 0 ]
  [ "$(sha256_of "$DB")" = "$before" ]
}
