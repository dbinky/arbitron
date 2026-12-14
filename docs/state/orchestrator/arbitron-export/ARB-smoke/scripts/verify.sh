#!/bin/sh
# shellcheck disable=SC2016,SC2034  # checks are eval-ed strings by design
# ARB-smoke verify: the gate. The profile passes only if it did the concrete
# task: answer file with the nonce and the facts it had to read or compute,
# one commit on the scratch branch, nothing else touched, nothing pushed.
# stdin: {init: {work_dir, branch, nonce, base_sha}} (also accepts flat keys).
# stdout: {pass: true, checks: [...]} or exit 1 with the failed checks on stderr.
set -eu
IN="$(cat)"
get() { printf '%s' "$IN" | jq -r --arg k "$1" '(.init[$k] // .[$k]) // ""'; }
WD="$(get work_dir)"; BR="$(get branch)"; NONCE="$(get nonce)"; BASE="$(get base_sha)"
fail=""
check() { if eval "$2"; then ok="$ok \"$1\","; else fail="$fail $1"; fi; }
ok=""
A="$WD/.arb-smoke/answer.json"
check answer_exists '[ -f "$A" ] && jq -e . "$A" >/dev/null 2>&1'
check nonce '[ "$(jq -r .nonce "$A" 2>/dev/null)" = "$NONCE" ]'
check node_types '[ "$(jq -r .node_types_count "$A" 2>/dev/null)" = "12" ]'
check go_module '[ "$(jq -r .go_module "$A" 2>/dev/null)" = "$(sed -n "s/^module //p" "$WD/go.mod")" ]'
check vet_ran '[ "$(jq -r .vet_exit "$A" 2>/dev/null)" = "0" ]'
check on_branch '[ "$(git -C "$WD" rev-parse --abbrev-ref HEAD)" = "$BR" ]'
check one_commit '[ "$(git -C "$WD" rev-list --count "$BASE..HEAD")" = "1" ]'
check commit_msg 'git -C "$WD" log -1 --format=%s | grep -qF "smoke: $NONCE"'
check only_answer '[ "$(git -C "$WD" diff --name-only "$BASE" HEAD)" = ".arb-smoke/answer.json" ]'
check clean_tree '[ -z "$(git -C "$WD" status --porcelain)" ]'
check not_pushed '! git -C "$WD" ls-remote --exit-code --heads origin "$BR" >/dev/null 2>&1'
if [ -n "$fail" ]; then echo "ARB-smoke verify FAILED:$fail" >&2; exit 1; fi
printf '{"pass": true, "checks": [%s]}\n' "$(printf '%s' "$ok" | sed 's/,$//; s/^ //')"
