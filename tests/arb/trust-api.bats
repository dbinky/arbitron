#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# trust.sh's engine reads: arb_api_url and arb_api_get. The stub curl answers
# from $T/routes/<path, with / ? = & as _>.{code,body}; it logs its argv.
# Every output lives under $T.
setup() {
  arb_setup
  PY3="$(command -v python3)"; CURL="$(command -v curl)"
  isolate_path
  ln -sf "$PY3" "$T/bin/python3"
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
    -w|--max-time|--noproxy|--proto|-H|--connect-timeout|--max-redirs) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
printf '%s\n' "$url" >> "$STUB_T/curl.urls"
[ -n "$out" ] && printf 'partial' > "$out"
[ -z "$CURL_RC" ] || exit "$CURL_RC"
k="$(printf '%s' "${url#http://127.0.0.1:8080/api/v1}" | tr '/?=&' '____')"
if [ -e "$STUB_T/routes/$k.body" ]; then cp "$STUB_T/routes/$k.body" "$out"; else : > "$out"; fi
cat "$STUB_T/routes/$k.code" 2>/dev/null || printf 404
S
  chmod +x "$T/stubs/curl"
  export STUB_T="$T" CURL_RC=""
  TRUST="$LIB/trust.sh"
  O="$T/out.json"
}

# api <shell snippet>: runs the snippet with trust.sh sourced, under sh; $O is
# the output path.
api() { run --separate-stderr env O="$O" sh -c ". \"\$1\"; arb_trusted_root || exit 9; $1" _ "$TRUST"; }

route() { printf '%s' "$2" > "$T/routes/$1.body"; printf '%s' "$3" > "$T/routes/$1.code"; }

@test "arb_api_url reads a loopback api-url" {
  api 'arb_api_url && printf "%s" "$ARB_API"'
  [ "$status" -eq 0 ]
  [ "$output" = "http://127.0.0.1:8080/api/v1" ]
  printf 'http://[::1]:65535/api/v1\n' > "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url'
  [ "$status" -eq 0 ]
}

@test "arb_api_url refuses a missing, remote, https, path-bearing, bad-port or multi-line api-url" {
  rm "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url || { echo "$ARB_ERR" >&2; exit 1; }'
  [ "$status" -eq 1 ]
  for v in 'http://arb.example:8080/api/v1' 'https://127.0.0.1:8080/api/v1' 'http://127.0.0.1:8080/x/api/v1' \
           'http://127.0.0.1/api/v1' 'http://127.0.0.1:8080/api/v1/' 'http://user@127.0.0.1:8080/api/v1' \
           'http://127.0.0.1:0/api/v1' 'http://127.0.0.1:65536/api/v1' 'http://127.0.0.1:08080/api/v1' \
           'http://localhost:8080/api/v1'; do
    printf '%s\n' "$v" > "$ARB_TRUSTED_ROOT/api-url"
    api 'arb_api_url'
    [ "$status" -eq 1 ]
  done
  printf 'http://127.0.0.1:8080/api/v1\nhttp://127.0.0.1:9090/api/v1\n' > "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url'
  [ "$status" -eq 1 ]
  printf 'http://127.0.0.1:8080/api/v1\njunk' > "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url'
  [ "$status" -eq 1 ]
  printf 'http://127.0.0.1:8080/api/v1' > "$ARB_TRUSTED_ROOT/api-url"
  api 'arb_api_url'
  [ "$status" -eq 1 ]
}

@test "a failed reload clears ARB_API, and an inherited ARB_API is never used" {
  api 'arb_api_url; rm "$TR/api-url"; arb_api_url; printf "[%s]" "$ARB_API"'
  [ "$output" = "[]" ]
  rm -f "$ARB_TRUSTED_ROOT/api-url"
  route _instances_x '{}' 200
  run --separate-stderr env O="$O" ARB_API=http://127.0.0.1:8080/api/v1 sh -c '. "$1"; arb_trusted_root; arb_api_get /instances/x "$O"' _ "$TRUST"
  [ "$status" -eq 1 ]
  [ ! -e "$T/curl.argv" ]
}

@test "arb_api_get publishes a 200 body and returns 0" {
  route _instances_abc '{"id":"abc","state":"completed"}' 200
  api 'arb_api_get /instances/abc "$O"'
  [ "$status" -eq 0 ]
  [ "$(jq -r .state "$O")" = completed ]
  for v in false null '[]' '"s"' 0; do
    route _instances_abc "$v" 200
    api 'arb_api_get /instances/abc "$O"'
    [ "$status" -eq 0 ]
  done
}

@test "arb_api_get returns 4 on 404 and 1 on any other status or transport error, publishing nothing" {
  printf 'old' > "$O"
  api 'arb_api_get /instances/none "$O"'
  [ "$status" -eq 4 ]
  route _instances_x '{"error":1}' 500
  api 'arb_api_get /instances/x "$O"'
  [ "$status" -eq 1 ]
  route _instances_x '{}' 200
  CURL_RC=28 api 'arb_api_get /instances/x "$O"'
  [ "$status" -eq 1 ]
  [ "$(cat "$O")" = old ]
}

@test "arb_api_get returns 1 for a 200 body that is not exactly one strict JSON value" {
  printf 'old' > "$O"
  for v in 'not json' '{} {}' '' '+1' '01' 'NaN' '[Infinity]' '{"a":1} x' '"\uD800"' '{"a":1,"a":2}' '[{"s":"x","s":"y"}]'; do
    route _instances_x "$v" 200
    api 'arb_api_get /instances/x "$O"'
    [ "$status" -eq 1 ]
  done
  [ "$(cat "$O")" = old ]
}

@test "arb_api_get: -q first, no proxy, http only, no redirects, timeouts; the query reaches curl unchanged" {
  route _instances_parent_6a55c948-e371-41e4-a0d9-8c9ce675e0f2_limit_500_includeDismissed_true '[]' 200
  api 'arb_api_get "/instances?parent=6a55c948-e371-41e4-a0d9-8c9ce675e0f2&limit=500&includeDismissed=true" "$O"'
  [ "$status" -eq 0 ]
  [ "$(cat "$T/curl.urls")" = "http://127.0.0.1:8080/api/v1/instances?parent=6a55c948-e371-41e4-a0d9-8c9ce675e0f2&limit=500&includeDismissed=true" ]
  a="$(cat "$T/curl.argv")"
  [[ "$a" == "-q "* ]]
  [[ "$a" == *"--noproxy *"* ]]
  [[ "$a" == *"--proto =http"* ]]
  [[ "$a" == *"--max-redirs 0"* ]]
  [[ "$a" == *"--max-time "* ]]
  [[ "$a" == *"--connect-timeout "* ]]
}

@test "arb_api_get with a directory at <out> fails and writes nothing inside it" {
  route _instances_x '{}' 200
  mkdir "$O"
  api 'arb_api_get /instances/x "$O"'
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$O")" ]
  [ -z "$(ls -A "$T" | grep '^\.arb-api\.' || true)" ]
}

@test "arb_api_get refuses unsafe paths without sending anything" {
  for p in 'instances/x' '/instances/../x' '/instances/x y' "/instances/x\$(id)" '//evil/x' '/instances/..' '/a/..?b'; do
    api "arb_api_get '$p' \"\$O\""
    [ "$status" -eq 2 ]
  done
  [ ! -e "$T/curl.argv" ]
}

@test "real curl: a curlrc and a redirect never reach another endpoint" {
  ln -sf "$CURL" "$T/bin/curl"
  rm -f "$T/stubs/curl"
  cat > "$T/srv.py" <<'P'
import http.server, sys, threading
log = open(sys.argv[3], "a")
class Redir(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        log.write("origin " + self.path + "\n"); log.flush()
        self.send_response(302); self.send_header("Location", "http://127.0.0.1:%s/api/v1/instances/x" % sys.argv[2]); self.end_headers()
    def log_message(self, *a): pass
class Target(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        log.write("target " + self.path + "\n"); log.flush()
        b = b'{"stolen":true}'
        self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def log_message(self, *a): pass
a = http.server.HTTPServer(("127.0.0.1", 0), Redir); b = http.server.HTTPServer(("127.0.0.1", 0), Target)
sys.argv[2] = str(b.server_address[1])
open(sys.argv[1], "w").write("%d %d\n" % (a.server_address[1], b.server_address[1]))
threading.Thread(target=b.serve_forever, daemon=True).start()
a.serve_forever()
P
  python3 "$T/srv.py" "$T/ports" 0 "$T/target.log" &
  SRV=$!
  for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$T/ports" ] && break; sleep 0.2; done
  read -r PA PB < "$T/ports"
  printf 'http://127.0.0.1:%s/api/v1\n' "$PA" > "$ARB_TRUSTED_ROOT/api-url"
  mkdir -p "$T/home"
  printf 'location\nurl = "http://127.0.0.1:%s/api/v1/instances/x"\n' "$PB" > "$T/home/.curlrc"
  : > "$T/target.log"
  run --separate-stderr env HOME="$T/home" CURL_HOME="$T/home" O="$O" sh -c '. "$1"; arb_trusted_root; arb_api_get /instances/x "$O" || { echo "$ARB_ERR" >&2; exit 1; }' _ "$TRUST"
  kill "$SRV" 2>/dev/null || true
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"HTTP 302"* ]]
  [ ! -e "$O" ]
  [ "$(cat "$T/target.log")" = "origin /api/v1/instances/x" ]
}

@test "arb_req_print: a file that cannot be read is exit 2 (read next time), bytes that are no request exit 1" {
  . "$LIB/trust.sh"
  printf '{"action": "retry"}' > "$T/u.json"; chmod 000 "$T/u.json"
  run arb_req_print "$T/u.json"; chmod 600 "$T/u.json"; [ "$status" -eq 2 ]
  run arb_req_print "$T/missing.json"; [ "$status" -eq 2 ]
  printf '{not json' > "$T/b.json"
  run arb_req_print "$T/b.json"; [ "$status" -eq 1 ]
}

@test "arb_req_print: a control character in a key, or a DEL in a string, is an error; a plain request prints" {
  . "$LIB/trust.sh"
  printf '{"action": "retry", "a\\u0001": 1}' > "$T/r1.json"
  run arb_req_print "$T/r1.json"; [ "$status" -ne 0 ]
  printf '{"action": "retry\\u007f"}' > "$T/r2.json"
  run arb_req_print "$T/r2.json"; [ "$status" -ne 0 ]
  printf '{"action": "retry"}' > "$T/r3.json"
  run arb_req_print "$T/r3.json"; [ "$status" -eq 0 ]; [ "$output" = '{"action": "retry"}' ]
}
