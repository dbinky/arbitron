#!/usr/bin/env bash
# shell-prune.sh: the evidence for removing bats tests. Run from the repository
# root. Every suite run has its own fresh clone of HEAD, HOME, TMPDIR and session,
# and whatever is left of the session is killed when the run ends. Two things
# still pass from one run to the next: state in a fixed path such as /tmp/x, and
# a process that starts a session of its own.
#
#   shell-prune.sh check  [--with <suite.bats>]... <suite.bats> <remove-file>
#   shell-prune.sh faults [--with <suite.bats>]... [--jobs N] <suite.bats> <remove-file> <patch-dir>
#
# The remove file holds one test title of <suite.bats> per line, as bats prints it.
# The tests of a --with suite are all kept: it is where the behavior of removed
# tests may have moved. None of them may skip, and given such a suite no title may
# occur twice in all the suites together.
#
# check prints {removed, lost_lines, untraced}. lost_lines are the script lines,
# as file:line, that the suite runs and that neither the suite without the batch
# nor a --with suite does. A script outside the clone goes by the tracked file it
# is a copy of (all of them, as a=b, if several are the same), else by
# outside/<name>@<digest>. untraced are the tests of the batch that, run alone, run
# no traced line (lines of setup and teardown count).
#
# faults applies each <patch-dir>/*.patch alone and runs the batch, then the --with
# suites, then, only if none of those caught it, the suite without the batch. The
# tests that fail are run once more, on their own, and only those that fail both
# times have caught the patch. That counts only if the same tests, on their own,
# pass without the patch. It prints
# {patches, lost, not_caught_before, not_caught_by_batch, unproven, incomplete,
# caught_by}: lost are the patches only the batch caught, not_caught_before those
# nothing caught, not_caught_by_batch those no test of the batch caught, unproven
# the tests of the batch that caught no patch, and incomplete the patches that did
# not apply, or with which some run (a repeat and its control included) did not
# finish, ran other tests than it should, or proves nothing. caught_by are the kept
# tests seen to catch each patch. It can be partial: once a --with test has caught
# the patch, the main suite is not run.
#
# --jobs N judges up to N patches (1 to 4, default 1) at the same time. A test that
# fails because of the other jobs looks like a catch if it fails again in the
# repeat, which rules out most such cases but not all. So do not use it with tests
# that share a fixed path or port, have tight deadlines of their own, or count or
# kill processes by name.
#
# Exit 0: nothing lost. Exit 1: the batch is refused, also for an incomplete patch.
# Exit 2: bad input, a run without a patch that did not finish or pass (but for the
# control), or a patch without a verdict. SHELL_PRUNE_TIMEOUT limits each suite run, in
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

# end_session: kill what remains of the run's session, and nothing outside it. Its
# record goes with it, as the system may then use the id again.
end_session() {
  local i
  [ -n "$session" ] || return 0
  for ((i = 0; i < 100; i++)); do
    pkill -KILL -s "$session" 2>/dev/null || {
      rm -f "$tmp"/session.*."$session"
      break
    }
    sleep 0.1
  done
  session=
}

# start_time <pid>: when the process started, field 22 of its stat. The command
# name, field 2, is in parentheses and may hold spaces and parentheses itself.
start_time() {
  local stat fields
  { stat=$(<"/proc/$1/stat"); } 2>/dev/null || return 1
  read -ra fields <<<"${stat##*) }"
  printf '%s\n' "${fields[19]}"
}

# end_orphans: end the sessions of jobs that died without doing it. Each record is
# named session.<pid of the job>.<session> and holds the start time of the leader.
end_orphans() {
  local record owner started
  for record in "$tmp"/session.*; do
    [ -e "$record" ] || continue
    session=${record##*.}
    owner=${record%.*}
    if [[ $'\n'$(jobs -pr)$'\n' == *$'\n'"${owner##*.}"$'\n'* ]]; then
      session=
      continue
    fi
    if started=$(start_time "$session"); then
      if [ "$started" != "$(<"$record")" ]; then
        # Another process has the id, so nothing of the session is left.
        rm -f "$record"
        session=
        continue
      fi
      # Also by pid, as in stop_run.
      kill -KILL "$session" 2>/dev/null || true
    fi
    end_session
  done
}

# drop <dir>: delete it, even if a test made parts of it read-only.
drop() {
  [ -e "$1" ] || return 0
  find "$1" -type d ! -perm -u+rwx -exec chmod u+rwx {} + 2>/dev/null || true
  rm -rf "$1"
}

# stop_run: end this process's own suite run, on the way out.
stop_run() {
  trap '' INT TERM HUP
  set +e
  if [ -n "$runner" ]; then
    # Also by pid: the signal may arrive before it has its own session.
    kill -KILL "$runner" 2>/dev/null
    wait "$runner" 2>/dev/null
  fi
  end_session
}

cleanup() {
  local workers
  stop_run
  # The jobs of faults, each of which ends its own run.
  mapfile -t workers < <(jobs -pr)
  [ "${#workers[@]}" -eq 0 ] || kill -TERM "${workers[@]}" 2>/dev/null
  wait 2>/dev/null
  [ -z "$tmp" ] || end_orphans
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

usage='usage: shell-prune.sh check [--with <suite.bats>]... <suite.bats> <remove-file> | faults [--with <suite.bats>]... [--jobs N] <suite.bats> <remove-file> <patch-dir>'
[ $# -gt 0 ] || die "$usage"
mode=$1
shift
with=()
max_jobs=1
while [[ ${1:-} == --* ]]; do
  case "$mode:$1:${2:+value}" in
    check:--with:value | faults:--with:value) with+=("$2") ;;
    faults:--jobs:value)
      [[ $2 =~ ^[1-4]$ ]] || die "--jobs takes 1 to 4, not $2"
      max_jobs=$2
      ;;
    *) die "$usage" ;;
  esac
  shift 2
done
case "$mode:$#" in
  check:2 | faults:3) ;;
  *) die "$usage" ;;
esac
limit=${SHELL_PRUNE_TIMEOUT:-1200}
[[ $limit =~ ^[1-9][0-9]*$ ]] || die "SHELL_PRUNE_TIMEOUT is not a number of seconds: $limit"
for tool in bats git jq timeout realpath setsid pkill; do
  command -v "$tool" >/dev/null || die "$tool is not installed"
done
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
# The caller's Go caches, so that a fresh HOME does not rebuild everything.
go_env=()
if command -v go >/dev/null; then
  for name in GOCACHE GOMODCACHE GOPATH; do
    value=$(go env "$name") || die "go env $name failed"
    go_env+=("$name=$value")
  done
fi
unset XDG_CACHE_HOME XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME # HOME decides
# An outer bats run must not steer the runs here: its own bats is first on PATH
# and needs its variables.
[ -z "${BATS_LIBEXEC:-}" ] || PATH=${PATH//"$BATS_LIBEXEC:"/}
for name in $(compgen -e); do
  [[ $name != BATS_* ]] || unset "$name"
done

[ "$(git rev-parse --is-inside-work-tree 2>/dev/null)" = true ] && [ -z "$(git rev-parse --show-prefix)" ] ||
  die "run this from the repository root"
# set_tracked <path>: set tracked_suite to the repository's name for this suite.
set_tracked() {
  tracked_suite=$(git ls-files --full-name --error-unmatch -- "$1" 2>/dev/null) || tracked_suite=
  [[ $tracked_suite == *.bats && $tracked_suite != *$'\n'* && -f $1 ]] || die "$1 is not a tracked .bats file"
}
set_tracked "$1"
suite=$tracked_suite
declare -A given=(["$suite"]=1)
for i in "${!with[@]}"; do
  set_tracked "${with[$i]}"
  [ -z "${given[$tracked_suite]:-}" ] || die "$tracked_suite is given twice"
  given[$tracked_suite]=1
  with[i]=$tracked_suite
done
changes=$(git --no-optional-locks status --porcelain --untracked-files=no) || die "git status failed"
[ -z "$changes" ] || die "tracked files have uncommitted changes"

[ -f "$2" ] && [ -r "$2" ] || die "cannot read $2"
batch=()
declare -A in_batch=()
while IFS= read -r title || [ -n "$title" ]; do
  [[ $title =~ ^[[:space:]]*$ ]] && continue
  [ -z "${in_batch[$title]:-}" ] || die "listed twice in $2: $title"
  in_batch[$title]=1
  batch+=("$title")
done <"$2"

patches=()
if [ "$mode" = faults ]; then
  [ "${#batch[@]}" -gt 0 ] || die "$2 is empty: there is no batch to judge"
  shopt -s nullglob dotglob
  for patch in "$3"/*.patch; do
    [ -f "$patch" ] && [ -r "$patch" ] || die "${patch##*/} is not a readable file"
    patches+=("$(realpath "$patch")")
  done
  shopt -u nullglob dotglob
  [ "${#patches[@]}" -gt 0 ] || die "no *.patch files in $3"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/shell-prune.XXXXXX")
tmp=$(realpath "$tmp")
work=$tmp/run # the files of the suite run; each job of faults has its own
clone=$work/clone
head=$(git rev-parse HEAD)
repo=$PWD
mkdir "$tmp/bin"

# fresh_run: a new clone of HEAD, HOME, TMPDIR and trace directory, the old ones gone.
fresh_run() {
  drop "$work" || die "cannot delete the last run's files"
  mkdir -p "$work/t" "$work/home" "$work/trace" || die "cannot make the run's directories"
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

# run_suite <suite> <traced|plain> <filter or ''> [patch]: one run in a fresh clone.
# Sets run_status; the TAP is in $work/tap and a traced run's trace in $work/trace.
# Fails, running nothing, if the patch does not apply or changes nothing.
run_suite() {
  local path=$PATH args=(--tap --no-tempdir-cleanup) owner=$BASHPID leader started
  fresh_run
  if [ -n "${4:-}" ]; then
    git -C "$clone" apply "$4" 2>/dev/null || return 1
    [ -n "$(git -C "$clone" status --porcelain --ignored)" ] || return 1
  fi
  [ "$2" != traced ] || path=$tmp/bin:$PATH
  [ -z "$3" ] || args+=(--filter "$3")
  (
    leader=$BASHPID # not in $(), which has a pid of its own
    cd "$clone" && started=$(start_time "$leader") || exit 125
    printf '%s\n' "$started" >"$tmp/session.$owner.$leader" || exit 125
    # A background job ignores INT and QUIT; a suite may need them.
    PATH=$path TMPDIR=$work/t HOME=$work/home exec setsid env --default-signal=INT,QUIT "${go_env[@]}" \
      timeout -k 10 "$limit" bats "${args[@]}" "$1"
  ) </dev/null >"$work/tap" 2>"$work/bats.err" &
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
  done <"$work/tap"
  [ -n "$plan" ] && [ "$plan" -eq "${#titles[@]}" ] && [ "$run_status" -eq "$failed" ]
}

# results: the last run's titles with their states, sorted.
results() {
  local i
  for i in "${!titles[@]}"; do printf '%s\t%s\n' "${titles[$i]}" "${states[$i]}"; done | LC_ALL=C sort
}

# failures: the titles the last run failed.
failures() {
  local i
  for i in "${!titles[@]}"; do
    [ "${states[$i]}" != notok ] || printf '%s\n' "${titles[$i]}"
  done
}

# unpatched <what> <suite> <traced|plain> <filter or ''>: a run that must finish all green.
unpatched() {
  local what=$1
  shift
  run_suite "$@"
  case $run_status in
    124 | 137) die "$what ran past its time limit of ${limit}s" ;;
  esac
  read_tap || die "$what did not finish: $(cat "$work/bats.err" "$work/tap" | grep -v '^BATS_RUN_TMPDIR: ' | grep -m1 . || true)"
  [ "$run_status" -eq 0 ] || die "$what did not pass: $(failures | joined)"
}

# literal <title>: a filter pattern for it. Bats filters on the title as written
# and prints it with its shell quoting removed, so a backslash may precede these.
literal() { printf '%s' "$1" | sed -e 's/[][\.^$*+?(){}|]/\\&/g' -e 's/\\[$\\]\|["`]/\\\\?&/g'; }

# only <title>...: a filter that selects these tests.
only() {
  local title filter=
  for title in "$@"; do filter+=${filter:+|}$(literal "$title"); done
  printf '^(%s)$' "$filter"
}

# keep: check the batch against the last run's titles. Sets kept, the titles it
# leaves, and kept_filter and batch_filter, which select the two parts.
keep() {
  local i title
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
    else
      kept+=("$title")
    fi
  done
  kept_filter=$(only "${kept[@]}")
  batch_filter=$(only "${batch[@]}")
}

sorted() { printf '%s\n' "$@" | LC_ALL=C sort; }

# ran <title>...: whether the last run ran exactly these titles.
ran() { [ "$(sorted "${titles[@]}")" = "$(sorted "$@")" ]; }

# retraced <what> <suite> <filter or ''>: the run whose results are in $tmp/plain, once more
# but traced. Every test must do what it did there.
retraced() {
  local changed
  run_suite "$2" traced "$3"
  case $run_status in
    124 | 137) die "$1 ran past its time limit of ${limit}s" ;;
  esac
  read_tap || die "$1 did not finish"
  changed=$(results | LC_ALL=C comm -3 "$tmp/plain" - | sed 's/^\t//' | cut -f1 | LC_ALL=C sort -u | joined)
  [ -z "$changed" ] || die "tracing changed the result of: $changed"
}

declare -A titles_of=() # of each --with suite, one per line

# unpatched_with [each]: every --with suite must pass, skip nothing and share no
# title with another test. Called after keep, with the main suite's results last.
# Runs the command each, with the suite, after each one's run.
unpatched_with() {
  local s i title
  local -A used=()
  for title in "${titles[@]}"; do
    [ "${#with[@]}" -eq 0 ] || used_once "$title"
  done
  for s in "${with[@]}"; do
    unpatched "$s" "$s" plain ''
    [ "${#titles[@]}" -gt 0 ] || die "$s has no test"
    for i in "${!titles[@]}"; do
      used_once "${titles[$i]}"
      [ "${states[$i]}" != skip ] || die "skipped, so the run says nothing about it: ${titles[$i]}"
    done
    titles_of[$s]=$(sorted "${titles[@]}")
    [ -z "${1:-}" ] || "$1" "$s"
  done
}

# used_once <title>: note it in the caller's used; it must be new there.
used_once() {
  [ -z "${used[_$1]:-}" ] || die "a title used by two tests: $1"
  used[_$1]=1
}

# The tracked files by content. Those that are the same share one entry.
declare -A tracked=() digests=()
while IFS=$'\t' read -r blob path; do
  blob=${blob##* }
  tracked[$blob]+=${tracked[$blob]:+=}$path
done < <(git -c core.quotePath=false ls-tree -r "$head")

# What differs between two runs in a script that a test wrote: the directory of
# this tool, and the names bats and mktemp choose in it.
root=$(printf '%s' "$tmp" | sed 's/[][\.^$*+?(){}|#]/\\&/g')
same_script=(-E -e "s#$root/run/t/bats-run-[A-Za-z0-9]+(/(test|file)/[0-9]+)?#@bats/\\2#g"
  -e "s#$root/run/t/tmp\\.[A-Za-z0-9]{10}#@mktemp#g" -e "s#$root#@#g")

# identities: stdin's files outside the clone, each followed by a tab and its name
# in the report. The caller's shell keeps the digests.
identities() {
  local file blob
  tee "$tmp/outside" | git hash-object --no-filters --stdin-paths >"$tmp/blobs" || die "cannot read a script a test ran"
  while IFS=$'\t' read -r file blob; do
    if [ -n "${tracked[$blob]:-}" ]; then
      printf '%s\t%s\n' "$file" "${tracked[$blob]}"
    else
      [ -n "${digests[$blob]:-}" ] || digests[$blob]=$(sed "${same_script[@]}" -- "$file" | git hash-object --stdin)
      printf '%s\toutside/%s@%s\n' "$file" "${file##*/}" "${digests[$blob]:0:12}"
    fi
  done < <(paste "$tmp/outside" "$tmp/blobs")
}

# lines <out>: the script lines the last traced run ran, as file:line, sorted.
# A relative source is found from the directory it was sourced in ($0 from the
# one its process started in). Anything that cannot be followed is exit 2.
lines() {
  local files=("$work"/trace/*) src
  : >"$tmp/raw"
  : >"$tmp/bad"
  [ ! -e "${files[0]}" ] || awk -v token="$token" -v shell="$bash" -v bad="$tmp/bad" '
    FNR == 1 { start = ""; split("", sourced); split("", twice) }
    index($0, token "cwd|") == 1 { start = substr($0, length(token) + 5); next }
    {
      if (!sub("^[+]+" token "[|]", "")) next
      split($0, part, "|")
      text = part[1] == "c"; zero = part[2]; pwd = part[3]; src = part[4]; line = part[5]; cmd = part[6]
      # Any mention of the two variables counts, as there are many ways to set one.
      if (cmd ~ /^((command|builtin) (-p |-- )*)*(set ((.* )?[+][A-Za-z]*(x|o xtrace)|([-+][A-Za-z]+ ([a-z]+ )?)*-( |$))|shopt -[a-z]*u[a-z]* .*xtrace)/ ||
          cmd ~ /(^|[^A-Za-z0-9_])(PS4|BASH_XTRACEFD)([^A-Za-z0-9_]|$)/)
        off[src ":" line ": " cmd] = 1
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
    }
    END {
      for (where in off) all = all (all == "" ? "" : ", ") where
      if (all != "") print "a script turns tracing off, so its lines cannot be followed: " all > bad
    }' "${files[@]}" | LC_ALL=C sort -u >"$tmp/raw"
  [ ! -s "$tmp/bad" ] || die "$(head -n1 "$tmp/bad")"
  cut -f1 "$tmp/raw" | uniq >"$tmp/sources"
  while IFS= read -r src; do
    [ -f "$src" ] || die "cannot find the script a line ran from: $src"
  done <"$tmp/sources"
  xargs -r -d '\n' realpath -m -- <"$tmp/sources" >"$tmp/real"
  awk -v root="$clone/" 'index($0, root) != 1' "$tmp/real" | LC_ALL=C sort -u >"$tmp/strangers"
  identities <"$tmp/strangers" >"$tmp/names"
  paste "$tmp/sources" "$tmp/real" >"$tmp/pairs"
  awk -F '\t' -v root="$clone/" '
    FILENAME == ARGV[1] { name[$1] = $2; next }
    FILENAME == ARGV[2] { as[$1] = index($2, root) == 1 ? substr($2, length(root) + 1) : name[$2]; next }
    { print as[$1] ":" $2 }
  ' "$tmp/names" "$tmp/pairs" "$tmp/raw" | LC_ALL=C sort -u >"$1"
}

# array <item>...: a JSON array of the arguments.
array() { jq -nc '$ARGS.positional' --args -- "$@"; }

# lines_with <suite>: add the lines of a --with suite, whose plain run was the last.
lines_with() {
  results >"$tmp/plain"
  retraced "$1, traced," "$1" ''
  lines "$tmp/more"
  cat "$tmp/more" >>"$tmp/elsewhere"
}

check() {
  local skipped title
  local untraced=()
  unpatched "the suite before removal" "$suite" plain ''
  keep
  results >"$tmp/plain"
  cp "$tmp/plain" "$tmp/whole"
  retraced "the traced suite" "$suite" ''

  : >"$tmp/lost"
  lines "$tmp/full"
  : >"$tmp/elsewhere"
  unpatched_with lines_with
  if [ "${#batch[@]}" -gt 0 ]; then
    [ -s "$tmp/full" ] || die "the traced suite ran no script line, so this cannot judge a removal"
    unpatched "the suite without the batch" "$suite" plain "$kept_filter"
    ran "${kept[@]}" || die "the run without the batch did not run exactly the kept tests"
    results >"$tmp/plain"
    skipped=$(LC_ALL=C comm -13 "$tmp/whole" "$tmp/plain" | sed -n 's/\tskip$//p' | joined)
    [ -z "$skipped" ] || die "skipped only without the batch: $skipped"
    retraced "the traced suite without the batch" "$suite" "$kept_filter"
    lines "$tmp/reduced"
    LC_ALL=C sort -u "$tmp/reduced" "$tmp/elsewhere" | LC_ALL=C comm -23 "$tmp/full" - >"$tmp/lost"
    # Lines cannot speak for a test that runs none of them.
    for title in "${batch[@]}"; do
      unpatched "$title, run alone," "$suite" traced "$(only "$title")"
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

# patched <patch or ''> <suite> <filter or ''> <title>...: run it with one fault. Fails if
# the patch does not apply or changes nothing, the run does not finish, or it runs
# other tests than these.
patched() {
  run_suite "$2" plain "$3" "$1" && read_tap && ran "${@:4}"
}

# caught <patch> <suite> <filter or ''> <title>...: set caught_by to the tests, as a
# JSON array, that fail with the patch and fail again when run once more on their
# own. Fails if a run is no evidence, or if those tests do not pass on their own
# without the patch: then their second failure says nothing about it.
caught() {
  local failed repeated alone
  caught_by='[]'
  patched "$@" || return 1
  [ "$run_status" -ne 0 ] || return 0
  mapfile -t failed < <(failures)
  alone=$(only "${failed[@]}")
  patched "$1" "$2" "$alone" "${failed[@]}" || return 1
  [ "$run_status" -ne 0 ] || return 0
  repeated=$(failures | jq -Rnc '[inputs]') || return 1
  patched '' "$2" "$alone" "${failed[@]}" || return 1
  [[ $run_status -eq 0 && " ${states[*]} " != *' skip '* ]] || return 1
  caught_by=$repeated
}

# judge <patch>: print {patch, batch, kept}: the tests that caught it in the batch
# and among the kept tests, or null where a run says nothing.
judge() {
  local s of_with caught_by by_batch=null by_kept=null
  if caught "$1" "$suite" "$batch_filter" "${batch[@]}"; then
    by_batch=$caught_by
    by_kept='[]'
    for s in "${with[@]}"; do
      mapfile -t of_with <<<"${titles_of[$s]}"
      if ! caught "$1" "$s" '' "${of_with[@]}"; then
        by_kept=null
        break
      fi
      by_kept=$(jq -c --argjson more "$caught_by" '. + $more' <<<"$by_kept")
    done
    if [ "$by_kept" = '[]' ]; then
      if caught "$1" "$suite" "$kept_filter" "${kept[@]}"; then by_kept=$caught_by; else by_kept=null; fi
    fi
  fi
  jq -nc --arg patch "${1##*/}" --argjson batch "$by_batch" --argjson kept "$by_kept" \
    '{patch: $patch, batch: $batch, kept: $kept}'
}

# settle <n>: wait until fewer than n jobs run, and clean up after any that died.
settle() {
  while [ "$(jobs -pr | wc -l)" -ge "$1" ]; do
    wait -n || true
    end_orphans
  done
  end_orphans
}

# job <n>: judge patch n in a directory of its own.
job() {
  trap stop_run EXIT
  trap 'exit 2' INT TERM HUP
  work=$tmp/job.$1
  clone=$work/clone
  judge "${patches[$1]}" >"$tmp/$1.json" 2>"$tmp/$1.err"
  drop "$work"
}

faults() {
  local i patch changed report judged=()
  fresh_run
  for patch in "${patches[@]}"; do
    git -C "$clone" apply --cached "$patch" 2>/dev/null || continue
    changed=$(git -C "$clone" diff --cached --no-renames --name-only HEAD)
    git -C "$clone" read-tree HEAD
    ! grep -qE '\.(bats|bash)"?$' <<<"$changed" || die "${patch##*/} changes a .bats or .bash file; a fault belongs in the code under test"
  done

  # The whole suite, once, for its titles: bats cannot list them or run all but some.
  unpatched "the suite before removal" "$suite" plain ''
  keep
  unpatched_with
  unpatched "the batch alone" "$suite" plain "$batch_filter"
  ran "${batch[@]}" || die "the run of the batch alone did not run exactly its tests"
  unpatched "the suite without the batch" "$suite" plain "$kept_filter"
  ran "${kept[@]}" || die "the run without the batch did not run exactly the kept tests"

  # A job that dies leaves no verdict, which is what tells; the shell's note of its
  # death is dropped.
  {
    for i in "${!patches[@]}"; do
      settle "$max_jobs"
      job "$i" &
    done
    settle 1
  } 2>/dev/null
  for i in "${!patches[@]}"; do
    [ -s "$tmp/$i.json" ] || die "no verdict on ${patches[$i]##*/}: $(cat "$tmp/$i.err")"
    judged+=("$tmp/$i.json")
  done

  report=$(jq -sc --argjson titles "$(array "${batch[@]}")" '
    def patches(which): map(select(which) | .patch);
    {patches: patches(true),
      lost: patches(.batch != null and .batch != [] and .kept == []),
      not_caught_before: patches(.batch == [] and .kept == []),
      not_caught_by_batch: patches(.batch == []),
      unproven: ($titles - (map(.batch // []) | add)),
      incomplete: patches(.batch == null or .kept == null),
      caught_by: (map(select(.kept != null and .batch + .kept != []) | {(.patch): .kept}) | add // {})}' "${judged[@]}")
  printf '%s\n' "$report"
  # not_caught_by_batch holds all of not_caught_before.
  if jq -e '.lost + .not_caught_by_batch + .unproven + .incomplete == []' <<<"$report" >/dev/null; then verdict=0; else verdict=1; fi
}

"$mode"
