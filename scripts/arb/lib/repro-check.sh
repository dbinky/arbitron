#!/bin/sh
# repro-check.sh: ARB-fix's "reproducing test first" rule (ARB design §9): the
# plan's root test must fail on the branch before the fix, and the fix must
# leave the reproducing test as it was.
#
#   repro-check.sh --init-key <key> --slice-key <key> red
#   repro-check.sh --init-key <key> --slice-key <key> --red-key <key> kept
#
# TRUSTED (trust.sh): the init output at --init-key, the approved plan record
# the slice object at --slice-key names (its root_tests), the gate evidence
# gates.sh wrote for the commit, and this script's own red records. Everything
# else on stdin is ignored, so a doer cannot claim a reproduction.
#
# RED judges the work tree's HEAD, fetched into the trusted repo (the work tree
# must be clean, and the init base must still be the merge-base of HEAD and the
# target). It needs gates.sh's summary for HEAD (run with at least build and
# go-tests): <trusted root>/evidence/<run_id>/<HEAD>/summary.json, for this
# run and base, from the gate container. HEAD is red when:
#   - base..HEAD changes something, and only test files: *_test.go or a path
#     with a testdata/ directory; and, only when the plan has a Vitest root,
#     a dashboard/src/ file named *.test.ts or *.test.tsx (a Go-only plan
#     keeps the Go-only policy, in both modes);
#   - for Go root tests ("<dir>:Test..."): the build gate passed (a test
#     that does not compile reproduces nothing); the go-tests gate failed,
#     and every Go root test ("<module>/<dir> <Name>", the module read from
#     go.mod at HEAD) is in the summary's new_failures; each is defined
#     ("func <Name>(") in a *_test.go file of its own directory at HEAD;
#   - for Vitest root tests (decision 0032: a dir under dashboard/src and a
#     file name *.test.ts or *.test.tsx; the root test is the file): each is
#     changed by base..HEAD (an untouched file that happens to fail is not a
#     reproduction: root_test_not_changed); the
#     summary's dashboard_tests show tsc passing and vitest failing, and
#     each root file "fail" (at least one failed assertion; a file that
#     errored without one is "error", not a reproduction); each file exists
#     at HEAD.
# The gates a plan's roots need must have run: build and go-tests for a Go
# root, the dashboard gate with dashboard_tests for a Vitest root. A summary
# missing them is refused, not judged.
#
# WHAT RED PROVES. Branch code produced the evidence, so a test can make
# itself fail on purpose, or print a failure event. Neither gets further than
# a genuine test whose outcome depends on the code the fix changes: kept
# freezes every test file after red, and the fix must then make the root test
# pass in the full gates. Whether the root test exercises the reported bug is
# the review's judgement, not this script's.
# A red verdict is recorded at <trusted root>/evidence/<run_id>/repro/<HEAD>.json.
# stdout: {verdict: red|not_red, red_sha, base_sha, root_tests, files,
#   non_test_files, reasons}. reasons: no_change, non_test_change,
#   build_not_passing, go_tests_not_failing, tsc_not_passing,
#   dashboard_not_failing, root_test_not_failing, root_test_not_defined,
#   root_test_not_changed, root_case_ambiguous. For Vitest roots, failed_cases
#   lists each root file's failed cases by full name (at least one per file;
#   a name reported twice is ambiguous), recorded with the verdict. A Vitest
#   root must be a regular file with no same-stem .ts/.tsx sibling, and its
#   content new since base (a mode change is not a change).
#
# KEPT judges HEAD against the red commit the node at --red-key names
# (red_sha), which counts only through its red record. HEAD is kept when it
# descends from the red commit and red..HEAD changes no test file at all
# (the same test files as red): every test change belongs in the reproducing
# commit, where red judged it, so the fix cannot weaken the root test or a
# helper or fixture it relies on. With a Vitest root, the files that shape how
# a dashboard test runs (arb_is_vitest_env_file: Vite and Vitest config, test
# setup, mocks, fixtures, the dashboard package manifest and lock) are frozen
# the same way and reported in touched. With a Vitest root, kept also needs
# this run's gate evidence for HEAD (the full gates run first) and every case
# red recorded in failed_cases "passed" there; a case missing (no longer
# collected) or not passed is listed in cases_not_passing.
# stdout: {verdict: kept|not_kept, red_sha, head_sha, touched, reasons}.
#   cases_not_passing. reasons: not_descended, test_changed,
#   no_gate_evidence, red_case_not_passing.
#
# Exit 2: bad input (nothing printed). Exit 3: refused, nothing judged (no
# evidence, record or approved plan, a dirty work tree, a moved base).
# Exit 1: git failure.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu
die() { echo "repro-check: $*" >&2; exit 2; }
refuse() { echo "repro-check: refusing: $*" >&2; exit 3; }
fail() { echo "repro-check: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" SLICE_KEY="" RED_KEY="" MODE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --slice-key) [ $# -ge 2 ] || die "--slice-key needs a key"; SLICE_KEY="$2"; shift ;;
    --red-key) [ $# -ge 2 ] || die "--red-key needs a key"; RED_KEY="$2"; shift ;;
    red|kept) [ -z "$MODE" ] || die "one mode only"; MODE="$1" ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$MODE" ] || die "mode red or kept required"
[ -n "$INIT_KEY" ] || die "--init-key required"
[ -n "$SLICE_KEY" ] || die "--slice-key required"
[ "$MODE" = red ] || [ -n "$RED_KEY" ] || die "kept needs --red-key"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
arb_trusted_root
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
arb_load_plan "$(arb_getpath "$IN" "$SLICE_KEY")" "$TMP" || refuse "$ARB_ERR"
arb_sync || refuse "$ARB_ERR"
arb_dirty > "$TMP/dirty" || refuse "$ARB_ERR"
[ ! -s "$TMP/dirty" ] || refuse "the work tree has uncommitted changes"
arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$ARB_HEAD" || refuse "$ARB_ERR"
RDIR="$TR/evidence/$INIT_RUN/repro"

# in_plan_scope <path>: under a "dir/" entry of the approved scope_paths by
# prefix, or equal to (or under) an entry without a slash.
jq -r '.scope_paths // [] | .[] | strings' "$TMP/plan.json" > "$TMP/pscope" 2>/dev/null || : > "$TMP/pscope"
in_plan_scope() {
  while IFS= read -r _s; do
    _s="${_s#./}"
    case "$_s" in */) case "$1" in "$_s"*) return 0 ;; esac ;;
      *) [ "$1" = "$_s" ] && return 0; case "$1" in "$_s"/*) return 0 ;; esac ;;
    esac
  done < "$TMP/pscope"
  return 1
}

# lines_json <file>: a JSON array of its lines.
lines_json() { jq -Rn '[inputs | select(. != "")]' < "$1"; }
# dash_links: SYML is true when the commit judged has a symbolic link under
# dashboard/. Vite resolves a link before the module graph sees it, so a
# test input reached through one (a golden file repointed) is invisible to
# the frozen-input comparison: evidence is refused while any exists. An
# unreadable tree fails.
SYML=false
dash_links() {
  SYML=false
  [ "$HAS_VT" = true ] || return 0
  tg ls-tree -r "$ARB_HEAD" -- dashboard/ > "$TMP/dl" || fail "cannot read dashboard/ in $ARB_HEAD"
  if awk '$1 == "120000" { f = 1 } END { exit !f }' "$TMP/dl"; then SYML=true; else SYML=false; fi
}

# HAS_VT: the plan has a Vitest root. Only then are dashboard test files test
# files here (decision 0032); a Go-only plan keeps the Go-only policy.
HAS_VT=false; : > "$TMP/kvroots"
while IFS="$(printf '\t')" read -r d n; do
  if arb_is_vitest_root "$d" "$n"; then HAS_VT=true; printf '%s/%s\n' "$d" "$n" >> "$TMP/kvroots"; fi
done <<EOF_ROOTS
$(jq -r '.root_tests // [] | .[] | [(.dir | sub("/+$"; "") | if . == "" then "." else . end), .name] | @tsv' "$TMP/plan.json" 2>/dev/null)
EOF_ROOTS
# is_test <path>: a test file under this plan's policy.
is_test() { arb_is_go_test_file "$1" || { [ "$HAS_VT" = true ] && arb_is_dash_test_file "$1"; }; }

# donor <path>: a file that could have carried a case to a root: a
# dashboard test file, any file under dashboard/ that Vitest's default
# include collects (*.test.* or *.spec.*, testdata/ included), or any
# testdata/ or fixtures/ file under dashboard/ (a table test's rows),
# wherever the Go policy puts it.
donor() {
  arb_is_dash_test_file "$1" && return 0
  case "$1" in dashboard/*) ;; *) return 1 ;; esac
  case "${1##*/}" in *.test.*|*.spec.*) return 0 ;; esac
  # Test data a table test registers its cases from (rows.json).
  case "$1" in */testdata/*|*/fixtures/*) return 0 ;; esac
  return 1
}

if [ "$MODE" = red ]; then
  SUM="$TR/evidence/$INIT_RUN/$ARB_HEAD/summary.json"
  [ -f "$SUM" ] || refuse "no gate evidence for $ARB_HEAD (run gates.sh with build,go-tests first)"
  jq -e --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg t "${ARB_TEST_MODE:-}" '
    .head_sha == $h and .base_sha == $b and .run_id == $r and (.runner == "container" or $t == "1")' \
    "$SUM" >/dev/null 2>&1 || refuse "the gate evidence is not for this commit, base, run and the gate container"
  # The plan's roots, by kind: dir<TAB>name in roots.go and roots.vt.
  jq -r '.root_tests // [] | .[] | [(.dir | sub("/+$"; "") | if . == "" then "." else . end), .name] | @tsv' "$TMP/plan.json" > "$TMP/rootdirs"
  [ -s "$TMP/rootdirs" ] || refuse "the approved plan names no root test"
  : > "$TMP/roots.go"; : > "$TMP/roots.vt"
  while IFS="$(printf '\t')" read -r d n; do
    if arb_is_vitest_root "$d" "$n"; then printf '%s\t%s\n' "$d" "$n" >> "$TMP/roots.vt"
    else printf '%s\t%s\n' "$d" "$n" >> "$TMP/roots.go"; fi
  done < "$TMP/rootdirs"
  if [ -s "$TMP/roots.go" ]; then
    jq -e '[.gates.build.status, .gates["go-tests"].status] | all(. == "pass" or . == "fail")' "$SUM" >/dev/null 2>&1 ||
      refuse "build and go-tests must both have run for a Go root test (gates.sh --only build,go-tests at least)"
  fi
  if [ -s "$TMP/roots.vt" ]; then
    jq -e '(.gates.dashboard.status == "pass" or .gates.dashboard.status == "fail")
           and (.dashboard_tests | type == "object")
           and ([.dashboard_tests.tsc, .dashboard_tests.vitest] | all(. == "pass" or . == "fail" or . == "not_run"))
           and (.dashboard_tests.files | type == "object") and (.dashboard_tests.typed | type == "array")
           and (.dashboard_tests.flags | type == "object")' "$SUM" >/dev/null 2>&1 ||
      refuse "the dashboard gate must have run with test results for a Vitest root test (gates.sh --only dashboard at least)"
  fi

  arb_names "$TMP/files" --no-renames "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  # A dashboard test file the commit deletes (or moves: --no-renames reports
  # a move as a deletion) could carry an old failure to a new name.
  arb_names "$TMP/deleted" --no-renames --diff-filter=D "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  : > "$TMP/deltests"
  if [ "$HAS_VT" = true ]; then
    while IFS= read -r p; do
      if donor "$p"; then printf '%s\n' "$p" >> "$TMP/deltests"; fi
    done < "$TMP/deleted"
  fi
  # An existing dashboard test file the commit modifies could have given a
  # case to a new root (a case moved out, the file kept): a new root has no
  # base run to show it, so it is refused beside one (ambiguous_test_move).
  arb_names "$TMP/modified" --no-renames --diff-filter=M "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  : > "$TMP/modtests"
  if [ "$HAS_VT" = true ]; then
    while IFS= read -r p; do
      if donor "$p"; then printf '%s\n' "$p" >> "$TMP/modtests"; fi
    done < "$TMP/modified"
  fi
  : > "$TMP/nontest"
  while IFS= read -r p; do
    is_test "$p" || printf '%s\n' "$p" >> "$TMP/nontest"
  done < "$TMP/files"

  : > "$TMP/roots"; : > "$TMP/undefined"; : > "$TMP/vroots"
  if [ -s "$TMP/roots.go" ]; then
    MOD="$(tg show "$ARB_HEAD:go.mod" 2>/dev/null | sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' | head -n 1)"
    [ -n "$MOD" ] || refuse "no module path in go.mod at $ARB_HEAD"
    # Each Go root test must be defined in a *_test.go file directly in its
    # own directory (not a subdirectory: that is another package).
    while IFS="$(printf '\t')" read -r d n; do
      if [ "$d" = . ]; then printf '%s %s\n' "$MOD" "$n" >> "$TMP/roots"; spec=""
      else printf '%s/%s %s\n' "$MOD" "$d" "$n" >> "$TMP/roots"; spec="$d/"; fi
      found=""
      if [ -z "$spec" ]; then tg ls-tree --name-only "$ARB_HEAD" > "$TMP/ls" 2>/dev/null || true
      else tg ls-tree --name-only "$ARB_HEAD" -- "$spec" > "$TMP/ls" 2>/dev/null || true; fi
      while IFS= read -r f; do
        case "$f" in *_test.go) ;; *) continue ;; esac
        rest="${f#"$spec"}"
        case "$rest" in */*) continue ;; esac
        if tg show "$ARB_HEAD:$f" 2>/dev/null | grep -qE "^func $n\\("; then found=1; break; fi
      done < "$TMP/ls"
      [ -n "$found" ] || printf '%s\n' "$d:$n" >> "$TMP/undefined"
    done < "$TMP/roots.go"
  fi
  # Each Vitest root test is a regular file at HEAD (mode 100644), with no
  # same-stem .ts/.tsx sibling, whose content is new since base (absent at
  # base, or another blob): a mode change or an untouched file is not a
  # reproduction.
  : > "$TMP/vsame"
  while IFS="$(printf '\t')" read -r d n; do
    printf '%s/%s\n' "$d" "$n" >> "$TMP/vroots"
    # A failed lookup is an error, never an absent file.
    hl="$(tg ls-tree "$ARB_HEAD" -- "$d/$n")" || fail "cannot read $d/$n in $ARB_HEAD"
    bl="$(tg ls-tree "$INIT_BASE" -- "$d/$n")" || fail "cannot read $d/$n in the base $INIT_BASE"
    hm="$(printf '%s\n' "$hl" | awk 'NF {print $1" "$3}')"
    bm="$(printf '%s\n' "$bl" | awk 'NF {print $3}')"
    if [ "${hm%% *}" != 100644 ] || tg cat-file -e "$ARB_HEAD:$(arb_vitest_root_sibling "$d/$n")" 2>/dev/null; then
      printf '%s\n' "$d:$n" >> "$TMP/undefined"
    elif [ -n "$bm" ] && [ "$bm" = "${hm#* }" ]; then
      printf '%s/%s\n' "$d" "$n" >> "$TMP/vsame"
    fi
  done < "$TMP/roots.vt"
  cat "$TMP/vroots" >> "$TMP/roots"

  dash_links
  # Path lists go through files, never arguments (a large change would
  # exceed one argument's size limit).
  for _l in files nontest roots vroots undefined vsame deltests modtests; do lines_json "$TMP/$_l" > "$TMP/$_l.json"; done
  jq -n --slurpfile s "$SUM" --slurpfile F "$TMP/files.json" \
     --slurpfile NT "$TMP/nontest.json" --slurpfile R "$TMP/roots.json" \
     --argjson goroots "$(wc -l < "$TMP/roots.go" | tr -d ' ')" \
     --slurpfile VR "$TMP/vroots.json" --slurpfile U "$TMP/undefined.json" --slurpfile VS "$TMP/vsame.json" \
     --slurpfile DL "$TMP/deltests.json" --slurpfile ML "$TMP/modtests.json" \
     --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --argjson syml "$SYML" '
    $F[0] as $files | $NT[0] as $nontest | $R[0] as $roots | $VR[0] as $vroots | $U[0] as $undef | $VS[0] as $vsame
    | $DL[0] as $deltests | $ML[0] as $modtests
    | $s[0] as $sum
    | ($sum.new_failures // []) as $nf
    | ($roots - $vroots) as $groots
    | ($sum.dashboard_tests // {}) as $dt
    | ($vroots | map({key: ., value: (($dt.cases // {})[.] // {})}) | from_entries) as $vc
    # Reproduced: a case failing now that a complete base run shows absent
    # or passing (gates.sh dt_base: {} for a root new since base, null when
    # the base run gave no record or collected nothing). An old failure never
    # stands for a new one, and a base state that proves neither (unverified:
    # retried or duplicated; skipped; todo) leaves the base unknown.
    | ($dt.base // {}) as $bc
    | ($dt.alone // {}) as $al
    | ($vc | to_entries | map(.key as $f | {key: $f, value: [.value | to_entries[]
        | . as $e | select($e.value == "failed" and (($bc[$f] // {}) | (has($e.key) | not) or .[$e.key] == "passed")) | .key]})
        | from_entries) as $failed0
    # The base run is the root alone: so is the evidence it is compared with.
    # A case credited only by the full suite (state an earlier file left
    # behind, say) is no reproduction: it must fail in its own body when the
    # root runs alone at HEAD too. (A root with no such record is refused as
    # test_inputs_unknown, and is not filtered here.)
    | ($failed0 | with_entries(.key as $f | ((($al[$f] // {}).cases // null)) as $ac
        | if ($ac | type) == "object" then .value |= map(select($ac[.] == "failed")) else . end)) as $failed
    | ($failed0 | to_entries | any((.value | length) > 0) and
        ($failed | to_entries | all(.value | length == 0))) as $suiteonly
    | ($vroots | map(. as $r | select(($bc | has($r) | not) or $bc[$r] == null
        or (($vc[$r] // {}) | to_entries | any(. as $e | $e.value == "failed" and ($bc[$r] | has($e.key))
                                                 and ($bc[$r][$e.key] | IN("passed", "failed") | not)))
        # A base title that proves nothing (a duplicate, a retry) may hide a
        # failure that now shows under any credited title: a new one (a
        # rename) or one that passed at base (rows reordered).
        or ((($bc[$r] // {}) | to_entries | any(.value | IN("passed", "failed") | not))
            and ((($failed0[$r] // []) | length) > 0))))) as $bunk
    # What the reproduction reads: the root, the test files the commit
    # changed, and everything the run of the root alone loaded (gates.sh
    # dt_alone: its setup files, helpers and data, whoever imports them).
    | ($vroots | any(. as $r | ($al[$r] | type) != "object" or ($al[$r].cases | type) != "object")) as $alunk
    | (($files + $vroots + [$vroots[] as $r | (($al[$r] // {}).loaded // [])[]]) | unique) as $scope
    # A case that did not pass at base (failed, or unverified, skipped or
    # todo) and is gone now could be the same failure under a new name (a
    # describe renamed, a retry removed): the base cannot tell.
    # Both HEAD runs are read: the full suite and the root alone (the base
    # run is the root alone).
    | ($vroots | map(. as $r | {key: $r, value: ([($vc[$r] // {})] + ((($al[$r] // {}).cases // null) | if type == "object" then [.] else [] end))})
        | from_entries) as $hm
    | ($vroots | any(. as $r | ($bc[$r] | type) == "object"
        and ($bc[$r] | to_entries | any(. as $e | $e.value != "passed" and ($hm[$r] | any(has($e.key) | not)))))) as $vanished
    # A case that failed at base and does not fail now, beside a failure
    # under another title, could be the same failure renamed (a table row
    # renumbered by a row added before it): no case identity survives a
    # title change, so the base cannot tell.
    | ($vroots | any(. as $r | ($bc[$r] | type) == "object"
        and ($bc[$r] | to_entries | any(. as $e | $e.value == "failed" and ($hm[$r] | any(.[$e.key] // null | . != null and . != "failed"))))))
      as $bfmoved
    | [ (if ($files | length) == 0 then "no_change" else empty end),
        (if ($nontest | length) > 0 then "non_test_change" else empty end),
        (if $goroots > 0 and $sum.gates.build.status != "pass" then "build_not_passing" else empty end),
        (if $goroots > 0 and $sum.gates["go-tests"].status != "fail" then "go_tests_not_failing" else empty end),
        (if ($vroots | length) > 0 and $dt.tsc != "pass" then "tsc_not_passing" else empty end),
        (if ($vroots | length) > 0 and $dt.vitest != "fail" then "dashboard_not_failing" else empty end),
        (if ($groots | all(. as $r | $nf | index([$r])))
            and ($vroots | all(. as $f | ($dt.files // {})[$f] == "fail"))
         then empty else "root_test_not_failing" end),
        (if ($undef | length) > 0 then "root_test_not_defined" else empty end),
        (if ($vsame | length) == 0 then empty else "root_test_not_changed" end),
        (if ($vroots | any(. as $f | (($dt.flags // {})[$f] // []) | index(["suppresses"]))) then "root_suppresses_type_checking" else empty end),
        # What the reporter cannot tell apart from a body failure, or what
        # reads inputs the module graph does not show, has no place in a
        # reproduction (the root, or a test file it changed).
        (if ($vroots | length) > 0 and ($scope | any(. as $f | (($dt.flags // {})[$f] // []) | index(["cleanup_hooks"])))
         then "cleanup_hook_in_reproduction" else empty end),
        (if ($vroots | length) > 0 and ($scope | any(. as $f | (($dt.flags // {})[$f] // []) | (index(["glob"]) or index(["fs"]) or index(["native_load"]))))
         then "dynamic_inputs_in_reproduction" else empty end),
        (if ($vroots | length) > 0 and ($alunk or ($dt.inputs | type) != "array")
         then "test_inputs_unknown" else empty end),
        # A script the run of the root loaded outside dashboard/src was never
        # scanned: what it reads cannot be established.
        (if ($vroots | length) > 0 and ([$vroots[] as $r | (($al[$r] // {}).loaded // [])[]]
              | any(test("\\.(ts|tsx|js|jsx|mjs|cjs|mts|cts)$") and (startswith("dashboard/src/") | not)))
         then "helper_not_scanned" else empty end),
        # Anything the run resolved outside dashboard/ (bar node_modules) is
        # an input no freeze covers.
        (if ($vroots | length) > 0 and ([$vroots[] as $r | (($al[$r] // {}).outside // [])[]] | length) > 0
         then "input_outside_dashboard" else empty end),
        (if ($vroots | length) > 0 and ($deltests | length) > 0 then "test_file_removed" else empty end),
        # Another dashboard test file the commit changed could have given up
        # a failure the root now claims (a case moved between two files that
        # both existed at base): its base run is never taken, so refused.
        # Between two roots, a base failure can move from one to the other
        # under a reused title, so no title rule sees it: with more than one
        # root, any root whose base run did not pass whole is refused too.
        (if ($vroots | length) > 0 and (($modtests - $vroots | length) > 0
              or (($vroots | length) > 1 and ($vroots | any(. as $r | ($bc[$r] // {}) | to_entries | any(.value != "passed")))))
         then "ambiguous_test_move" else empty end),
        (if $vanished then "base_case_vanished" else empty end),
        (if $bfmoved then "base_failure_moved" else empty end),
        (if ($bunk | length) > 0 then "base_run_unknown" else empty end),
        (if ($vroots | length) > 0 and $syml then "symlink_in_dashboard" else empty end),
        (if ($vroots | length) > 0 then (($dt.flags // {}) | [.[][]] | unique
            | (if index(["expected_fail"]) then "expected_fail_in_dashboard" else empty end),
              (if index(["file_snapshot"]) then "file_snapshot_in_dashboard" else empty end),
              (if index(["reserved"]) then "reserved_name_in_dashboard" else empty end),
              (if index(["unreadable"]) then "dashboard_scan_incomplete" else empty end)) else empty end),
        (if ($vroots | all(. as $f | ($dt.typed // []) | index([$f]))) then empty else "root_not_type_checked" end),
        (if ($vc | to_entries | all(.value | to_entries | all(.value != "duplicate"))) then empty else "root_case_ambiguous" end),
        (if $suiteonly then "root_fails_only_in_suite" else empty end),
        (if ($failed | to_entries | all(.value | length > 0)) then empty
         elif ($vc | to_entries | all(.value | to_entries | any(.value == "failed"))) then "no_new_failure"
         else "root_test_not_failing" end)
      ] as $reasons
    | {verdict: (if ($reasons | length) == 0 then "red" else "not_red" end),
       red_sha: $h, base_sha: $b, root_tests: $roots, files: $files,
       non_test_files: $nontest, failed_cases: $failed, inputs: (if ($dt.inputs | type) == "array" then $dt.inputs else [] end),
       reasons: ($reasons | unique)}' > "$TMP/out"
  if jq -e '.verdict == "red"' "$TMP/out" >/dev/null; then
    mkdir -p "$RDIR"
    jq --arg r "$INIT_RUN" --arg p "$PLAN_SHA" '. + {run_id: $r, plan_sha256: $p}' "$TMP/out" > "$RDIR/.$ARB_HEAD.tmp"
    mv "$RDIR/.$ARB_HEAD.tmp" "$RDIR/$ARB_HEAD.json"
  fi
  cat "$TMP/out"
  exit 0
fi

# kept
RED="$(arb_getpath "$IN" "$RED_KEY.red_sha" | jq -r '. // "" | tostring')"
printf '%s\n' "$RED" | grep -qE '^[0-9a-f]{40}([0-9a-f]{24})?$' || refuse "the node at '$RED_KEY' names no red_sha"
REC="$RDIR/$RED.json"
[ -f "$REC" ] || refuse "no red record for $RED in this run"
jq -e --arg h "$RED" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg p "$PLAN_SHA" '
  .verdict == "red" and .red_sha == $h and .base_sha == $b and .run_id == $r and .plan_sha256 == $p' \
  "$REC" >/dev/null 2>&1 || refuse "the record for $RED is not a red verdict of this run, base and plan"
tg cat-file -e "$RED^{commit}" 2>/dev/null || refuse "the red commit $RED is not in the fetched history"

: > "$TMP/touched"
if tg merge-base --is-ancestor "$RED" "$ARB_HEAD"; then
  DESC=true
  arb_names "$TMP/since" --no-renames "$RED" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  : > "$TMP/fixsrc"
  while IFS= read -r p; do
    if is_test "$p" || { [ "$HAS_VT" = true ] && { arb_is_vitest_env_file "$p" || ! arb_is_fix_source "$p"; }; }; then printf '%s\n' "$p"
    elif [ "$HAS_VT" = true ]; then
      # A fix source counts only when its content changed: a mode-only
      # change leaves the same blob at red and at the head.
      # It counts toward the fix only inside the approved scope_paths: a
      # comment in an unrelated file is no fix of the flaky case.
      # A failed lookup is an error, never an absent file.
      _rb="$(tg ls-tree "$RED" -- "$p")" || fail "cannot read $p in $RED"
      _hb="$(tg ls-tree "$ARB_HEAD" -- "$p")" || fail "cannot read $p in $ARB_HEAD"
      _rb="$(printf '%s\n' "$_rb" | awk 'NF {print $3}')"; _hb="$(printf '%s\n' "$_hb" | awk 'NF {print $3}')"
      if [ "$_rb" != "$_hb" ] && in_plan_scope "$p"; then printf '%s\n' "$p" >> "$TMP/fixsrc"; fi
    fi
  done < "$TMP/since" > "$TMP/touched"
  # A script file added after red that another module path resolves to
  # instead (a sibling with the same stem and another extension, or a file
  # beside a directory of that name, whose index it shadows) changes what a
  # frozen import loads: it counts as touched.
  if [ "$HAS_VT" = true ]; then
    arb_names "$TMP/added" --no-renames --diff-filter=A "$RED" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
    while IFS= read -r p; do
      case "$p" in dashboard/*.ts|dashboard/*.tsx|dashboard/*.js|dashboard/*.jsx|dashboard/*.mjs|dashboard/*.cjs|dashboard/*.mts|dashboard/*.cts) ;; *) continue ;; esac
      stem="${p%.*}"; shadow=false
      tg cat-file -e "$RED:$stem" 2>/dev/null && shadow=true
      for e in ts tsx js jsx mjs cjs mts cts; do
        [ "$stem.$e" = "$p" ] && continue
        if tg cat-file -e "$RED:$stem.$e" 2>/dev/null; then shadow=true; fi
      done
      if [ "$shadow" = true ]; then
        grep -qxF "$p" "$TMP/touched" || printf '%s\n' "$p" >> "$TMP/touched"
        grep -vxF "$p" "$TMP/fixsrc" > "$TMP/fixsrc.n" || true; mv "$TMP/fixsrc.n" "$TMP/fixsrc"
      fi
    done < "$TMP/added"
  fi
else
  DESC=false
fi
# With a Vitest root, every case red recorded failing must have passed at
# HEAD in this run's gate evidence (the full gates run before this check),
# taken for this plan (a summary without the slice key, or for another
# plan, has no per-root runs and is no evidence).
printf '{}\n' > "$TMP/hsum"; HEV=none
if [ "$HAS_VT" = true ]; then
  HS="$TR/evidence/$INIT_RUN/$ARB_HEAD/summary.json"
  if [ -f "$HS" ] && jq -e --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg t "${ARB_TEST_MODE:-}" --arg p "$PLAN_SHA" '
       .head_sha == $h and .base_sha == $b and .run_id == $r and (.runner == "container" or $t == "1")
       and $p != "" and .plan_sha256 == $p
       and (.dashboard_tests.cases | type == "object") and (.dashboard_tests.flags | type == "object")' "$HS" >/dev/null 2>&1; then
    cp "$HS" "$TMP/hsum"; HEV=present
  else HEV=missing; fi
fi
[ -f "$TMP/fixsrc" ] || : > "$TMP/fixsrc"
[ -f "$TMP/since" ] || : > "$TMP/since"
dash_links
# Path lists go through files, never arguments (a large change would exceed
# one argument's size limit).
lines_json "$TMP/touched" > "$TMP/t.json"; lines_json "$TMP/fixsrc" > "$TMP/fx.json"; lines_json "$TMP/since" > "$TMP/since.json"
lines_json "$TMP/kvroots" > "$TMP/kvr.json"
jq -n --arg r "$RED" --arg h "$ARB_HEAD" --argjson d "$DESC" --slurpfile T "$TMP/t.json" --argjson syml "$SYML" --argjson hasvt "$HAS_VT" \
   --argjson vt "$HAS_VT" --slurpfile FX "$TMP/fx.json" --slurpfile SI "$TMP/since.json" \
   --arg hev "$HEV" --slurpfile rec "$REC" --slurpfile hs "$TMP/hsum" --slurpfile KV "$TMP/kvr.json" '
  $T[0] as $t | $FX[0] as $fx | $SI[0] as $since | $KV[0] as $kvr
  | ($rec[0].failed_cases // {}) as $fc
  | ($hs[0].dashboard_tests.cases // {}) as $hc
  # The generated bundle may change with the fix when the HEAD
  # embedded-dist gate proved it is exactly a fresh build of it.
  | (if $hev == "present" and $hs[0].gates["embedded-dist"].status == "pass"
     then [$t[] | select(startswith("adapter/dashboard/dist/") | not)] else $t end) as $t
  | (($hs[0].dashboard_tests.flags // {}) | [.[][]] | unique) as $hf
  # Each red case must pass both in the full suite and when its root runs
  # alone at HEAD (red compared the isolated runs; so does kept).
  | ($hs[0].dashboard_tests.alone // {}) as $ha
  # A reused title cannot say which failure it now names (a failing row
  # prepended to a table): every case of a red root, not only the red
  # titles, must pass in both runs.
  | [ $fc | to_entries[] | .key as $f | .value[]
      | select((($hc[$f] // {})[.]) != "passed" or ((($ha[$f] // {}).cases // {})[.]) != "passed") | "\($f) > \(.)" ]
    + [ $fc | keys[] as $f | ((($hc[$f] // {}) | to_entries[]), ((($ha[$f] // {}).cases // {}) | to_entries[]))
        | select(.value != "passed") | "\($f) > \(.key)" ]
    | unique as $np
  # Test inputs (what only tests, fixtures or setup files load, from the
  # module graph of the run) are frozen like the tests themselves: those of
  # the red run (recorded with red) and those of this run, so an input that
  # disappeared since red stays frozen.
  | ($hs[0].dashboard_tests.inputs) as $inp
  | ((if ($inp | type) == "array" then $inp else [] end) + (if ($rec[0].inputs | type) == "array" then $rec[0].inputs else [] end)) as $all
  # A path is frozen with everything under it (a directory the config
  # probed: adding its first file changes what the probe answers).
  | [$since[] | select(. as $p | $all | any(. as $i | $i == $p or ($p | startswith($i + "/"))))] as $ti
  | [ (if $d then empty else "not_descended" end), (if ($t | length) > 0 then "test_changed" else empty end),
      (if $hev == "missing" then "no_gate_evidence" else empty end),
      (if $hev == "present" and ($np | length) > 0 then "red_case_not_passing" else empty end),
      # A Vitest fix needs a fix: a source change after red (a rerun of the
      # red commit that passes is a flake, not a fix).
      (if $vt and $d and ($fx | length) == 0 then "no_fix_change" else empty end),
      (if $hev == "present" and ($hf | index(["expected_fail"])) then "expected_fail_in_dashboard" else empty end),
      (if $hev == "present" and ($hf | index(["file_snapshot"])) then "file_snapshot_in_dashboard" else empty end),
      (if $hev == "present" and ($hf | index(["reserved"])) then "reserved_name_in_dashboard" else empty end),
      (if $hev == "present" and (($inp | type) != "array"
          or ($kvr | any(. as $r | (($hs[0].dashboard_tests.alone // {})[$r] | type) != "object"))) then "test_inputs_unknown" else empty end),
      # Anything the run of a kept root resolved outside dashboard/ (bar
      # node_modules) is an input no freeze covers, as at red.
      (if $hev == "present" and ($kvr | any(. as $r | ((($hs[0].dashboard_tests.alone // {})[$r] // {}).outside // []) | length > 0))
       then "input_outside_dashboard" else empty end),
      # The inputs of the red run must be on its record: without them an input that
      # disappeared since red could change unseen.
      (if $hasvt and ($rec[0].inputs | type) != "array" then "red_inputs_unknown" else empty end),
      (if ($ti | length) > 0 then "test_input_changed" else empty end),
      (if $hev == "present" and ($hf | index(["unreadable"])) then "dashboard_scan_incomplete" else empty end),
      (if $hasvt and $syml then "symlink_in_dashboard" else empty end) ] as $reasons
  | {verdict: (if ($reasons | length) == 0 then "kept" else "not_kept" end),
     red_sha: $r, head_sha: $h, touched: (($t + $ti) | unique), cases_not_passing: $np, reasons: $reasons}'
