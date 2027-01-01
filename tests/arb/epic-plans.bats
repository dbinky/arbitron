#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers
load plan-cases

# ARB-epic's plan check (docs/designs/2026-12-03-arb-epic.md, Stages 2): at
# HEAD of the run's work tree, the index and the plans under
# docs/slices/<epic>/ must agree, every plan must pass slice-check (or halt),
# and the epic-level rules must hold.
setup() {
  arb_setup
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  export ARB_TRUSTED_ROOT="$T/trusted"
  git init -q -b main "$WORK"
  printf 'module example.com/m\n\ngo 1.25\n' > "$WORK/go.mod"
  mkdir -p "$WORK/domain/thing"
  printf 'package thing\n\ntype Existing struct{}\n' > "$WORK/domain/thing/thing.go"
  printf 'package thing\n\ntype TestOnly struct{}\n' > "$WORK/domain/thing/thing_test.go"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m base
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  EPIC=ep
  D="$WORK/docs/slices/$EPIC"
  mkdir -p "$D"
  plan S01 '[]' 'adapter/runner/' Registry
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  index S01 S02
  commit kickoff
  TARGET=epic/x
  SCOPE='adapter/,cmd/'
}

# plan <id> <depends_on> <scope> <produces> [body]: a slice plan that passes
# slice-check, at docs/slices/<epic>/<id>.md.
plan() {
  local test="Test$4_Root"
  {
    printf -- '---\nslice: %s\ndepends_on: %s\nroot_test: adapter/runner:%s\nentry_point: %s\n' "$1" "$2" "$test" "$4"
    printf 'scope_paths: [%s, docs/slices/%s/%s.md]\nproduces: [%s]\nconsumes: [%s]\n---\n\n# Slice %s\n\n' "$3" "$EPIC" "$1" "$4" "${CONSUMES:-}" "$1"
    printf '## Task 1: build it\n- [ ] write adapter/runner:%s driving %s\n- [ ] make it pass\n' "$test" "$4"
    [ -z "${5:-}" ] || printf '%s\n' "$5"
  } > "$D/$1.md"
}

index() { jq -nc --arg e "$EPIC" '{epic: $e, slices: $ARGS.positional}' --args "$@" > "$D/index.json"; }
commit() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "$1"; HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; }

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg t "$TARGET" \
    --arg run "${RUN_ID:-run-0001}" \
    '{init: {work_dir:$w, workspace:$ws, base_sha:$b, target:$t, branch:"arb/ep-kickoff", run_id:$run,
             repo_url:"file:///nonexistent.git"}}'
}

ep() { run_lib epic-plans.sh "$(snap | jq -c "${SNAPF:-.}")" --init-key init --epic "$EPIC" --epic-scope "$SCOPE" --final-target main "$@"; }

viol() { j '[.violations[].rule] | unique | join(",")'; }

# restart: back to the kickoff commit's plans, for the next case of a table.
restart() {
  git -C "$WORK" reset -q --hard "$KICKOFF"
  git -C "$WORK" clean -fdq
}

# rejected <case> <rules>: note the case in FAILED unless the last run was a
# routed reject for exactly these rules. A table ends with no_case_failed.
rejected() {
  if [ "$status" -ne 0 ] || [ "$(j .verdict)" != reject ] || [ "$(viol)" != "$2" ]; then
    FAILED+="$1: exit $status, printed ${output:0:400}"$'\n'
  fi
}

no_case_failed() {
  printf '%s' "${FAILED:-}"
  [ -z "${FAILED:-}" ]
}

# --- success ---------------------------------------------------------------

@test "two good plans: pass, both ready, the check recorded against the commit" {
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j .commit)" = "$HEAD_SHA" ]
  [ "$(j '[.slices[] | "\(.id)=\(.status)"] | join(" ")')" = "S01=ready S02=ready" ]
  [ "$(j '.slices[1].depends_on | join(",")')" = S01 ]
  [ "$(j '.slices[0].plan_sha256')" = "$(sha256_of "$D/S01.md")" ]
  [ "$(j '.slices[0].file')" = "docs/slices/ep/S01.md" ]
  [ "$(j '.slices[0].attempt_prefix')" = "ep-s01-a" ]
  R="$ARB_TRUSTED_ROOT/epics/ep/checks/run-0001/$HEAD_SHA.json"
  [ -f "$R" ]
  [ "$(jq -r .verdict "$R")" = pass ]
  [ "$(jq -r .commit "$R")" = "$HEAD_SHA" ]
  [ "$(jq -r .epic_scope "$R")" = "$SCOPE" ]
  [ "$(jq -r .base_sha "$R")" = "$BASE" ]
}

@test "two runs checking one commit keep separate records" {
  ep
  SCOPE='adapter/runner/'
  RUN_ID=run-0002 ep
  [ "$(j .verdict)" = pass ]
  [ "$(jq -r .epic_scope "$ARB_TRUSTED_ROOT/epics/ep/checks/run-0001/$HEAD_SHA.json")" = 'adapter/,cmd/' ]
  [ "$(jq -r .epic_scope "$ARB_TRUSTED_ROOT/epics/ep/checks/run-0002/$HEAD_SHA.json")" = 'adapter/runner/' ]
}

@test "a plan using a name defined on the base passes (slice-check's globs intact)" {
  CONSUMES=thing.Existing plan S01 '[]' 'adapter/runner/' Registry
  commit base-name
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a name defined only in a test file on the base is not a definition" {
  CONSUMES=thing.TestOnly plan S01 '[]' 'adapter/runner/' Registry
  commit test-only
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(j '[.violations[] | select(.slice == "S01") | .rule] | join(",")')" = 3 ]
}

@test "free snapshot variables do not reach slice-check" {
  SNAPF='. + {max_tasks: 0, plans_dir: "/nonexistent"}'
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
}

@test "an executable index.json is a regular file" {
  chmod +x "$D/index.json"
  commit exec-index
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a later correction round in the same run re-checks unchanged plans" {
  ep
  [ "$(j .verdict)" = pass ]
  plan S03 '[]' 'adapter/runner/' Three
  index S01 S02 S03
  commit revise-1
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
}

@test "a plan copied to the wrong id cannot poison a later round of the same run" {
  cp "$D/S01.md" "$D/S02.md"
  index S02 S01
  commit copied
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = id ]
  no_evidence
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  commit corrected
  ep
  [ "$(j .verdict)" = pass ]
}

@test "the order is the index's, not the file system's" {
  index S02 S01
  commit reorder
  ep
  [ "$(j '[.slices[].id] | join(",")')" = "S02,S01" ]
}

# --- halts -------------------------------------------------------------------

@test "a halting plan is halted, its dependents (transitively) blocked, others ready" {
  plan S01 '[]' 'adapter/runner/' Registry 'GAP: the lease length is not decided.'
  plan S03 '[S02]' 'adapter/runner/' Lease
  plan S04 '[]' 'adapter/runner/' Other
  index S01 S02 S03 S04
  commit halt
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j '[.slices[] | "\(.id)=\(.status)"] | join(" ")')" = "S01=halted S02=blocked S03=blocked S04=ready" ]
  [ "$(j '.slices[0].halts[0].text')" = "GAP: the lease length is not decided." ]
  [ "$(j '.slices[2].blocked_by | join(",")')" = S01 ]
}

@test "a slice behind two halted ancestors lists both, once" {
  plan S01 '[]' 'adapter/runner/' Registry 'GAP: one'
  plan S02 '[S01]' 'adapter/runner/' Dispatcher 'DECISION: two'
  plan S03 '[S01, S02]' 'adapter/runner/' Three
  index S01 S02 S03
  commit converge
  ep
  [ "$(j '[.slices[] | "\(.id)=\(.status)"] | join(" ")')" = "S01=halted S02=halted S03=blocked" ]
  [ "$(j '.slices[2].blocked_by | sort | join(",")')" = "S01,S02" ]
  [ "$(j '.slices[1].blocked_by | join(",")')" = S01 ]
}

@test "a halt does not excuse a structural violation" {
  plan S01 '[]' '.github/workflows/' Registry 'GAP: x'
  commit both
  ep
  [ "$(j .verdict)" = reject ]
}

# --- rejects (exit 0, routed) --------------------------------------------------

@test "a dirty work tree is a reject" {
  printf 'x\n' > "$WORK/stray.txt"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = dirty ]
}

@test "an index entry with no plan file is a reject" {
  index S01 S02 S09
  commit missing
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a plan file the index does not list is a reject" {
  plan S05 '[]' 'adapter/runner/' Five
  commit extra
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "anything else in the plans directory is a reject" {
  printf 'x\n' > "$D/notes.txt"
  commit notes
  ep
  [ "$(viol)" = index ]
  git -C "$WORK" rm -q "$D/notes.txt"
  mkdir -p "$D/sub"
  printf 'x\n' > "$D/sub/S06.md"
  commit subdir
  ep
  [ "$(viol)" = index ]
}

@test "the plans directory must hold exactly the index and the plans it lists" {
  KICKOFF="$HEAD_SHA"
  index S01 S02 S09
  commit missing
  ep
  rejected 'a listed plan is missing' index
  restart
  plan S05 '[]' 'adapter/runner/' Five
  commit extra
  ep
  rejected 'a plan is not listed' index
  restart
  printf 'x\n' > "$D/notes.txt"
  commit notes
  ep
  rejected 'a file that is no plan' index
  restart
  mkdir -p "$D/sub"
  printf 'x\n' > "$D/sub/S06.md"
  commit subdir
  ep
  rejected 'a subdirectory' index
  restart
  git -C "$WORK" rm -q "$D/index.json"
  commit noindex
  ep
  rejected 'no index at all' index
  no_case_failed
}

@test "a symlinked plan is a reject" {
  mv "$D/S02.md" "$WORK/S02.md"
  ln -s ../../../S02.md "$D/S02.md"
  commit link
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a malformed index is a reject" {
  for body in 'not json' '{"epic":"other","slices":["S01","S02"]}' '{"epic":"ep","slices":"S01"}' \
              '{"epic":"ep","slices":["S01","S01","S02"]}' '{"epic":"ep","slices":["../S01","S02"]}' \
              '{"epic":"ep","slices":["S01","S02"]}{"epic":"ep","slices":[]}' '{"epic":"ep","slices":[]}'; do
    printf '%s\n' "$body" > "$D/index.json"
    commit "index $body"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(viol)" = index ]
  done
}

@test "an index id with a trailing newline, duplicate keys or extra fields is a reject" {
  for body in '{"epic":"ep","slices":["S01","S02\n"]}' '{"epic":"ep","slices":["S01","S02"],"epic":"other"}' \
              '{"epic":"other","slices":["S01","S02"],"epic":"ep"}' '{"epic":"ep","slices":["S09"],"slices":["S01","S02"]}' \
              '{"epic":"ep","slices":["S01","S02"],"note":"x"}' \
              '{"epic":{"ignored":1},"epic":"ep","slices":["S01","S02"]}' \
              '{"epic":"ep","slices":[["S09"]],"slices":["S01","S02"]}' \
              '{"epic":"ep","slices":{"a":"S09"},"slices":["S01","S02"]}' \
              '{"epic":"other","slices":["S01","S02"],"\u0065pic":"ep"}' \
              '{"\u0065pic":"ep","slices":["S01","S02"]}' '{"epic":"ep","slices":["S0\u0031","S02"]}'; do
    printf '%s\n' "$body" > "$D/index.json"
    commit "index $body"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(viol)" = index ]
  done
}

@test "an index that is not exactly this epic and its distinct slice ids is a reject" {
  for body in 'not json' '{"epic":"other","slices":["S01","S02"]}' '{"epic":"ep","slices":"S01"}' \
              '{"epic":"ep","slices":["S01","S01","S02"]}' '{"epic":"ep","slices":["../S01","S02"]}' \
              '{"epic":"ep","slices":["S01","S02"]}{"epic":"ep","slices":[]}' '{"epic":"ep","slices":[]}' \
              '{"epic":"ep","slices":["S01","S02\n"]}' '{"epic":"ep","slices":["S01","S02"],"epic":"other"}' \
              '{"epic":"other","slices":["S01","S02"],"epic":"ep"}' '{"epic":"ep","slices":["S09"],"slices":["S01","S02"]}' \
              '{"epic":"ep","slices":["S01","S02"],"note":"x"}' \
              '{"epic":{"ignored":1},"epic":"ep","slices":["S01","S02"]}' \
              '{"epic":"ep","slices":[["S09"]],"slices":["S01","S02"]}' \
              '{"epic":"ep","slices":{"a":"S09"},"slices":["S01","S02"]}' \
              '{"epic":"other","slices":["S01","S02"],"\u0065pic":"ep"}' \
              '{"\u0065pic":"ep","slices":["S01","S02"]}' '{"epic":"ep","slices":["S0\u0031","S02"]}'; do
    printf '%s\n' "$body" > "$D/index.json"
    commit "index $body"
    ep
    rejected "$body" index
  done
  no_case_failed
}

@test "an index spread over lines with JSON whitespace passes" {
  printf '{\n  "slices": [\n    "S01",\n    "S02"\n  ],\n  "epic": "ep"\n}\n' > "$D/index.json"
  commit pretty
  ep
  [ "$(j .verdict)" = pass ]
}

@test "an index of more than 64 slices is a reject" {
  # Every listed plan exists, so only the cap can reject it.
  for i in $(seq -f 'S%03g' 65); do printf -- '---\nslice: %s\n---\n' "$i" > "$D/$i.md"; done
  git -C "$WORK" rm -q "$D/S01.md" "$D/S02.md"
  index $(seq -f 'S%03g' 65)
  commit big-index
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

# raw_tree <entries>: a tree object from "mode name hexid" lines exactly as
# given (git mktree would sort, check and canonicalise them).
raw_tree() {
  printf '%s\n' "$1" | perl -ne 'chomp; my ($m,$n,$h)=split / /; print "$m $n\0", pack("H*",$h)' > "$T/tree.raw"
  git -C "$WORK" hash-object -t tree -w --literally "$T/tree.raw"
}

# head_with_dir <dir entries>: HEAD becomes a commit whose docs/slices/ep/
# holds exactly the given raw entries (everything else as at HEAD).
head_with_dir() {
  local ep sl docs root
  ep="$(raw_tree "$1")"
  sl="$(raw_tree "40000 ep $ep")"
  docs="$(raw_tree "40000 slices $sl")"
  root="$(raw_tree "40000 docs $docs
40000 domain $(git -C "$WORK" rev-parse HEAD:domain)
100644 go.mod $(git -C "$WORK" rev-parse HEAD:go.mod)")"
  git -C "$WORK" update-ref refs/heads/main "$(git -C "$WORK" commit-tree -p HEAD -m raw "$root")"
  git -C "$WORK" reset -q --hard HEAD 2>/dev/null || true
}

@test "a duplicate index.json entry in the committed tree is a reject" {
  BAD="$(printf '{"epic":"other","slices":["S01","S02"]}\n' | git -C "$WORK" hash-object -w --stdin)"
  head_with_dir "100644 S01.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S01.md)
100644 S02.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S02.md)
100644 index.json $BAD
100644 index.json $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/index.json)"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a non-canonical file mode in the committed tree is a reject" {
  head_with_dir "100644 S01.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S01.md)
100664 S02.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S02.md)
100644 index.json $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/index.json)"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a duplicated directory on the plans path is a reject" {
  ep_t="$(git -C "$WORK" rev-parse HEAD:docs/slices/ep)"
  sl="$(raw_tree "100644 ep $(printf 'x\n' | git -C "$WORK" hash-object -w --stdin)
40000 ep $ep_t")"
  docs="$(raw_tree "40000 slices $sl")"
  root="$(raw_tree "40000 docs $docs
40000 domain $(git -C "$WORK" rev-parse HEAD:domain)
100644 go.mod $(git -C "$WORK" rev-parse HEAD:go.mod)")"
  git -C "$WORK" update-ref refs/heads/main "$(git -C "$WORK" commit-tree -p HEAD -m raw "$root")"
  git -C "$WORK" reset -q --hard HEAD 2>/dev/null || true
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
  [[ "$(j '.violations[0].detail')" == *"more than once"* ]]
}

@test "a plans path component that is a file is a reject" {
  sl="$(raw_tree "100644 ep $(printf 'x\n' | git -C "$WORK" hash-object -w --stdin)")"
  docs="$(raw_tree "40000 slices $sl")"
  root="$(raw_tree "40000 docs $docs
40000 domain $(git -C "$WORK" rev-parse HEAD:domain)
100644 go.mod $(git -C "$WORK" rev-parse HEAD:go.mod)")"
  git -C "$WORK" update-ref refs/heads/main "$(git -C "$WORK" commit-tree -p HEAD -m raw "$root")"
  git -C "$WORK" reset -q --hard HEAD 2>/dev/null || true
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [[ "$(j '.violations[0].detail')" == *"not a directory"* ]]
}

# move_epic <from> <to>: the committed plans directory renamed, slug inside kept.
move_epic() { git -C "$WORK" mv "docs/slices/$1" "docs/slices/$2"; }

@test "path components compare byte-exactly, never numerically" {
  EPIC=1 D="$WORK/docs/slices/1"
  git -C "$WORK" rm -rq docs/slices/ep
  mkdir -p "$WORK/docs/slices/01"
  D="$WORK/docs/slices/01"; plan S01 '[]' 'adapter/runner/' Registry; plan S02 '[S01]' 'adapter/runner/' Dispatcher; index S01 S02
  commit only-01
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [[ "$(j '.violations[0].detail')" == *"no docs/slices/1/"* ]]
  mkdir -p "$WORK/docs/slices/1"
  D="$WORK/docs/slices/1"; plan S01 '[]' 'adapter/runner/' Registry; plan S02 '[S01]' 'adapter/runner/' Dispatcher; index S01 S02
  commit both
  SCOPE='adapter/'
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[0].file')" = docs/slices/1/S01.md ]
}

@test "an epic slug with a leading hyphen is read" {
  EPIC=-ep
  git -C "$WORK" rm -rq docs/slices/ep
  D="$WORK/docs/slices/-ep"; mkdir -p "$D"
  plan S01 '[]' 'adapter/runner/' Registry; plan S02 '[S01]' 'adapter/runner/' Dispatcher; index S01 S02
  commit hyphen
  run_lib epic-plans.sh "$(snap)" --init-key init --epic -ep --epic-scope "$SCOPE" --final-target main
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
}

@test "a tree whose entries are out of git order is a reject" {
  head_with_dir "100644 index.json $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/index.json)
100644 S02.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S02.md)
100644 S01.md $(git -C "$WORK" rev-parse HEAD:docs/slices/ep/S01.md)"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a directory entry naming a non-tree object never passes" {
  # The trusted fetch's fsck refuses it first (exit 1); the walk's own type
  # check (a routed reject) is defence behind it.
  blob="$(printf 'x\n' | git -C "$WORK" hash-object -w --stdin)"
  sl="$(raw_tree "40000 ep $blob")"
  docs="$(raw_tree "40000 slices $sl")"
  root="$(raw_tree "40000 docs $docs
40000 domain $(git -C "$WORK" rev-parse HEAD:domain)
100644 go.mod $(git -C "$WORK" rev-parse HEAD:go.mod)")"
  git -C "$WORK" update-ref refs/heads/main "$(git -C "$WORK" commit-tree -p HEAD -m raw "$root")"
  git -C "$WORK" reset -q --hard HEAD 2>/dev/null || true
  ep
  if [ "$status" -eq 0 ]; then
    [ "$(j .verdict)" = reject ]
    [[ "$(j '.violations[0].detail')" == *"not a tree object"* ]]
  else
    [ "$status" -eq 1 ]
  fi
}

@test "a symlinked index.json is a reject" {
  mv "$D/index.json" "$WORK/index.json"
  ln -s ../../../index.json "$D/index.json"
  commit link-index
  ep
  [ "$(viol)" = index ]
}

@test "a file name with a control character is a reject" {
  printf 'x\n' > "$D/$(printf 'S0\t1.md')"
  commit ctrl-name
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
}

@test "a plan over 2 MiB is a reject before slice-check reads it" {
  head -c 2097153 /dev/zero | tr '\0' 'x' >> "$D/S02.md"
  commit big-plan
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = size ]
}

@test "a directory of many extra files is a bounded, routed reject" {
  for i in $(seq -f 'X%04g' 300); do printf 'x\n' > "$D/$i.md"; done
  commit many
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
  [ "$(j '.violations[0].detail | length')" -le 600 ]
  [[ "$(j '.violations[0].detail')" == *"more than 130 entries"* ]]
}

@test "an oversized plans tree is refused before its entries are read" {
  # 200 entries of 60-character names: over 16 KiB of tree object.
  for i in $(seq -f '%03g' 200); do printf 'x\n' > "$D/Y$i$(printf 'y%.0s' $(seq 53)).md"; done
  commit big-tree
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = index ]
  [[ "$(j '.violations[0].detail')" == *"over 16 KiB"* ]]
}

@test "a checkout that converts line endings still checks the committed bytes" {
  printf '*.md text eol=crlf\n' > "$WORK/.gitattributes"
  commit attrs
  rm "$D/S01.md" "$D/S02.md"
  git -C "$WORK" checkout -- "$D"
  grep -q $'\r' "$D/S01.md"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[0].plan_sha256')" = "$(git -C "$WORK" show "HEAD:docs/slices/ep/S01.md" | sha256sum | cut -d' ' -f1)" ]
}

@test "no index at all is a reject" {
  git -C "$WORK" rm -q "$D/index.json"
  commit noindex
  ep
  [ "$(viol)" = index ]
}

@test "a plan whose slice id differs from its index entry is a reject" {
  sed -i 's/^slice: S02$/slice: S02-other/' "$D/S02.md"
  commit rename
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = id ]
}

# fm <id> <sed-expression>: edits plan <id>'s text in place.
fm() { sed -i "$2" "$D/$1.md"; }

@test "front matter slice-check would read lossily is a format reject" {
  for e in 's/^slice: S02$/slice: S02\tsuffix/' 's/^slice: S02$/slice: [S02, S09]/' \
           's/^depends_on: \[S01\]$/depends_on: [S01]\ndepends_on: []/' \
           's/^scope_paths: .*/&\nscope_paths: [adapter\/runner\/, docs\/slices\/ep\/S02.md, .github\/]/' \
           's/^slice: S02$/slice: S02\r/'; do
    plan S02 '[S01]' 'adapter/runner/' Dispatcher
    fm S02 "$e"
    commit "lossy $e"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(j '[.violations[] | select(.slice == "S02") | .rule] | join(",")')" == *format* ]]
  done
}

# no_evidence: slice-check never ran in this run (its records live here).
no_evidence() { [ ! -e "$ARB_TRUSTED_ROOT/evidence/run-0001/plan" ]; }

# as_read <ids>: the violations the check must report of these plans, as JSON: for each plan plan-strict.pl refuses, in this order, just what it says of it.
as_read() {
  local id
  for id; do
    printf '{"slice": "%s", "fm": ' "$id"
    perl "$LIB/plan-strict.pl" < "$D/$id.md" || return 1
    printf '}\n'
  done | jq -s '[.[] | select(.fm.ok == false) | {slice, rule: .fm.rule, detail: .fm.detail}]'
}

# refuses <ids>: the check rejects HEAD, whose index lists these plans. It gives the
# reader the bytes of each, reports what the reader refuses and nothing else, and
# stops there. What the reader should refuse is tested in plan-strict.bats.
refuses() {
  local id n=0 blobs=() given=()
  for id; do
    blobs+=("HEAD:docs/slices/$EPIC/$id.md") given+=("$T/read/$n")
    n=$((n + 1))
  done
  as_read "$@" > "$T/want"
  rm -rf "$T/read"
  mkdir "$T/read"
  PATH="$T/stubs:$PATH" ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(j '.slices == []')" = true ]
  # Not by j, whose jq -r would print a string holding the array as the array.
  diff <(jq -S . "$T/want") <(printf '%s' "$output" | jq -S .violations)
  [ "$(find "$T/read" -type f | wc -l)" -eq $# ]
  diff <(git -C "$WORK" rev-parse "${blobs[@]}") <(git hash-object --no-filters "${given[@]}")
  no_evidence
}

# record_reader: in refuses, what plan-strict.pl is given goes to $T/read/<n> too, one
# file for each call.
record_reader() {
  mkdir -p "$T/stubs"
  cat > "$T/stubs/perl" <<EOF
#!/bin/sh
case "\$1" in
  */plan-strict.pl)
    n=0
    while [ -e "$T/read/\$n" ]; do n=\$((n + 1)); done
    tee "$T/read/\$n" | "$(command -v perl)" "\$@" ;;
  *) exec "$(command -v perl)" "\$@" ;;
esac
EOF
  chmod +x "$T/stubs/perl"
}

@test "every plan of the strict reader's tables is read as committed and reported as read; corrected in place, all pass" {
  local i n=0 per=16 round table ids=(S01) case_names=()
  record_reader
  # Rounds of one run, 16 plans in each (the cheapest split: a slice that passes
  # costs more than a round). Every round has the same ids, so each slice is given
  # one plan after another. The ids are in no order.
  for ((i = 1; i < per; i++)); do ids+=("Plan$((i * 29 % 97))"); done
  # Each case's plan, numbered, whatever the reader makes of it, and built with the
  # id of the slice it is for.
  mkdir "$T/cases"
  plan_cases_setup "${ids[0]}"
  is_read() {
    mv "$T/plan.md" "$T/cases/$n"
    case_names[n]="$1"
    n=$((n + 1))
    plan_cases_setup "${ids[n % per]}"
  }
  is_refused() { is_read "$1"; }
  for table in $(compgen -A function cases_); do "$table"; done
  [ -z "${FAILED:-}" ]
  [ "$n" -eq 144 ] # all the cases there are, so none is lost unseen
  git -C "$WORK" rm -q "$D/S01.md" "$D/S02.md"
  index "${ids[@]}"
  for ((round = 0; round * per < n; round++)); do
    for ((i = 0; i < per && round * per + i < n; i++)); do
      echo "round $round, ${ids[i]}: ${case_names[round * per + i]}"
      cp "$T/cases/$((round * per + i))" "$D/${ids[i]}.md"
    done
    commit "round $round"
    refuses "${ids[@]}"
  done
  for i in "${ids[@]}"; do plan "$i" '[]' 'adapter/runner/' "$i"; done
  commit corrected
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
  [ "$(j '[.slices[] | "\(.id)=\(.status)"] | join(" ")')" = "$(printf '%s=ready\n' "${ids[@]}" | paste -sd' ')" ]
}

@test "one refused plan rejects the epic, by either rule, first or last in the index, after a round that passed" {
  local id line
  record_reader
  KICKOFF="$HEAD_SHA"
  ep
  [ "$(j .verdict)" = pass ]
  rm -rf "$ARB_TRUSTED_ROOT/evidence"
  for line in 'extra_key: x' 'contract: maybe'; do
    for id in S01 S02; do
      restart
      fm "$id" "s/^slice: .*/&\n$line/"
      commit "$id $line"
      refuses S01 S02
      [ "$(jq length "$T/want")" -eq 1 ]
    done
  done
}

@test "plans in every form the strict reader allows pass slice-check, read the same" {
  # slice-check has its own, lenient reader, so its answer on these forms is
  # not settled by plan-strict.bats.
  hide $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [a](guide.md)\nRun ``go test`` here, then `x`.\n***\n> a quote\n1. a numbered item\n- > [note] quoted prose\n\xef\xbc\x91. [note] prose\n\n* * *\n- - -\n_ _ _\n1. [a](b.md)\n2. [c](d.md)\n\n3. [e](f.md)\nprose\n\n4. [g](h.md)\n```\nx\n```\n5. [i](j.md)\n- [empty]()'
  fm S02 "s/^slice: S02\$/&\ntitle: Fix the user's workflow/"
  fm S02 's/^depends_on: \[S01\]$/depends_on:\n  - S01/'
  plan S03 '[]' 'adapter/runner/' Boxes $'- [n/a] skipped\n- [a link](https://example.com)\n- [guide](guide.md "Guide")\n- [g2](g.md \'T\')\n- [x] done\n1. [a](b.md)\n- [ ]'
  plan S04 '[]' 'adapter/runner/' Nested '   - [ ] a sub-step where a<b'
  fm S04 '/make it pass$/d'
  plan S05 '[]' 'adapter/runner/' Fence $'```sh\n#a comment, not a heading\necho ok\n```'
  plan S06 '[]' 'adapter/runner/' TabCloser $'```sh\necho ok\n```\t\n- [ ] a step after the fence'
  index S01 S02 S03 S04 S05 S06
  commit forms
  ep
  j '.violations[]'
  [ "$(j .verdict)" = pass ]
  [ "$(j '[.slices[] | "\(.id)=\(.status)"] | join(" ")')" = "S01=ready S02=ready S03=ready S04=ready S05=ready S06=ready" ]
  [ "$(j '.slices[1].depends_on | join(",")')" = S01 ]
}

@test "every field slice-check reads is bounded before it runs" {
  LONG="$(printf 'c%.0s' $(seq 200000))"
  for e in "s/^consumes: \\[\\]\$/consumes: [$LONG]/" \
           "s/^root_test: .*/root_test: adapter\\/runner:T$LONG/" \
           "s/^slice: S02\$/&\\ntitle: $LONG/" \
           's/^slice: S02$/&\nextra_key: x/'; do
    plan S02 '[S01]' 'adapter/runner/' Dispatcher
    printf '%s\n' "$e" > "$T/sed"
    sed -i -f "$T/sed" "$D/S02.md"
    commit "bounded"
    rm -rf "$ARB_TRUSTED_ROOT/evidence"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
    no_evidence
  done
}

@test "many task headings, checkboxes or halt lines in a small plan are a bounded reject" {
  for body in "$(for i in $(seq 40); do printf '## Task %s\n- [ ] s\n' "$i"; done)" \
              "$(for i in $(seq 600); do printf -- '- [ ] s%s\n' "$i"; done)" \
              "$(for i in $(seq 40); do printf 'GAP: g%s\n' "$i"; done)"; do
    plan S01 '[]' 'adapter/runner/' Registry "$body"
    commit many
    rm -rf "$ARB_TRUSTED_ROOT/evidence"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
    no_evidence
  done
}

@test "a halt line over 500 characters is a format reject; a long one under it is cut, and halts" {
  plan S01 '[]' 'adapter/runner/' Registry "GAP: $(printf 'h%.0s' $(seq 100000))"
  commit huge-halt
  rm -rf "$ARB_TRUSTED_ROOT/evidence"
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *format* ]]
  no_evidence
  plan S01 '[]' 'adapter/runner/' Registry "GAP: $(printf 'h%.0s' $(seq 450))"
  commit long-halt
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[0].status')" = halted ]
  [ "$(j '.slices[0].halts[0].text | length')" -le 300 ]
  [ "$(wc -c < "$ARB_TRUSTED_ROOT/epics/ep/checks/run-0001/$HEAD_SHA.json")" -lt 20000 ]
  [ "$(find "$ARB_TRUSTED_ROOT/evidence" -type f -size +20k | wc -l)" -eq 0 ]
}

@test "a halt line of 455 characters halts, its text cut to 300" {
  plan S01 '[]' 'adapter/runner/' Registry "GAP: $(printf 'h%.0s' $(seq 450))"
  commit long-halt
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[0].status')" = halted ]
  [ "$(j '.slices[0].halts[0].text | length')" -le 300 ]
  [ "$(wc -c < "$ARB_TRUSTED_ROOT/epics/ep/checks/run-0001/$HEAD_SHA.json")" -lt 20000 ]
  [ "$(find "$ARB_TRUSTED_ROOT/evidence" -type f -size +20k | wc -l)" -eq 0 ]
}

@test "a result over the output budget is a small routed reject; the record keeps it all" {
  # 14 slices, each halting on 32 lines of 300 four-byte characters: over
  # 512 KiB of halt text in the result.
  g="GAP: $(printf '\xf0\x9f\x98\x80%.0s' $(seq 295))"
  body="$(for i in $(seq 32); do printf '%s\n' "$g"; done)"
  ids=""
  for i in $(seq -f 'H%02g' 14); do plan "$i" '[]' 'adapter/runner/' "N$i" "$body"; ids="$ids $i"; done
  git -C "$WORK" rm -q "$D/S01.md" "$D/S02.md"
  index $ids
  commit big-result
  ep
  [ "$status" -eq 0 ]
  [ "${#output}" -lt 4096 ]
  printf '%s' "$output" | jq -e . >/dev/null
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = size ]
  R="$ARB_TRUSTED_ROOT/epics/ep/checks/run-0001/$HEAD_SHA.json"
  [ "$(jq -r .verdict "$R")" = reject ]
  [ "$(jq '.full_result.slices | length' "$R")" -eq 14 ]
}

@test "halt lines indented with Unicode spaces count toward the cap" {
  plan S01 '[]' 'adapter/runner/' Registry "$(for i in $(seq 33); do printf '\xe2\x80\x83GAP: g%s\n' "$i"; done)"
  commit em-space
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *format* ]]
}

@test "aggregate slice-check work over the epic is bounded before it runs" {
  # One slice consuming 64 names from 33 direct dependencies: 2112 lookups.
  ids=""
  for i in $(seq -f 'P%02g' 33); do plan "$i" '[]' 'adapter/runner/' "N$i"; ids="$ids $i"; done
  names="$(seq -f 'C%02g' 64 | paste -sd, - | sed 's/,/, /g')"
  CONSUMES="$names" plan S02 "[$(echo $ids | sed 's/ /, /g')]" 'adapter/runner/' Dispatcher
  index S01 S02 $ids
  commit dense
  rm -rf "$ARB_TRUSTED_ROOT/evidence"
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = size ]
  no_evidence
}

@test "a long step line, or too much step text, is a format reject before slice-check" {
  long="- [ ] $(for i in $(seq 40000); do printf 'xadapter/runner:TestRegistry_Rootx '; done)"
  many="$(for i in $(seq 400); do printf -- '- [ ] %s\n' "$(printf 'y%.0s' $(seq 100))"; done)"
  one="- [ ] $(printf 'z%.0s' $(seq 600))"
  for body in "$long" "$many" "$one"; do
    plan S01 '[]' 'adapter/runner/' Registry "$body"
    commit long-steps
    rm -rf "$ARB_TRUSTED_ROOT/evidence"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
    no_evidence
  done
}

@test "front matter over 16 KiB is a format reject before slice-check" {
  plan S01 '[]' 'adapter/runner/' Registry
  c="$(for i in $(seq 400); do printf '# %s\n' "$(printf 'c%.0s' $(seq 60))"; done)"
  printf '%s\n' "$c" > "$T/c"
  sed -i "1r $T/c" "$D/S01.md"
  commit big-fm
  rm -rf "$ARB_TRUSTED_ROOT/evidence"
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *format* ]]
  no_evidence
}

@test "consumed names over 512 across the epic are bounded before slice-check runs" {
  names="$(seq -f 'C%02g' 64 | paste -sd, - | sed 's/,/, /g')"
  ids=""
  for i in $(seq -f 'Q%02g' 9); do CONSUMES="$names" plan "$i" '[]' 'adapter/runner/' "N$i"; ids="$ids $i"; done
  index S01 S02 $ids
  commit many-consumes
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(viol)" = size ]
}

# hide <body>: S01 with its real task replaced by <body>.
hide() {
  plan S01 '[]' 'adapter/runner/' Registry
  perl -0pi -e 's/## Task 1: build it\n.*\z//s' "$D/S01.md"
  printf '%s\n' "$1" >> "$D/S01.md"
}

@test "work hidden in a list-item fence, indented code or raw HTML is a format reject" {
  for body in $'## Task 1: t\n- ```text\n  - [ ] adapter/runner:TestRegistry_Root driving Registry\n  ```' \
              $'## Task 1: t\nprose\n\n    - [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n\t- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'<pre>\n## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n</pre>' \
              $'## Task 1: t\n  <div>\n- [ ] adapter/runner:TestRegistry_Root driving Registry'; do
    hide "$body"
    commit hidden
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
  done
  # Nested steps indented by up to three spaces, and a<b in prose, are fine.
  hide $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n   - [ ] a sub-step where a<b'
  commit nested
  ep
  [ "$(j .verdict)" = pass ]
}

@test "Markdown-ambiguous lines holding the only work are a format reject" {
  for body in $'## Task 1: t\n```\ncode\n    ```\n## Task 2: u\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n```' \
              $'## Task 1: t\n- <pre>\n  - [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\nNotes\n-----\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\nNotes\n=====\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n  ## Notes\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n- ## Notes\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n  ```\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n  ```' \
              $'## Task 1: t\n```a`b\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n- [ ]adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [x](' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n+ [ ] plus bullet' \
              $'## Task 1: t\n```\ncode\n  ```\nprose\n```\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n#\n- [ ] adapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n> + [ ] quoted' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n1. [X] ordered' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n  + [ ] nested plus' \
              $'## Task 1: t\n- [ ]\tadapter/runner:TestRegistry_Root driving Registry' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [X](<missing)' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [g](a(b).md)' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [g](guide.md (Guide))' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [X\\](guide.md)' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [a`](x.md)`' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [g](a\x01b.md)' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n+\n  [X] another item' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n1.\n   [X] another item' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [<https://example.test/](guide.md)>' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [<span a="](guide.md)">' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\nsome prose\n2. [X] after a paragraph' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n1. a\n   more\n2. [X] after a continuation' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [X]( "two words")' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry | notes\n--- | ---' $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n|:-|-:|' \
              $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry |\n:---:' $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry |\n  ---:'; do
    hide "$body"
    commit ambiguous
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
  done
  hide $'## Task 1: t\n- [ ] adapter/runner:TestRegistry_Root driving Registry\n- [a](guide.md)\nRun ``go test`` here, then `x`.\n***\n> a quote\n1. a numbered item\n- > [note] quoted prose\n\xef\xbc\x91. [note] prose\n\n* * *\n- - -\n_ _ _\n1. [a](b.md)\n2. [c](d.md)\n\n3. [e](f.md)\nprose\n\n4. [g](h.md)\n```\nx\n```\n5. [i](j.md)\n- [empty]()'
  commit plain
  ep
  [ "$(j .verdict)" = pass ]
}

@test "the checkbox total is counted in bytes, not characters" {
  plan S01 '[]' 'adapter/runner/' Registry "$(for i in $(seq 30); do printf -- '- [ ] %s\n' "$(printf '\xe2\x82\xac%.0s' $(seq 400))"; done)"
  commit multibyte
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *format* ]]
}

@test "a fence closed by a line with a trailing tab is closed" {
  plan S01 '[]' 'adapter/runner/' Registry $'```sh\necho ok\n```\t\n- [ ] a step after the fence'
  commit tab-closer
  ep
  [ "$(j .verdict)" = pass ]
}

@test "tasks or steps inside a fence are a format reject" {
  for body in $'```\n## Task 2: fenced\n- [ ] adapter/runner:TestRegistry_Root\n```' \
              $'~~~~\n```\n- [x] inner\n~~~~' $'````\n```\n- [x] inner\n````' \
              $'```\n## Task 2: fenced heading\n```\n- [ ] a step slice-check gives the fenced task' \
              $'```go\n- [ ] unterminated fence' \
              $'- item\n    ```\n    - [ ] adapter/runner:TestRegistry_Root nested\n    ```' \
              $'<!--\n## Task 2: hidden\n- [ ] hidden step\n-->' $'```sh\n# sample\n```\n- [ ] after'; do
    plan S01 '[]' 'adapter/runner/' Registry "$body"
    commit fenced
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
  done
  plan S01 '[]' 'adapter/runner/' Registry $'```sh\n#a comment, not a heading\necho ok\n```'
  commit plain-fence
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a checkbox marker that is not exactly [ ], [x] or [n/a] is a format reject" {
  for box in '- [X] upper' '- [xx] long' '- [  ] wide' '- [N/A] caps' '-  [ ] spaced' '* [nope] five' '- [ unclosed' \
             '- [X](' '- [X](no close'; do
    plan S01 '[]' 'adapter/runner/' Registry "$box"
    commit "box $box"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* ]]
  done
  plan S01 '[]' 'adapter/runner/' Registry $'- [n/a] skipped\n- [a link](https://example.com)\n- [guide](guide.md "Guide")\n- [g2](g.md \'T\')\n- [x] done\n1. [a](b.md)\n- [ ]'
  commit good-boxes
  ep
  [ "$(j .verdict)" = pass ]
}

@test "front matter tokens are exact: empty slots refused, prose apostrophes kept" {
  for e in 's/^depends_on: \[S01\]$/depends_on: [, S01, ,]/' 's/^produces: \[Dispatcher\]$/produces: [Dispatcher, ]/' \
           's/^depends_on: \[S01\]$/depends_on:\n  - S01\n  - /' \
           "s/^slice: S02\$/&\\ncontract: $(printf '\v')true/" "s/^slice: S02\$/&\\ncontract: true$(printf '\f')/" "s/^slice: S02\$/&\\ncontract: true$(printf '\xc2\xa0')/" \
           "s/^slice: S02\$/&\\ntitle: a$(printf '\x1b')b/" "s/^slice: S02\$/&\\ntitle: a$(printf '\xc2\x9b')b/" \
           's/^entry_point: Dispatcher$/entry_point: .Existing/' 's/^consumes: \[\]$/consumes: [.Existing]/' \
           's/^consumes: \[\]$/consumes: [thing.]/' 's/^consumes: \[\]$/consumes: [a.b.c]/'; do
    plan S02 '[S01]' 'adapter/runner/' Dispatcher
    printf '%s\n' "$e" > "$T/sed"
    sed -i -f "$T/sed" "$D/S02.md"
    commit "tokens"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *format* || "$(viol)" == *contract* ]]
  done
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  fm S02 "s/^slice: S02\$/&\ntitle: Fix the user's workflow/"
  fm S02 's/^depends_on: \[S01\]$/depends_on:\n  - S01/'
  commit prose
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[1].depends_on | join(",")')" = S01 ]
}

@test "a Unicode noncharacter is refused with its own diagnostic" {
  plan S01 '[]' 'adapter/runner/' Registry "$(printf 'text \xef\xbf\xbf here')"
  commit nonchar
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '.violations[0].detail')" == *noncharacter* ]]
  plan S01 '[]' 'adapter/runner/' Registry "$(printf 'text \xff here')"
  commit malformed
  ep
  [[ "$(j '.violations[0].detail')" == *"not valid UTF-8"* ]]
}

@test "a plan that is not valid UTF-8 is a format reject, so no halt hides" {
  plan S01 '[]' 'adapter/runner/' Registry "$(printf 'GAP: \xff undecided')"
  commit bad-utf8
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *format* ]]
}

@test "unsafe or glob-shaped scope entries are a routed reject, never a crash" {
  for sc in 'adapter/runner/, ../x/' 'adapter/runner/, /abs/' 'adapter/runner/, adapter/*' \
            "adapter/runner/, adapter/:(glob)x/" 'adapter/runner/, adapter/run ner/'; do
    plan S01 '[]' "$sc" Registry
    commit "unsafe $sc"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
  done
}

@test "an over-long id or dependency name is a routed reject" {
  LONGDEP="$(printf 'd%.0s' $(seq 300000))"
  plan S02 "[S01, $LONGDEP]" 'adapter/runner/' Dispatcher
  commit long-dep
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = reject ]
}

@test "an entry point produced only by an undeclared sibling is a reject" {
  # S02 names Registry (S01's) as its entry point without depending on S01.
  plan S02 '[]' 'adapter/runner/' Dispatcher
  fm S02 's/^entry_point: Dispatcher$/entry_point: Registry/'
  fm S02 's/driving Dispatcher$/driving Registry/'
  commit undeclared
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.slice == "S02") | .detail] | join(" ")')" == *"entry_point is not produced"* ]]
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  fm S02 's/^entry_point: Dispatcher$/entry_point: Registry/'
  commit declared
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a qualified entry point matched only by an undeclared sibling's name is a reject" {
  plan S02 '[]' 'adapter/runner/' Dispatcher
  fm S02 's/^entry_point: Dispatcher$/entry_point: runner.Registry/'
  commit qualified
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.slice == "S02") | .detail] | join(" ")')" == *"entry_point is not produced"* ]]
}

@test "an entry point only an undeclared sibling produces is a reject; declared, it passes" {
  for entry in runner.Registry Registry; do
    plan S02 '[]' 'adapter/runner/' Dispatcher
    fm S02 "s/^entry_point: Dispatcher\$/entry_point: $entry/"
    [ "$entry" != Registry ] || fm S02 's/driving Dispatcher$/driving Registry/'
    commit "undeclared $entry"
    ep
    if [ "$status" -ne 0 ] || [ "$(j .verdict)" != reject ] ||
       [[ "$(j '[.violations[] | select(.slice == "S02") | .detail] | join(" ")')" != *"entry_point is not produced"* ]]; then
      FAILED+="$entry: exit $status, printed ${output:0:400}"$'\n'
    fi
  done
  no_case_failed
  # The same run again, only S02 corrected: this also proves that a later round
  # re-checks an unchanged plan (S01), looks the producer up again though the index
  # and the entry point are the same (so Registry comes last above), and can pass.
  plan S02 '[S01]' 'adapter/runner/' Dispatcher
  fm S02 's/^entry_point: Dispatcher$/entry_point: Registry/'
  commit declared
  ep
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ]
}

@test "an entry point defined on the base passes, even if an unrelated sibling also lists it" {
  plan S01 '[]' 'adapter/runner/' Existing
  plan S02 '[]' 'adapter/runner/' Dispatcher
  fm S02 's/^entry_point: Dispatcher$/entry_point: Existing/'
  commit base-entry
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a consumed name produced only by an undeclared sibling is a reject" {
  CONSUMES=Registry plan S02 '[]' 'adapter/runner/' Dispatcher
  commit consume-undeclared
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.slice == "S02") | .rule] | join(",")')" == *3* ]]
}

@test "an entry point produced by a transitive dependency passes" {
  # Consumed names resolve through direct dependencies only (slice-check rule 3).
  plan S03 '[S02]' 'adapter/runner/' Three
  fm S03 's/^entry_point: Three$/entry_point: Registry/'
  index S01 S02 S03
  commit transitive
  ep
  [ "$(j .verdict)" = pass ]
}

@test "a plan slice-check rejects is a reject, carrying its violations" {
  printf '## Task 2: prose only\nNothing to tick.\n' >> "$D/S01.md"
  commit stepless
  ep
  [ "$(j .verdict)" = reject ]
  [ "$(j '[.violations[] | select(.slice == "S01") | .rule] | join(",")')" = 4 ]
}

@test "depends_on naming an unlisted slice is a reject" {
  plan S02 '[S01, S07]' 'adapter/runner/' Dispatcher
  commit unknown
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *deps* ]]
}

@test "a dependency cycle is a reject, naming what is in or behind it" {
  plan S01 '[S02]' 'adapter/runner/' Registry
  plan S03 '[S02]' 'adapter/runner/' Three
  index S01 S02 S03
  commit cycle
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *cycle* ]]
  [[ "$(j '.violations[] | select(.rule == "cycle") | .detail')" == *"in or depending on a cycle"*S03* ]]
}

@test "a scope outside the epic scope is a reject" {
  plan S01 '[]' 'domain/thing/' Registry
  commit outside
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *scope* ]]
}

@test "a scope covering sibling plans or the index is a reject" {
  for sc in 'adapter/runner/, docs/slices/ep/' 'adapter/runner/, docs/slices/ep/index.json' \
            'adapter/runner/, docs/slices/ep/S02.md' 'adapter/runner/, docs/'; do
    plan S01 '[]' "$sc" Registry
    commit "sib $sc"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *scope* ]]
  done
}

@test "sibling plans and the index stay reserved under a broad epic scope" {
  SCOPE='adapter/,docs/'
  for sc in 'adapter/runner/, docs/' 'adapter/runner/, docs/slices/' 'adapter/runner/, docs/slices/ep/' \
            'adapter/runner/, docs/slices/ep/index.json' 'adapter/runner/, docs/slices/ep/S02.md' 'adapter/runner/, docs/slices'; do
    plan S01 '[]' "$sc" Registry
    commit "broad $sc"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(j '[.violations[] | select(.rule == "scope") | .detail] | join(" ")')" == *reserved* ]]
  done
}

@test "a scope that does not cover the slice's own plan is a reject" {
  # slice-check reads a snapshot outside the work tree, so the epic check
  # holds rule 2's own-plan requirement itself.
  sed -i 's|, docs/slices/ep/S01.md\]|]|' "$D/S01.md"
  commit no-own
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.rule == "scope") | .detail] | join(" ")')" == *"own plan"* ]]
}

@test "a root test package must lie in the epic scope, not under the slice's own plan" {
  plan S01 '[]' 'adapter/runner/' Registry
  sed -i 's|^root_test: .*|root_test: docs/slices/ep/S01.md/sub:TestRegistry_Root|; s|write adapter/runner:TestRegistry_Root|write docs/slices/ep/S01.md/sub:TestRegistry_Root|' "$D/S01.md"
  commit root-under-plan
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '[.violations[] | select(.rule == "scope") | .detail] | join(" ")')" == *"root test package"* ]]
}

@test "epic-scope containment is by path component, not raw prefix" {
  SCOPE='adapter/runner'
  plan S01 '[]' 'adapter/runner/, adapter/runnerx/' Registry
  commit near
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(j '.violations[] | select(.rule == "scope") | .detail')" == *runnerx* ]]
  plan S01 '[]' 'adapter/runner/' Registry
  commit near-ok
  ep
  [ "$(j .verdict)" = pass ]
}

@test "an unnormalised scope entry is a reject" {
  # Each lies under the epic scope by raw prefix, so only normalisation
  # can refuse it.
  for sc in 'adapter/runner/, adapter//x/' 'adapter/runner/, adapter/./x/' 'adapter/runner/, ./cmd/'; do
    plan S01 '[]' "$sc" Registry
    commit "dot $sc"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [[ "$(j '[.violations[] | .detail] | join(" ")')" == *"normalised"* ]]
  done
}

@test "a scope reaching .github/ is a reject" {
  for sc in '.github/' '.github/workflows/' '.gith'; do
    plan S01 '[]' "$sc" Registry
    commit "gh $sc"
    ep
    [ "$(j .verdict)" = reject ]
    [[ "$(viol)" == *scope* ]]
  done
}

@test "a plan's contract flag is read from its front matter" {
  sed -i 's/^slice: S01$/slice: S01\ncontract: true/' "$D/S01.md"
  commit contract
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '[.slices[] | "\(.id)=\(.contract)"] | join(" ")')" = "S01=true S02=false" ]
}

@test "a contract flag that is not exactly true or false, or given twice, is a reject" {
  for c in 'contract: maybe' 'contract:' 'contract: [true]' 'contract: "true"' \
           "$(printf 'contract: false\ncontract: true')" "contract: $(printf 'x%.0s' $(seq 2000))"; do
    plan S01 '[]' 'adapter/runner/' Registry
    # The line goes through a file: a 200 000-character value is too long for
    # an argument.
    printf '%s\n' "$c" > "$T/cline"
    awk 'NR == FNR { c = c (FNR > 1 ? "\n" : "") $0; next } FNR == 2 { print; print c; next } { print }' \
      "$T/cline" "$D/S01.md" > "$T/p" && mv "$T/p" "$D/S01.md"
    commit "contract"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(viol)" = contract ]
  done
}

@test "an unknown key naming contract is a format violation, a bad contract value a contract one" {
  plan S01 '[]' 'adapter/runner/' Registry
  fm S01 's/^slice: S01$/&\nsubcontract: true/'
  commit subcontract
  ep
  [ "$(viol)" = format ]
  plan S01 '[]' 'adapter/runner/' Registry
  fm S01 's/^slice: S01$/&\ncontract: maybe/'
  commit badcontract
  ep
  [ "$(viol)" = contract ]
}

@test "a malformed contract list is a contract violation" {
  for c in 'contract: [true,]' 'contract: [true' 'contract:[true]'; do
    plan S01 '[]' 'adapter/runner/' Registry
    fm S01 "s/^slice: S01\$/&\\n$c/"
    commit "clist $c"
    ep
    [ "$(viol)" = contract ]
  done
}

@test "contract mentioned only in the body is not a flag" {
  plan S01 '[]' 'adapter/runner/' Registry 'contract: true'
  commit body
  ep
  [ "$(j .verdict)" = pass ]
  [ "$(j '.slices[0].contract')" = false ]
}

@test "a scope under .github/ in a nested path is not the CI directory" {
  plan S01 '[]' 'adapter/runner/, adapter/.github/' Registry
  commit nested
  ep
  [ "$(j .verdict)" = pass ]
}

@test "two slice ids that normalise to one attempt slug are a reject" {
  plan s01 '[]' 'adapter/runner/' Lower
  index S01 S02 s01
  commit clash
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *slug* ]]
}

@test "an attempt slug of exactly 60 characters, after normalisation, passes" {
  # ep- + id + -a99: the id normalises to 53 characters; its dots and
  # underscores collapse to single dashes, as init.sh does.
  ID="S01.$(printf 'x%.0s' $(seq 25))__$(printf 'y%.0s' $(seq 23))"
  git -C "$WORK" rm -q "$D/S01.md"
  plan "$ID" '[]' 'adapter/runner/' Registry
  plan S02 "[$ID]" 'adapter/runner/' Dispatcher
  index "$ID" S02
  commit sixty
  ep
  [ "$(j .verdict)" = pass ]
  P="$(j '.slices[0].attempt_prefix')"
  [ "$(( ${#P} + 2 ))" -eq 60 ]
  SLUG="$(printf '%s' "ep-${ID}-a99" | tr '[:upper:]' '[:lower:]' | tr -cs 'a-z0-9' '-' | sed 's/^-*//; s/-*$//')"
  [ "${P}99" = "$SLUG" ]
}

@test "an attempt branch equal to the epic branch or the final target is a reject" {
  for tgt in arb/ep-s01-a1 arb/ep-s02-a37 arb/ep-s01-a1/integration arb; do
    TARGET="$tgt"
    ep
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(viol)" = slug ]
  done
  TARGET=epic/x
  for fin in arb/ep-s02-a99 arb/ep-s02-a99/x; do
    run_lib epic-plans.sh "$(snap)" --init-key init --epic "$EPIC" --epic-scope "$SCOPE" --final-target "$fin"
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = reject ]
    [ "$(viol)" = slug ]
  done
  # A sibling name sharing a prefix, not a path component, is no conflict.
  TARGET=arb/ep-s01-a1x
  ep
  [ "$(j .verdict)" = pass ]
}

@test "an attempt slug over 60 characters is a reject" {
  LONG="S01-$(printf 'x%.0s' $(seq 52))"
  git -C "$WORK" rm -q "$D/S01.md"
  plan "$LONG" '[]' 'adapter/runner/' Registry
  plan S02 "[$LONG]" 'adapter/runner/' Dispatcher
  index "$LONG" S02
  commit long
  ep
  [ "$(j .verdict)" = reject ]
  [[ "$(viol)" == *slug* ]]
}

# --- bad input (exit 2) ------------------------------------------------------

@test "a bad epic slug is bad input" {
  for e in '' EP 'ep/x' "$(printf 'e%.0s' $(seq 31))"; do
    run_lib epic-plans.sh "$(snap)" --init-key init --epic "$e" --epic-scope "$SCOPE" --final-target main
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "an epic scope that is empty, unsafe or reaches .github/ is bad input" {
  for s in '' '/abs/' 'a\\b/' '../x/' 'a//b/' '.github/' '.github/workflows/' '.github' '.' 'adapter/*' 'a b/' 'a/,,b/' "$(printf 'a/\nb/')"; do
    SCOPE="$s"
    ep
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "an epic scope entry is validated literally, never glob-expanded" {
  # A file in the caller's directory that the pattern would match.
  mkdir -p "$T/cwd" && : > "$T/cwd/adapterx"
  cd "$T/cwd"
  SCOPE='adapter*'
  ep
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "a distinct component beside .github is in scope when the epic scope names it" {
  SCOPE='adapter/,.gith'
  plan S01 '[]' 'adapter/runner/, .gith' Registry
  commit near-gh
  ep
  [ "$(j .verdict)" = pass ]
}

@test "an epic branch that is main or the final target is refused" {
  TARGET=main
  ep
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  TARGET=release
  run_lib epic-plans.sh "$(snap)" --init-key init --epic "$EPIC" --epic-scope "$SCOPE" --final-target release
  [ "$status" -eq 2 ]
}

@test "flags are required and given once" {
  run_lib epic-plans.sh "$(snap)" --init-key init --epic-scope "$SCOPE" --final-target main
  [ "$status" -eq 2 ]
  run_lib epic-plans.sh "$(snap)" --init-key init --epic "$EPIC" --final-target main
  [ "$status" -eq 2 ]
  run_lib epic-plans.sh "$(snap)" --init-key init --epic "$EPIC" --epic-scope "$SCOPE"
  [ "$status" -eq 2 ]
  ep --epic other
  [ "$status" -eq 2 ]
  ep --bogus
  [ "$status" -eq 2 ]
}

# --- trusted state (exit 1) ----------------------------------------------------

@test "a missing init output fails" {
  run_lib epic-plans.sh '{}' --init-key init --epic "$EPIC" --epic-scope "$SCOPE" --final-target main
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}
