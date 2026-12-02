#!/bin/sh
# mark.sh: per-task pass bookkeeping and the escalation signal (ARB design
# §10): two strikes move a task to the rescue doer; the same failure again
# after the rescue doer's fix stops it.
#
#   mark.sh [--task <id>] [--outcome <o>] [--failure <signature>]
#
# stdin (one JSON object): workspace (absolute), and task / outcome / failure
# unless given as flags (flags win).
#   outcome   done       the task is finished
#             progress   an accepted pass that did not finish the task
#             void       the tamper gate voided the pass (a strike)
#             gate_fail  gates.sh failed the pass (a strike)
#   failure   optional signature of a strike's failure (for example
#             "go-tests:TestX"), compared for the repeat rule
#
# stdout (one JSON object):
#   {task, outcome, pass, strikes, rescue, doer, action, status,
#    repeat_failure, ignored, tasks_in_rescue}
#   action   continue  keep going with the default doer
#            retry     a strike; still the default doer
#            rescue    the task is on the rescue doer (from the 2nd strike on)
#            stop      the same failure recurred after the rescue doer's fix;
#                      stop the pipeline and ask the owner
#            done      the task is finished
#   doer     default | rescue
#
# Strikes are cumulative per task; progress does not reset them, and rescue is
# sticky. A strike while already on rescue whose non-empty failure signature
# equals the previous strike's is the repeat: the task stops. A done or
# stopped task is terminal: marking it again changes nothing and reports
# ignored:true with its terminal action.
#
# State: <workspace>/arb/marks.json, replaced atomically. Exit 2: bad input
# (nothing printed). Exit 1: the state file exists but is not valid state (it
# is left untouched).
set -eu

die() { echo "mark: $*" >&2; exit 2; }

TASK_F=""; OUT_F=""; FAIL_F=""; HAVE_FAIL=0
while [ $# -gt 0 ]; do
  case "$1" in
    --task) [ $# -ge 2 ] || die "--task needs a value"; TASK_F="$2"; shift ;;
    --outcome) [ $# -ge 2 ] || die "--outcome needs a value"; OUT_F="$2"; shift ;;
    --failure) [ $# -ge 2 ] || die "--failure needs a value"; FAIL_F="$2"; HAVE_FAIL=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '.[$k] // "" | tostring'; }

WS="$(get workspace)"
TASK="${TASK_F:-$(get task)}"
OUTCOME="${OUT_F:-$(get outcome)}"
if [ "$HAVE_FAIL" = 1 ]; then FAILURE="$FAIL_F"; else FAILURE="$(get failure)"; fi

[ -n "$WS" ] || die "workspace not set"
case "$WS" in /*) ;; *) die "workspace must be absolute: $WS" ;; esac
[ -n "$TASK" ] || die "task not set"
[ "${#TASK}" -le 128 ] || die "task id longer than 128 characters"
case "$TASK" in
  -*|*..*) die "unsafe task id: $TASK" ;;
  *[!A-Za-z0-9._/-]*) die "task id may use only [A-Za-z0-9._/-]: $TASK" ;;
esac
case "$OUTCOME" in
  done|progress|void|gate_fail) ;;
  *) die "outcome must be done, progress, void or gate_fail: $OUTCOME" ;;
esac

DIR="$WS/arb"
FILE="$DIR/marks.json"
mkdir -p "$DIR"
if [ -f "$FILE" ]; then
  jq -e 'type == "object" and (.tasks | type == "object")' "$FILE" >/dev/null 2>&1 ||
    { echo "mark: $FILE is not valid state; left untouched" >&2; exit 1; }
  STATE="$(cat "$FILE")"
else
  STATE='{"tasks":{}}'
fi

RESULT="$(printf '%s' "$STATE" | jq -c --arg t "$TASK" --arg o "$OUTCOME" --arg f "$FAILURE" '
  (.tasks[$t] // {passes: 0, strikes: 0, rescue: false, status: "open", last_outcome: null,
                  last_failure: null, history: []}) as $old
  | if $old.status != "open" then
      {state: ., out: {task: $t, outcome: $o, pass: $old.passes, strikes: $old.strikes, rescue: $old.rescue,
                       doer: (if $old.rescue then "rescue" else "default" end),
                       action: (if $old.status == "done" then "done" else "stop" end),
                       status: $old.status, repeat_failure: false, ignored: true}}
    else
      ($o == "void" or $o == "gate_fail") as $strike
      | ($strike and $old.rescue and $f != "" and $old.last_failure == $f) as $repeat
      | ($old.strikes + (if $strike then 1 else 0 end)) as $strikes
      | ($old.rescue or $strikes >= 2) as $rescue
      | (if $o == "done" then "done" elif $repeat then "stopped" else "open" end) as $status
      | (if $o == "done" then "done" elif $repeat then "stop" elif $rescue then "rescue"
         elif $strike then "retry" else "continue" end) as $action
      | ($old + {passes: ($old.passes + 1), strikes: $strikes, rescue: $rescue, status: $status,
                 last_outcome: $o,
                 last_failure: (if $strike then $f else $old.last_failure end),
                 history: ($old.history + [{pass: ($old.passes + 1), outcome: $o, failure: $f}])}) as $new
      | .tasks[$t] = $new
      | {state: ., out: {task: $t, outcome: $o, pass: $new.passes, strikes: $strikes, rescue: $rescue,
                         doer: (if $rescue then "rescue" else "default" end), action: $action,
                         status: $status, repeat_failure: $repeat, ignored: false}}
    end
  | .out.tasks_in_rescue = ([.state.tasks[] | select(.rescue and .status == "open")] | length)')"

printf '%s' "$RESULT" | jq '.state' > "$FILE.tmp.$$"
mv -f "$FILE.tmp.$$" "$FILE"
printf '%s' "$RESULT" | jq '.out'
