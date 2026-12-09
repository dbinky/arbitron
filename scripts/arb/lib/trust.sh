# shellcheck shell=sh
# shellcheck disable=SC2034 # ARB_ERR, ARB_HEAD and INIT_* are read by the callers
# trust.sh: sourced by gates.sh, tamper-gate.sh and finalize-pr.sh. It holds the
# ARB trust boundary in one place.
#
# UNTRUSTED: anything a doer can influence. That is the work tree and its git
# metadata (config, hooks, refs), workspace files, agent-node outputs and free
# workflow variables.
#
# TRUSTED: script ARGUMENTS in the manifest (owner-authored), the output of
# the init node (computed before any doer ran), found by a key named in an
# argument, and files under the trusted root, which only script nodes write.
# An approval is trusted only as a record a script wrote there: a slice
# object on stdin merely NAMES a plan record (arb_load_plan), and a judge's
# rulings count only once gates.sh --record-judge has written them.
# The trusted root lies outside every workspace and is never mounted into a
# gate container:
#   ${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}
#     repos/<run_id>/                 a git repo this file creates. Objects
#                                     are fetched into it from the work tree;
#                                     only its own config is ever honoured.
#     baselines/<sha>.json            Go test baselines (gates.sh)
#     bin/                            redaction-check.sh and tamper-gate.sh,
#                                     installed from main (install-lib.sh)
#     evidence/<run_id>/plan/<sha256>.{md,json}
#                                     each plan slice-check.sh read (one
#                                     copy) and its verdict on that copy
#     evidence/<run_id>/<sha>/        gate evidence (gates.sh), read by
#                                     finalize-pr.sh
#
# Every host git command runs in that repo through tg (or tgn for the network:
# the operator's global config, for credentials, but never the system's nor
# the workspace's). No git command runs with the work tree's .git as its
# repository, so its config, hooks and attributes drivers are never honoured.
# Callers set TR (arb_trusted_root) and TREPO (arb_sync).

# arb_names <out> <diff args...>: the changed paths, one per line, read
# NUL-delimited so none is quoted. A name holding a control character (tab,
# newline ...) cannot be listed one per line faithfully, so it is refused:
# returns 2 with ARB_ERR set. Returns 1 when git fails.
arb_names() {
  _out="$1"; shift
  tg diff -z --name-only "$@" > "$_out.z" || { ARB_ERR="cannot list changed paths"; return 1; }
  # Counted byte-wise: a line-oriented grep never sees a newline in a name.
  if [ "$(tr -d '\000' < "$_out.z" | LC_ALL=C tr -cd '[:cntrl:]' | wc -c)" -ne 0 ]; then
    ARB_ERR="a changed path holds a control character; rename it"; return 2
  fi
  tr '\000' '\n' < "$_out.z" > "$_out"
}

# arb_evidence_lock: an exclusive lock (fd 6) on this run's evidence,
# held until the script exits. Gate runs, the judge recorder and finalize all
# take it, so finalize checks and pushes against one generation of the
# evidence. Waits ARB_EVIDENCE_LOCK_WAIT seconds (default 3600). Branch code
# never inherits fd 6 (run_in closes it).
arb_evidence_lock() {
  mkdir -p "$TR/evidence/$INIT_RUN" || { ARB_ERR="cannot create the evidence directory"; return 1; }
  exec 6>>"$TR/evidence/$INIT_RUN/.lock" || { ARB_ERR="cannot open the evidence lock"; return 1; }
  flock -w "${ARB_EVIDENCE_LOCK_WAIT:-3600}" 6 ||
    { ARB_ERR="the run's evidence lock is held by another gate run or finalize"; return 1; }
}

tg() {
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$TREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c core.attributesFile=/dev/null -c core.quotepath=off "$@"
}
tgn() {
  GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$TREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"
}

# arb_gh_repo <repo_url>: gh's --repo, [HOST/]OWNER/REPO from the URL, else
# the URL itself (a file:// URL in tests).
arb_gh_repo() {
  case "$1" in
    file://*) printf '%s' "$1" ;;
    *) printf '%s' "$1" | sed -E -e 's#\.git$##' \
         -e 's#^https://([^/@]+@)?([^/]+)/([^/]+)/([^/]+)$#\2/\3/\4#' \
         -e 's#^ssh://([^/@]+@)?([^/:]+)(:[0-9]+)?/([^/]+)/([^/]+)$#\2/\4/\5#' \
         -e 's#^[^@/:]+@([^:/]+):([^/]+)/([^/]+)$#\1/\2/\3#' ;;
  esac
}

# arb_api_url: sets ARB_API from <trusted root>/api-url, the server's own REST
# base that install-lib.sh records: exactly one newline-terminated line,
# http://(127.0.0.1|[::1]):<port 1-65535>/api/v1 (no host name: an older
# curl could resolve one off loopback). Needs TR. The
# server runs in local auth mode, where loopback needs no token, so no
# credential is ever read or sent. ARB_API is cleared first; returns 1 with
# ARB_ERR set (and ARB_API empty) when the record is missing or malformed.
arb_api_url() {
  ARB_API=""
  _au="$(cat "$TR/api-url" 2>/dev/null)" || { ARB_ERR="no readable api-url in the trusted root (install-lib.sh writes it)"; return 1; }
  # One open: the value read must be the whole file, plus its one newline.
  printf '%s\n' "$_au" | cmp -s - "$TR/api-url" || { ARB_ERR="the trusted api-url must be exactly one line"; return 1; }
  arb_loopback_api "$_au" || { ARB_ERR="the trusted api-url is not a loopback http://host:port/api/v1"; return 1; }
  ARB_API="$_au"
}

# arb_loopback_api <value>: 0 when the value is exactly a loopback API base
# (one line, http, loopback host, port 1-65535, path /api/v1).
arb_loopback_api() {
  case "$1" in *'
'*) return 1 ;; esac
  printf '%s' "$1" | grep -qxE 'http://(127\.0\.0\.1|\[::1\]):[0-9]{1,5}/api/v1' || return 1
  _ap="$(printf '%s' "$1" | sed -E 's#^http://(127\.0\.0\.1|\[::1\]):([0-9]+)/api/v1$#\2#')"
  case "$_ap" in 0*) return 1 ;; esac
  [ "$_ap" -ge 1 ] && [ "$_ap" -le 65535 ]
}

# arb_strict_json <file>: 0 when the file is exactly one strict JSON value:
# UTF-8, no NaN/Infinity, no non-standard numbers, no trailing data and no
# duplicate key in any object (python3).
# arb_strict_print <file>: reads <file> once, parses it as arb_strict_json
# does, and prints it as canonical JSON; 1 when it is not strict JSON. Needs
# no temporary file (callers that must work with no TMPDIR use it).
arb_strict_print() {
  python3 -I -c '
import json, sys
def bad(x): raise ValueError(x)
def pairs(ps):
    d = {}
    for k, v in ps:
        if k in d: raise ValueError("duplicate key")
        d[k] = v
    return d
with open(sys.argv[1], "rb") as f: b = f.read()
sys.stdout.write(json.dumps(json.loads(b.decode("utf-8"), parse_constant=bad, object_pairs_hook=pairs)))
' "$1" 2>/dev/null
}
# arb_req_print <file>: a request, read once: arb_strict_print, and no number
# that is not an integer literal (a request has none: 1e0 or 1.0 for a
# generation is refused, never read as 1 by one reader and 1.0 by another).
# A replan holding such a number prints as {"action": "replan",
# "generation": null}, from this same read, so its reader consumes it
# invalid without opening the file again (another reader could see a
# replacement). A string or key holding a control character (a newline the
# shell would strip, so "retry\n" would act as retry) is refused: requests
# carry none. Every reader of a request (route, the cycle, publication)
# classifies the canonical text this prints, never the file again.
arb_req_print() {
  python3 -I -c '
import json, sys
class Flt: pass
def bad(x): raise ValueError(x)
def pairs(ps):
    d = {}
    for k, v in ps:
        if k in d: raise ValueError("duplicate key")
        d[k] = v
    return d
def ctl(s): return any(ord(c) < 0x20 or ord(c) == 0x7f for c in s)
def has_flt(v):
    if isinstance(v, str) and ctl(v): raise ValueError("control character")
    if isinstance(v, dict) and any(ctl(k) for k in v): raise ValueError("control character")
    if isinstance(v, Flt): return True
    if isinstance(v, dict): return any(has_flt(x) for x in v.values())
    if isinstance(v, list): return any(has_flt(x) for x in v)
    return False
# A read that fails (open or read) is exit 2, never "invalid": the caller
# leaves the request for the next read. Bytes that are no request exit 1.
try:
    with open(sys.argv[1], "rb") as f: b = f.read()
except OSError:
    sys.exit(2)
v = json.loads(b.decode("utf-8"), parse_constant=bad, parse_float=lambda s: Flt(), object_pairs_hook=pairs)
if has_flt(v):
    if isinstance(v, dict) and v.get("action") == "replan":
        v = {"action": "replan", "generation": None}
    else:
        raise ValueError("float")
sys.stdout.write(json.dumps(v))
' "$1" 2>/dev/null
}
arb_strict_json() {
  python3 -I -c '
import json, sys
def bad(x): raise ValueError(x)
def pairs(ps):
    d = {}
    for k, v in ps:
        if k in d: raise ValueError("duplicate key")
        d[k] = v
    return d
with open(sys.argv[1], "rb") as f: b = f.read()
json.loads(b.decode("utf-8"), parse_constant=bad, object_pairs_hook=pairs)
' "$1" 2>/dev/null
}

# arb_api_get <path> <out>: GET <api-url><path> and, only on success, move the
# reply to <out> (callers keep <out> in trusted storage). The endpoint is
# re-read from the trusted record on every call; an inherited ARB_API plays no
# part. The path starts with one /, holds only [A-Za-z0-9/._?=&-] and no ..
# segment (else 2, nothing sent). curl runs with -q first (no curlrc), no
# proxy, http only, no redirects, timeouts. Returns 0 on a 200 whose body is
# exactly one strict JSON value (arb_strict_json: no NaN, +1, 01, trailing
# data or duplicate keys; and jq must read it), 4 on
# a 404, 1 on anything else; <out> is untouched unless it returns 0.
arb_api_get() {
  case "$1" in
    //*|*[!A-Za-z0-9/._?=\&-]*|*/../*|*/..|*/..\?*) ARB_ERR="unsafe API path"; return 2 ;;
    /*) ;;
    *) ARB_ERR="unsafe API path"; return 2 ;;
  esac
  arb_api_url || return 1
  # Staged beside <out>, so the publish is one rename on one filesystem.
  _ab="$(mktemp "$(dirname -- "$2")/.arb-api.XXXXXX")" || { ARB_ERR="cannot stage the reply"; return 1; }
  _ac="$(curl -q -s --noproxy '*' --proto '=http' --max-redirs 0 --connect-timeout 5 --max-time 30 \
    -o "$_ab" -w '%{http_code}' "$ARB_API$1" 2>/dev/null)" || { rm -f "$_ab"; ARB_ERR="the server is unreachable"; return 1; }
  case "$_ac" in
    200) ;;
    404) rm -f "$_ab"; return 4 ;;
    *) rm -f "$_ab"; ARB_ERR="the server answered HTTP $_ac"; return 1 ;;
  esac
  arb_strict_json "$_ab" || { rm -f "$_ab"; ARB_ERR="the server's reply is not one strict JSON value"; return 1; }
  # And jq, which every caller parses it with, must read it too (it rejects
  # what Python lets through, such as a lone surrogate escape).
  jq -se 'length == 1' "$_ab" >/dev/null 2>&1 || { rm -f "$_ab"; ARB_ERR="the server's reply is not one strict JSON value"; return 1; }
  mv -fT -- "$_ab" "$2" || { rm -f "$_ab"; ARB_ERR="cannot write the reply"; return 1; }
}

# arb_getpath <json> <dotted-key>: the value at the key, or null.
arb_getpath() { printf '%s' "$1" | jq -c --arg k "$2" 'getpath($k | split(".")) // null'; }

# arb_trusted_root: sets TR.
arb_trusted_root() {
  TR="${ARB_TRUSTED_ROOT:-${HOME:-}/.arbitron/arb}"
  case "$TR" in /?*) ;; *) ARB_ERR="the trusted root must be an absolute path: $TR"; return 1 ;; esac
  TR="${TR%/}"
  return 0
}

# arb_load_init <json> <key>: reads the init node's output object at <key> and
# sets INIT_WORK INIT_WS INIT_BASE INIT_TARGET INIT_BRANCH INIT_RUN INIT_REPO.
# Needs TR. Returns 1 with ARB_ERR set when anything is missing or unsafe.
arb_load_init() {
  _io="$(arb_getpath "$1" "$2")"
  if ! printf '%s' "$_io" | jq -e 'type == "object"' >/dev/null 2>&1; then
    ARB_ERR="no init output object at '$2'"; return 1
  fi
  INIT_WORK="$(printf '%s' "$_io" | jq -r '.work_dir // "" | tostring')"
  INIT_WS="$(printf '%s' "$_io" | jq -r '.workspace // "" | tostring')"
  INIT_BASE="$(printf '%s' "$_io" | jq -r '.base_sha // "" | tostring')"
  INIT_TARGET="$(printf '%s' "$_io" | jq -r '.target // "" | tostring')"
  INIT_BRANCH="$(printf '%s' "$_io" | jq -r '.branch // "" | tostring')"
  INIT_RUN="$(printf '%s' "$_io" | jq -r '.run_id // "" | tostring')"
  INIT_REPO="$(printf '%s' "$_io" | jq -r '.repo_url // "" | tostring')"
  case "$INIT_WORK" in /?*) ;; *) ARB_ERR="init work_dir is not an absolute path"; return 1 ;; esac
  case "$INIT_WS" in /?*) ;; *) ARB_ERR="init workspace is not an absolute path"; return 1 ;; esac
  # arb_sync fetches file://$INIT_WORK (the pack protocol, never local-clone
  # shortcuts); git percent-decodes that URL, so a "%" could name another repo.
  case "$INIT_WORK$INIT_WS" in *%*) ARB_ERR="init work_dir or workspace holds a '%'"; return 1 ;; esac
  INIT_WS="${INIT_WS%/}"
  case "$INIT_WORK/" in "$INIT_WS"/?*) ;; *) ARB_ERR="init work_dir is not inside the workspace"; return 1 ;; esac
  printf '%s\n' "$INIT_BASE" | grep -qE '^[0-9a-f]{40}([0-9a-f]{24})?$' || { ARB_ERR="init base_sha is not a full commit id"; return 1; }
  printf '%s\n' "$INIT_RUN" | grep -qE '^[A-Za-z0-9_-]{8,128}$' || { ARB_ERR="init run_id is missing or malformed"; return 1; }
  for _r in "$INIT_TARGET" "$INIT_BRANCH"; do
    case "$_r" in ''|-*) ARB_ERR="init target/branch missing or begins with '-'"; return 1 ;; esac
    git check-ref-format "refs/heads/$_r" >/dev/null 2>&1 || { ARB_ERR="init target/branch is not a branch name: $_r"; return 1; }
  done
  case "$INIT_REPO" in ''|-*) ARB_ERR="init repo_url missing or begins with '-'"; return 1 ;; esac
  case "$TR/" in "$INIT_WS"/*) ARB_ERR="the trusted root is inside the workspace"; return 1 ;; esac
  case "$INIT_WS/" in "$TR"/*) ARB_ERR="the workspace is inside the trusted root"; return 1 ;; esac
  return 0
}

# arb_sync: makes TREPO (TR/repos/<run_id>) and fetches the work tree's HEAD
# into it as refs/arb/head over the pack protocol. Sets ARB_HEAD.
arb_sync() {
  TREPO="$TR/repos/$INIT_RUN"
  if [ ! -d "$TREPO/.git" ]; then
    mkdir -p "$TR/repos" || { ARB_ERR="cannot create $TR/repos"; return 1; }
    chmod 700 "$TR" 2>/dev/null || true
    GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git init -q "$TREPO" >/dev/null 2>&1 ||
      { ARB_ERR="cannot create the trusted repo"; return 1; }
  fi
  tg fetch --quiet --no-tags --prune --no-write-fetch-head "file://$INIT_WORK" "+HEAD:refs/arb/head" "+refs/*:refs/ws/*" >/dev/null 2>&1 ||
    { ARB_ERR="cannot fetch the work tree's HEAD"; return 1; }
  ARB_HEAD="$(tg rev-parse --verify -q 'refs/arb/head^{commit}')" || { ARB_ERR="the work tree has no HEAD commit"; return 1; }
  return 0
}

# arb_dirty: prints the paths where the work tree differs from ARB_HEAD
# (modified, deleted or untracked), compared through a private index so the
# work tree's own index is never trusted. Returns 1 (ARB_ERR set) when git
# cannot inspect the work tree: a failure is never an empty, clean answer.
arb_dirty() {
  _idx="$(mktemp)" || { ARB_ERR="cannot inspect the work tree (mktemp)"; return 1; }
  _drc=0
  if GIT_INDEX_FILE="$_idx" tg read-tree "$ARB_HEAD" >/dev/null 2>&1; then
    # --refresh exits 1 when entries need updating (the normal case for a
    # fresh index); any other failure means the work tree was not inspected.
    _rrc=0
    GIT_INDEX_FILE="$_idx" tg --work-tree="$INIT_WORK" update-index -q --refresh >/dev/null 2>&1 || _rrc=$?
    [ "$_rrc" -le 1 ] || _drc=1
    GIT_INDEX_FILE="$_idx" tg --work-tree="$INIT_WORK" diff-files --name-only 2>/dev/null || _drc=1
    GIT_INDEX_FILE="$_idx" tg --work-tree="$INIT_WORK" ls-files --others --exclude-standard 2>/dev/null || _drc=1
  else
    _drc=1
  fi
  rm -f "$_idx"
  [ "$_drc" = 0 ] || ARB_ERR="cannot inspect the work tree (git failed)"
  return "$_drc"
}

# arb_fetch_target: fetches the target branch from the init repo_url into
# refs/arb/target.
arb_fetch_target() {
  tgn fetch --quiet --no-tags --no-write-fetch-head "$INIT_REPO" "+refs/heads/$INIT_TARGET:refs/arb/target" >/dev/null 2>&1 ||
    { ARB_ERR="cannot fetch $INIT_TARGET from the repository"; return 1; }
}

# arb_check_base <sha>: INIT_BASE is an ancestor of <sha> and its merge-base
# with the target. Needs refs/arb/target.
arb_check_base() {
  tg cat-file -e "$INIT_BASE^{commit}" 2>/dev/null || { ARB_ERR="base $INIT_BASE is not in the fetched history"; return 1; }
  tg merge-base --is-ancestor "$INIT_BASE" "$1" || { ARB_ERR="base $INIT_BASE is not an ancestor of $1"; return 1; }
  _mb="$(tg merge-base "$1" refs/arb/target 2>/dev/null || true)"
  [ "$_mb" = "$INIT_BASE" ] || { ARB_ERR="base $INIT_BASE is not the merge-base of $1 and $INIT_TARGET (${_mb:-none})"; return 1; }
  return 0
}

# arb_snapshot <sha> <dir> [<path>...]: a fresh copy of the tree at <sha> (or
# of the given paths) in <dir>, written from the trusted repo: no .git, and
# no attribute (export-ignore, filters) of the branch is honoured.
arb_snapshot() {
  _sha="$1"; _dir="$2"; shift 2
  rm -rf "$_dir" && mkdir -p "$_dir" || return 1
  _sidx="$(mktemp)"
  GIT_INDEX_FILE="$_sidx" tg read-tree "$_sha" || { rm -f "$_sidx"; return 1; }
  if [ $# -eq 0 ]; then
    GIT_INDEX_FILE="$_sidx" tg checkout-index -a -f -q --prefix="$_dir/" || { rm -f "$_sidx"; return 1; }
  else
    GIT_INDEX_FILE="$_sidx" tg ls-files -z -- "$@" |
      GIT_INDEX_FILE="$_sidx" tg checkout-index -f -q -z --stdin --prefix="$_dir/" || { rm -f "$_sidx"; return 1; }
  fi
  rm -f "$_sidx"
}

# arb_sha256: the SHA-256 (hex) of stdin.
arb_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 | cut -d' ' -f1
  else echo "trust: no sha256sum or shasum" >&2; return 1
  fi
}

# arb_load_plan <slice-json> <dir>: the APPROVED plan of this run. The slice
# object (untrusted: any node could hold a look-alike) only names a record by
# its plan_sha256; the record itself is what slice-check.sh wrote under
#   <trusted root>/evidence/<run_id>/plan/<sha256>.md    the plan copy it read
#   <trusted root>/evidence/<run_id>/plan/<sha256>.json  its verdict on it
# It must be a pass, for this run and the init base, and the copy must still
# hash to its name. Copies both into <dir>/plan.md and <dir>/plan.json and
# sets PLAN_SHA. Returns 1 with ARB_ERR set otherwise.
arb_load_plan() {
  # Validated in jq, as the JSON value: shell extraction would strip a
  # trailing newline and drop a NUL before any check saw them.
  PLAN_SHA="$(printf '%s' "$1" | jq -r 'if type == "object" and (.plan_sha256 | type) == "string"
      and (.plan_sha256 | test("^[0-9a-f]{64}$") and (explode | length) == 64)
    then .plan_sha256 else "" end' 2>/dev/null || true)"
  [ "${#PLAN_SHA}" -eq 64 ] || { ARB_ERR="the slice names no plan_sha256 (an approved slice-check record)"; return 1; }
  _pr="$TR/evidence/$INIT_RUN/plan/$PLAN_SHA"
  [ -f "$_pr.md" ] && [ -f "$_pr.json" ] || { ARB_ERR="no slice-check record of plan $PLAN_SHA in this run"; return 1; }
  cp "$_pr.md" "$2/plan.md" && cp "$_pr.json" "$2/plan.json" || { ARB_ERR="cannot read the plan record $PLAN_SHA"; return 1; }
  [ "$(arb_sha256 < "$2/plan.md")" = "$PLAN_SHA" ] || { ARB_ERR="the recorded plan copy does not hash to $PLAN_SHA"; return 1; }
  jq -e --arg h "$PLAN_SHA" --arg run "$INIT_RUN" --arg b "$INIT_BASE" \
    '.verdict == "pass" and .plan_sha256 == $h and .run_id == $run and .base_sha == $b' "$2/plan.json" >/dev/null 2>&1 ||
    { ARB_ERR="plan $PLAN_SHA was not approved (slice-check pass) for this run and base"; return 1; }
  return 0
}

# arb_shared_gate <path|@target> <dir>: a private copy of the shared tamper
# gate in <dir>/shared-gate.sh, from a TRUSTED place only:
#   <path>    whose real path (symlinks resolved) is under the trusted root,
#             for example <trusted root>/bin/tamper-gate.sh (install-lib.sh)
#   @target   samples/_lib/tamper-gate.sh at the target branch's tip,
#             fetched from repo_url into the trusted repo (needs TREPO)
# The copy is what runs, so the file cannot change between check and use.
arb_shared_gate() {
  case "$1" in
    @target)
      arb_fetch_target || return 1
      tg show "refs/arb/target:samples/_lib/tamper-gate.sh" > "$2/shared-gate.sh" 2>/dev/null ||
        { ARB_ERR="$INIT_TARGET has no samples/_lib/tamper-gate.sh"; return 1; } ;;
    /*)
      [ -f "$1" ] && [ -r "$1" ] || { ARB_ERR="the shared gate is not readable: $1"; return 1; }
      _sd="$(cd -P "$(dirname "$1")" 2>/dev/null && pwd -P)" || { ARB_ERR="cannot resolve the shared gate: $1"; return 1; }
      _sf="$_sd/$(basename "$1")"
      while [ -L "$_sf" ]; do
        _sl="$(readlink "$_sf")"
        case "$_sl" in /*) ;; *) _sl="$_sd/$_sl" ;; esac
        _sd="$(cd -P "$(dirname "$_sl")" 2>/dev/null && pwd -P)" || { ARB_ERR="cannot resolve the shared gate: $1"; return 1; }
        _sf="$_sd/$(basename "$_sl")"
      done
      _tr="$(cd -P "$TR" 2>/dev/null && pwd -P)" || { ARB_ERR="the trusted root does not exist: $TR"; return 1; }
      case "$_sf" in "$_tr"/*) ;; *) ARB_ERR="the shared gate must resolve under the trusted root ($TR) or be @target: $1"; return 1 ;; esac
      cp "$_sf" "$2/shared-gate.sh" || { ARB_ERR="cannot copy the shared gate"; return 1; } ;;
    *) ARB_ERR="the shared gate must be an absolute path or @target: $1"; return 1 ;;
  esac
  return 0
}

# arb_isx <value> <ERE>: the WHOLE value matches (grep -x alone accepts any
# one matching line of a multi-line value).
arb_isx() {
  case "$1" in *"
"*) return 1 ;; esac
  printf '%s' "$1" | grep -qxE "$2"
}

# arb_replan_pending <dir> <generation> <state file>: true when a replan
# request for that (approved) generation waits unconsumed in <epic
# dir>/requests: a regular file with a valid id, strict JSON, {action:
# replan, generation: <generation>} (<dir> is the epic directory, or a cycle's request batch). The run that sees one takes no
# new action: the next run's route step applies it (epic-dispatch.sh --route).
arb_replan_pending() {
  [ -d "$1/requests" ] && [ ! -L "$1/requests" ] || return 1
  for _rp_f in "$1/requests"/*.json; do
    [ -f "$_rp_f" ] && [ ! -L "$_rp_f" ] || continue
    _rp_id="${_rp_f##*/}"; _rp_id="${_rp_id%.json}"
    arb_isx "$_rp_id" '[a-z0-9][a-z0-9-]{0,63}' || continue
    jq -e --arg i "$_rp_id" 'any(.consumed[]?; (if type == "object" then .id else . end) == $i)' "$3" >/dev/null 2>&1 && continue
    # One read: the check and the classification use the same bytes.
    _rp_q="$(arb_req_print "$_rp_f")" || continue
    printf '%s' "$_rp_q" | jq -e --arg g "$2" 'type == "object" and .action == "replan"
                        and (.generation | type) == "number" and (.generation | tostring) == $g' >/dev/null 2>&1 &&
      return 0
  done
  return 1
}

# arb_plans_history <git function> <base> <head> <epic> <tmp dir>: the rule
# publication applies to every commit in base..head of a plans branch, shared
# with the plan check so a violation gets a correction round before approval.
# head descends from base; no merge commit; at least one commit; each commit
# changes only the trees
# docs, docs/slices, docs/slices/<epic> (trees or absent on both sides) and
# files directly under the last (mode 100644 or absent on both sides: a
# change made and reverted counts). Prints the reason (no path names);
# returns 0 clean, 1 a violation, 2 git failed.
arb_plans_history() {
  _ph_g="$1"; _ph_b="$2"; _ph_h="$3"; _ph_e="$4"; _ph_t="$5"
  _ph_rc=0; "$_ph_g" merge-base --is-ancestor "$_ph_b" "$_ph_h" 2>/dev/null || _ph_rc=$?
  case "$_ph_rc" in
    0) ;;
    1) echo "the plans commit does not descend from the recorded base; rebuild the plan commits on it"; return 1 ;;
    *) echo "cannot compare the plans commit with the base"; return 2 ;;
  esac
  _ph_rc=0; "$_ph_g" diff --quiet "$_ph_b" "$_ph_h" -- 2>/dev/null || _ph_rc=$?
  case "$_ph_rc" in
    0) echo "the plans change nothing against the base"; return 1 ;;
    1) ;;
    *) echo "cannot compare the plans with the base"; return 2 ;;
  esac
  "$_ph_g" rev-list --min-parents=2 "$_ph_b..$_ph_h" > "$_ph_t/ph-merges" 2>/dev/null || { echo "cannot list the commits"; return 2; }
  [ ! -s "$_ph_t/ph-merges" ] || { echo "a merge commit lies between the epic branch and the plans"; return 1; }
  "$_ph_g" rev-list "$_ph_b..$_ph_h" > "$_ph_t/ph-commits" 2>/dev/null || { echo "cannot list the commits"; return 2; }
  [ -s "$_ph_t/ph-commits" ] || { echo "the plans commit adds nothing to the epic branch"; return 1; }
  while IFS= read -r _ph_c; do
    "$_ph_g" diff-tree -r -t -z --raw --no-commit-id --no-renames "$_ph_c" > "$_ph_t/ph-paths.z" 2>/dev/null ||
      { echo "cannot list the paths of commit $_ph_c"; return 2; }
    # shellcheck disable=SC2016 # a Perl program
    _ph_n="$(perl -e '
      local $/ = "\0"; my $e = shift; my $bad = 0;
      while (defined(my $h = <STDIN>)) {
        chomp $h; my $p = <STDIN>;
        if (!defined $p) { $bad++; last }
        chomp $p;
        if ($p =~ /[\x00-\x1f\x7f]/) { $bad++; next }
        my ($om, $nm) = $h =~ /\A:([0-7]{6}) ([0-7]{6}) /;
        if (!defined $nm) { $bad++; next }
        my %tree = ("040000" => 1, "000000" => 1); my %file = ("100644" => 1, "000000" => 1);
        if ($p eq "docs" || $p eq "docs/slices" || $p eq "docs/slices/$e") {
          $bad++ unless $tree{$om} && $tree{$nm};
        } elsif ($p =~ m{\Adocs/slices/\Q$e\E/[^/]+\z}) {
          $bad++ unless $file{$om} && $file{$nm};
        } else { $bad++ }
      }
      print $bad;' -- "$_ph_e" < "$_ph_t/ph-paths.z")" || { echo "cannot check the paths of commit $_ph_c"; return 2; }
    [ "$_ph_n" -eq 0 ] || {
      echo "commit $_ph_c changes $_ph_n path(s) a plans commit may not (outside docs/slices/$_ph_e/, or not mode 100644; names not shown)"
      return 1; }
  done < "$_ph_t/ph-commits"
  return 0
}

# arb_epic_draining <state file>: 0 while the generation still has work in
# flight that a replan would cut loose: a slice launching, running or
# approved (its PR may yet merge), or a sent merge intent for the plans or a
# slice (an unsent one reached nothing: the intent is saved sent before the
# call). 1 when drained. 2 when the state cannot be read that way (a merge
# intent that is neither null nor an object): never taken as drained. A
# replan is applied only once this is 1; until then the cycle reconciles and
# finishes merges but starts nothing (wait replan_draining). Settled slices
# (pending, merged, failed, blocked, ci_failed, needs_sync) do not hold it.
arb_epic_draining() {
  jq -e 'def sent: if . == null then false elif type == "object" then .sent == true
                   else error("a merge intent is neither null nor an object") end;
         if type != "object" or ((.plans // {}) | type) != "object" or ((.slices // {}) | type) != "object"
         then error("bad state") else . end
         | ((.plans // {}) | .merging | sent)
           or any((.slices // {})[]; (.merging | sent) or (.status | IN("launching", "running", "approved")))' \
    "$1" >/dev/null 2>&1
  case $? in 0) return 0 ;; 1) return 1 ;; *) return 2 ;; esac
}

# ARB_ADM_JQDEFS: the admission record's exact shape (arb-admission.sh owns
# the record; every reader checks it with these definitions: `record`).
# shellcheck disable=SC2016 # jq definitions, not shell
ARB_ADM_JQDEFS='
def ts: type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\\z")
        and ((try (fromdateiso8601 | todate) catch "") == .);
def uuid: type == "string" and test("\\A[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z");
def tok: type == "string" and test("\\A[A-Za-z0-9._:/-]{1,200}\\z");
def nul(f): . == null or f;
def res: type == "object"
  and (keys == ["gen", "parent", "parent_run", "parent_token", "retry_pending", "run", "token", "workflow", "written_at"])
  and (.gen | type == "number" and . >= 1 and . == floor and . < 1000000000)
  and ((.token | endswith("/review")) == (.parent_token != null))
  and (.parent_token == null or (.workflow == "ARB-review" and .token == .parent_token + "/review"))
  and (.token | tok) and (.workflow | type == "string" and test("\\AARB-[A-Za-z0-9-]{1,40}\\z"))
  and (.parent | nul(uuid)) and (.parent_token | nul(tok and (endswith("/review") | not))) and (.parent_run | nul(uuid))
  and (.run | nul(uuid)) and (.written_at | ts) and (.retry_pending | nul(ts))
  and (.retry_pending == null or .run != null)
  and (.parent == null or .parent_token == null)
  and (.parent_run == null or .parent_token != null);
def record: type == "object" and (keys == ["reservations", "spent", "version"]) and .version == 1
  and (.reservations | type == "array" and all(.[]; res))
  and (.spent | type == "array" and all(.[]; type == "object" and (keys == ["gen", "run", "token"])
                                             and (.token | tok) and (.run | nul(uuid))
                                             and (.gen | type == "number" and . >= 1 and . == floor and . < 1000000000)))
  and ([.reservations[].token] | length == (unique | length))
  and ([.spent[].token] | length == (unique | length))
  and ([.reservations[].token] as $h | all(.spent[]; .token as $s | ($h | index([$s])) == null))
  and (([.reservations[], .spent[] | select(.run != null) | {key: .token, value: .run}] | from_entries) as $runs
       | all(.reservations[]; .parent_run == null or ($runs[.parent_token] == .parent_run))
         and all(.reservations[] | select(.run != null and .parent_token != null);
                 .parent_run != null and $runs[.parent_token] == .parent_run))
  and ([.reservations[].run, .spent[].run | select(. != null)] | length == (unique | length))
  and ([.reservations[], .spent[] | select(.run != null) | .token] as $bound
       | all(.spent[] | select((.token | endswith("/review")) and .run != null);
             (.token | rtrimstr("/review")) as $b | ($bound | index([$b])) != null))
  and ([.reservations[].token, .spent[].token] as $all
       | all(.reservations[] | select(.parent_token != null); .parent_token as $pt | ($all | index([$pt])) != null)
         and all(.spent[] | select(.token | endswith("/review"));
                 (.token | rtrimstr("/review")) as $b
                 | ($b | endswith("/review") | not) and ($all | index([$b])) != null));
'

# arb_adm_holds <admission record> <tokens JSON array> <any|unbound>: 0 when
# the record holds a reservation for one of the tokens or its review token
# (unbound: only those with no run, which no child can release). 1 when none,
# or no record. 2 when the record is not a regular file, not strict JSON, or
# not exactly the shape arb-admission.sh writes: never taken as none.
arb_adm_holds() {
  [ -e "$1" ] || [ -L "$1" ] || return 1
  [ -f "$1" ] && [ ! -L "$1" ] || return 2
  arb_strict_json "$1" || return 2
  jq -se "$ARB_ADM_JQDEFS"' length == 1 and (.[0] | record)' "$1" >/dev/null 2>&1 || return 2
  jq -e --argjson ts "$2" --arg m "$3" '[.reservations[] | select($m == "any" or .run == null) | .token] as $h
      | any($ts[]; . as $t | any($h[]; . == $t or . == ($t + "/review")))' "$1" >/dev/null 2>&1
  case $? in 0) return 0 ;; 1) return 1 ;; *) return 2 ;; esac
}

# arb_new_uuid: prints a fresh random UUID, lower case (uuidgen, else the
# kernel's); 1 when neither gives a well-formed one.
arb_new_uuid() {
  _u="$( { uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid 2>/dev/null; } | tr 'A-F' 'a-f' | head -n 1)"
  printf '%s\n' "$_u" | grep -qxE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' || return 1
  printf '%s\n' "$_u"
}

# arb_epic_state_ok <file>: the one validator of an epic's state.json (the
# design, S9): every writer runs it on what it loads and on what it is about
# to write. ARB_ERR names the first failing part. Statuses come from the
# design's slice table; a launching slice carries its whole launch record;
# fences and leftovers have their recorded shapes.
# shellcheck disable=SC2016 # a jq program
ARB_EPIC_STATE_JQ='
def int: type == "number" and . == floor and . >= 0 and . < 1000000 and tostring == (floor | tostring);
def prn: type == "number" and . == floor and . >= 1 and . < 1000000000 and tostring == (floor | tostring);
def tok: type == "string" and test("\\Aarb:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z");
def opt($k; f): (has($k) | not) or (.[$k] | f);
def uuid: type == "string" and test("\\A[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z");
# A timestamp is a real UTC second: it parses, and prints back unchanged.
def ts: type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\\z")
        and ((try (fromdateiso8601 | todate) catch "") == .);
def str: type == "string";
def prs: type == "array" and all(.[]; type == "object" and (.child | uuid) and (.pr | prn));
def prl: type == "array" and all(.[]; prn);
def disc: type == "object" and (.branch | str) and (.child | uuid) and (.slice | str) and (.generation | int) and (.since | ts);
def statuses: ["pending", "contract", "launching", "running", "approved", "merged", "halted", "failed",
               "blocked", "ci_failed", "needs_sync"];
def mid: type == "string" and test("\\Am-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z");
def intent: . == null or (type == "object" and (.id | mid) and (.at | ts) and (.head | str) and (.pr | prn)
  and (.sent | type == "boolean") and (.text | str)
  and ((.waits // 0) | int) and ((.nonopen // 0) | int) and (.merged == null or (.merged | str))
  and opt("unsettled"; . == null or IN("unresolved", "unconfirmed"))
  and opt("answered"; . == null or type == "boolean")
  # Transitions, not only types: an answer needs a send, a recorded merge
  # SHA an affirmative answer, and a settlement streak a send.
  and (.answered != true or .sent == true)
  and (.merged == null or (.answered == true and .sent == true))
  and ((.unsettled // null) == null or .sent == true));
def launch: . == null or (. as $p | type == "object" and (.slug | str) and (.token | tok) and (.spawner | uuid)
  and (.reserved | type == "boolean") and (.at | ts)
  and (.prev_attempt | int) and (.prev_hw | int)
  and (.inputs | type == "object" and .arb_launch == $p.token and .slug == $p.slug));
def slice: type == "object" and (.status | IN(statuses[])) and (.attempt | int)
  and opt("attempt_prefix"; str)
  and opt("merging"; intent) and opt("launch"; launch)
  and opt("pr"; . == null or prn) and opt("observed_pr"; . == null or prn) and opt("child"; . == null or uuid)
  and opt("open_prs"; prl)
  and (.status != "launching" or ((.launch | type) == "object"))
  # A settled slice holds no sent intent (reconciliation never reaches it).
  and (.status != "merged" or ((.merging // {}).sent != true))
  and (.status != "running" or (.child | uuid));
def fence: type == "object" and (.slice | str) and (.generation | int) and (.attempt | int) and (.slug | str)
  and (.token | str) and (.spawner | uuid) and (.reserved | type == "boolean") and (.open | type == "boolean")
  and (.child == null or (.child | uuid)) and (.at | ts) and opt("pr"; . == null or prn)
  and opt("pr_final"; type == "boolean") and opt("open_prs"; prl)
  and opt("children"; type == "array" and all(.[]; uuid)) and opt("prs"; prs);
def leftover: type == "object" and (.generation | int) and (.slice | str) and opt("pr"; . == null or prn)
  and opt("children"; type == "array" and all(.[]; uuid)) and opt("prs"; prs) and opt("open_prs"; prl);
if type != "object" then "not an object"
elif (.generation | int and . >= 1) | not then "generation"
elif (has("approval") and (.approval == null or .approval == "plans/g\(.generation).json")) | not then "approval"
elif (.slices | type) != "object" then "slices"
elif (.slices | keys | any(ascii_downcase == "plans")) then "slices (a slice named plans)"
elif (opt("plans"; type == "object" and opt("merging"; intent)
        and opt("status"; IN("open", "merged", "changed", "ci_failed", "merge_abandoned"))
        # Settled plans hold no sent intent: reconciliation never reaches it.
        and (((.status // "") | IN("merged", "merge_abandoned") | not) or ((.merging // {}).sent != true)))) | not then "plans"
elif (opt("merge_history"; type == "array" and all(.[]; type == "object"))) | not then "merge_history"
elif (opt("attempts"; type == "object" and all(.[]; int))) | not then "attempts"
elif (opt("retired"; type == "object" and all(.[]; type == "object" and (.attempt | int) and opt("status"; str)))) | not then "retired"
elif (opt("identity"; . == null or (type == "object" and keys == ["epic_branch", "repo"]
        and (.repo | str) and (.epic_branch | str)))) | not then "identity"
elif ((.slices | to_entries | map(select(.value | slice | not)) | .[0].key) // null) as $k | $k != null then "slice \((.slices | to_entries | map(select(.value | slice | not)) | .[0].key))"
elif (.consumed | type) != "array" then "consumed"
elif (opt("unreachable"; int)) | not then "unreachable"
elif (opt("fences"; type == "array" and all(.[]; fence))) | not then "fences"
elif (opt("leftovers"; type == "array" and all(.[]; leftover))) | not then "leftovers"
elif (opt("discovery"; type == "array" and all(.[]; disc))) | not then "discovery"
# A generation not yet approved has nothing in flight: no launch, run,
# approved slice or sent merge (a replan is applied only once drained).
elif .approval == null and (((.plans // {}).merging // {}).sent == true
       or any(.slices[]; ((.merging // {}).sent == true) or (.status | IN("launching", "running", "approved")))) then "approval (work in flight)"
else "ok" end'
arb_epic_state_ok() {
  # One read of the bytes (the argument may be a pipe), parsed strictly
  # (no duplicate keys, NaN or invalid UTF-8) and then checked: every entry
  # point gives the same answer for the same bytes.
  _esv="$(arb_strict_print "$1")" || { ARB_ERR="state.json is malformed"; return 1; }
  ARB_ERR="$(printf '%s' "$_esv" | jq -r "$ARB_EPIC_STATE_JQ" 2>/dev/null)" || { ARB_ERR="state.json is unreadable"; return 1; }
  [ "$ARB_ERR" = ok ] && { ARB_ERR=""; return 0; }
  ARB_ERR="state.json: $ARB_ERR is not valid"; return 1
}

# arb_epic_committed_ok <state> <approval> <repo> <epic branch>: a state with
# a committed approval (both already checked by arb_epic_state_ok and
# arb_epic_approval_ok) belongs to them and to this run: its identity is
# exactly the run's repository and epic branch, and its slices are exactly
# the approval's ids (approve writes both). Route, the cycle and publication
# run it before any side effect. ARB_ERR on failure.
arb_epic_committed_ok() {
  jq -e --slurpfile a "$2" --arg r "$3" --arg b "$4" '.approval != null
      and .identity == {repo: $r, epic_branch: $b}
      and (.slices | keys) == ([$a[0].slices[].id] | sort)' "$1" >/dev/null 2>&1 ||
    { ARB_ERR="state.json does not match its approval and this run (identity, or the approved slices)"; return 1; }
}

# arb_epic_approval_ok <file> <generation> <epic> <repo> [<epic branch>]:
# the one check of a committed approval (S9), for route, the cycle and
# publication: the generation, epic and repository (and the epic branch when
# given), a full commit and base, 1 to 64 distinct slice ids (never
# "plans"), each with its contract flag, its file under docs/slices/<epic>/,
# its plan_sha256 and a depends_on list of known ids. ARB_ERR on failure.
arb_epic_approval_ok() {
  [ -f "$1" ] && [ ! -L "$1" ] || { ARB_ERR="the approval is missing or not a regular file"; return 1; }
  arb_strict_json "$1" || { ARB_ERR="the approval is malformed"; return 1; }
  jq -e --argjson g "$2" --arg e "$3" --arg r "$4" --arg b "${5:-}" '
    .generation == $g and .epic == $e and .repo == $r and ($b == "" or .epic_branch == $b)
    and (.epic_branch | type) == "string"
    and (.commit | type == "string" and test("\\A[0-9a-f]{40}\\z"))
    and (.base_sha | type == "string" and test("\\A[0-9a-f]{40}\\z"))
    and (.slices | type) == "array" and (.slices | length) > 0 and (.slices | length) <= 64
    and all(.slices[]; type == "object" and (.id | type == "string" and test("\\A[A-Za-z0-9][A-Za-z0-9._-]{0,59}\\z")
                                              and ascii_downcase != "plans"))
    and ([.slices[].id] | unique | length) == (.slices | length)
    and ([.slices[].id] as $ids
         | all(.slices[]; (.depends_on | type) == "array"
               and all(.depends_on[]; type == "string" and (. as $d | $ids | index([$d])) != null)))
    and all(.slices[]; (.contract | type) == "boolean"
            and (.file | type == "string" and test("\\Adocs/slices/" + $e + "/[A-Za-z0-9._-]+\\.md\\z")
                 and (split("/") | all(. != "" and . != ".." and . != ".")))
            and (.plan_sha256 | type == "string" and test("\\A[0-9a-f]{64}\\z")))' "$1" >/dev/null 2>&1 ||
    { ARB_ERR="the approval does not belong to this epic, repository and branch, or is incomplete"; return 1; }
}
