#!/bin/sh
# risk.sh: maps the paths a change touches to Arbitron areas and a risk tier
# (ARB design §5), and emits the tier dials that tier sets.
#
# stdin (one JSON object), either:
#   {"paths": ["rel/path", ...]}                     a path list, or
#   {"work_dir": "/abs", "base_sha": "<commit>", "head": "<rev>"?}
#                                                     the diff base_sha..head
#                                                     (head defaults to HEAD;
#                                                     renames count both sides)
#   {"scope": ["prefix/", "file"], "files": [...]?}  scope mode: the areas a
#                                                     scope MAY reach (below)
# "paths" wins when both are given.
#
# Scope mode classifies prefixes, not files: an entry reaches an area when the
# area's literal path prefix lies under it, when a probe path under it
# matches, when the entry itself does, or when a listed file under it does.
# A generated copy under samples/_lib/arb/ (with a nonempty suffix) is paired
# with its source scripts/arb/lib/<suffix> when that exact source is in the
# changed path list (paths/diff mode) or is covered by the scope (scope mode);
# a paired copy takes its source's area and tier. Other copies keep the
# ordinary shared-lib classification.
# stdout: {tier, areas, r3_areas, r3_area_names, scope: [{entry, areas}]}.
#
# stdout (one JSON object):
#   tier               R1 | R2 | R3: the highest tier touched. Bookkeeping
#                      paths never raise it; an empty or bookkeeping-only
#                      change is R1.
#   paths              [{path, area, tier}] sorted, unique
#   areas              [{area, tier, paths: <count>}]
#   r3_areas           number of distinct R3 areas touched
#   r3_area_names      their names, sorted
#   empty              no paths at all
#   bookkeeping_only   every path is bookkeeping (and there is at least one)
#   dials              {judges, judge_rule, harden: {enabled, threshold},
#                       refine, race, canary, owner_approval,
#                       owner_approval_areas}
#
# The first matching row wins. A path no row lists is R2 "unclassified"
# (conservative: §5 lists no catch-all row). Diagnostics go to stderr; exit 2
# means bad input and nothing is printed.
set -eu

die() { echo "risk: $*" >&2; exit 2; }

# Areas table (§5). "re" are jq (Oniguruma) regexes over repo-relative paths.
AREAS='[
  {"area":"bookkeeping","tier":"bookkeeping","re":["^docs/(state|decision-requests|decisions)/"]},
  {"area":"engine","tier":"R3","re":["^domain/engine/"]},
  {"area":"authz","tier":"R3","re":[
    "^domain/(identity|instance)/",
    "^domain/workflow/([^/]*service[^/]*|scope(_test)?|visibility(_test)?|publishing(_test)?|layout_access(_test)?|group_ownership(_test)?|admin_ops(_test)?)\\.go$",
    "^domain/provider/authz(_test)?\\.go$"]},
  {"area":"credentials","tier":"R3","re":[
    "^domain/provider/(connection[^/]*|crypto[^/]*|lunaroute_(connection|reveal)[^/]*)\\.go$",
    "^domain/config/redact[^/]*\\.go$",
    "^adapter/(procenv|crypto)/",
    "^adapter/[^/]+/([^/]*_)?env(_test)?\\.go$"]},
  {"area":"db-schema","tier":"R3","re":["^adapter/sqlite/(migrations|queries)/"]},
  {"area":"wire-contracts","tier":"R3","re":[
    "^domain/workflow/workflow(_test)?\\.go$",
    "^adapter/mcp/tools_[^/]*\\.go$",
    "^adapter/runnerproto/"]},
  {"area":"shared-lib","tier":"R3","re":["^samples/_lib/"]},
  {"area":"queue-scheduler-workspace","tier":"R2","re":[
    "^domain/(queue|schedule)/",
    "^adapter/filesystem/([^/]*_)?workspace[^/]*\\.go$"]},
  {"area":"dashboard","tier":"R2","re":["^dashboard/","^adapter/dashboard/"]},
  {"area":"adapters","tier":"R2","re":["^adapter/"]},
  {"area":"composition-root","tier":"R2","re":["^cmd/"]},
  {"area":"bundled-workflows","tier":"R2","re":["^samples/"]},
  {"area":"tooling","tier":"R2","re":["^Makefile$","^\\.github/","^scripts/","^install[^/]*$"]},
  {"area":"docs","tier":"R1","re":["^docs/"]}
]'

# Paths that turn on the scratch-server canary at R2.
CANARY_RE='^(cmd/|adapter/http/|adapter/mcp/|samples/)'
# Areas whose changes need the owner's approval (R3 only).
APPROVAL='["wire-contracts","db-schema","shared-lib"]'

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"

TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

if ! printf '%s' "$IN" | jq -e 'has("paths")' >/dev/null && printf '%s' "$IN" | jq -e 'has("scope")' >/dev/null; then
  printf '%s' "$IN" | jq -e '(.scope | type == "array" and all(.[]; type == "string"))
                              and ((.files // []) | type == "array" and all(.[]; type == "string"))' >/dev/null ||
    die "scope and files must be arrays of strings"
  printf '%s' "$IN" | jq -e '.scope | all(.[]; ltrimstr("./") as $e
      | $e != "" and $e != "." and ($e | startswith("/") | not) and ($e | test("(^|/)\\.\\.(/|$)") | not)
        and ($e | test("\\\\") | not))' >/dev/null || die "unsafe scope entry"
  # A scope entry reaches an area when the area's literal path prefix lies
  # under the entry, when a probe path under the entry matches the area, when
  # the entry itself (as a file) matches it, or when a listed file under the
  # entry does. Over-approximate on purpose: the scope is what a doer MAY
  # touch, so a broad prefix counts every R3 area it could reach.
  printf '%s' "$IN" | jq --argjson A "$AREAS" '
    def rank: {"bookkeeping": 0, "R1": 1, "R2": 2, "R3": 3}[.];
    def lit: ltrimstr("^") | match("^[^.\\[\\](){}*+?|\\\\$^]*").string;
    def classify($p): (first($A[] | select(any(.re[]; . as $r | $p | test($r)))) // {area: "unclassified", tier: "R2"})
                      | {area, tier};
    def copy_source($e):
      if ($e | startswith("samples/_lib/arb/"))
         and (($e | ltrimstr("samples/_lib/arb/")) != "")
      then "scripts/arb/lib/" + ($e | ltrimstr("samples/_lib/arb/"))
      else null end;
    def covers($s; $p):
      ($p == $s) or
      (if ($s | endswith("/")) then
        ($p | startswith($s)) and (($p | length) > ($s | length))
      else
        ($p | startswith($s + "/"))
      end);
    (.files // []) as $files
    | ([ .scope[] | ltrimstr("./") ]) as $scope
    | [ $scope[] | . as $e
        | copy_source($e) as $src
        | (if $src != null and any($scope[]; covers(.; $src)) then $src else $e end) as $target
        | (if ($target | endswith("/")) then $target else $target + "/" end) as $d
        | ([$d + "x", $d + "x/y", $d + "x.go", $d + "x/y.go"]) as $probes
        | { entry: $e,
            areas: ( [ $A[] | select(any(.re[]; . as $r | ($r | lit) as $l
                         | ($l | startswith($d)) or (($d | startswith($l)) and any($probes[]; test($r)))))
                       | {area, tier} ]
                     + [ $probes[] | classify(.) ]
                     + (if ($target | endswith("/")) then [] else [classify($target)] end)
                     + [ $files[] | select(. == $target or startswith($d)) | classify(.) ]
                     | unique) } ] as $per
    | ([$per[].areas[]] | unique) as $all
    | ($all | map(select(.tier != "bookkeeping"))) as $real
    | ($all | map(select(.tier == "R3") | .area) | unique | sort) as $r3
    | { tier: (if ($real | length) == 0 then "R1" else ($real | max_by(.tier | rank) | .tier) end),
        areas: $all, r3_areas: ($r3 | length), r3_area_names: $r3, scope: $per }'
  exit 0
fi

if printf '%s' "$IN" | jq -e 'has("paths")' >/dev/null; then
  printf '%s' "$IN" | jq -e '.paths | type == "array" and all(.[]; type == "string")' >/dev/null ||
    die "paths must be an array of strings"
  printf '%s' "$IN" | jq -r '.paths[]' > "$TMP/paths"
else
  WORK="$(printf '%s' "$IN" | jq -r '.work_dir // ""')"
  BASE="$(printf '%s' "$IN" | jq -r '.base_sha // ""')"
  HEAD="$(printf '%s' "$IN" | jq -r '.head // "HEAD"')"
  [ -n "$WORK" ] || die "neither paths nor work_dir given"
  [ -n "$BASE" ] || die "base_sha not set"
  git -C "$WORK" rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "not a git worktree: $WORK"
  B="$(git -C "$WORK" rev-parse --verify -q "$BASE^{commit}")" || die "base_sha is not a commit: $BASE"
  H="$(git -C "$WORK" rev-parse --verify -q "$HEAD^{commit}")" || die "head is not a commit: $HEAD"
  # NUL-delimited, so no name is quoted; a control character is refused.
  git -C "$WORK" diff -z --no-ext-diff --no-renames --name-only "$B" "$H" -- > "$TMP/paths.z" || die "cannot list changed paths"
  if tr -d '\000' < "$TMP/paths.z" | LC_ALL=C grep -q '[[:cntrl:]]'; then
    die "a changed path holds a control character; rename it"
  fi
  tr '\000' '\n' < "$TMP/paths.z" > "$TMP/paths"
fi

# Normalise: drop a leading ./, refuse absolute and parent-relative paths.
: > "$TMP/norm"
while IFS= read -r p; do
  p="${p#./}"
  [ -n "$p" ] || continue
  case "$p" in
    /*) die "path must be relative: $p" ;;
    ..|../*|*/..|*/../*) die "path must not contain '..': $p" ;;
  esac
  printf '%s\n' "$p" >> "$TMP/norm"
done < "$TMP/paths"

jq -Rn --argjson A "$AREAS" --argjson approval "$APPROVAL" --arg canary "$CANARY_RE" '
  def rank: {"bookkeeping": 0, "R1": 1, "R2": 2, "R3": 3}[.];
  def classify($p):
    (first($A[] | select(any(.re[]; . as $r | $p | test($r)))) // {area: "unclassified", tier: "R2"})
    | {area, tier};
  ([inputs] | unique) as $all
  | ($all | map(
      . as $p
      | (if ($p | startswith("samples/_lib/arb/"))
            and (($p | ltrimstr("samples/_lib/arb/")) != "")
         then ("scripts/arb/lib/" + ($p | ltrimstr("samples/_lib/arb/"))) as $src
              | (if ($all | index($src)) != null then $src else $p end)
         else $p end) as $target
      | {path: $p} + classify($target)
    )) as $ps
  | ($ps | map(select(.tier != "bookkeeping"))) as $real
  | (if ($real | length) == 0 then "R1" else ($real | max_by(.tier | rank) | .tier) end) as $tier
  | ($ps | group_by(.area) | map({area: .[0].area, tier: .[0].tier, paths: length})) as $areas
  | ($areas | map(select(.tier == "R3") | .area) | sort) as $r3
  | ($r3 | map(select(. as $a | $approval | index($a) != null))) as $appr
  | { tier: $tier,
      paths: $ps,
      areas: $areas,
      r3_areas: ($r3 | length),
      r3_area_names: $r3,
      empty: (($ps | length) == 0),
      bookkeeping_only: (($ps | length) > 0 and ($real | length) == 0),
      dials: {
        judges: (if $tier == "R3" then 2 else 1 end),
        judge_rule: (if $tier == "R3" then "two families, neither the author'"'"'s" else "one family other than the author'"'"'s" end),
        harden: (if $tier == "R1" then {enabled: false, threshold: null}
                 elif $tier == "R2" then {enabled: true, threshold: 70}
                 else {enabled: true, threshold: 80} end),
        refine: ({"R1": "none", "R2": "short", "R3": "full"}[$tier]),
        race: ($tier != "R1"),
        canary: (if $tier == "R3" then true
                 elif $tier == "R2" then ($real | any(.path | test($canary)))
                 else false end),
        owner_approval: ($tier == "R3" and ($appr | length) > 0),
        owner_approval_areas: (if $tier == "R3" then $appr else [] end) } }' < "$TMP/norm"
