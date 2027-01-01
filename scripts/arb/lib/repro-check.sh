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
#   - base..HEAD changes something, and only test files: *_test.go, or a
#     path with a testdata/ directory;
#   - the build gate passed (a test that does not compile reproduces nothing);
#   - the go-tests gate failed, and every root test of the plan
#     ("<module>/<dir> <Name>", the module read from go.mod at HEAD) is in
#     the summary's new_failures;
#   - every root test is defined ("func <Name>(") in a *_test.go file of its
#     own directory at HEAD.
# Both gates must have run: a summary with build or go-tests absent or
# skipped is refused, not judged.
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
#   build_not_passing, go_tests_not_failing, root_test_not_failing,
#   root_test_not_defined.
#
# KEPT judges HEAD against the red commit the node at --red-key names
# (red_sha), which counts only through its red record. HEAD is kept when it
# descends from the red commit and red..HEAD changes no test file at all
# (*_test.go or testdata/): every test change belongs in the reproducing
# commit, where red judged it, so the fix cannot weaken the root test or a
# helper or fixture it relies on.
# stdout: {verdict: kept|not_kept, red_sha, head_sha, touched, reasons}.
#   reasons: not_descended, test_changed.
#
# TEST-DEFECT PLANS (decision 0066): when the approved record has
# test_defect: true, the defect is in the root test itself, and both modes
# judge gates.sh --repeat evidence (<evidence>/repeat.json) instead.
# Structural checks come first and need no evidence; then the evidence must
# match this HEAD, base, run, runner, plan and root test, with count 20, its
# counts consistent and all 20 runs complete, else refused (exit 3).
#   red:  HEAD is the base (else not_at_base), and at least one run failed, or
#         (Go only, decision 0218) a recent trusted gate recorded the root
#         test as flaky (else not_reproduced). stdout adds test_file and, when
#         red, evidence: repeat, or gate_record with gate_record: {run_id, sha}.
#         The record is <trusted root>/evidence/<run_id>/<sha>/summary.json of
#         any run and commit: a regular file in real directories, fresh (no
#         reused_from), from the gate container, written at most 14 days ago,
#         whose flaky list holds exactly "<module>/<dir> <Name>" (" (race)"
#         added for a race: true plan). The repeat must still be complete.
#   kept: red..HEAD changes exactly the record's test_file (nothing:
#         test_file_unchanged; anything else: outside_test_file, listed in
#         touched), the root test is still defined in it (else
#         root_test_not_defined), and all 20 runs passed (else
#         repeat_not_green).
# A bats root (decision 0203; the record's kind) is still defined only when
# test_file is a regular file holding its one plain @test block (trust.sh
# bats_root_block, the wiring gate's check).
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
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM
arb_load_plan "$(arb_getpath "$IN" "$SLICE_KEY")" "$TMP" || refuse "$ARB_ERR"
arb_sync || refuse "$ARB_ERR"
arb_dirty > "$TMP/dirty" || refuse "$ARB_ERR"
[ ! -s "$TMP/dirty" ] || refuse "the work tree has uncommitted changes"
arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$ARB_HEAD" || refuse "$ARB_ERR"
RDIR="$TR/evidence/$INIT_RUN/repro"

# lines_json <file>: a JSON array of its lines.
lines_json() { jq -Rn '[inputs | select(. != "")]' < "$1"; }

DEFECT=false
jq -e '.test_defect == true' "$TMP/plan.json" >/dev/null 2>&1 && DEFECT=true
if [ "$DEFECT" = true ]; then
  TFILE="$(jq -r '.test_file // ""' "$TMP/plan.json")"
  [ -n "$TFILE" ] && [ "$(jq '.root_tests | length' "$TMP/plan.json")" = 1 ] ||
    refuse "the test_defect record names no test_file or not exactly one root test"
  R_DIR="$(jq -r '.root_tests[0].dir' "$TMP/plan.json")"
  R_NAME="$(jq -r '.root_tests[0].name' "$TMP/plan.json")"
  R_KIND="$(jq -r '.root_tests[0].kind // "go"' "$TMP/plan.json")"
fi

# repeat_evidence <head>: $TMP/rep.json, gates.sh --repeat's evidence for
# <head>, checked against everything trusted; refused when it does not match
# or is not 20 complete runs.
repeat_evidence() {
  _rep="$TR/evidence/$INIT_RUN/$1/repeat.json"
  [ -f "$_rep" ] || refuse "no repeat evidence for $1 (run gates.sh --repeat first)"
  # Exactly one object, and the copy checked is the copy judged.
  jq -s -e 'length == 1 and (.[0] | type) == "object"' "$_rep" >/dev/null 2>&1 ||
    refuse "the repeat evidence for $1 is not one JSON object"
  jq -s '.[0]' "$_rep" > "$TMP/rep.json" || refuse "cannot read the repeat evidence for $1"
  jq -e --arg h "$1" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg t "${ARB_TEST_MODE:-}" --arg p "$PLAN_SHA" \
    --arg d "$R_DIR" --arg n "$R_NAME" '
    def n: type == "number" and . >= 0 and . == floor;
    .head_sha == $h and .base_sha == $b and .run_id == $r and (.runner == "container" or $t == "1")
    and .plan_sha256 == $p and .root == {dir: $d, name: $n} and .count == 20
    and ([.complete, .passed, .failed, .incomplete] | all(n))
    and .passed + .failed == .complete and .complete + .incomplete == .count' "$TMP/rep.json" >/dev/null 2>&1 ||
    refuse "the repeat evidence is not for this commit, base, run, runner, plan and root test, or its counts do not add up"
  jq -e '.complete == 20' "$TMP/rep.json" >/dev/null || refuse "insufficient evidence: not all 20 runs of the root test completed"
}

# gate_record <literal> <now>: {run_id, sha} of one trusted gate summary that
# lists <literal> in flaky (decision 0218), else null. Nothing is followed
# below the trusted root, and age and content come from one open file.
gate_record() {
  python3 -I -c '
import json, os, re, stat, sys
root, want, now = sys.argv[1], sys.argv[2], int(sys.argv[3])
def bad(x): raise ValueError(x)
def pairs(ps):
    d = {}
    for k, v in ps:
        if k in d: raise ValueError("duplicate key")
        d[k] = v
    return d
def opendir(name, fd=None):
    return os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
def entries(fd, pattern):
    return sorted(n for n in os.listdir(fd) if re.fullmatch(pattern, n))
def qualifies(fd, run, sha):
    f = os.open("summary.json", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
    with os.fdopen(f, "rb") as h:
        st = os.fstat(h.fileno())
        if not stat.S_ISREG(st.st_mode) or not 0 <= now - st.st_mtime_ns // 10**9 <= 14 * 24 * 60 * 60:
            return False
        s = json.loads(h.read().decode("utf-8"), parse_constant=bad, object_pairs_hook=pairs)
    fl = s.get("flaky")
    return (s.get("run_id") == run and s.get("head_sha") == sha and s.get("runner") == "container"
            and "reused_from" not in s and isinstance(fl, list)
            and all(isinstance(x, str) for x in fl) and want in fl)
def find():
    top = opendir(os.path.join(root, "evidence"))
    for run in entries(top, "[A-Za-z0-9_-]{8,128}"):
        try:
            rfd = opendir(run, top)
            shas = entries(rfd, "[0-9a-f]{40}([0-9a-f]{24})?")
        except OSError:
            continue
        for sha in shas:
            try:
                sfd = opendir(sha, rfd)
                try:
                    if qualifies(sfd, run, sha):
                        return {"run_id": run, "sha": sha}
                finally:
                    os.close(sfd)
            except Exception:
                continue
        os.close(rfd)
try:
    found = find()
except OSError:
    found = None
print(json.dumps(found))
' "$TR" "$1" "$2"
}

if [ "$DEFECT" = true ] && [ "$MODE" = red ]; then
  if [ "$ARB_HEAD" != "$INIT_BASE" ]; then
    jq -n --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg f "$TFILE" \
      '{verdict: "not_red", red_sha: $h, base_sha: $b, test_file: $f, reasons: ["not_at_base"]}'
    exit 0
  fi
  repeat_evidence "$ARB_HEAD"
  GATE=null
  # Only Go: gates.sh records no Bats isolation flake.
  if [ "$R_KIND" = go ] && jq -e '.failed == 0' "$TMP/rep.json" >/dev/null; then
    MOD="$(tg show "$INIT_BASE:go.mod" 2>/dev/null | sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' | head -n 1)"
    [ -n "$MOD" ] || refuse "no module path in go.mod at $INIT_BASE"
    WANT="$(jq -r --arg m "$MOD" '.race as $race | .root_tests[0]
      | (if .dir == "." or .dir == "" then $m else $m + "/" + (.dir | sub("/+$"; "")) end) + " " + .name
        + (if $race == true then " (race)" else "" end)' "$TMP/plan.json")" || fail "cannot read the approved root test"
    NOW="$(date +%s)" || fail "cannot read the clock"
    GATE="$(gate_record "$WANT" "$NOW")" || fail "cannot search the gate records"
  fi
  jq -n --argjson g "$GATE" --slurpfile e "$TMP/rep.json" --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg f "$TFILE" \
    --arg d "$R_DIR" --arg n "$R_NAME" '
    [ (if $e[0].failed >= 1 or $g != null then empty else "not_reproduced" end) ] as $reasons
    | {verdict: (if ($reasons | length) == 0 then "red" else "not_red" end),
       red_sha: $h, base_sha: $b, root_tests: ["\($d) \($n)"], test_file: $f,
       repeat: {passed: $e[0].passed, failed: $e[0].failed}, reasons: $reasons}
    | if $e[0].failed >= 1 then . + {evidence: "repeat"}
      elif $g != null then . + {evidence: "gate_record", gate_record: $g}
      else . end' > "$TMP/out"
  if jq -e '.verdict == "red"' "$TMP/out" >/dev/null; then
    mkdir -p "$RDIR"
    jq --arg r "$INIT_RUN" --arg p "$PLAN_SHA" '. + {run_id: $r, plan_sha256: $p, test_defect: true}' "$TMP/out" > "$RDIR/.$ARB_HEAD.tmp"
    mv "$RDIR/.$ARB_HEAD.tmp" "$RDIR/$ARB_HEAD.json"
  fi
  cat "$TMP/out"
  exit 0
fi

if [ "$MODE" = red ]; then
  SUM="$TR/evidence/$INIT_RUN/$ARB_HEAD/summary.json"
  [ -f "$SUM" ] || refuse "no gate evidence for $ARB_HEAD (run gates.sh with build,go-tests first)"
  jq -e --arg h "$ARB_HEAD" --arg b "$INIT_BASE" --arg r "$INIT_RUN" --arg t "${ARB_TEST_MODE:-}" '
    .head_sha == $h and .base_sha == $b and .run_id == $r and (.runner == "container" or $t == "1")' \
    "$SUM" >/dev/null 2>&1 || refuse "the gate evidence is not for this commit, base, run and the gate container"
  jq -e '[.gates.build.status, .gates["go-tests"].status] | all(. == "pass" or . == "fail")' "$SUM" >/dev/null 2>&1 ||
    refuse "build and go-tests must both have run (gates.sh --only build,go-tests at least)"

  arb_names "$TMP/files" --no-renames "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  : > "$TMP/nontest"
  while IFS= read -r p; do
    case "$p" in
      *_test.go|testdata/*|*/testdata/*) ;;
      *) printf '%s\n' "$p" >> "$TMP/nontest" ;;
    esac
  done < "$TMP/files"

  MOD="$(tg show "$ARB_HEAD:go.mod" 2>/dev/null | sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' | head -n 1)"
  [ -n "$MOD" ] || refuse "no module path in go.mod at $ARB_HEAD"
  jq -r --arg m "$MOD" '.root_tests // [] | .[] |
      (if .dir == "." or .dir == "" then $m else $m + "/" + (.dir | sub("/+$"; "")) end) + " " + .name' \
    "$TMP/plan.json" > "$TMP/roots"
  [ -s "$TMP/roots" ] || refuse "the approved plan names no root test"
  # Each root test must be defined in a *_test.go file directly in its own
  # directory (not a subdirectory: that is another package).
  : > "$TMP/undefined"
  jq -r '.root_tests // [] | .[] | [(.dir | sub("/+$"; "") | if . == "" then "." else . end), .name] | @tsv' "$TMP/plan.json" > "$TMP/rootdirs"
  while IFS="$(printf '\t')" read -r d n; do
    if [ "$d" = . ]; then spec=""; else spec="$d/"; fi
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
  done < "$TMP/rootdirs"

  jq -n --slurpfile s "$SUM" --argjson files "$(lines_json "$TMP/files")" \
     --argjson nontest "$(lines_json "$TMP/nontest")" --argjson roots "$(lines_json "$TMP/roots")" \
     --argjson undef "$(lines_json "$TMP/undefined")" \
     --arg h "$ARB_HEAD" --arg b "$INIT_BASE" '
    $s[0] as $sum
    | ($sum.new_failures // []) as $nf
    | [ (if ($files | length) == 0 then "no_change" else empty end),
        (if ($nontest | length) > 0 then "non_test_change" else empty end),
        (if $sum.gates.build.status != "pass" then "build_not_passing" else empty end),
        (if $sum.gates["go-tests"].status != "fail" then "go_tests_not_failing" else empty end),
        (if ($roots | all(. as $r | $nf | index([$r]))) then empty else "root_test_not_failing" end),
        (if ($undef | length) > 0 then "root_test_not_defined" else empty end)
      ] as $reasons
    | {verdict: (if ($reasons | length) == 0 then "red" else "not_red" end),
       red_sha: $h, base_sha: $b, root_tests: $roots, files: $files,
       non_test_files: $nontest, reasons: $reasons}' > "$TMP/out"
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

if [ "$DEFECT" = true ]; then
  : > "$TMP/since"
  if tg merge-base --is-ancestor "$RED" "$ARB_HEAD"; then
    DESC=true
    arb_names "$TMP/since" --no-renames "$RED" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  else
    DESC=false
  fi
  # Every path an outgoing commit touches, not only the net diff: a
  # production edit made and then reverted is still pushed.
  # Byte-oriented, as finalize-pr.sh --docs: git's status is checked, a name
  # holding a control character is refused (a newline would split it into
  # an allowed name), and no step drops a name that is not UTF-8.
  : > "$TMP/hist.z"
  if [ "$DESC" = true ]; then
    tg log -z --format= --name-only --no-renames -m "$RED..$ARB_HEAD" -- > "$TMP/hist.z" 2>/dev/null ||
      fail "cannot list the outgoing commits' paths"
  fi
  if [ "$(tr -d '\000' < "$TMP/hist.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -ne 0 ]; then
    refuse "an outgoing commit touches a path holding a control character"
  fi
  { tr '\000' '\n' < "$TMP/hist.z"; cat "$TMP/since"; } | LC_ALL=C grep -a . | LC_ALL=C sort -u |
    { LC_ALL=C grep -avxF -- "$TFILE" || true; } > "$TMP/touched"
  DEFINED=false
  if [ "$R_KIND" = bats ]; then
    # A regular file holding the one plain block the wiring gate accepts: a
    # symlink's blob could spell one without being the suite that runs.
    _td_ls="$(tg ls-tree "$ARB_HEAD" -- "$TFILE" 2>/dev/null)" || fail "cannot list $TFILE at $ARB_HEAD"
    case "$_td_ls" in
      "100644 blob "*|"100755 blob "*)
        ! bats_root_block "$ARB_HEAD" "$TFILE" "$R_NAME" >/dev/null || DEFINED=true ;;
    esac
  else
    tg show "$ARB_HEAD:$TFILE" 2>/dev/null | grep -qE "^func $R_NAME\\(" && DEFINED=true
  fi
  jq -n --arg r "$RED" --arg h "$ARB_HEAD" --argjson d "$DESC" --argjson def "$DEFINED" \
    --argjson since "$(lines_json "$TMP/since")" --argjson t "$(lines_json "$TMP/touched")" '
    [ (if $d then empty else "not_descended" end),
      (if $d and ($since | length) == 0 then "test_file_unchanged" else empty end),
      (if ($t | length) > 0 then "outside_test_file" else empty end),
      (if $def then empty else "root_test_not_defined" end) ] as $reasons
    | {verdict: (if ($reasons | length) == 0 then "kept" else "not_kept" end),
       red_sha: $r, head_sha: $h, touched: $t, reasons: $reasons}' > "$TMP/out"
  if jq -e '.verdict == "kept"' "$TMP/out" >/dev/null; then
    repeat_evidence "$ARB_HEAD"
    if ! jq -e '.passed == 20' "$TMP/rep.json" >/dev/null; then
      jq '.verdict = "not_kept" | .reasons = ["repeat_not_green"]' "$TMP/out" > "$TMP/out2" && mv "$TMP/out2" "$TMP/out"
    fi
  fi
  # The trusted kept record finalize-pr.sh requires for a test-defect plan.
  if jq -e '.verdict == "kept"' "$TMP/out" >/dev/null; then
    mkdir -p "$RDIR"
    jq --arg r "$INIT_RUN" --arg p "$PLAN_SHA" --arg b "$INIT_BASE" \
      '. + {run_id: $r, plan_sha256: $p, base_sha: $b, test_defect: true}' "$TMP/out" > "$RDIR/.kept-$ARB_HEAD.tmp"
    mv "$RDIR/.kept-$ARB_HEAD.tmp" "$RDIR/kept-$ARB_HEAD.json"
  fi
  cat "$TMP/out"
  exit 0
fi

: > "$TMP/touched"
if tg merge-base --is-ancestor "$RED" "$ARB_HEAD"; then
  DESC=true
  arb_names "$TMP/since" --no-renames "$RED" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
  while IFS= read -r p; do
    case "$p" in *_test.go|testdata/*|*/testdata/*) printf '%s\n' "$p" ;; esac
  done < "$TMP/since" > "$TMP/touched"
else
  DESC=false
fi
jq -n --arg r "$RED" --arg h "$ARB_HEAD" --argjson d "$DESC" --argjson t "$(lines_json "$TMP/touched")" '
  [ (if $d then empty else "not_descended" end), (if ($t | length) > 0 then "test_changed" else empty end) ] as $reasons
  | {verdict: (if ($reasons | length) == 0 then "kept" else "not_kept" end),
     red_sha: $r, head_sha: $h, touched: $t, reasons: $reasons}'
