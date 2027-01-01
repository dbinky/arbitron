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
# The trusted root lies outside every workspace. Nothing of it is mounted into
# a gate container but that gate's own snapshots, under work/:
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
#     reuse/<sha>/                    passes of that commit another run may
#                                     be given (gates.sh; REUSE below)
#     work/                           each running gate's private directory:
#                                     its copy of the library and every file
#                                     it works on (gates.sh)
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

# Git's own variables, when a caller leaves them set, change what git answers
# (GIT_LITERAL_PATHSPECS, GIT_DIR, GIT_INDEX_FILE, GIT_CONFIG_*, ...). All go,
# once, here; only what reaching the remote may need stays. That includes
# GIT_CONFIG_GLOBAL, which names the operator's own config: tgn reads it, tg
# never does.
for _gv in $(env | sed -n 's/^\(GIT_[A-Za-z0-9_]*\)=.*/\1/p'); do
  case "$_gv" in GIT_ASKPASS|GIT_CONFIG_GLOBAL|GIT_SSH|GIT_SSH_*|GIT_SSL_*|GIT_PROXY_*) ;; *) unset "$_gv" ;; esac
done

# arb_put <src> <dest>: <dest> becomes a copy of <src> in one rename, through
# a file made for it alone (no foreseeable name) in the same directory. A
# <dest> that is a directory is refused. Returns 1, nothing left behind.
arb_put() {
  _pt="$(mktemp "${2%/*}/.put.XXXXXX" 2>/dev/null)" || return 1
  if cp "$1" "$_pt" 2>/dev/null && mv -fT -- "$_pt" "$2" 2>/dev/null; then return 0; fi
  rm -f "$_pt"
  return 1
}

# arb_evidence_lock [run]: an exclusive lock (fd 6) on the evidence of <run>
# (default: this run), held until the script exits. Gate runs, the judge recorder and finalize all
# take it, so finalize checks and pushes against one generation of the
# evidence. Waits ARB_EVIDENCE_LOCK_WAIT seconds (default 3600). Branch code
# never inherits fd 6 (run_in closes it).
arb_evidence_lock() {
  _el="$TR/evidence/${1:-$INIT_RUN}"
  mkdir -p "$_el" || { ARB_ERR="cannot create the evidence directory"; return 1; }
  { command exec 6>>"$_el/.lock"; } 2>/dev/null || { ARB_ERR="cannot open the evidence lock"; return 1; }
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
  # Nor through a symlink.
  if _tp="$(cd -P "$TR" 2>/dev/null && pwd -P)" && _wp="$(cd -P "$INIT_WS" 2>/dev/null && pwd -P)"; then
    case "$_tp/" in "$_wp"/*) ARB_ERR="the trusted root is inside the workspace"; return 1 ;; esac
    case "$_wp/" in "$_tp"/*) ARB_ERR="the workspace is inside the trusted root"; return 1 ;; esac
  fi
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

# bats_root_block <sha> <suite> <test name>: print the body of the one
# @test "<name>" { block. Fails unless no other line holding "@test" names
# <name> (whatever its spacing or form), the definition starts at column 0
# and ends in "{", and the body ends at a "}" at column 0 (a trailing
# "# comment" allowed) with no "}" word, function definition or @test line
# inside it; no hand-written test_* function and no control byte anywhere. Plain titles only (slice-check refuses quotes, backslashes and
# "$" in a bats root name). Strings come through ENVIRON: awk -v would
# expand escapes.
bats_root_block() {
  _bs="$(mktemp)" || return 1
  _brc=0
  _bats_root_block "$_bs" "$@" || _brc=$?
  rm -f "$_bs"
  return "$_brc"
}
_bats_root_block() {
  # Control bytes (NUL, CR and the like) fail: bats strips some of them
  # before parsing, so the suite it runs is not the text checked here.
  tg show "$2:$3" > "$1" 2>/dev/null || return 1
  [ "$(wc -c < "$1")" = "$(tr -d '\000' < "$1" | wc -c)" ] || return 1
  ! LC_ALL=C grep -q "$(printf '[\001-\010\013-\037\177]')" "$1" || return 1
  ARB_N="$4" awk '
    BEGIN { n = ENVIRON["ARB_N"]; d = "@test \"" n "\"" }
    # A hand-written test_* function could replace the function bats
    # generates for the root.
    # Any form: after any non-name character, with any body or none on the
    # line. A ":" after the parentheses is Python (def test_a():), not shell.
    /(^|[^A-Za-z0-9_])function[ \t]+test_/ || /(^|[^A-Za-z0-9_])test_[A-Za-z0-9_-]*[ \t]*\([ \t]*\)([ \t]*[^ \t:]|[ \t]*$)/ { bad = 1 }
    !inb && /@test/ && index($0, n) > 0 {
      defs++
      if (index($0, d) != 1 || substr($0, length(d) + 1) !~ /^[ \t]*\{[ \t]*$/) bad = 1
      if (!closed) inb = 1
      next
    }
    inb && /^\}[ \t]*(#.*)?$/ { inb = 0; closed = 1; next }
    inb {
      if ($0 ~ /(^|[ \t;&|])\}([ \t;&|<>]|$)/ || $0 ~ /@test/ || $0 ~ /(^|[ \t;&|(])function[ \t]/ ||
          $0 ~ /[A-Za-z_][A-Za-z0-9_:.-]*[ \t]*\([ \t]*\)/) bad = 1
      print; next
    }
    END { exit (defs == 1 && closed && !bad && !inb) ? 0 : 1 }' "$1"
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
  # One object: every later reader then sees the one judged here.
  jq -se --arg h "$PLAN_SHA" --arg run "$INIT_RUN" --arg b "$INIT_BASE" \
    'length == 1 and (.[0] | .verdict == "pass" and .plan_sha256 == $h and .run_id == $run and .base_sha == $b)' "$2/plan.json" >/dev/null 2>&1 ||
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

# REUSE (decision 0166). A full pass gates.sh earned in the gate container may
# be given to another run that asks for exactly the same check of the same
# commit. <trusted root>/reuse/<head>/ holds, for one commit:
#   .lock          one lock (fd 4) for every reader, writer and revoker
#   generation     a random token, made by the first run that needs one. Every
#                  pass, and every copy of it given to a run, names the token
#                  it was made under, and counts only while that token is the
#                  current one. Revoking deletes the token: a token made later
#                  never equals an old one, so a slow writer or reader from
#                  before the revocation cannot bring a pass back.
#   <key>.json     a pass, named by the SHA-256 of everything it must match
# Anything unsafe, unreadable or malformed here means "no pass": it can cost
# a run of the suites, never save one. Above all, a store counts only while it
# is one a pass could be revoked in (arb_safe_dir), at every lookup, store and
# act. Lock order: the run's evidence lock (fd 6), then this one. Branch code
# inherits neither (gates.sh run_in).

# arb_owned <path> <f|d>: 0 when <path> is itself (not through a symlink) ours
# and writable by no one else, and a regular file with one name, or a
# directory we can add to and delete from.
arb_owned() {
  _ow_l="-links 1"; [ "$2" = f ] || _ow_l=""
  # shellcheck disable=SC2086 # -links 1 is two arguments, or none
  [ -n "$(find "$1" -prune -type "$2" $_ow_l -user "$(id -u)" ! -perm -0020 ! -perm -0002 -print 2>/dev/null)" ] || return 1
  [ "$2" = f ] || [ -w "$1" ]
}

# arb_safe_dir <dir>: 0 when the trusted root and every directory from it down
# to <trusted root>/<dir> is arb_owned. Nothing below one that is not is read,
# written or deleted.
arb_safe_dir() {
  _sf_p="$TR"; _sf_r="$1/"
  arb_owned "$TR/." d || return 1
  while [ -n "$_sf_r" ]; do
    _sf_p="$_sf_p/${_sf_r%%/*}"; _sf_r="${_sf_r#*/}"
    arb_owned "$_sf_p" d || return 1
  done
}

# arb_reuse_lock <head>: takes the commit's lock (REUSE_HELD says it is held).
# Waits ARB_REUSE_LOCK_WAIT seconds (default 600: a push is made under it).
# Returns 2 when that runs out, 1 when the store is missing or unsafe.
REUSE_HELD=""
arb_reuse_lock() {
  [ "$REUSE_HELD" != "$1" ] || return 0
  ARB_ERR="the reuse store of $1 is missing or unsafe"
  arb_safe_dir "reuse/$1" && arb_owned "$TR/reuse/$1/.lock" f || return 1
  { command exec 4>>"$TR/reuse/$1/.lock"; } 2>/dev/null || return 1
  flock -w "${ARB_REUSE_LOCK_WAIT:-600}" 4 || { exec 4>&-; ARB_ERR="the reuse lock of $1 is held"; return 2; }
  REUSE_HELD="$1"
}
arb_reuse_unlock() { exec 4>&-; REUSE_HELD=""; }

# arb_reuse_generation <head>: prints the current token; 1 when there is none
# or it is unusable. Needs the lock.
arb_reuse_generation() {
  arb_owned "$TR/reuse/$1/generation" f || return 1
  _rg="$(cat "$TR/reuse/$1/generation" 2>/dev/null)" || return 1
  [ "${#_rg}" -eq 32 ] || return 1
  case "$_rg" in *[!0-9a-f]*) return 1 ;; esac
  printf '%s' "$_rg"
}

# arb_reuse_begin <head>: makes the store when it is new, takes the lock (left
# held) and sets REUSE_GEN, making a token when there is none (REUSE_NEW is
# then true). Returns 1, the lock not held, when the store cannot be trusted:
# no reuse then.
arb_reuse_begin() {
  _rb="$TR/reuse/$1"; REUSE_NEW=false
  ARB_ERR="the reuse store of $1 is missing or unsafe"
  # One level at a time: nothing is made below an unsafe one.
  for _rb_d in reuse "reuse/$1"; do
    [ -e "$TR/$_rb_d" ] || (umask 077; mkdir "$TR/$_rb_d") 2>/dev/null || true
    arb_safe_dir "$_rb_d" || return 1
  done
  (umask 077; set -C; : > "$_rb/.lock") 2>/dev/null || true
  arb_reuse_lock "$1" || return 1
  if [ ! -e "$_rb/generation" ] && [ ! -L "$_rb/generation" ]; then
    REUSE_NEW=true
    od -An -N16 -tx1 /dev/urandom | tr -d ' \n' > "$TMP/generation" && arb_put "$TMP/generation" "$_rb/generation" ||
      { arb_reuse_unlock; ARB_ERR="cannot make a reuse token for $1"; return 1; }
  fi
  REUSE_GEN="$(arb_reuse_generation "$1")" || { arb_reuse_unlock; ARB_ERR="the reuse token of $1 is unusable"; return 1; }
}

# arb_reuse_revoke <head>: no pass of the commit, stored or already given to a
# run, counts after this. The token goes first, before any wait (a kill in the
# wait leaves no live pass), and again under the lock: by then every act begun
# on a pass is over, and so is any token made meanwhile. Returns 1 (ARB_ERR
# set) when the store is one it may not touch, the token is still there, or
# the lock's wait ran out: whoever holds it may be acting on a pass right now.
arb_reuse_revoke() {
  _rv="$TR/reuse/$1"; _rv_held="$REUSE_HELD"; _rv_rc=0
  [ -e "$TR/reuse" ] || [ -L "$TR/reuse" ] || return 0
  _rv_e="cannot revoke the reusable passes of $1"
  arb_safe_dir reuse || { ARB_ERR="$_rv_e: the store is unsafe"; return 1; }
  [ -e "$_rv" ] || [ -L "$_rv" ] || return 0
  arb_safe_dir "reuse/$1" || { ARB_ERR="$_rv_e: the store is unsafe"; return 1; }
  rm -rf "$_rv/generation" 2>/dev/null || true
  arb_reuse_lock "$1" || _rv_rc=$?
  rm -rf "$_rv/generation" 2>/dev/null || true
  if [ -e "$_rv/generation" ] || [ -L "$_rv/generation" ]; then ARB_ERR="$_rv_e"; _rv_rc=2; fi
  rm -f "$_rv"/*.json 2>/dev/null || true
  [ -n "$_rv_held" ] || [ -z "$REUSE_HELD" ] || arb_reuse_unlock
  [ "$_rv_rc" -ne 2 ]
}

# arb_reuse_authorize <run> <head>: may the gate evidence of <run> for <head>
# be acted on? 0 at once for evidence of the run's own gates (no reused_from
# in the summary). For a pass given to the run: 0, with the reuse lock held
# until arb_reuse_unlock, only when its provenance (reuse.json) vouches for
# exactly this summary and these findings, and its token is still current.
# Act before unlocking, so no revocation can complete in between. Needs the
# run's evidence lock.
arb_reuse_authorize() {
  _ra="$TR/evidence/$1/$2"
  # Only a clear "false" is the run's own: jq failing is not.
  [ "$(jq 'has("reused_from")' "$_ra/summary.json" 2>/dev/null)" != false ] || return 0
  arb_reuse_lock "$2" || return 1
  if _arb_reuse_live "$1" "$2"; then return 0; fi
  arb_reuse_unlock
  ARB_ERR="the reused gate evidence for $2 is no longer valid"
  return 1
}
_arb_reuse_live() {
  _rl_g="$(arb_reuse_generation "$2")" || return 1
  for _rl_f in summary.json reuse.json tamper/findings.json; do
    [ -f "$_ra/$_rl_f" ] && [ ! -L "$_ra/$_rl_f" ] && arb_strict_json "$_ra/$_rl_f" || return 1
  done
  _rl_s="$(arb_sha256 < "$_ra/summary.json")" && _rl_t="$(arb_sha256 < "$_ra/tamper/findings.json")" || return 1
  jq -e --arg run "$1" --arg h "$2" --arg g "$_rl_g" --arg s "$_rl_s" --arg t "$_rl_t" --slurpfile S "$_ra/summary.json" '
    .version == 1 and .run_id == $run and .head_sha == $h and .generation == $g
    and .summary_sha256 == $s and .findings_sha256 == $t
    and (.source_run_id | type) == "string" and .source_run_id == $S[0].reused_from' "$_ra/reuse.json" >/dev/null 2>&1
}
