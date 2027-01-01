#!/usr/bin/env bash
# Claude Code PreToolUse hook: while ~/.arbitron/maintenance exists, refuse run
# actions, except the hold's own keyed resume. It is a guard over the text of a
# call; the rule itself is docs/method/shared-server.md, "The maintenance hold".
set -u

# Command substitution would drop NUL bytes. read stops at one and succeeds only
# then, so success means the input is not JSON.
nul=""
if IFS= read -r -d '' input; then nul=1; fi
flag="${HOME-}/.arbitron/maintenance"
[ -e "$flag" ] || exit 0

# Exit 0 allows the call; anything else is classified here as "blocked: <action>".
# All matching happens inside jq, so the decoded strings are compared intact.
# shellcheck disable=SC2016
classify='
  $docs[0] as $flags |
  def hold_key:
    if ($flags | length) == 1 and ($flags[0] | type) == "object"
      and ($flags[0].hold | type) == "string" and $flags[0].hold != ""
    then $flags[0].hold else null end;
  def is_hold_key($k): hold_key != null and $k == hold_key;

  # A tool_input that is not an object has no fields: it must not yield an empty
  # stream, which would read as "allow".
  def field($name): .tool_input | if type == "object" then .[$name] else null end;

  if length != 1 or (.[0] | type) != "object" or (.[0].tool_name | type) != "string"
  then "this call"
  else .[0]
  | if .tool_name == "Bash" then
      if (field("command") | type) != "string" then "this call"
      else field("command")
      | [scan("[A-Za-z0-9_-]+")] as $words
      | [$words[] | select(IN("trigger", "retry", "rerun", "resume", "cancel", "run-now"))] as $actions
      | if ($words | index("arb")) == null or ($actions | length) == 0 then empty
        else
          (sub("\\A[ \\t\\n\\r\\f\\u000b]+"; "") | sub("[ \\t\\n\\r\\f\\u000b]+\\z"; "")
           | [capture("\\Aarb instance resume [A-Za-z0-9-]+ --hold[ =](?<key>[A-Za-z0-9._:-]+)\\z")]) as $resume
          | if ($resume | length) == 1 and is_hold_key($resume[0].key) then empty
            else $actions[0] end
        end
      end
    else
      (.tool_name
       | [capture("\\Amcp__(arbitron|plugin_arbitron_arbitron)__(?<tool>instance_(trigger|retry|rerun|resume|cancel)|schedule_run_now)\\z")]) as $run
      | if ($run | length) == 0 then empty
        elif $run[0].tool == "instance_resume" and is_hold_key(field("hold")) then empty
        else $run[0].tool end
    end
  end
'

# jq also accepts numbers and literals that are not JSON (01, +1, .5, nan), so
# check the raw text first: with every well-formed string emptied, each word left
# between the punctuation must be a JSON string, number or literal. fromjson then
# checks the structure.
# A surrogate escape passes only in a pair: jq reads a lone one as U+FFFD, which
# would make unequal keys match.
# shellcheck disable=SC2016
json_words='
  gsub("\"(?:[^\"\\\\\u0000-\u001f]++|\\\\[\"\\\\/bfnrt]|\\\\u(?![dD][89a-fA-F])[0-9a-fA-F]{4}|\\\\u[dD][89abAB][0-9a-fA-F]{2}\\\\u[dD][c-fC-F][0-9a-fA-F]{2})*+\""; "\"\"")
      | [splits("[ \t\n\r{}\\[\\]:,]+")]
      | all(.[]; test("\\A(?:|\"\"|true|false|null|-?(?:0|[1-9][0-9]*)(?:\\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)\\z"))
'
# jq also replaces bytes that are not UTF-8 as it reads them, so each text is
# compared with jq's copy of it.
# An unreadable or non-JSON flag yields no hold key. Only "hold" is kept, and it
# reaches later jq calls as a file: it may be too large for one argument.
flags='[]'
if [ -f "$flag" ] && jq -Rsj . "$flag" 2>/dev/null | cmp -s - "$flag"; then
  flags="$(jq -Rsc "if ($json_words) then [fromjson | if type == \"object\" then {hold} else null end] else [] end" \
    "$flag" 2>/dev/null)" || flags='[]'
fi

if [ -z "$nul" ] \
  && printf '%s' "$input" | jq -Rsj . 2>/dev/null | cmp -s - <(printf '%s' "$input") \
  && printf '%s' "$input" | jq -Rse "$json_words" >/dev/null 2>&1 \
  && action="$(printf '%s' "$input" | jq -rs --slurpfile docs <(printf '%s' "$flags") "$classify" 2>/dev/null)"; then
  [ -n "$action" ] || exit 0
else
  action="this call"
fi

# The key, only when it fits the exact Bash form.
key="$(printf '%s' "$flags" | jq -r '
  . as $flags
  | if ($flags | length) == 1 and ($flags[0] | type) == "object"
    and ($flags[0].hold | type) == "string"
    and ($flags[0].hold | test("\\A[A-Za-z0-9._:-]+\\z"))
  then $flags[0].hold else empty end' 2>/dev/null)" || key=""

{
  printf 'maintenance hold: %s exists; %s waits until the hold is released\n' "$flag" "$action"
  if [ -n "$key" ]; then
    printf 'The only Bash form allowed, for runs this hold paused: arb instance resume <id> --hold %s\n' "$key"
  else
    printf 'The flag has no usable hold key: no Bash keyed resume is available under it.\n'
  fi
} >&2
exit 2
