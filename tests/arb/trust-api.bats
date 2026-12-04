#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# trust.sh's engine reads: arb_api_url and arb_api_get. The stub curl answers
# from $T/routes/<path with / as _>.{code,body}; it logs its argv.
setup() {
  arb_setup
  isolate_path
  export ARB_TRUSTED_ROOT="$T/trusted"
  mkdir -p "$ARB_TRUSTED_ROOT" "$T/routes"
  printf 'http://127.0.0.1:8080/api/v1\n' > "$ARB_TRUSTED_ROOT/api-url"
  cat > "$T/stubs/curl" <<'S'
#!/bin/sh
printf '%s\n' "$*" >> "$STUB_T/curl.argv"
out=""; url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -w|--max-time|--noproxy|--proto|-H|--connect-timeout) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
[ -z "$CURL_RC" ] || exit "$CURL_RC"
k="$(printf '%s' "${url#http://127.0.0.1:8080/api/v1}" | tr '/?=&' '____')"
if [ -e "$STUB_T/routes/$k.body" ]; then cp "$STUB_T/routes/$k.body" "$out"; else : > "$out"; fi
cat "$STUB_T/routes/$k.code" 2>/dev/null || printf 404
S
  chmod +x "$T/stubs/curl"
  export STUB_T="$T" CURL_RC=""
  TRUST="$LIB/trust.sh"
}

# api <shell snippet>: runs the snippet with trust.sh sourced, under sh.
api() { run --separate-stderr sh -c ". \"\$1\"; arb_trusted_root || exit 9; $1" _ "$TRUST"; }

route() { printf '%s' "$2" > "$T/routes/$1.body"; printf '%s' "$3" > "$T/routes/$1.code"; }

@test "arb_api_url reads a loopback api-url" {
  api 'arb_api_url && printf "%s" "$ARB_API"'
  [ "$status" -eq 0 ]
  [ "$output" = "http://127.0.0.1:8080/api/v1" ]
}

@test "arb_api_url refuses a missing, remote, https, path-bearing or multi-line api-url" {
  rm "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url || { echo "$ARB_ERR" >&2; exit 1; }'
  [ "$status" -eq 1 ]
  for v in 'http://arb.example:8080/api/v1' 'https://127.0.0.1:8080/api/v1' 'http://127.0.0.1:8080/x/api/v1' \
           'http://127.0.0.1/api/v1' 'http://127.0.0.1:8080/api/v1/' 'http://user@127.0.0.1:8080/api/v1'; do
    printf '%s\n' "$v" > "$ARB_TRUSTED_ROOT/api-url"
    api 'arb_api_url'
    [ "$status" -eq 1 ]
  done
  printf 'http://127.0.0.1:8080/api/v1\nhttp://127.0.0.1:9090/api/v1\n' > "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url'
  [ "$status" -eq 1 ]
}

@test "arb_api_get writes a 200 body and returns 0" {
  route _instances_abc '{"id":"abc","state":"completed"}' 200
  api 'arb_api_url && arb_api_get /instances/abc "$1.out"; rc=$?; cat "$1.out"; exit $rc'
  [ "$status" -eq 0 ]
  [ "$(j .state)" = completed ]
}

@test "arb_api_get returns 4 on 404 and 1 on any other status or transport error" {
  api 'arb_api_url && arb_api_get /instances/none "$HOME/o"'
  [ "$status" -eq 4 ]
  route _instances_x '{}' 500
  api 'arb_api_url && arb_api_get /instances/x "$HOME/o"'
  [ "$status" -eq 1 ]
  route _instances_x '{}' 200
  CURL_RC=7 api 'arb_api_url && arb_api_get /instances/x "$HOME/o"'
  [ "$status" -eq 1 ]
}

@test "arb_api_get returns 1 for a 200 body that is not one JSON value" {
  route _instances_x 'not json' 200
  api 'arb_api_url && arb_api_get /instances/x "$HOME/o"'
  [ "$status" -eq 1 ]
  route _instances_x '{} {}' 200
  api 'arb_api_url && arb_api_get /instances/x "$HOME/o"'
  [ "$status" -eq 1 ]
}

@test "arb_api_get never uses a proxy, always times out, and refuses unsafe paths" {
  route _instances_x '{}' 200
  api 'arb_api_url && arb_api_get /instances/x "$HOME/o"'
  [ "$status" -eq 0 ]
  grep -q -- "--noproxy \\*" "$T/curl.argv"
  grep -q -- "--max-time" "$T/curl.argv"
  : > "$T/curl.argv"
  for p in 'instances/x' '/instances/../x' '/instances/x y' "/instances/x\$(id)" '//evil/x'; do
    api "arb_api_url && arb_api_get '$p' \"\$HOME/o\""
    [ "$status" -eq 2 ]
  done
  [ ! -s "$T/curl.argv" ]
}
