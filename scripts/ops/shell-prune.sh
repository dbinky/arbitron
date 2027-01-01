#!/usr/bin/env bash
# shell-prune.sh: the evidence for removing bats tests. Run from the repository
# root. Every suite run has its own fresh clone of HEAD, HOME, TMPDIR and session,
# and whatever is left of the session is killed when the run ends. Two things
# still pass from one run to the next: state in a fixed path such as /tmp/x, and
# a process that starts a session of its own. The suites judged are trusted code: they
# run as the same user and could signal any process or rewrite any file themselves.
# This guards against accidents, not against a hostile suite.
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
# nor a --with suite does. A script with other content than HEAD has at its path
# goes by the tracked file it is a copy of (all of them, as a=b, if several are the
# same), else by outside/<name>@<digest>. A script that changes once a test has run
# it is exit 2, unless that run is over within a tick of the file system's clock or a
# directory on the way to it was replaced and put back among other changes. untraced are the tests of the batch that, run alone, run
# no traced line (lines of setup and teardown count).
#
# faults puts each <patch-dir>/*.patch alone into the clone's HEAD and runs the batch, then the --with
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
# the patch, the main suite is not run. A test that compares a file with a checksum,
# HEAD's id or a second copy of the file fails for any change to it, and so gets
# credit it has not earned. Look for such tests in caught_by: the tool cannot tell.
# No tag may contain HEAD, but for lightweight ones on HEAD itself.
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
tmp=      # the tool's own files
runs=     # the files of the suite runs, in a directory with no path to tmp
runner=   # the suite run not yet waited for
session=  # its session, until nothing of it is left
registry= # the pipe on which the jobs of faults report their sessions

# stat_field <pid> <n>: field n, from 3 on, of the process's stat. The command name,
# field 2, is in parentheses and may hold spaces and parentheses itself.
stat_field() {
  local stat fields
  { stat=$(<"/proc/$1/stat"); } 2>/dev/null || return 1
  read -ra fields <<<"${stat##*) }"
  printf '%s\n' "${fields[$2 - 3]}"
}
own_session=$(stat_field $$ 6)

# end_session: kill what remains of the run's session, and nothing outside it.
end_session() {
  local i
  # pkill takes session 0 for the caller's own.
  if [[ $session =~ ^[1-9][0-9]*$ && $session != 1 && $session != "$own_session" ]]; then
    for ((i = 0; i < 100; i++)); do
      pkill -KILL -s "$session" 2>/dev/null || {
        # The system may now use the id again.
        [ -z "$registry" ] || printf 'ended %s %s\n' "$BASHPID" "$session" >&"$registry"
        break
      }
      sleep 0.1
    done
  fi
  session=
}

# end_orphans: end the sessions of jobs that died without doing it. Jobs report over
# a pipe the suites do not have, so that no file a test leaves can name a session.
declare -A reported=() # start time of the leader, by "<pid of the job> <session>"
end_orphans() {
  local what owner id started key
  [ -n "$registry" ] || return 0
  while read -r -t 0 -u "$registry" && read -r -u "$registry" what owner id started; do
    if [ "$what" = began ]; then reported["$owner $id"]=$started; else unset "reported[$owner $id]"; fi
  done
  for key in "${!reported[@]}"; do
    owner=${key% *}
    id=${key#* }
    [[ $'\n'$(jobs -pr)$'\n' != *$'\n'"$owner"$'\n'* ]] || continue
    if started=$(stat_field "$id" 22); then
      # If another process has the id, nothing of the session is left.
      if [ "$started" = "${reported[$key]}" ]; then
        # Also by pid, as in stop_run.
        kill -KILL "$id" 2>/dev/null || true
        session=$id
      fi
    else
      session=$id
    fi
    end_session
    unset "reported[$key]"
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
  end_orphans
  # A failure to tidy up must not become the exit status.
  [ -z "$tmp" ] || drop "$tmp"
  [ -z "$runs" ] || drop "$runs"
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
runs=$(mktemp -d "${TMPDIR:-/tmp}/shell-prune-runs.XXXXXX")
runs=$(realpath "$runs")
# Each job of faults has its own of these two.
work=$runs/run # the files of the suite run
out=$tmp/main  # its TAP is in $out.tap, its stderr in $out.err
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
# the environment. Each process writes its own file, led by the time and the
# directory it started in; the token keeps a traced argument from passing for a trace line.
token="shellprune$$x$RANDOM$RANDOM"
bash=$(command -v bash)
{
  printf '#!%s\n' "$bash"
  # shellcheck disable=SC2016 # the wrapper expands these, not this script
  printf 'exec {fd}>>%q/"$$.$RANDOM" || exit 125\n' "$runs/run/trace"
  # shellcheck disable=SC2016
  printf 'printf "%%s\\n" "%scwd|${EPOCHREALTIME/,/.}|$PWD" >&"$fd"\n' "$token"
  # Each line says: run from -c text or not, $0, the directory, the file, the line.
  printf "PS4='+%s|\${BASH_EXECUTION_STRING+c}|\${0}|\${PWD-}|\${BASH_SOURCE-}|\${LINENO}|' BASH_XTRACEFD=\$fd exec %q --posix -x \"\$@\"\n" "$token" "$bash"
} >"$tmp/bin/sh"
chmod +x "$tmp/bin/sh"

# plant <patch>: put the mutation in the clone as if HEAD had always held it, so that
# a test which looks for changes sees none. Fails if the patch does not apply,
# changes nothing or leaves the clone unclean.
plant() {
  local tree commit ref
  git -C "$clone" apply --index "$1" 2>/dev/null || return 1
  ! git -C "$clone" diff --cached --quiet HEAD || return 1
  tree=$(git -C "$clone" write-tree) || die "cannot commit the patch in the clone"
  commit=$(git -C "$clone" cat-file commit HEAD | LC_ALL=C sed "1s/.*/tree $tree/" |
    git -C "$clone" hash-object -t commit -w --stdin) || die "cannot commit the patch in the clone"
  while IFS= read -r ref; do
    git -C "$clone" update-ref "$ref" "$commit" || die "cannot move $ref in the clone"
  done < <(git -C "$clone" for-each-ref --points-at="$head" --format='%(refname)')
  git -C "$clone" update-ref --no-deref HEAD "$commit" || die "cannot commit the patch in the clone"
  [ -z "$(git -C "$clone" status --porcelain --ignored)" ] || return 1
}

# run_suite <suite> <traced|plain> <filter or ''> [patch]: one run in a fresh clone.
# Sets run_status; the TAP is in $out.tap and a traced run's trace in $work/trace.
# Fails, running nothing, if the patch cannot be planted.
run_suite() {
  local path=$PATH args=(--tap --no-tempdir-cleanup) owner=$BASHPID leader started
  fresh_run
  [ -z "${4:-}" ] || plant "$4" || return 1
  [ "$2" != traced ] || path=$tmp/bin:$PATH
  [ -z "$3" ] || args+=(--filter "$3")
  (
    cd "$clone" || exit 125
    if [ -n "$registry" ]; then
      leader=$BASHPID # not in $(), which has a pid of its own
      started=$(stat_field "$leader" 22) || exit 125
      printf 'began %s %s %s\n' "$owner" "$leader" "$started" >&"$registry"
      exec {registry}>&-
    fi
    # A background job ignores INT and QUIT; a suite may need them.
    PATH=$path TMPDIR=$work/t HOME=$work/home exec setsid env --default-signal=INT,QUIT "${go_env[@]}" \
      timeout -k 10 "$limit" bats "${args[@]}" "$1"
  ) </dev/null >"$out.tap" 2>"$out.err" &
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
  done <"$out.tap"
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
  read_tap || die "$what did not finish: $(cat "$out.err" "$out.tap" | grep -v '^BATS_RUN_TMPDIR: ' | grep -m1 . || true)"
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

# The tracked files by content, those that are the same in one entry, and by path.
declare -A tracked=() blob_at=() digests=()
while IFS=$'\t' read -r blob path; do
  blob=${blob##* }
  tracked[$blob]+=${tracked[$blob]:+=}$path
  blob_at[$path]=$blob
done < <(git -c core.quotePath=false ls-tree -r "$head")

# What differs between two runs in a script that a test wrote: the directories of
# this tool, and the names bats and mktemp choose in them.
root=$(printf '%s' "$runs" | sed 's/[][\.^$*+?(){}|#]/\\&/g')
own=$(printf '%s' "$tmp" | sed 's/[][\.^$*+?(){}|#]/\\&/g')
same_script=(-E -e "s#$root/run/t/bats-run-[A-Za-z0-9]+(/(test|file)/[0-9]+)?#@bats/\\2#g"
  -e "s#$root/run/t/tmp\\.[A-Za-z0-9]{10}#@mktemp#g" -e "s#$root#@#g" -e "s#$own#@#g")

# identities: stdin's files, each followed by a tab and its name in the report. Only
# the tracked content makes a file the tracked one, wherever it is.
identities() {
  local file blob path
  tee "$tmp/files" | git hash-object --no-filters --stdin-paths >"$tmp/blobs" || die "cannot read a script a test ran"
  while IFS=$'\t' read -r file blob; do
    path=${file#"$clone/"}
    if [ "${blob_at[$path]:-}" = "$blob" ]; then
      printf '%s\t%s\n' "$file" "$path"
    elif [ -n "${tracked[$blob]:-}" ]; then
      printf '%s\t%s\n' "$file" "${tracked[$blob]}"
    else
      [ -n "${digests[$blob]:-}" ] || digests[$blob]=$(sed "${same_script[@]}" -- "$file" | git hash-object --stdin)
      printf '%s\toutside/%s@%s\n' "$file" "${file##*/}" "${digests[$blob]:0:12}"
    fi
  done < <(paste "$tmp/files" "$tmp/blobs")
}

# way <file>: every path the system visits on the way to it, each link and what it
# leads to included, followed by a tab and the file. Fails if one holds a tab or newline.
way() {
  local todo=$1 at='' part target
  while [ -n "$todo" ]; do
    [[ $todo != *[$'\t\n']* ]] || return 1
    part=${todo%%/*}
    todo=${todo#"$part"}
    todo=${todo#/}
    case $part in
      '' | .) continue ;;
      ..) at=${at%/*} && continue ;;
    esac
    at+=/$part
    printf '%s\t%s\n' "$at" "$1"
    if [ -L "$at" ]; then
      target=$(readlink -n "$at" && printf /) || return 1 # the / keeps a last newline
      todo=$target$todo
      at=${at%/*}
      [[ $target != /* ]] || at=
    fi
  done
}

# changed_since: the first script in $tmp/sources that changed after the time in
# $tmp/begun, or a link or directory on the way to it did. A new entry in a directory
# sets both its times, but moving the directory sets only that of its status.
changed_since() {
  local src
  while IFS= read -r src; do
    way "$src" || return 1
  done <"$tmp/sources" >"$tmp/ways"
  # shellcheck disable=SC2016 # the inner bash expands it
  cut -f1 "$tmp/ways" | LC_ALL=C sort -u |
    xargs -r -d '\n' bash -c 'find "$@" -maxdepth 0 -printf "%C@\t%T@\t%y\t%p\n"' _ >"$tmp/times" || return 1
  LC_ALL=C awk -F '\t' '
    FILENAME == ARGV[1] { if ($3 != "d" || $1 != $2) changed[$4] = $1 + 0; next }
    FILENAME == ARGV[2] { begun[$1] = $2 + 0; next }
    changed[$1] > begun[$2] && !found { print $2; found = 1 }
  ' "$tmp/times" "$tmp/begun" "$tmp/ways"
}

# lines <out>: the script lines the last traced run ran, as file:line, sorted.
# A relative source is found from the directory it was sourced in ($0 from the
# one its process started in). Anything that cannot be followed is exit 2, such as a
# script that changed after a process started that ran it: it may have run as both.
lines() {
  local files=("$work"/trace/*) src changed
  : >"$tmp/raw"
  : >"$tmp/bad"
  : >"$tmp/begun"
  [ ! -e "${files[0]}" ] || LC_ALL=C awk -v token="$token" -v shell="$bash" -v bad="$tmp/bad" -v begun="$tmp/begun" '
    FNR == 1 { start = ""; split("", sourced); split("", twice) }
    index($0, token "cwd|") == 1 {
      start = substr($0, length(token) + 5)
      time = substr(start, 1, index(start, "|") - 1)
      start = substr(start, index(start, "|") + 1)
      next
    }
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
        if (file != "") {
          print file "\t" line
          if (!(file in first) || time < first[file]) first[file] = time
        }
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
      for (file in first) print file "\t" first[file] > begun
      if (all != "") print "a script turns tracing off, so its lines cannot be followed: " all > bad
    }' "${files[@]}" | LC_ALL=C sort -u >"$tmp/raw"
  [ ! -s "$tmp/bad" ] || die "$(head -n1 "$tmp/bad")"
  cut -f1 "$tmp/raw" | uniq >"$tmp/sources"
  while IFS= read -r src; do
    [ -f "$src" ] || die "cannot find the script a line ran from: $src"
  done <"$tmp/sources"
  xargs -r -d '\n' realpath -m -- <"$tmp/sources" >"$tmp/real"
  paste "$tmp/sources" "$tmp/real" >"$tmp/pairs"
  changed=$(changed_since) || die "cannot tell whether a script changed"
  [ -z "$changed" ] || die "changed after a test ran it, so its lines cannot be told apart: $changed"
  LC_ALL=C sort -u "$tmp/real" | identities >"$tmp/names"
  awk -F '\t' '
    FILENAME == ARGV[1] { name[$1] = $2; next }
    FILENAME == ARGV[2] { as[$1] = name[$2]; next }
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
  work=$runs/job.$1
  clone=$work/clone
  out=$tmp/$1
  judge "${patches[$1]}" >"$tmp/$1.json" 2>"$tmp/$1.why"
  drop "$work"
}

faults() {
  local i patch changed report tags judged=()
  # plant moves a lightweight tag on HEAD. It cannot move an annotated one, or keep
  # HEAD in the history of a later one.
  tags=$(git for-each-ref refs/tags --contains="$head" --format='%(objectname) %(refname:lstrip=2)' |
    sed -n "/^$head /!s/^[^ ]* //p" | joined)
  [ -z "$tags" ] || die "these tags would not survive a changed HEAD: $tags; run this from another commit"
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

  exec {registry}<> <(:)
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
    [ -s "$tmp/$i.json" ] || die "no verdict on ${patches[$i]##*/}: $(cat "$tmp/$i.why")"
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
