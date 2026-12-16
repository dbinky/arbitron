#!/bin/sh
# epic-plans.sh: ARB-epic's plan check (docs/designs/2026-12-03-arb-epic.md,
# Stages 2), run at HEAD of the run's work tree after each kickoff node.
#
#   epic-plans.sh --init-key <key> --epic <slug> --epic-scope <p/,q/,...>
#                 --final-target <branch>
#
# Every flag is required, once.
#   --epic          the epic's slug, [a-z0-9-]{1,30}
#   --epic-scope    comma-separated path prefixes every slice's scope_paths
#                   must lie under. Each is [A-Za-z0-9._/-] (no glob, no
#                   space), relative and normalised, and is neither .github
#                   nor under it, so no slice can edit the CI workflows that
#                   supply its required checks.
#                   A prefix "p/" covers what starts with it; "p" covers p and
#                   what is under "p/" (path components, as slice-check and
#                   the tamper gate read scope). Besides the epic scope, a
#                   slice may name exactly its own plan file,
#                   docs/slices/<epic>/<id>.md, and its scope must cover that
#                   file (slice-check rule 2: the slice ticks it). Sibling
#                   plans and index.json are reserved: no entry may cover
#                   them, whatever the epic scope says.
#   --final-target  the branch the epic finally merges into. The epic branch
#                   (init.target) may be neither it nor main.
#
# TRUSTED (trust.sh): the arguments and the init output at --init-key. The
# plans are read at the work tree's HEAD, fetched into the trusted repo, and
# checked from a snapshot of the committed blobs under the trusted root
# (never the checkout, whose bytes line-ending attributes can change). The
# work tree must also be clean. Every plan is read first by plan-strict.pl,
# a strict reader that also bounds what slice-check would do; if any plan
# fails it, the check rejects without running slice-check at all. Otherwise
# slice-check must read the same slice, depends_on, scope_paths and
# entry_point. Each slice-check sees, as its plans_dir, only the plans of the
# slice's dependencies, direct or not: an entry point or consumed name is
# resolved with slice-check's own rules (Name or pkg.Name; this slice, a
# dependency, or a definition on the base), never by an unrelated sibling.
#
# CHECKS, in docs/slices/<epic>/ at HEAD:
#   index      index.json (at most 64 KiB) is exactly one object with exactly
#              the keys epic and slices, none repeated, spelled without JSON
#              escapes and holding only plain strings: this epic, and 1 to 64
#              distinct ids, each the whole string [A-Za-z0-9][A-Za-z0-9._-]*,
#              at most 60 characters. The directory holds exactly index.json
#              and one <id>.md per listed id, all regular, non-executable
#              files (mode 100644, as publication requires): no executable,
#              symlink, subdirectory or other file.
#              The directory holds at most 130 entries.
#   merged_changed  a slice already merged (state.json) whose plan path or
#              SHA-256 changed: restore it; new work takes a new slice id.
#   history    HEAD does not descend from the base, the plans change nothing
#              against it, or a commit since it that
#              publication would refuse (trust.sh arb_plans_history: a merge, a
#              path outside docs/slices/<epic>/, a non-100644 file, even one
#              later fixed): rewrite the commits on the base.
#   size       a plan over 2 MiB (checked before anything parses it); more
#              than 512 consumed names across the epic, or more than 2048
#              producer lookups (each slice's consumed names times its direct
#              dependencies, summed), checked before slice-check runs; or plans whose
#              critic input (--critic-pack) would be over 512 KiB together.
#   format     plan-strict.pl refuses the plan (encoding, a lossy, unknown or
#              repeated key, an unsafe or over-long value, a task or step in
#              a fence, an inexact checkbox, too many tasks, steps or halts),
#              or slice-check read its structural fields differently.
#   dirty      the work tree differs from HEAD.
#   id         a plan's front-matter slice id differs from its index entry
#              (checked before slice-check runs).
#   1..4, format   slice-check's own violations, per plan.
#   deps       depends_on names a slice the index does not list.
#   cycle      depends_on is not a DAG.
#   scope      a scope_paths entry is outside the epic scope, is .github or
#              under it, or covers a sibling plan or index.json; or no entry
#              covers the slice's own plan; or a root test package lies
#              outside the epic scope (the own-plan grant is for the plan
#              file alone; plan-progress.sh refuses it as anything but a
#              regular file, so nothing can exist below it in a passing run).
#   slug       an attempt slug, init.sh-normalised "<epic>-<id>-a<n>" for n up
#              to 99, is over 60 characters or shared with another slice, or
#              its branch arb/<slug> clashes with the epic branch or the
#              final target: the same ref, or one a directory of the other.
#   contract   "contract:" is bare true or false, at most once; absent is
#              false. Only the front matter counts, never the body.
#
# stdout: {verdict: pass|reject, epic, commit, slices: [{id, file,
#   plan_sha256, plan_hash, depends_on, scope_paths, contract, attempt_prefix,
#   status: ready|halted|blocked, halts (at most 32, each text cut to 300
#   characters), blocked_by}], violations: [{slice,
#   rule, detail}]}. Any violation is a reject, even where a plan also halts.
#   Otherwise a halting plan (slice-check rule 5) is "halted" and every slice
#   depending on it, directly or not, "blocked".
# OUTPUT BUDGET: a result over 512 KiB (stdout is cut at 1 MiB) is replaced
#   by a reject with one size violation and no slices; the record then also
#   holds the whole result as full_result.
# RECORD: the same object plus run_id, base_sha, epic_scope and
#   final_target, at <trusted root>/epics/<epic>/checks/<run_id>/<commit>.json
#   (written through a unique temporary file and renamed).
# Exit 0 for pass and reject (the workflow routes on verdict). Exit 2: bad
# input (nothing printed). Exit 1: trusted state missing or unsafe, or a
# check could not run.
# shellcheck disable=SC2153 # INIT_*, TR and ARB_HEAD are set by trust.sh
set -eu

die() { echo "epic-plans: $*" >&2; exit 2; }
fail() { echo "epic-plans: $*" >&2; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" EPIC="" ESCOPE="" FINAL=""
HAVE_IK="" HAVE_E="" HAVE_S="" HAVE_F=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --epic) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_E" "$1"; EPIC="$2"; HAVE_E=1; shift ;;
    --epic-scope) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_S" "$1"; ESCOPE="$2"; HAVE_S=1; shift ;;
    --final-target) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_F" "$1"; FINAL="$2"; HAVE_F=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$HAVE_E" ] || die "--epic not given"
[ -n "$HAVE_S" ] || die "--epic-scope not given"
[ -n "$HAVE_F" ] || die "--final-target not given"

# printable <value>: only printable ASCII, byte by byte (tr, so a newline,
# which grep would treat as a record separator, counts).
printable() { [ "$(printf '%s' "$1" | LC_ALL=C tr -d ' -~' | wc -c)" -eq 0 ]; }

case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
printable "$FINAL" || die "--final-target is not a branch name"
case "$FINAL" in ''|-*) die "--final-target is not a branch name" ;; esac
git check-ref-format "refs/heads/$FINAL" >/dev/null 2>&1 || die "--final-target is not a branch name"

[ -n "$ESCOPE" ] || die "--epic-scope is empty"
printable "$ESCOPE" || die "--epic-scope holds a control or non-ASCII character"
case ",$ESCOPE," in *,,*) die "--epic-scope has an empty entry" ;; esac
case "$ESCOPE" in *[!A-Za-z0-9._/,-]*) die "--epic-scope entries are [A-Za-z0-9._/-], comma-separated" ;; esac
SCOPES_JSON="$(printf '%s' "$ESCOPE" | jq -Rc 'split(",")')"
# The charset above leaves no glob or space, and globbing is off besides, so
# the loop sees exactly the entries that are enforced.
set -f
_ifs="$IFS"; IFS=,
for _p in $ESCOPE; do
  case "$_p" in /*) die "--epic-scope entry is not relative: $_p" ;; esac
  case "/${_p%/}/" in *//*|*/./*|*/../*) die "--epic-scope entry is not normalised: $_p" ;; esac
  case "$_p" in .github|.github/*) die "--epic-scope entry is .github or under it: $_p" ;; esac
done
IFS="$_ifs"
set +f

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

arb_trusted_root || fail "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
case "$INIT_TARGET" in main|"$FINAL") die "the epic branch may not be main or the final target: $INIT_TARGET" ;; esac
INIT_JSON="$(arb_getpath "$IN" "$INIT_KEY")" || fail "cannot read the init output"
TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM
arb_sync || fail "$ARB_ERR"
DIR="docs/slices/$EPIC"

# emit <verdict> <slices-json> <violations-json>: prints the result and
# records it against the commit, atomically.
emit() {
  jq -n --arg v "$1" --arg e "$EPIC" --arg c "$ARB_HEAD" --slurpfile s "$2" --slurpfile x "$3" \
    '{verdict: $v, epic: $e, commit: $c, slices: $s[0], violations: $x[0]}' > "$TMP/out.json" ||
    fail "cannot build the result"
  _extra='{}'
  # The output budget: a script's stdout is cut at 1 MiB, and a cut verdict
  # cannot be decoded. Over 512 KiB, the result becomes a small size reject;
  # the record keeps the whole result as full_result.
  if [ "$(wc -c < "$TMP/out.json")" -gt 524288 ]; then
    mv "$TMP/out.json" "$TMP/full.json"
    jq -n --arg e "$EPIC" --arg c "$ARB_HEAD" '{verdict: "reject", epic: $e, commit: $c, slices: [],
        violations: [{slice: null, rule: "size", detail: "the check'"'"'s result is over 512 KiB (long or many halts, many slices); shorten or split the epic"}]}' \
      > "$TMP/out.json" || fail "cannot build the result"
    _extra="$TMP/full.json"
  fi
  if [ "$_extra" = '{}' ]; then
    jq --arg run "$INIT_RUN" --arg b "$INIT_BASE" --arg sc "$ESCOPE" --arg f "$FINAL" \
      '. + {run_id: $run, base_sha: $b, epic_scope: $sc, final_target: $f}' "$TMP/out.json" > "$TMP/rec.json" ||
      fail "cannot build the record"
  else
    jq --arg run "$INIT_RUN" --arg b "$INIT_BASE" --arg sc "$ESCOPE" --arg f "$FINAL" --slurpfile full "$_extra" \
      '. + {run_id: $run, base_sha: $b, epic_scope: $sc, final_target: $f, full_result: $full[0]}' "$TMP/out.json" > "$TMP/rec.json" ||
      fail "cannot build the record"
  fi
  _rd="$TR/epics/$EPIC/checks/$INIT_RUN"
  mkdir -p "$_rd" || fail "cannot create $_rd"
  _tmp="$(mktemp "$_rd/.rec.XXXXXX")" || fail "cannot record the check"
  cp "$TMP/rec.json" "$_tmp" && mv -f "$_tmp" "$_rd/$ARB_HEAD.json" || { rm -f "$_tmp"; fail "cannot record the check"; }
  cat "$TMP/out.json"
  exit 0
}

# reject_now <rule> <detail>: an early reject, with no per-slice results.
reject_now() {
  printf '[]' > "$TMP/none.json"
  _d="$(printf '%s' "$2" | cut -c1-500)"
  jq -nc --arg r "$1" --arg d "$_d" '[{slice: null, rule: $r, detail: $d}]' > "$TMP/early.json"
  emit reject "$TMP/none.json" "$TMP/early.json"
}

# --- the plans directory at HEAD -------------------------------------------
# Read from the raw tree objects, not git ls-tree, which canonicalises modes
# and lists a repeated entry twice without complaint. Each of docs, slices
# and <epic> must appear exactly once, as a directory (mode 40000), and the
# plans directory's entries must have distinct, plain names.
# tree_entries <tree id> <max bytes>: one line per raw entry, "<mode> <id> <hex name>
# <name>", the mode exactly as committed and the name hex-encoded (compared
# byte-exactly); the last field is the name itself when it is a plain file
# name, else "BAD". Exit 3: not a well-formed tree, or entries out of git's
# order (git's path lookup assumes it); 4: over <max bytes> (checked before
# the tree is read); 5: the object is not a tree (cat-file tree would peel a
# commit or tag to another object); 1: it could not be read.
tree_entries() {
  _tty="$(tg cat-file -t "$1" 2>/dev/null)" || return 1
  [ "$_tty" = tree ] || return 5
  _tsz="$(tg cat-file -s "$1" 2>/dev/null)" || return 1
  case "$_tsz" in ''|*[!0-9]*) return 1 ;; esac
  [ "${#_tsz}" -le 9 ] && [ "$_tsz" -le "$2" ] || return 4
  tg cat-file tree "$1" > "$TMP/tree.raw" 2>/dev/null || return 1
  perl -0777 -ne '
    my $len = length; pos($_) = 0; my $prev;
    while (pos($_) < $len) {
      m/\G([0-7]{5,6}) ([^\0\/]+)\0(.{20})/gcs or exit 3;
      my ($m, $n, $h) = ($1, $2, unpack("H*", $3));
      # git order: names compared bytewise, a tree as if it ended in "/"
      my $key = $m eq "40000" ? "$n/" : $n;
      exit 3 if defined $prev && !($prev lt $key);
      $prev = $key;
      my $plain = $n =~ m{\A[A-Za-z0-9][A-Za-z0-9._-]*\z} ? $n : "BAD";
      print "$m $h ", unpack("H*", $n), " $plain\n";
    }' "$TMP/tree.raw" || return $?
}
# entries_of <tree id> <what> <max bytes>: tree_entries into $TMP/ents,
# routing failures.
entries_of() {
  _erc=0
  tree_entries "$1" "$3" > "$TMP/ents" || _erc=$?
  case "$_erc" in
    0) ;;
    3) reject_now index "a malformed tree object at $2" ;;
    4) reject_now index "the tree object at $2 is over $(( $3 / 1024 )) KiB" ;;
    5) reject_now index "the entry at $2 is not a tree object" ;;
    *) fail "cannot read the tree at $2" ;;
  esac
}
_t="$(tg rev-parse --verify -q "$ARB_HEAD^{tree}" 2>/dev/null)" || fail "cannot read HEAD's tree"
_at=""
for _c in docs slices "$EPIC"; do
  entries_of "$_t" "${_at:-the root}" 1048576
  _at="$_at$_c/"
  _hex="$(printf '%s' "$_c" | od -An -v -tx1 | tr -d ' \n')"
  awk -v c="$_hex" '$3 == c ""' "$TMP/ents" > "$TMP/hit"
  [ -s "$TMP/hit" ] || reject_now index "no $DIR/ at HEAD"
  [ "$(wc -l < "$TMP/hit")" -eq 1 ] || reject_now index "$_at appears more than once in its parent tree"
  read -r _m _t _x _n < "$TMP/hit"
  [ "$_m" = 40000 ] || reject_now index "$_at is not a directory"
done
# 130 entries of names up to 64 bytes fit in 16 KiB.
entries_of "$_t" "$DIR/" 16384
[ -s "$TMP/ents" ] || reject_now index "no $DIR/ at HEAD"
[ "$(wc -l < "$TMP/ents")" -le 130 ] || reject_now index "$DIR/ holds more than 130 entries"
! grep -q ' BAD$' "$TMP/ents" || reject_now index "$DIR/ holds an entry whose name is not a plain file name"
[ -z "$(cut -d' ' -f4 "$TMP/ents" | sort | uniq -d)" ] ||
  reject_now index "$DIR/ holds two entries of one name: $(cut -d' ' -f4 "$TMP/ents" | sort | uniq -d | head -n 3 | tr '\n' ' ')"
# "<mode> <type> <id> <name>", the type as the object store has it.
cut -d' ' -f2 "$TMP/ents" | tg cat-file --batch-check='%(objecttype)' > "$TMP/types" 2>/dev/null ||
  fail "cannot read the object types in $DIR/"
[ "$(wc -l < "$TMP/types")" -eq "$(wc -l < "$TMP/ents")" ] || fail "cannot read the object types in $DIR/"
paste -d' ' "$TMP/types" "$TMP/ents" | awk '{print $2, $1, $3, $5}' > "$TMP/dir.txt"
awk '{print $4, $3}' "$TMP/dir.txt" > "$TMP/oids"
# And by git's own path lookup (the one later stages use, HEAD:<path>): each
# entry must resolve to the very object the raw walk found.
awk -v h="$ARB_HEAD" -v d="$DIR" '{print h ":" d "/" $1}' "$TMP/oids" |
  tg cat-file --batch-check='%(objectname)' > "$TMP/resolved" 2>/dev/null || fail "cannot resolve the plans at HEAD"
[ "$(cut -d' ' -f2 "$TMP/oids")" = "$(cat "$TMP/resolved")" ] ||
  reject_now index "a path in $DIR/ does not resolve, by git's lookup, to the entry the tree holds"

INDEX_OID="" PLAN_FILES="" OVERSIZE=""
while read -r _mode _type _oid _name; do
  case "$_name" in
    index.json)
      case "$_mode $_type" in
        "100644 blob") INDEX_OID="$_oid" ;;
        "100755 blob") reject_now index "index.json is executable: publication needs mode 100644 in every commit, so a new commit cannot fix it; rewrite the local commits since the base so that none adds it executable" ;;
        *) reject_now index "index.json is not a regular file" ;;
      esac ;;
    *.md)
      case "$_mode $_type" in
        "100755 blob") reject_now index "$_name is executable: publication needs mode 100644 in every commit, so a new commit cannot fix it; rewrite the local commits since the base so that none adds it executable" ;;
        "100644 blob")
          _psz="$(tg cat-file -s "$_oid" 2>/dev/null)" || fail "cannot read the size of $_name at HEAD"
          case "$_psz" in ''|*[!0-9]*) fail "cannot read the size of $_name at HEAD" ;; esac
          [ "${#_psz}" -le 7 ] && [ "$_psz" -le 2097152 ] || OVERSIZE="$OVERSIZE $_name"
          PLAN_FILES="$PLAN_FILES ${_name%.md}" ;;
        *) reject_now index "$_name is not a regular file" ;;
      esac ;;
    *) reject_now index "$DIR/ holds $_name, which is neither index.json nor a plan" ;;
  esac
done < "$TMP/dir.txt"
[ -n "$INDEX_OID" ] || reject_now index "no $DIR/index.json at HEAD"

_isz="$(tg cat-file -s "$INDEX_OID" 2>/dev/null)" || fail "cannot read index.json at HEAD"
case "$_isz" in ''|*[!0-9]*) fail "cannot read index.json at HEAD" ;; esac
[ "${#_isz}" -le 6 ] && [ "$_isz" -le 65536 ] || reject_now index "index.json is over 64 KiB"
tg cat-file blob "$INDEX_OID" > "$TMP/index.json" 2>/dev/null || fail "cannot read index.json at HEAD"
# The exact grammar first, on the raw text: jq keeps the last of a repeated
# key, so two distinct keys, spelled without escapes, are matched here, each
# holding a plain string or an array of plain strings.
_jrc=0
perl -0777 -ne '
  my $w = qr/[ \t\n\r]*/; my $s = qr/"[A-Za-z0-9._-]*"/; my $v = qr/(?:$s|\[$w(?:$s$w(?:,$w$s$w)*)?\])/;
  exit((/\A$w\{$w"(epic|slices)"$w:$w$v$w,$w"(epic|slices)"$w:$w$v$w\}$w\z/ && $1 ne $2) ? 0 : 3)
' "$TMP/index.json" 2>/dev/null || _jrc=$?
case "$_jrc" in 0) ;; 3) reject_now index "index.json is not {\"epic\": ..., \"slices\": [...]} with plain strings and no repeated key" ;;
  *) fail "cannot check index.json" ;; esac
_jrc=0
jq -se --arg e "$EPIC" '
  length == 1 and (.[0] | type) == "object" and (.[0] | keys) == ["epic", "slices"]
  and .[0].epic == $e
  and (.[0].slices | type) == "array" and (.[0].slices | length) > 0 and (.[0].slices | length) <= 64
  and (.[0].slices | all(type == "string" and test("\\A[A-Za-z0-9][A-Za-z0-9._-]{0,59}\\z") and ascii_downcase != "plans"))
  and (.[0].slices | unique | length) == (.[0].slices | length)' "$TMP/index.json" >/dev/null 2>&1 || _jrc=$?
case "$_jrc" in
  0) ;;
  1|2|4|5) reject_now index "index.json is not {epic: \"$EPIC\", slices: [1 to 64 distinct ids, none named plans]} and nothing else" ;;
  *) fail "cannot check index.json" ;;
esac
IDS="$(jq -r '.slices[]' "$TMP/index.json")"
_want="$(printf '%s\n' "$IDS" | sort)"
# shellcheck disable=SC2086 # word-split on purpose: plain file names, checked above
_have="$(printf '%s\n' $PLAN_FILES | sed '/^$/d' | sort)"
[ -z "$OVERSIZE" ] || reject_now size "plans over 2 MiB:$OVERSIZE"
[ "$_want" = "$_have" ] || reject_now index "index.json and the plans in $DIR/ differ (listed: $(printf '%s' "$_want" | tr '\n' ' ' | cut -c1-200); files: $(printf '%s' "$_have" | tr '\n' ' ' | cut -c1-200))"

# --- clean work tree --------------------------------------------------------
arb_dirty > "$TMP/dirty" || fail "$ARB_ERR"
[ ! -s "$TMP/dirty" ] || reject_now dirty "the work tree differs from HEAD: $(head -n 5 "$TMP/dirty" | tr '\n' ' ')"

# --- a private snapshot of the committed plans, read strictly ---------------
# At a stable path per run: slice-check records each plan by its bytes and
# refuses the same bytes at a second path in one run, and every correction
# round (kickoff, revise-1, revise-2) checks the unchanged plans again. The
# run's nodes execute one at a time, so the path is never shared.
SNAP="$TR/epics/$EPIC/snapshot/$INIT_RUN"
rm -rf "$SNAP" && mkdir -p "$SNAP/$DIR" || fail "cannot create the snapshot"
: > "$TMP/strict.jsonl"
for _id in $IDS; do
  _rel="$DIR/$_id.md"
  _blob="$(awk -v n="$_id.md" '$1 == n {print $2}' "$TMP/oids")"
  [ -n "$_blob" ] || fail "cannot read $_rel at HEAD"
  tg cat-file blob "$_blob" > "$SNAP/$_rel" 2>/dev/null || fail "cannot read $_rel at HEAD"
  perl "$HERE/plan-strict.pl" < "$SNAP/$_rel" > "$TMP/fm.json" || fail "cannot read the front matter of $_rel"
  jq -c --arg id "$_id" --arg rel "$_rel" --arg b "$_blob" '{id: $id, file: $rel, blob: $b, fm: .}' "$TMP/fm.json" \
    >> "$TMP/strict.jsonl" || fail "cannot read the front matter of $_rel"
done
if ! jq -se 'all(.fm.ok == true)' "$TMP/strict.jsonl" >/dev/null 2>&1; then
  printf '[]' > "$TMP/none.json"
  jq -s '[.[] | select(.fm.ok != true)
          | {slice: .id, rule: .fm.rule, detail: .fm.detail}]' \
    "$TMP/strict.jsonl" > "$TMP/fmviol.json" || fail "cannot report the front-matter violations"
  emit reject "$TMP/none.json" "$TMP/fmviol.json"
fi
# Ids before any slice-check: a plan's bytes hold its id and its snapshot
# path is set by its index entry, so once every id matches, the same bytes
# can never sit at two paths, and slice-check (which records each approved
# plan by content, per run) cannot pin a wrong path that a later correction
# round of this run would then conflict with.
jq -s '[.[] | select(.fm.slice != .id)
        | {slice: .id, rule: "id", detail: "front matter slice \(.fm.slice | tojson), index entry \(.id | tojson)"}]' \
  "$TMP/strict.jsonl" > "$TMP/idviol.json" || fail "cannot check the ids"
[ "$(jq 'length' "$TMP/idviol.json")" -eq 0 ] || { printf '[]' > "$TMP/none.json"; emit reject "$TMP/none.json" "$TMP/idviol.json"; }
# The work slice-check would do, bounded over the whole epic: each consumed
# name is looked up in every direct dependency and, failing that, searched
# for on the base.
jq -s '[ (map(.fm.consumes | length) | add) as $c | if $c > 512
           then {slice: null, rule: "size", detail: "\($c) consumed names across the epic: at most 512"} else empty end,
         (map((.fm.consumes | length) * (.fm.depends_on | length)) | add) as $w | if $w > 2048
           then {slice: null, rule: "size", detail: "\($w) producer lookups (consumed names times direct dependencies, summed): at most 2048"} else empty end ]' \
  "$TMP/strict.jsonl" > "$TMP/workviol.json" || fail "cannot bound the work"
[ "$(jq 'length' "$TMP/workviol.json")" -eq 0 ] || { printf '[]' > "$TMP/none.json"; emit reject "$TMP/none.json" "$TMP/workviol.json"; }

# --- each plan through slice-check, on the snapshot ---------------------------
# Each slice's plans_dir holds only its dependencies' plans, direct or not
# (ids are the index's, so listed and plain): hard links into the snapshot.
jq -sc '(map({key: .id, value: .fm.depends_on}) | from_entries) as $d
  | (map(.id)) as $ids
  | (reduce range(0; ($ids | length) + 1) as $_ ($d;
       . as $t | with_entries(.value = ([.value[], (.value[] as $x | ($t[$x] // [])[])] | unique))))
  | to_entries[] | .key as $k | {id: $k, deps: [.value[] | select(. as $x | $x != $k and ($ids | index($x)))]}' \
  "$TMP/strict.jsonl" > "$TMP/trans.jsonl" || fail "cannot compute the dependencies"
while IFS= read -r _t; do
  _id="$(printf '%s' "$_t" | jq -r .id)"
  mkdir -p "$SNAP/deps/$_id" || fail "cannot create the snapshot"
  for _d in $(printf '%s' "$_t" | jq -r '.deps[]'); do
    ln "$SNAP/$DIR/$_d.md" "$SNAP/deps/$_id/$_d.md" || fail "cannot create the snapshot"
  done
done < "$TMP/trans.jsonl"
: > "$TMP/plans.jsonl"
while IFS= read -r _row; do
  _id="$(printf '%s' "$_row" | jq -r .id)"
  _rel="$DIR/$_id.md"
  # Only the trusted init object and this script's own paths: no free
  # snapshot variable (max_tasks, plans_dir, ...) reaches slice-check.
  _sc="$(jq -nc --arg k "$INIT_KEY" --argjson init "$INIT_JSON" --arg p "$SNAP/$_rel" --arg d "$SNAP/deps/$_id" \
    '{plan_file: $p, plans_dir: $d} | setpath($k | split("."); $init)')" || fail "cannot build slice-check input"
  _out="$(printf '%s' "$_sc" | sh "$HERE/slice-check.sh" --init-key "$INIT_KEY" 2>"$TMP/sc.err")" ||
    fail "slice-check failed on $_id: $(head -c 300 "$TMP/sc.err")"
  printf '%s' "$_out" | jq -c --argjson row "$_row" '. + {id: $row.id, file: $row.file, fm: $row.fm,
      same_bytes: (.plan_hash == $row.blob)}' >> "$TMP/plans.jsonl" || fail "cannot read slice-check's output on $_id"
done < "$TMP/strict.jsonl"
jq -se 'all(.same_bytes)' "$TMP/plans.jsonl" >/dev/null 2>&1 || fail "slice-check read other bytes than the committed plans"

# --- epic rules, in jq --------------------------------------------------------
jq -s --arg e "$EPIC" --argjson scopes "$SCOPES_JSON" --arg dir "$DIR/" --arg tgt "$INIT_TARGET" --arg fin "$FINAL" '
  def norm: ascii_downcase | gsub("[^a-z0-9]+"; "-") | sub("^-+"; "") | sub("-+$"; "");
  def gh($p): $p == ".github" or ($p | startswith(".github/"));
  # two branch names git cannot hold at once: equal, or one a directory of the other
  def clash($a; $b): $a == $b or ($a | startswith($b + "/")) or ($b | startswith($a + "/"));
  # slice-check and the tamper gate: "p/" covers by prefix, "p" covers p and p/...
  def under($e; $p): if ($p | endswith("/")) then ($e | startswith($p)) else ($e == $p or ($e | startswith($p + "/"))) end;
  def unnormal($e): ($e | startswith("/")) or ($e | test("\\\\")) or (("/" + $e) | test("//|/\\./|/\\.\\./|/\\.$|/\\.\\.$"));
  . as $plans
  | ($plans | map(.id)) as $ids
  | ($plans | map({key: .id, value: .fm.depends_on}) | from_entries) as $deps
  # Kahn: what remains after repeatedly removing slices whose deps are gone.
  | (reduce range(0; ($ids | length) + 1) as $_ ($ids;
       . as $left | map(select(. as $x | ($deps[$x] // []) | map(select(. as $d | $left | index($d))) | length > 0))))
      as $cyclic
  | [ $plans[] as $p
      | ( ($p.violations // [])[] | {slice: $p.id, rule: (.rule | tostring), detail} ),
        ( if $p.slice != $p.fm.slice or ($p.depends_on // []) != $p.fm.depends_on
             or ($p.scope_paths // []) != $p.fm.scope_paths or ($p.entry_point // null) != $p.fm.entry_point
          then {slice: $p.id, rule: "format", detail: "slice-check reads this front matter differently from the strict reader"}
          else empty end ),
        ( $p.fm.depends_on[] | select(. as $d | $ids | index($d) | not)
          | {slice: $p.id, rule: "deps", detail: "depends on \(. | tojson), which the index does not list"} ),
        ( if ($p.fm.scope_paths | any(. as $s | under($p.file; $s))) then empty
          else {slice: $p.id, rule: "scope", detail: "no scope_paths entry covers its own plan, \($p.file)"} end ),
        ( ($p.root_tests // [])[] | .dir as $d
          | if ($scopes | any(. as $q | under($d + "/"; $q))) then empty
            else {slice: $p.id, rule: "scope", detail: "root test package \($d) is outside the epic scope (the own-plan grant covers the plan file only)"} end ),
        ( $p.fm.scope_paths[] as $s
          | if unnormal($s) then {slice: $p.id, rule: "scope", detail: "\($s) is not a normalised relative path"}
            elif gh($s) then {slice: $p.id, rule: "scope", detail: "\($s) is .github or under it"}
            elif $s == $p.file then empty
            elif ($s | startswith($dir)) or under($dir + "index.json"; $s)
            then {slice: $p.id, rule: "scope", detail: "\($s) covers the reserved plans directory (sibling plans, index.json)"}
            elif ($scopes | any(. as $q | under($s; $q))) then empty
            else {slice: $p.id, rule: "scope", detail: "\($s) is outside the epic scope (only its own plan file is in scope beyond it)"} end ),
        ( ("\($e)-\($p.id)" | norm) as $pre
          | if (($pre | length) + 4) > 60 then {slice: $p.id, rule: "slug", detail: "attempt slug \($pre)-a99 is over 60 characters"}
            elif ([$plans[] | "\($e)-\(.id)" | norm] | map(select(. == $pre)) | length) > 1
            then {slice: $p.id, rule: "slug", detail: "attempt slug \($pre)-a<n> is shared with another slice"}
            elif ([range(1; 100) | "arb/\($pre)-a\(.)" as $b | $tgt, $fin | select(clash($b; .))] | length) > 0
            then {slice: $p.id, rule: "slug", detail: "an attempt branch arb/\($pre)-a<n> clashes with the epic branch or the final target (the same ref, or one a directory of the other)"}
            else empty end )
    ] + (if ($cyclic | length) > 0 then [{slice: null, rule: "cycle", detail: "slices in or depending on a cycle: \($cyclic | join(", "))"}] else [] end)
  | . as $viol
  | ($plans | map(select(.verdict == "halt")) | map(.id)) as $halted
  # every halted ancestor of each slice, by fixed point over depends_on
  | (reduce range(0; ($ids | length) + 1) as $_ ($ids | map({key: ., value: []}) | from_entries;
       . as $anc | with_entries(.key as $k | .value = ([($deps[$k] // [])[] as $d
         | (if ($halted | index($d)) then [$d] else [] end) + ($anc[$d] // [])] | add // [] | unique))))
      as $blockers
  | {viol: $viol,
     slices: [ $plans[] | {id, file, plan_sha256, plan_hash, depends_on: .fm.depends_on,
                scope_paths: .fm.scope_paths, contract: (.fm.contract == "true"),
                attempt_prefix: ("\($e)-\(.id)" | norm | . + "-a"),
                halts: (.halts // [] | .[:32] | map(.text |= .[:300])),
                blocked_by: ($blockers[.id] // []),
                status: (if .verdict == "halt" then "halted"
                         elif (($blockers[.id] // []) | length) > 0 then "blocked" else "ready" end)} ]}
' "$TMP/plans.jsonl" > "$TMP/epic.json" || fail "cannot apply the epic rules"

jq '.slices' "$TMP/epic.json" > "$TMP/slices.json" && jq '.viol' "$TMP/epic.json" > "$TMP/viol.json" ||
  fail "cannot read the epic rules' result"
if [ "$(jq 'length' "$TMP/viol.json")" -gt 0 ]; then
  emit reject "$TMP/slices.json" "$TMP/viol.json"
fi
# A slice already merged keeps the plan it was built against: changed
# requirements are new work under a new slice id (the merged one is skipped).
_st="$TR/epics/$EPIC/state.json"
if [ -f "$_st" ] && [ ! -L "$_st" ] && arb_strict_json "$_st"; then
  jq -c --slurpfile st "$_st" '
    ((($st[0].retired // {}) + ($st[0].slices // {})) | if type == "object" then with_entries(select((.value | type) == "object"
       and .value.status == "merged")) else {} end) as $m
    | [.[] | select($m[.id] != null and ($m[.id].plan_sha256 != .plan_sha256 or $m[.id].file != .file))
      | {slice: .id, rule: "merged_changed", detail: "slice \(.id) is already merged against another version of its plan; restore that plan, and put new work in a new slice id"}]' \
    "$TMP/slices.json" > "$TMP/mviol.json" || fail "cannot compare the merged slices' plans"
  [ "$(jq 'length' "$TMP/mviol.json")" -eq 0 ] || emit reject "$TMP/slices.json" "$TMP/mviol.json"
elif [ -e "$_st" ] || [ -L "$_st" ]; then
  fail "the epic's state.json is unreadable"
fi

# Every commit since the base, by publication's rule (trust.sh
# arb_plans_history): a commit that ever touched a path outside the epic's
# slice directory, or added an executable plan, is rewritten before approval.
_rc=0; _why="$(arb_plans_history tg "$INIT_BASE" "$ARB_HEAD" "$EPIC" "$TMP")" || _rc=$?
case "$_rc" in
  0) ;;
  1) jq -n --arg d "$_why; rewrite the local commits since the base (never push) so that no commit does this" \
       '[{slice: null, rule: "history", detail: $d}]' > "$TMP/viol.json" || fail "cannot build the result"
     emit reject "$TMP/slices.json" "$TMP/viol.json" ;;
  *) fail "cannot check the commits since the base: $_why" ;;
esac

# The critic's input (epic-dispatch.sh --critic-pack) holds every plan's text
# and must stay within 512 KiB: built here the same way from the snapshot, so
# plans too long together are a size reject with a correction round, never a
# failure after the check has passed.
: > "$TMP/pack.jsonl"
jq -c '.[] | {id, file, plan_sha256}' "$TMP/slices.json" > "$TMP/prow.jsonl" || fail "cannot size the critic's input"
while IFS= read -r _row; do
  _f="$(printf '%s' "$_row" | jq -r .file)" || fail "cannot size the critic's input"
  jq -Rsc --argjson r "$_row" '{id: $r.id, file: $r.file, plan_sha256: $r.plan_sha256, text: .}' < "$SNAP/$_f" \
    >> "$TMP/pack.jsonl" || fail "cannot size the critic's input"
done < "$TMP/prow.jsonl"
jq -sc --arg c "$ARB_HEAD" '{commit: $c, plans: .}' "$TMP/pack.jsonl" > "$TMP/pack.json" || fail "cannot size the critic's input"
if [ "$(wc -c < "$TMP/pack.json")" -gt 524288 ]; then
  jq -n '[{slice: null, rule: "size", detail: "the plans together are over 512 KiB as the critic'"'"'s input; shorten them or split the epic"}]' \
    > "$TMP/viol.json" || fail "cannot build the result"
  emit reject "$TMP/slices.json" "$TMP/viol.json"
fi
emit pass "$TMP/slices.json" "$TMP/viol.json"
