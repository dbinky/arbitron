#!/usr/bin/env bats
# Tests for scripts/ops/books-paths.sh: classify a change by whether it touches
# the orchestrator's books. CI uses it to keep fork PRs out of the books (the
# suite skip for docs-only PRs uses scripts/ops/docs-paths.sh).

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/books-paths.sh"
  R="$BATS_TEST_TMPDIR/repo"
  git init -q -b main "$R"
  mkdir -p "$R/docs/state" "$R/docs/decisions" "$R/src"
  echo s > "$R/docs/state/STATUS.md"; echo x > "$R/src/a.go"
  git -C "$R" add -A; c base
  git -C "$R" checkout -q -b pr
  cd "$R"
}
c() { git -C "$R" -c user.email=t@t -c user.name=t commit -qm "$1"; }

@test "books-only change" {
  echo more >> docs/state/STATUS.md; echo d > docs/decisions/0001-x.md
  git add -A; c books
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "only" ]
}

@test "code-only change" {
  echo y >> src/a.go; git add -A; c code
  run "$SCRIPT" main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "none" ]
}

@test "mixed change" {
  echo y >> src/a.go; echo more >> docs/state/STATUS.md; git add -A; c mixed
  run "$SCRIPT" main HEAD
  [ "$output" = "mixed" ]
}

@test "a move from code into the books is mixed, not books-only" {
  git mv src/a.go docs/state/a.go; c movein
  run "$SCRIPT" main HEAD
  [ "$output" = "mixed" ]
}

@test "a move out of the books is mixed" {
  git mv docs/state/STATUS.md src/STATUS.md; c moveout
  run "$SCRIPT" main HEAD
  [ "$output" = "mixed" ]
}

@test "a lookalike prefix is not a book path" {
  mkdir -p docs/statehood; echo z > docs/statehood/x.md; git add -A; c look
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]
}

@test "odd file names are classified, not split" {
  printf 'q\n' > "docs/state/we\"ird name.md"; printf 'q\n' > "docs/state/new
line.md"
  git add -A; c odd
  run "$SCRIPT" main HEAD
  [ "$output" = "only" ]
}

@test "changes made only on the base do not count" {
  git checkout -q main; echo base-only >> docs/state/STATUS.md; git add -A; c basechange
  git checkout -q pr; echo y >> src/a.go; git add -A; c code
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]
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

@test "--commits counts a book change a later commit undoes" {
  echo y >> src/a.go; echo secret >> docs/state/STATUS.md; git add -A; c add
  sed -i '$d' docs/state/STATUS.md; git add -A; c undo
  run "$SCRIPT" main HEAD
  [ "$output" = "none" ]                       # the net diff hides it
  run "$SCRIPT" --commits main HEAD
  [ "$status" -eq 0 ]; [ "$output" = "mixed" ]
}

@test "--commits counts a book change carried in by a merge" {
  git checkout -q -b side main
  echo z >> docs/state/STATUS.md; git add -A; c side-books
  sed -i '$d' docs/state/STATUS.md; git add -A; c side-undo
  git checkout -q pr
  echo y >> src/a.go; git add -A; c code
  git -c user.email=t@t -c user.name=t merge -q --no-edit side
  run "$SCRIPT" --commits main HEAD
  [ "$output" = "mixed" ]
}

@test "--commits on a code-only history is none" {
  echo y >> src/a.go; git add -A; c one
  echo z >> src/a.go; git add -A; c two
  run "$SCRIPT" --commits main HEAD
  [ "$output" = "none" ]
}

@test "--commits on a books-only history is only" {
  echo a >> docs/state/STATUS.md; git add -A; c one
  echo b >> docs/state/STATUS.md; git add -A; c two
  run "$SCRIPT" --commits main HEAD
  [ "$output" = "only" ]
}

@test "a file at a books root itself counts as a book change" {
  rm -rf docs/decisions; echo x > docs/decisions; git add -A; c root-file
  run "$SCRIPT" --commits main HEAD
  [ "$output" = "only" ]
  run "$SCRIPT" main HEAD
  [ "$output" = "only" ]
}
