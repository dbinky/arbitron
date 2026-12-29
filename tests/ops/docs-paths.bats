#!/usr/bin/env bats
# Tests for scripts/ops/docs-paths.sh: classify a change by whether it touches
# only documentation (anything under docs/, including the orchestrator's books
# and images, plus markdown files at the repository root). CI uses it to let
# docs-only pull requests skip the test suite.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/docs-paths.sh"
  R="$BATS_TEST_TMPDIR/repo"
  git init -q -b main "$R"
  mkdir -p "$R/docs/state" "$R/docs/images" "$R/src" "$R/dashboard/public"
  echo s > "$R/docs/state/STATUS.md"; echo x > "$R/src/a.go"; echo r > "$R/README.md"
  git -C "$R" add -A; c base
  git -C "$R" checkout -q -b pr
  cd "$R"
}
c() { git -C "$R" -c user.email=t@t -c user.name=t commit -qm "$1"; }

@test "an image under docs/ is docs-only" {
  printf '\x89PNG' > docs/images/logo.png; git add -A; c logo
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "only" ]
}

@test "books, designs and root markdown together are docs-only" {
  echo more >> docs/state/STATUS.md; mkdir -p docs/designs; echo d > docs/designs/x.md
  echo more >> README.md; echo a > AGENTS.md
  git add -A; c docs
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "only" ]
}

@test "code-only change" {
  echo y >> src/a.go; git add -A; c code
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "none" ]
}

@test "docs plus code is mixed" {
  echo y >> src/a.go; echo more >> README.md; git add -A; c mixed
  run "$SCRIPT" main HEAD
  [ "$output" = "mixed" ]
}

@test "the orchestrator workflow export is code" {
  mkdir -p docs/state/orchestrator/arbitron-export/ARB-fix
  echo "{}" > docs/state/orchestrator/arbitron-export/ARB-fix/workflow.json
  git add -A; c export
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "none" ]
}

@test "the orchestrator workflow export plus docs is mixed" {
  mkdir -p docs/state/orchestrator/arbitron-export/ARB-fix
  echo "{}" > docs/state/orchestrator/arbitron-export/ARB-fix/workflow.json
  echo note > docs/README.md
  git add -A; c export-docs
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "mixed" ]
}

@test "markdown inside the orchestrator workflow export is code" {
  mkdir -p docs/state/orchestrator/arbitron-export/ARB-fix
  echo note > docs/state/orchestrator/arbitron-export/ARB-fix/README.md
  git add -A; c export-md
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "none" ]
}

@test "a sibling directory with the export prefix stays docs" {
  mkdir -p docs/state/orchestrator/arbitron-export-old
  echo note > docs/state/orchestrator/arbitron-export-old/README.md
  git add -A; c export-prefix
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "only" ]
}

@test "deleting a file inside the orchestrator export is code" {
  git checkout -q main
  mkdir -p docs/state/orchestrator/arbitron-export/ARB-fix
  echo "{}" > docs/state/orchestrator/arbitron-export/ARB-fix/workflow.json
  git add -A; c export-base
  git checkout -q -B pr main
  git rm -q docs/state/orchestrator/arbitron-export/ARB-fix/workflow.json
  c export-delete
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "none" ]
}

@test "an image outside docs/ is not docs (code can import it)" {
  printf '\x89PNG' > dashboard/public/logo.png; git add -A; c img
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]
}

@test "markdown below the root but outside docs/ is not docs" {
  mkdir -p samples/x; echo m > samples/x/prompt.md; git add -A; c prompt
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]
}

@test "a lookalike prefix is not docs" {
  mkdir -p docsite; echo z > docsite/x.md; git add -A; c look
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]
}

@test "a move from code into docs/ is mixed" {
  git mv src/a.go docs/a.go; c movein
  run "$SCRIPT" main HEAD
  [ "$output" = "mixed" ]
}

@test "odd file names are classified, not split" {
  printf 'q\n' > "docs/we\"ird name.md"; printf 'q\n' > "docs/new
line.md"
  git add -A; c odd
  run "$SCRIPT" main HEAD
  [ "$output" = "only" ]
}

@test "changes made only on the base do not count" {
  git checkout -q main; echo base-only >> src/a.go; git add -A; c basechange
  git checkout -q pr; echo more >> README.md; git add -A; c docs
  run "$SCRIPT" main HEAD
  [ "$output" = "only" ]
}

@test "an empty change is reported as empty" {
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "empty" ]
}

@test "a git error exits 2 with no verdict" {
  run "$SCRIPT" main no-such-ref
  [ "$status" -eq 2 ]
  [[ "$output" != "none" && "$output" != "only" ]]
}

@test "wrong arguments exit 2" {
  run "$SCRIPT" main
  [ "$status" -eq 2 ]
}
