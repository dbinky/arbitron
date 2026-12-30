#!/usr/bin/env bash
# Claude Code PreToolUse hook: while the maintenance flag exists, block run
# actions, except the hold's own keyed resume. A guard, not the rule: the rule
# is docs/method/shared-server.md ("The maintenance hold").
set -u
export LC_ALL=C

input="$(cat)"
flag="${HOME:-}/.arbitron/maintenance"
[ -e "$flag" ] || exit 0

block() {
  printf 'maintenance hold: $HOME/.arbitron/maintenance exists; %s waits until the hold is released\n' "$1" >&2
  exit 2
}

# holds_key <key as JSON>: the flag is one JSON object whose "hold" is exactly
# that non-empty string. JSON, because a shell variable drops NULs and trailing
# newlines.
holds_key() {
  jq -es --argjson k "$1" \
    'length == 1 and ($k | type == "string" and . != "") and (.[0] | type == "object" and .hold == $k)' \
    "$flag" >/dev/null 2>&1
}

printf '%s' "$input" | jq -es '
  length == 1 and (.[0] | type == "object"
    and (.tool_name | type == "string") and (.tool_input | type == "object"))
' >/dev/null 2>&1 || block "a call the hook cannot parse"

tool="$(printf '%s' "$input" | jq -r '.tool_name')"

case "$tool" in
  mcp__arbitron__* | mcp__plugin_arbitron_arbitron__*)
    action="${tool##*__}"
    case "$action" in
      instance_resume)
        key="$(printf '%s' "$input" | jq -c '.tool_input.hold')"
        holds_key "$key" || block "$action"
        ;;
      instance_trigger | instance_retry | instance_rerun | instance_cancel | schedule_run_now)
        block "$action"
        ;;
    esac
    exit 0
    ;;
  Bash) ;;
  *) exit 0 ;;
esac

printf '%s' "$input" | jq -e '.tool_input.command | type == "string"' >/dev/null 2>&1 ||
  block "a call the hook cannot parse"
S="$(printf '%s' "$input" | jq -r '.tool_input.command')"

# Without the letters "arb", even across quotes and line breaks, nothing to scan.
plain="${S//[\"\'\\$'\n']/}"
[[ "$plain" == *arb* ]] || exit 0

# check_command <word>...: one simple command.
check_command() {
  local words=("$@") n=$# i=0 group="" action="" key="" options=1 w
  while ((i < n)) && [[ "${words[i]}" =~ ^[A-Za-z_][A-Za-z0-9_]*\+?= ]]; do
    i=$((i + 1))
  done
  ((i < n)) && [ "${words[i]}" = arb ] || return 0
  # parse's dynamic[] marks the words the shell would still expand.
  local expands=0 j
  for ((j = i; j < n; j++)); do ((dynamic[j])) && expands=1; done
  for ((i = i + 1; i < n; i++)); do
    w="${words[i]}"
    case "$w" in
      --server | --ca-cert) i=$((i + 1)) ;;
      --server=* | --ca-cert=* | --table | --table=*) ;;
      *)
        if [ -z "$group" ]; then
          group="$w"
        elif [ -z "$action" ]; then
          action="$w"
        elif [ "$w" = -- ]; then
          options=0
        elif ((options)) && [ "$w" = --hold ]; then
          i=$((i + 1))
          key="${words[i]:-}"
        elif ((options)) && [[ "$w" == --hold=* ]]; then
          key="${w#--hold=}"
        fi
        ;;
    esac
  done
  case "$group $action" in
    "instance resume")
      # An expansion can add or override --hold, so the key is not established.
      ((!expands)) && holds_key "$(jq -cn --arg k "$key" '$k')" || block "arb instance resume"
      ;;
    "instance trigger" | "instance retry" | "instance rerun" | "instance cancel" | "schedule run-now")
      block "arb $group $action"
      ;;
  esac
}

# A quoted string is read as a command only when it starts with an invocation.
# An assignment's value may hold spaces when quoted or escaped. Substitutions
# and ${...} are first collapsed, innermost first.
value='([^[:space:]"'\''\\]|\\.|"([^"\\]|\\.)*"|'\''[^'\'']*'\'')*'
assignment='[A-Za-z_][A-Za-z0-9_]*\+?='"$value"'[[:space:]]+'
redirection='([0-9]+|\{[A-Za-z_][A-Za-z0-9_]*\})?(&>>?|[<>]+[&|]?)[[:space:]]*'"$value"'[[:space:]]+'
starts_with_arb='^[[:space:]]*('"$assignment"'|'"$redirection"')*arb([[:space:]<>]|&>|$)'
expansion='^(.*)\$(\([^()]*\)|\{[^{}]*\})(.*)$'

scan_quoted() {
  local t="$1"
  while [[ "$t" =~ $expansion ]]; do t="${BASH_REMATCH[1]}X${BASH_REMATCH[3]}"; done
  [[ "$t" =~ $starts_with_arb ]] || return 0
  local S="$1" P=0
  parse ""
}

# continuations: skips backslash-newlines at P.
continuations() {
  while [ "${S:P:2}" = $'\\\n' ]; do P=$((P + 2)); done
}

# braced: P is just past "${"; consumes up to its "}", reading any commands.
braced() {
  local c rest
  while ((P < ${#S})); do
    c="${S:P:1}"
    P=$((P + 1))
    case "$c" in
      '}') return 0 ;;
      "\\") P=$((P + 1)) ;;
      "'")
        rest="${S:P}"
        rest="${rest%%\'*}"
        P=$((P + ${#rest} + 1))
        ;;
      '"') double_quoted ;;
      '$')
        continuations
        case "${S:P:1}" in
          '(') P=$((P + 1)) && parse ")" ;;
          '{') P=$((P + 1)) && braced ;;
        esac
        ;;
    esac
  done
}

# double_quoted: P is just past the opening quote; sets QUOTED.
double_quoted() {
  local out="" c d expanded=0
  while ((P < ${#S})); do
    c="${S:P:1}"
    P=$((P + 1))
    case "$c" in
      '"') break ;;
      "\\")
        d="${S:P:1}"
        P=$((P + 1))
        case "$d" in
          '"' | "\\" | '$' | '`') out+="$d" ;;
          $'\n') ;;
          *) out+="$c$d" ;;
        esac
        ;;
      '`') out+="$c" expanded=1 ;;
      '$')
        expanded=1
        continuations
        if [ "${S:P:1}" = "(" ]; then
          P=$((P + 1))
          parse ")"
          out+='$()'
        else
          out+="$c"
        fi
        ;;
      *) out+="$c" ;;
    esac
  done
  QUOTED="$out" QUOTED_EXPANDS=$expanded
}

# heredoc_bodies: P is at the start of the line after the one that opened the
# heredocs in PENDING. A body is data, apart from $( in an unquoted one. A
# heredoc with no terminator is scanned as ordinary command text.
heredoc_bodies() {
  local entry delim strip quoted rest line test body used found
  for entry in "${PENDING[@]}"; do
    strip="${entry:0:1}" quoted="${entry:1:1}" delim="${entry:2}"
    rest="${S:P}" body="" used=0 found=0
    while [ -n "$rest" ]; do
      line="${rest%%$'\n'*}"
      used=$((used + ${#line} + 1))
      if [[ "$rest" == *$'\n'* ]]; then rest="${rest#*$'\n'}"; else rest=""; fi
      # An unquoted body joins continued lines before looking for the end.
      while ((!quoted)) && [ -n "$rest" ]; do
        local slashes="${line##*[!\\]}"
        ((${#slashes} % 2)) || break
        local next="${rest%%$'\n'*}"
        used=$((used + ${#next} + 1))
        if [[ "$rest" == *$'\n'* ]]; then rest="${rest#*$'\n'}"; else rest=""; fi
        line="${line%?}$next"
      done
      test="$line"
      if ((strip)); then
        while [[ "$test" == $'\t'* ]]; do test="${test#?}"; done
      fi
      if [ "$test" = "$delim" ]; then
        found=1
        break
      fi
      body+="$line"$'\n'
    done
    ((found)) || continue
    P=$((P + used))
    ((quoted)) || scan_substitutions "$body"
  done
  PENDING=()
}

scan_substitutions() {
  local S="$1" P=0
  while [[ "${S:P}" == *'$('* ]]; do
    local before="${S:P}"
    before="${before%%'$('*}"
    P=$((P + ${#before} + 2))
    # An even run of backslashes escapes itself, not the substitution.
    local slashes="${before##*[!\\]}"
    ((${#slashes} % 2)) || parse ")"
  done
}

# heredoc_open: P is just past "<<"; queues the delimiter.
heredoc_open() {
  local strip=0 quoted=0 delim="" c rest
  if [ "${S:P:1}" = - ]; then
    strip=1
    P=$((P + 1))
  fi
  while [[ "${S:P:1}" == [[:blank:]] ]]; do P=$((P + 1)); done
  while ((P < ${#S})); do
    c="${S:P:1}"
    case "$c" in
      [[:space:]] | ';' | '&' | '|' | '(' | ')' | '<' | '>') break ;;
      "'" | '"')
        quoted=1
        rest="${S:P+1}"
        rest="${rest%%"$c"*}"
        delim+="$rest"
        P=$((P + ${#rest} + 1))
        ;;
      "\\")
        quoted=1
        P=$((P + 1))
        delim+="${S:P:1}"
        ;;
      *) delim+="$c" ;;
    esac
    P=$((P + 1))
  done
  [ -z "$delim" ] || PENDING+=("$strip$quoted$delim")
}

# parse <closer>: reads commands from S at P until <closer> or the end.
parse() {
  local closer="$1" words=() word="" have=0 drop=0 c d rest
  local dynamic=() dyn=0

  end_word() {
    if ((have)); then
      if ((drop)); then drop=0; else words+=("$word") dynamic+=("$dyn"); fi
    fi
    word="" have=0 dyn=0
  }
  end_command() {
    end_word
    drop=0
    ((${#words[@]} == 0)) || check_command "${words[@]}"
    words=() dynamic=()
  }

  while ((P < ${#S})); do
    c="${S:P:1}"
    P=$((P + 1))
    case "$c" in
      [[:blank:]]) end_word ;;
      $'\n')
        end_command
        ((${#PENDING[@]} == 0)) || heredoc_bodies
        ;;
      ';' | '|') end_command ;;
      '&') [ "${S:P:1}" = ">" ] || end_command ;; # &> is a redirection
      '(')
        end_command
        parse ")"
        ;;
      ')')
        end_command
        [ "$closer" != ")" ] || return 0
        ;;
      '<' | '>')
        # A process substitution is part of a word, like $(...).
        if [ "${S:P:1}" = "(" ]; then
          P=$((P + 1))
          parse ")"
          word+='$()' have=1 dyn=1
          continue
        fi
        # A redirection and its target are not words of the command.
        [[ "$word" =~ ^([0-9]+|\{[A-Za-z_][A-Za-z0-9_]*\})$ ]] && word="" have=0 dyn=0
        end_word
        if [ "$c" = "<" ] && [ "${S:P:1}" = "<" ] && [ "${S:P+1:1}" != "<" ]; then
          P=$((P + 1))
          heredoc_open
        else
          while [[ "${S:P:1}" == [\<\>\&\|] ]]; do P=$((P + 1)); done
          drop=1
        fi
        ;;
      '#')
        if ((have)); then
          word+="$c"
        else
          rest="${S:P}"
          rest="${rest%%$'\n'*}"
          P=$((P + ${#rest}))
        fi
        ;;
      "\\")
        d="${S:P:1}"
        P=$((P + 1))
        [ "$d" = $'\n' ] || { word+="$d" have=1; }
        ;;
      "'")
        rest="${S:P}"
        rest="${rest%%\'*}"
        P=$((P + ${#rest} + 1))
        word+="$rest" have=1
        scan_quoted "$rest"
        ;;
      '"')
        double_quoted
        word+="$QUOTED" have=1
        ((!QUOTED_EXPANDS)) || dyn=1
        scan_quoted "$QUOTED"
        ;;
      '$')
        continuations
        if [ "${S:P:1}" = "(" ]; then
          P=$((P + 1))
          parse ")"
          word+='$()' have=1 dyn=1
        elif [ "${S:P:1}" = "{" ]; then
          P=$((P + 1))
          braced
          word+='${}' have=1 dyn=1
        else
          word+="$c" have=1 dyn=1
        fi
        ;;
      '`' | '*' | '?' | '[' | '{') word+="$c" have=1 dyn=1 ;;
      *) word+="$c" have=1 ;;
    esac
  done
  end_command
}

PENDING=()
P=0
parse ""
exit 0
