#!/usr/bin/env bash
# shell-prune.sh: the evidence for removing bats tests. Run from the repository
# root; every run is in a temporary clone of HEAD.
#
#   shell-prune.sh check <suite.bats> <remove-file>
#   shell-prune.sh faults <suite.bats> <remove-file> <patch-dir>
#
# The remove file holds one test title per line, as bats prints it.
#
# check prints {removed, lost_lines}: the script lines, as file:line, that the
# suite runs and the suite without the batch does not. A script outside the
# repository (usually a copy a test made) is outside/<name>:line.
#
# faults applies each <patch-dir>/*.patch alone and runs both suites. It prints
# {patches, lost, not_caught_before, incomplete}.
#
# Exit 0: nothing lost. Exit 1: the batch is refused. Exit 2: bad input, or a
# run that could not finish. SHELL_PRUNE_TIMEOUT limits each suite run, in
# seconds (default 1200).
#
# Lines are traced by putting an sh on PATH that is bash --posix -x. Only what is
# run as sh is traced: not a script run through its #! line, by bash, by /bin/sh
# or with sh not on PATH. A traced line counts as run whichever way its
# conditions went. Such behavior needs a fault patch.
set -euo pipefail

verdict=2
tmp=
runner=

cleanup() {
  trap '' INT TERM HUP
  if [ -n "$runner" ]; then
    kill -TERM "$runner" 2>/dev/null || true
    wait "$runner" 2>/dev/null || true
  fi
  # A failure to tidy up must not become the exit status.
  [ -z "$tmp" ] || rm -rf "$tmp" || true
  exit "$verdict"
}
trap cleanup EXIT
trap 'exit 2' INT TERM HUP

die() {
  printf 'shell-prune: %s\n' "$*" >&2
  exit 2
}

# joined: stdin's lines as one, separated by commas.
joined() { paste -sd, - | sed 's/,/, /g'; }

usage='usage: shell-prune.sh check <suite.bats> <remove-file> | faults <suite.bats> <remove-file> <patch-dir>'
mode=${1:-}
case "$mode:$#" in
  check:3 | faults:4) ;;
  *) die "$usage" ;;
esac
limit=${SHELL_PRUNE_TIMEOUT:-1200}
[[ $limit =~ ^[1-9][0-9]*$ ]] || die "SHELL_PRUNE_TIMEOUT is not a number of seconds: $limit"
for tool in bats git jq timeout realpath; do
  command -v "$tool" >/dev/null || die "$tool is not installed"
done
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
# An outer bats run must not steer the runs here: its own bats is first on PATH
# and needs its variables.
[ -z "${BATS_LIBEXEC:-}" ] || PATH=${PATH//"$BATS_LIBEXEC:"/}
for name in $(compgen -e); do
  [[ $name != BATS_* ]] || unset "$name"
done

[ "$(git rev-parse --is-inside-work-tree 2>/dev/null)" = true ] && [ -z "$(git rev-parse --show-prefix)" ] ||
  die "run this from the repository root"
suite=$(git ls-files --full-name --error-unmatch -- "$2" 2>/dev/null) || suite=
[[ $suite == *.bats && $suite != *$'\n'* && -f $2 ]] || die "$2 is not a tracked .bats file"
changes=$(git --no-optional-locks status --porcelain --untracked-files=no) || die "git status failed"
[ -z "$changes" ] || die "tracked files have uncommitted changes"

[ -f "$3" ] && [ -r "$3" ] || die "cannot read $3"
batch=()
declare -A in_batch=()
while IFS= read -r title || [ -n "$title" ]; do
  [[ $title =~ ^[[:space:]]*$ ]] && continue
  [ -z "${in_batch[$title]:-}" ] || die "listed twice in $3: $title"
  in_batch[$title]=1
  batch+=("$title")
done <"$3"

patches=()
if [ "$mode" = faults ]; then
  [ "${#batch[@]}" -gt 0 ] || die "$3 is empty: there is no batch to judge"
  for patch in "$4"/*.patch; do
    [ -f "$patch" ] && patches+=("$(realpath "$patch")")
  done
  [ "${#patches[@]}" -gt 0 ] || die "no *.patch files in $4"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/shell-prune.XXXXXX")
tmp=$(realpath "$tmp")
clone=$tmp/clone
head=$(git rev-parse HEAD)
git clone -q --no-hardlinks --no-checkout . "$clone" 2>/dev/null || die "cannot clone the repository"
git -C "$clone" checkout -q --detach "$head" 2>/dev/null || die "cannot check out HEAD in the clone"
# A test that pushes must not reach the caller's repository.
git -C "$clone" remote remove origin
mkdir "$tmp/t" "$tmp/bin"

# The sh of a traced run. It names its paths in full, because a suite may clear
# the environment. Each process writes its own file, led by the directory it
# started in; the token keeps a traced argument from passing for a trace line.
token="shellprune$$x$RANDOM$RANDOM"
bash=$(command -v bash)
{
  printf '#!%s\n' "$bash"
  # shellcheck disable=SC2016 # the wrapper expands these, not this script
  printf 'exec {fd}>>%q/"$$.$RANDOM" || exit 125\n' "$tmp/trace"
  # shellcheck disable=SC2016
  printf 'printf "%%s\\n" "%scwd|$PWD" >&"$fd"\n' "$token"
  printf "PS4='+%s|\${BASH_SOURCE-}|\${LINENO}|' BASH_XTRACEFD=\$fd exec %q --posix -x \"\$@\"\n" "$token" "$bash"
} >"$tmp/bin/sh"
chmod +x "$tmp/bin/sh"

restore() {
  git -C "$clone" reset -q --hard && git -C "$clone" clean -qffdx || die "cannot restore the clone"
}

# run_suite <traced|plain> [filter]: one run in the clone as it stands. Sets
# run_status; the TAP is in $tmp/tap.
run_suite() {
  local path=$PATH args=(--tap)
  if [ "$1" = traced ]; then
    rm -rf "$tmp/trace"
    mkdir "$tmp/trace"
    path=$tmp/bin:$PATH
  fi
  [ -z "${2:-}" ] || args+=(--filter "$2")
  (
    cd "$clone"
    # A background job ignores INT and QUIT; a suite may need them.
    PATH=$path TMPDIR=$tmp/t exec env --default-signal=INT,QUIT timeout -k 10 "$limit" bats "${args[@]}" "$suite"
  ) </dev/null >"$tmp/tap" 2>"$tmp/bats.err" &
  runner=$!
  run_status=0
  wait "$runner" || run_status=$?
  runner=
}

# read_tap: the last run's results, into titles and states (ok, notok, skip).
# Fails unless every planned test reported and the exit status agrees.
read_tap() {
  local line plan='' failed=0 state rest
  titles=()
  states=()
  while IFS= read -r line; do
    if [[ $line =~ ^1\.\.([0-9]+)$ ]]; then
      [ -z "$plan" ] || return 1
      plan=${BASH_REMATCH[1]}
    elif [[ $line =~ ^(ok|not\ ok)\ ([0-9]+)\ (.*)$ ]]; then
      [ "${BASH_REMATCH[2]}" -eq $((${#titles[@]} + 1)) ] || return 1
      state=${BASH_REMATCH[1]/ /}
      rest=${BASH_REMATCH[3]}
      if [ "$state" = ok ] && [[ $rest =~ ^(.*)\ \#\ skip($|\ ) ]]; then
        state=skip
        rest=${rest% \# skip*}
      fi
      [ "$state" = ok ] || [ "$state" = skip ] || failed=1
      titles+=("$rest")
      states+=("$state")
    fi
  done <"$tmp/tap"
  [ -n "$plan" ] && [ "$plan" -eq "${#titles[@]}" ] && [ "$run_status" -eq "$failed" ]
}

# failures: the titles the last run failed.
failures() {
  local i
  for i in "${!titles[@]}"; do
    [ "${states[$i]}" != notok ] || printf '%s\n' "${titles[$i]}"
  done
}

# unpatched <what> <traced|plain> [filter]: a run that must finish all green.
unpatched() {
  local what=$1
  shift
  restore
  run_suite "$@"
  case $run_status in
    124 | 137) die "$what ran past its time limit of ${limit}s" ;;
  esac
  read_tap || die "$what did not finish: $(cat "$tmp/bats.err" "$tmp/tap" | grep -m1 . || true)"
  [ "$run_status" -eq 0 ] || die "$what did not pass: $(failures | joined)"
}

# keep: check the batch against the last run's titles. Sets kept, the titles it
# leaves, and kept_filter, which selects them.
keep() {
  local i title escaped filter=
  local -A seen=()
  for title in "${titles[@]}"; do
    seen[$title]=$((${seen[$title]:-0} + 1))
  done
  for title in "${batch[@]}"; do
    case ${seen[$title]:-0} in
      0) die "not a test in $suite: $title" ;;
      1) ;;
      *) die "a title used by two tests in $suite: $title" ;;
    esac
  done
  [ "${#batch[@]}" -lt "${#titles[@]}" ] || die "the batch removes every test in $suite"
  kept=()
  for i in "${!titles[@]}"; do
    title=${titles[$i]}
    if [ -n "${in_batch[$title]:-}" ]; then
      [ "${states[$i]}" != skip ] || die "skipped, so the run says nothing about it: $title"
      continue
    fi
    kept+=("$title")
    # Literal, but bats filters on the title as written and prints it with its
    # shell quoting removed, so a backslash may precede these.
    escaped=$(printf '%s' "$title" | sed -e 's/[][\.^$*+?(){}|]/\\&/g' -e 's/\\[$\\]\|["`]/\\\\?&/g')
    filter+=${filter:+|}$escaped
  done
  kept_filter="^($filter)\$"
}

# ran_kept: whether the last run ran exactly the kept titles.
ran_kept() {
  [ "$(printf '%s\n' "${titles[@]}" | LC_ALL=C sort)" = "$(printf '%s\n' "${kept[@]}" | LC_ALL=C sort)" ]
}

# lines <out>: the script lines the last traced run ran, as file:line, sorted.
lines() {
  local files=("$tmp"/trace/*)
  : >"$tmp/raw"
  : >"$tmp/off"
  [ ! -e "${files[0]}" ] || awk -v token="$token" -v off="$tmp/off" '
    index($0, token "cwd|") == 1 { cwd = substr($0, length(token) + 5); next }
    {
      if (!sub("^[+]+" token "[|]", "")) next
      n = split($0, part, "|")
      if (part[3] ~ /^set (.* )?([+][A-Za-z]*x|[+]o xtrace|-$)/) print part[1] ":" part[2] > off
      if (n < 3 || part[1] == "" || part[2] !~ /^[0-9]+$/) next
      src = part[1]
      if (src !~ /^\//) src = cwd "/" src
      print src "\t" part[2]
    }' "${files[@]}" | LC_ALL=C sort -u >"$tmp/raw"
  # Lines after it would be missing from the trace.
  [ ! -s "$tmp/off" ] || die "a script turns tracing off, so its lines cannot be followed: $(head -n1 "$tmp/off")"
  cut -f1 "$tmp/raw" | uniq >"$tmp/sources"
  xargs -r -d '\n' realpath -m -- <"$tmp/sources" >"$tmp/real"
  paste "$tmp/sources" "$tmp/real" | awk -F '\t' -v root="$clone/" '
    NR == FNR {
      name = $2
      if (index(name, root) == 1) name = substr(name, length(root) + 1)
      else { sub(/.*\//, "", name); name = "outside/" name }
      as[$1] = name
      next
    }
    { print as[$1] ":" $2 }
  ' - "$tmp/raw" | LC_ALL=C sort -u >"$1"
}

# array <item>...: a JSON array of the arguments.
array() { jq -nc '$ARGS.positional' --args -- "$@"; }

check() {
  local before_titles before_states changed
  unpatched "the suite before removal" plain
  keep
  before_titles=("${titles[@]}")
  before_states=("${states[@]}")
  restore
  run_suite traced
  case $run_status in
    124 | 137) die "the traced suite ran past its time limit of ${limit}s" ;;
  esac
  read_tap || die "the traced suite did not finish"
  changed=$(
    LC_ALL=C comm -3 \
      <(for i in "${!before_titles[@]}"; do printf '%s\t%s\n' "${before_titles[$i]}" "${before_states[$i]}"; done | LC_ALL=C sort) \
      <(for i in "${!titles[@]}"; do printf '%s\t%s\n' "${titles[$i]}" "${states[$i]}"; done | LC_ALL=C sort) |
      sed 's/^\t//' | cut -f1 | LC_ALL=C sort -u | joined
  )
  [ -z "$changed" ] || die "tracing changed the result of: $changed"

  : >"$tmp/lost"
  lines "$tmp/full"
  if [ "${#batch[@]}" -gt 0 ]; then
    [ -s "$tmp/full" ] || die "the traced suite ran no script line, so this cannot judge a removal"
    unpatched "the suite without the batch" traced "$kept_filter"
    ran_kept || die "the run without the batch did not run exactly the kept tests"
    lines "$tmp/reduced"
    LC_ALL=C comm -23 "$tmp/full" "$tmp/reduced" >"$tmp/lost"
  fi
  jq -Rnc --argjson removed "$(array "${batch[@]}")" '{removed: $removed, lost_lines: [inputs]}' <"$tmp/lost"
  # Only once the report is out: any earlier failure is exit 2.
  if [ -s "$tmp/lost" ]; then verdict=1; else verdict=0; fi
}

# patched <patch> [filter]: run the suite with one fault. Fails if the patch does
# not apply or changes nothing, or the run does not finish.
patched() {
  restore
  git -C "$clone" apply "$1" 2>/dev/null || return 1
  [ -n "$(git -C "$clone" status --porcelain --ignored)" ] || return 1
  run_suite plain "${2:-}"
  read_tap
}

faults() {
  local patch name changed full_failures
  local lost=() unseen=() incomplete=() names=()
  for patch in "${patches[@]}"; do
    restore
    git -C "$clone" apply "$patch" 2>/dev/null || continue
    git -C "$clone" add -A -f
    changed=$(git -C "$clone" diff --cached --no-renames --name-only HEAD)
    ! grep -qE '\.(bats|bash)"?$' <<<"$changed" || die "${patch##*/} changes a .bats or .bash file; a fault belongs in the code under test"
  done

  unpatched "the suite before removal" plain
  keep
  unpatched "the suite without the batch" plain "$kept_filter"
  ran_kept || die "the run without the batch did not run exactly the kept tests"

  for patch in "${patches[@]}"; do
    name=${patch##*/}
    names+=("$name")
    if ! patched "$patch"; then
      incomplete+=("$name")
    elif [ "$run_status" -eq 0 ]; then
      unseen+=("$name")
    else
      full_failures=$(failures)
      if ! patched "$patch" "$kept_filter"; then
        incomplete+=("$name")
        continue
      fi
      ran_kept || die "with $name, the run without the batch did not run exactly the kept tests"
      if [ "$run_status" -eq 0 ]; then
        lost+=("$name")
      # A catch the whole suite did not see is flakiness or test order.
      elif ! grep -qxF -f <(printf '%s\n' "$full_failures") <<<"$(failures)"; then
        incomplete+=("$name")
      fi
    fi
  done
  jq -nc --argjson patches "$(array "${names[@]}")" --argjson lost "$(array "${lost[@]}")" \
    --argjson unseen "$(array "${unseen[@]}")" --argjson incomplete "$(array "${incomplete[@]}")" \
    '{patches: $patches, lost: $lost, not_caught_before: $unseen, incomplete: $incomplete}'
  if [ $((${#lost[@]} + ${#unseen[@]} + ${#incomplete[@]})) -gt 0 ]; then verdict=1; else verdict=0; fi
}

"$mode"
