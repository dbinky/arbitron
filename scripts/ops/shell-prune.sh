#!/usr/bin/env bash
# shell-prune.sh: the evidence for removing bats tests. Run from the repository
# root. Every suite run has its own fresh clone of HEAD, TMPDIR and session, and
# whatever is left of the session is killed when the run ends.
#
#   shell-prune.sh check <suite.bats> <remove-file>
#   shell-prune.sh faults <suite.bats> <remove-file> <patch-dir>
#
# The remove file holds one test title per line, as bats prints it.
#
# check prints {removed, lost_lines, untraced}. lost_lines are the script lines,
# as file:line, that the suite runs and the suite without the batch does not; a
# script outside the repository (usually a copy a test made) is
# outside/<name>:line. untraced are the tests of the batch that, run alone, run
# no traced line (lines of setup and teardown count).
#
# faults applies each <patch-dir>/*.patch alone and runs both suites. It prints
# {patches, lost, not_caught_before, incomplete}.
#
# Exit 0: nothing lost. Exit 1: the batch is refused. Exit 2: bad input, or a
# run that could not finish. SHELL_PRUNE_TIMEOUT limits each suite run, in
# seconds (default 1200).
#
# Lines are traced by putting an sh on PATH that is bash --posix -x. Scripts
# started with bash, /bin/sh or their #! line (or with sh not on PATH) are not
# traced, and a traced line counts as run whichever way its conditions went.
# Such behavior needs a fault patch.
set -euo pipefail

verdict=2
tmp=
runner=  # the suite run not yet waited for
session= # its session, until nothing of it is left

# end_session: kill what remains of the run's session, and nothing outside it.
end_session() {
  local i
  [ -n "$session" ] || return 0
  for ((i = 0; i < 100; i++)); do
    pkill -KILL -s "$session" 2>/dev/null || break
    sleep 0.1
  done
  session=
}

# drop <dir>: delete it, even if a test made parts of it read-only.
drop() {
  [ -e "$1" ] || return 0
  find "$1" -type d ! -perm -u+rwx -exec chmod u+rwx {} + 2>/dev/null || true
  rm -rf "$1"
}

cleanup() {
  trap '' INT TERM HUP
  set +e
  if [ -n "$runner" ]; then
    # Also by pid: the signal may arrive before it has its own session.
    kill -KILL "$runner" 2>/dev/null
    wait "$runner" 2>/dev/null
  fi
  end_session
  # A failure to tidy up must not become the exit status.
  [ -z "$tmp" ] || drop "$tmp"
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
for tool in bats git jq timeout realpath setsid pkill; do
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
  shopt -s nullglob dotglob
  for patch in "$4"/*.patch; do
    [ -f "$patch" ] && [ -r "$patch" ] || die "${patch##*/} is not a readable file"
    patches+=("$(realpath "$patch")")
  done
  shopt -u nullglob dotglob
  [ "${#patches[@]}" -gt 0 ] || die "no *.patch files in $4"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/shell-prune.XXXXXX")
tmp=$(realpath "$tmp")
clone=$tmp/run/clone
head=$(git rev-parse HEAD)
repo=$PWD
mkdir "$tmp/bin"

# fresh_run: a new clone of HEAD, TMPDIR and trace directory, the old ones gone.
fresh_run() {
  drop "$tmp/run" || die "cannot delete the last run's files"
  mkdir -p "$tmp/run/t" "$tmp/run/trace" || die "cannot make the run's directories"
  git clone -q --no-hardlinks --no-checkout "$repo" "$clone" 2>/dev/null || die "cannot clone the repository"
  git -C "$clone" checkout -q --detach "$head" 2>/dev/null || die "cannot check out HEAD in the clone"
  # A test that pushes must not reach the caller's repository.
  git -C "$clone" remote remove origin || die "cannot detach the clone"
}

# The sh of a traced run. It names its paths in full, because a suite may clear
# the environment. Each process writes its own file, led by the directory it
# started in; the token keeps a traced argument from passing for a trace line.
token="shellprune$$x$RANDOM$RANDOM"
bash=$(command -v bash)
{
  printf '#!%s\n' "$bash"
  # shellcheck disable=SC2016 # the wrapper expands these, not this script
  printf 'exec {fd}>>%q/"$$.$RANDOM" || exit 125\n' "$tmp/run/trace"
  # shellcheck disable=SC2016
  printf 'printf "%%s\\n" "%scwd|$PWD" >&"$fd"\n' "$token"
  # Each line says: run from -c text or not, $0, the directory, the file, the line.
  printf "PS4='+%s|\${BASH_EXECUTION_STRING+c}|\${0}|\${PWD-}|\${BASH_SOURCE-}|\${LINENO}|' BASH_XTRACEFD=\$fd exec %q --posix -x \"\$@\"\n" "$token" "$bash"
} >"$tmp/bin/sh"
chmod +x "$tmp/bin/sh"

# run_suite <traced|plain> <filter or ''> [patch]: one run in a fresh clone. Sets
# run_status; the TAP is in $tmp/tap and a traced run's trace in $tmp/run/trace.
# Fails, running nothing, if the patch does not apply or changes nothing.
run_suite() {
  local path=$PATH args=(--tap --no-tempdir-cleanup)
  fresh_run
  if [ -n "${3:-}" ]; then
    git -C "$clone" apply "$3" 2>/dev/null || return 1
    [ -n "$(git -C "$clone" status --porcelain --ignored)" ] || return 1
  fi
  [ "$1" != traced ] || path=$tmp/bin:$PATH
  [ -z "$2" ] || args+=(--filter "$2")
  (
    cd "$clone" || exit 125
    # A background job ignores INT and QUIT; a suite may need them.
    PATH=$path TMPDIR=$tmp/run/t exec setsid env --default-signal=INT,QUIT timeout -k 10 "$limit" bats "${args[@]}" "$suite"
  ) </dev/null >"$tmp/tap" 2>"$tmp/bats.err" &
  runner=$!
  session=$runner
  run_status=0
  wait "$runner" 2>/dev/null || run_status=$?
  runner=
  end_session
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

# unpatched <what> <traced|plain> <filter or ''>: a run that must finish all green.
unpatched() {
  local what=$1
  shift
  run_suite "$@"
  case $run_status in
    124 | 137) die "$what ran past its time limit of ${limit}s" ;;
  esac
  read_tap || die "$what did not finish: $(cat "$tmp/bats.err" "$tmp/tap" | grep -v '^BATS_RUN_TMPDIR: ' | grep -m1 . || true)"
  [ "$run_status" -eq 0 ] || die "$what did not pass: $(failures | joined)"
}

# literal <title>: a filter pattern for it. Bats filters on the title as written
# and prints it with its shell quoting removed, so a backslash may precede these.
literal() { printf '%s' "$1" | sed -e 's/[][\.^$*+?(){}|]/\\&/g' -e 's/\\[$\\]\|["`]/\\\\?&/g'; }

# keep: check the batch against the last run's titles. Sets kept, the titles it
# leaves, and kept_filter, which selects them.
keep() {
  local i title filter=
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
    filter+=${filter:+|}$(literal "$title")
  done
  kept_filter="^($filter)\$"
}

# ran <title>...: whether the last run ran exactly these titles.
ran() {
  [ "$(printf '%s\n' "${titles[@]}" | LC_ALL=C sort)" = "$(printf '%s\n' "$@" | LC_ALL=C sort)" ]
}

# lines <out>: the script lines the last traced run ran, as file:line, sorted.
# A relative source is found from the directory it was sourced in ($0 from the
# one its process started in). Anything that cannot be followed is exit 2.
lines() {
  local files=("$tmp"/run/trace/*) src
  : >"$tmp/raw"
  : >"$tmp/bad"
  [ ! -e "${files[0]}" ] || awk -v token="$token" -v shell="$bash" -v bad="$tmp/bad" '
    FNR == 1 { start = ""; split("", sourced); split("", twice) }
    index($0, token "cwd|") == 1 { start = substr($0, length(token) + 5); next }
    {
      if (!sub("^[+]+" token "[|]", "")) next
      split($0, part, "|")
      text = part[1] == "c"; zero = part[2]; pwd = part[3]; src = part[4]; line = part[5]; cmd = part[6]
      if (cmd ~ /^((command|builtin) )*(set (.* )?([+][A-Za-z]*x|[+]o xtrace|-$)|shopt -[a-z]*u[a-z]* .*xtrace)/ ||
          cmd ~ /^((export|readonly|unset) )?(PS4|BASH_XTRACEFD)(=|$)/)
        print "a script turns tracing off, so its lines cannot be followed: " src ":" line > bad
      if (src != "") {
        file = ""
        if (line !~ /^[0-9]+$/) print "cannot read a trace line of " src > bad
        else if (src in sourced) {
          if (src !~ /^\// && twice[src]) print "cannot tell which " src " a line ran from" > bad
          file = src ~ /^\// ? src : sourced[src] "/" src
        }
        # The text of sh -c or stdin, and functions taken from it: no script file.
        else if (src == shell || (text && src == zero) || (src == "environment" && src != zero)) file = ""
        else if (src ~ /^\//) file = src
        else if (src == zero) file = start "/" src
        else print "cannot find the script a line ran from: " src > bad
        if (file != "") print file "\t" line
      }
      if (match(cmd, /^((command|builtin) )*([.]|source) /)) {
        word = substr(cmd, RLENGTH + 1)
        if (substr(word, 1, 1) == "\047") { word = substr(word, 2); sub("\047.*", "", word) }
        else sub(/ .*/, "", word)
        if ((word in sourced && sourced[word] != pwd) || (word == zero && !text && pwd != start)) twice[word] = 1
        sourced[word] = pwd
      }
    }' "${files[@]}" | LC_ALL=C sort -u >"$tmp/raw"
  [ ! -s "$tmp/bad" ] || die "$(head -n1 "$tmp/bad")"
  cut -f1 "$tmp/raw" | uniq >"$tmp/sources"
  while IFS= read -r src; do
    [ -f "$src" ] || die "cannot find the script a line ran from: $src"
  done <"$tmp/sources"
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
  local before_titles before_states changed title
  local untraced=()
  unpatched "the suite before removal" plain ''
  keep
  before_titles=("${titles[@]}")
  before_states=("${states[@]}")
  run_suite traced ''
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
    ran "${kept[@]}" || die "the run without the batch did not run exactly the kept tests"
    lines "$tmp/reduced"
    LC_ALL=C comm -23 "$tmp/full" "$tmp/reduced" >"$tmp/lost"
    # Lines cannot speak for a test that runs none of them.
    for title in "${batch[@]}"; do
      unpatched "$title, run alone," traced "^($(literal "$title"))\$"
      ran "$title" && [ "${states[0]}" != skip ] || die "did not run when run alone: $title"
      lines "$tmp/alone"
      [ -s "$tmp/alone" ] || untraced+=("$title")
    done
  fi
  jq -Rnc --argjson removed "$(array "${batch[@]}")" --argjson untraced "$(array "${untraced[@]}")" \
    '{removed: $removed, lost_lines: [inputs], untraced: $untraced}' <"$tmp/lost"
  # Only once the report is out: any earlier failure is exit 2.
  if [ -s "$tmp/lost" ] || [ "${#untraced[@]}" -gt 0 ]; then verdict=1; else verdict=0; fi
}

# patched <patch> <filter or ''>: run the suite with one fault. Fails if the patch
# does not apply or changes nothing, or the run does not finish.
patched() {
  run_suite plain "$2" "$1" && read_tap
}

faults() {
  local patch name changed full_failures
  local lost=() unseen=() incomplete=() names=()
  for patch in "${patches[@]}"; do
    fresh_run
    git -C "$clone" apply "$patch" 2>/dev/null || continue
    git -C "$clone" add -A -f
    changed=$(git -C "$clone" diff --cached --no-renames --name-only HEAD)
    ! grep -qE '\.(bats|bash)"?$' <<<"$changed" || die "${patch##*/} changes a .bats or .bash file; a fault belongs in the code under test"
  done

  unpatched "the suite before removal" plain ''
  keep
  unpatched "the suite without the batch" plain "$kept_filter"
  ran "${kept[@]}" || die "the run without the batch did not run exactly the kept tests"

  for patch in "${patches[@]}"; do
    name=${patch##*/}
    names+=("$name")
    if ! patched "$patch" ''; then
      incomplete+=("$name")
    elif [ "$run_status" -eq 0 ]; then
      unseen+=("$name")
    else
      full_failures=$(failures)
      if ! patched "$patch" "$kept_filter"; then
        incomplete+=("$name")
        continue
      fi
      ran "${kept[@]}" || die "with $name, the run without the batch did not run exactly the kept tests"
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
