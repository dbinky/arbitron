#!/usr/bin/env bats
# The redaction check passes its own scan, and rewording its source changed
# nothing it detects. Sensitive-shaped fixtures are assembled at run time so
# this file never holds one.

# The pre-change base the equivalence test compares against.
BASE=f8c42cb81b1f7cd2391aca3ae2ab0310b565c7e2

setup() {
  cd "$BATS_TEST_DIRNAME/../.."
  REPO="$PWD"
}

@test "the redaction check accepts its own source" {
  : > "$BATS_TEST_TMPDIR/deny"
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/deny"
  run scripts/ops/redaction-check.sh --files scripts/ops/redaction-check.sh
  echo "$output"
  [ "$status" -eq 0 ]
  [[ "$output" == *"redaction-check: clean"* ]]
}

# same_as_base <expected status> <args>...: run the old script, then the new
# one, from the current directory; status and full output must be identical.
# Leaves the old script's result in $base_status and $base_output.
same_as_base() {
  local want="$1"
  shift
  run bash "$OLD" --denylist "$DENY" "$@"
  base_status="$status" base_output="$output"
  run bash "$REPO/scripts/ops/redaction-check.sh" --denylist "$DENY" "$@"
  if [ "$base_status" -ne "$want" ] || [ "$status" -ne "$base_status" ] || [ "$output" != "$base_output" ]; then
    printf 'want %s, base %s, new %s\n--- base\n%s\n--- new\n%s\n' \
      "$want" "$base_status" "$status" "$base_output" "$output"
    return 1
  fi
}

# positive <name> <category> <text>: one file holding one line.
positive() {
  printf '%s\n' "$3" > "$1"
  same_as_base 1 --files "$1"
  if [[ "$base_output" != *"$1:1: $2"* ]]; then
    printf 'missing finding %s for %s\n%s\n' "$2" "$1" "$base_output"
    return 1
  fi
}

@test "the reworded redaction check detects exactly what the base did" {
  if ! git cat-file -e "$BASE^{commit}" 2>/dev/null; then
    git fetch --no-tags --depth=1 --no-write-fetch-head origin "$BASE"
  fi
  OLD="$BATS_TEST_TMPDIR/base-check.sh"
  git show "$BASE:scripts/ops/redaction-check.sh" > "$OLD"
  [ -s "$OLD" ]

  W="$BATS_TEST_TMPDIR/w"
  mkdir -p "$W"
  cd "$W"
  DENY="$W/deny"
  local word="Acme""SecretProj" first="Jane" last="Roe"
  printf '# private names\n%s\n%s %s\n' "$word" "$first" "$last" > "$DENY"

  local s="/" bs='\' dc="::" at="@" dot="." su="ro""ot"
  local home="${s}ho""me" users="${s}Us""ers" win="C:" winu="Us""ers"

  positive secret-token secret "token: gh""p_$(printf 'a%.0s' {1..36})"
  positive secret-assign secret "pass""word: hunter""22"
  positive secret-keyblock secret "-----BEGIN OPENSSH PRIV""ATE KEY-----"
  positive webhook-url webhook "https:${s}${s}hooks${dot}slack${dot}com${s}services${s}abc"
  positive ip-four ip "host 10${dot}1${dot}2${dot}3"
  positive ip-six ip "addr fd12:3456${dc}9a"
  positive ip-linklocal ip "addr fe80${dc}1"
  positive ip-linklocal-bare ip "addr fe80${dc}"
  positive ip-lead-digit ip "addr ${dc}2"
  positive ip-lead-letters ip "addr ${dc}abcd"
  positive host-name hostname "ssh buildbox${dot}lo""cal"
  positive path-linux home-path "see ${home}${s}someone${s}x"
  positive path-mac home-path "see ${users}${s}someone${s}x"
  positive path-win home-path "see ${win}${bs}${winu}${bs}someone"
  positive path-win-doubled home-path "see ${win}${bs}${bs}${winu}${bs}${bs}someone"
  positive path-su home-path "cd ${s}${su}"
  positive path-su-beneath home-path "cat ${s}${su}${s}notes"
  positive mail email "mail someone${at}corp${dot}io"
  positive deny-case denylist "about ${word,,} today"
  positive deny-space denylist "ask ${first} ${last}"
  positive deny-underscore denylist "ask ${first^^}_${last^^}"
  positive deny-hyphen denylist "ask ${first}-${last}"

  {
    echo "ordinary prose about a workflow"
    echo "doc range 192.0.2.10 and loopback ${dc}1"
    echo "release 1.2.3 and the namespace dead${dc}"
    echo "${home}${s}arbitron${s}x and ${users}${s}Shared${s}x"
    echo "https://example.com/${su}/page"
    echo "a ${s}${su}-cause and ${s}${su}.go file"
    echo "api_key = PROVIDER_API_KEY"
    echo "https://example.com/webhook from someone@example.com"
    echo "${word}ion is another word"
  } > clean-doc
  same_as_base 0 --files clean-doc
  [[ "$base_output" == *"redaction-check: clean"* ]]

  same_as_base 2 --files no-such-file

  mkdir repo
  cd repo
  export GIT_CONFIG_GLOBAL="$BATS_TEST_TMPDIR/gitconfig" GIT_CONFIG_NOSYSTEM=1
  printf '[user]\n\tname = Test\n\temail = test@example.org\n' > "$GIT_CONFIG_GLOBAL"
  git init -q
  git commit -q --allow-empty -m base
  local from to
  from="$(git rev-parse HEAD)"
  printf 'a\0b\n' > blob
  git add blob
  git commit -q -m binary
  to="$(git rev-parse HEAD)"
  same_as_base 1 --diff "$from" --head "$to" -- .
  [[ "$base_output" == *"binary"* ]]
}
