#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# The stub curl plays the server's MCP endpoint. It records every request as
# one JSON line in $T/requests.ndjson: {url, method, session, auth, body} and
# answers by method. Knobs: INIT_CODE (HTTP status of initialize), NO_SESSION,
# SSE (answer as an event stream), TOOL_ERROR_PATH (that path gets isError),
# REPLY_SCOPE (scope echoed by workflow_write_file, default private).
setup() {
  arb_setup
  isolate_path
  SCRIPT="$(cd "$BATS_TEST_DIRNAME/../../scripts/arb" && pwd)/install-lib.sh"
  L="$T/lib"
  mkdir -p "$L"
  printf '#!/bin/sh\necho a\n' > "$L/a.sh"
  printf '# Preamble\n\nText with "quotes" and a\ttab.\n' > "$L/preamble.md"
  export INIT_CODE=200 NO_SESSION="" SSE="" TOOL_ERROR_PATH="" REPLY_SCOPE=private
  unset ARBITRON_TOKEN
  cat > "$T/stubs/curl" <<'EOF'
#!/bin/sh
out=""; hdr=""; data=""; url=""; session=""; auth=""
printf '%s\n' "$*" >> "$STUB_T/curl.argv"
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -D) hdr="$2"; shift ;;
    --data-binary) data="${2#@}"; shift ;;
    -H)
      h="$2"
      case "$h" in @*) h="$(cat "${h#@}")" ;; esac
      s="$(printf '%s\n' "$h" | sed -n 's/^Mcp-Session-Id: //p')"; [ -z "$s" ] || session="$s"
      printf '%s\n' "$h" | grep -q '^Authorization: ' && auth="$(printf '%s\n' "$h" | sed -n 's/^Authorization: //p')"
      shift ;;
    -w|--max-time|-X) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
body="$(cat "$data")"
jq -nc --arg u "$url" --arg s "$session" --arg a "$auth" --argjson b "$body" \
  '{url:$u, session:$s, auth:$a, method:$b.method, body:$b}' >> "$STUB_T/requests.ndjson"
method="$(printf '%s' "$body" | jq -r .method)"
id="$(printf '%s' "$body" | jq -c '.id // null')"
: > "$hdr"
case "$method" in
  initialize)
    [ -n "$NO_SESSION" ] || printf 'Mcp-Session-Id: sess-123\r\n' >> "$hdr"
    reply="$(jq -nc --argjson id "$id" '{jsonrpc:"2.0", id:$id, result:{protocolVersion:"2025-03-26", capabilities:{}}}')"
    code="$INIT_CODE" ;;
  notifications/initialized) : > "$out"; printf '202'; exit 0 ;;
  tools/call)
    p="$(printf '%s' "$body" | jq -r .params.arguments.path)"
    if [ "$p" = "$TOOL_ERROR_PATH" ]; then
      reply="$(jq -nc --argjson id "$id" '{jsonrpc:"2.0", id:$id, result:{isError:true, content:[{type:"text", text:"denied"}]}}')"
    else
      reply="$(jq -nc --argjson id "$id" --arg p "$p" --arg sc "$REPLY_SCOPE" \
        '{jsonrpc:"2.0", id:$id, result:{content:[{type:"text", text:({status:"written", name:"@lib", scope:$sc, path:$p} | tojson)}]}}')"
    fi
    code=200 ;;
esac
if [ -n "$SSE" ]; then printf 'event: message\ndata: %s\n\n' "$reply" > "$out"; else printf '%s\n' "$reply" > "$out"; fi
printf '%s' "$code"
EOF
  chmod +x "$T/stubs/curl"
  export STUB_T="$T"
}

inst() { run --separate-stderr sh "$SCRIPT" "$@"; }

reqs() { jq -sr "$1" "$T/requests.ndjson"; }

# --- Happy path

@test "writes every lib file to the private @lib under arb/ over MCP" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs 'map(.method) | join(",")')" = "initialize,notifications/initialized,tools/call,tools/call" ]
  [ "$(reqs '[.[] | select(.method=="tools/call") | .body.params.name] | unique | join(",")')" = workflow_write_file ]
  [ "$(reqs '[.[] | select(.method=="tools/call") | .body.params.arguments.path] | join(",")')" = "arb/a.sh,arb/preamble.md" ]
  [ "$(reqs '[.[] | select(.method=="tools/call") | .body.params.arguments.name] | unique | join(",")')" = "@lib" ]
}

@test "the scope is always explicitly private" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$(reqs '[.[] | select(.method=="tools/call") | .body.params.arguments.scope] | unique | join(",")')" = private ]
}

@test "file content is sent byte for byte" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  jq -sj '.[] | select(.body.params.arguments.path=="arb/preamble.md") | .body.params.arguments.content' \
    "$T/requests.ndjson" > "$T/sent"
  cmp "$T/sent" "$L/preamble.md"
}

@test "requests go to <base>/mcp and carry the session id after initialize" {
  inst --base-url http://127.0.0.1:8080/ --lib-dir "$L"
  [ "$(reqs 'map(.url) | unique | join(",")')" = "http://127.0.0.1:8080/mcp" ]
  [ "$(reqs '.[0].session')" = "" ]
  [ "$(reqs '.[1:] | map(.session) | unique | join(",")')" = sess-123 ]
}

@test "ARBITRON_TOKEN is sent as a bearer header and never on the command line" {
  ARBITRON_TOKEN=tok-secret-value inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs 'map(.auth) | unique | join(",")')" = "Bearer tok-secret-value" ]
  ! grep -q tok-secret-value "$T/curl.argv"
  [[ "$output$stderr" != *tok-secret-value* ]]
}

@test "without a token no Authorization header is sent" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$(reqs 'map(.auth) | unique | join(",")')" = "" ]
}

@test "an event-stream response is parsed" {
  SSE=1 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
}

@test "reports each file written" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [[ "$output" == *"wrote @lib/arb/a.sh (private)"* ]]
  [[ "$output" == *"wrote @lib/arb/preamble.md (private)"* ]]
}

@test "the default lib dir is scripts/arb/lib and every file there is listed" {
  inst --base-url http://127.0.0.1:8080 --dry-run
  [ "$status" -eq 0 ]
  for f in "$(dirname "$SCRIPT")"/lib/*; do
    [[ "$output" == *"@lib/arb/$(basename "$f") (private)"* ]]
  done
}

# --- Dry run

@test "--dry-run lists the files and makes no request" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
  [[ "$output" == *"would write @lib/arb/a.sh (private)"* ]]
  [ ! -e "$T/requests.ndjson" ]
}

@test "--dry-run needs no curl" {
  rm "$T/stubs/curl"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
}

# --- Errors

@test "a tool error stops the install and names the file" {
  TOOL_ERROR_PATH=arb/a.sh inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *arb/a.sh* ]]
  [ "$(reqs '[.[] | select(.method=="tools/call")] | length')" = 1 ]
}

@test "a reply that did not write the private scope fails" {
  REPLY_SCOPE=shared inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
}

@test "a non-200 initialize fails" {
  INIT_CODE=401 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(reqs 'length')" = 1 ]
}

@test "no session id fails" {
  NO_SESSION=1 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
}

@test "missing curl fails" {
  rm "$T/stubs/curl"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
}

@test "bad or missing --base-url exits 2" {
  inst --lib-dir "$L"
  [ "$status" -eq 2 ]
  for u in ftp://x 'http://a b' 'http://' 'localhost:8080' '-http://x'; do
    inst --base-url "$u" --lib-dir "$L"
    [ "$status" -eq 2 ]
  done
}

@test "unknown flags exit 2" {
  inst --base-url http://127.0.0.1:8080 --scope shared
  [ "$status" -eq 2 ]
}

@test "an empty lib dir exits 1" {
  mkdir -p "$T/empty"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$T/empty"
  [ "$status" -eq 1 ]
}

@test "an unsafe file name exits 2 before any request" {
  printf 'x\n' > "$L/a b.sh"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 2 ]
  [ ! -e "$T/requests.ndjson" ]
}

@test "subdirectories are refused (the lib is flat)" {
  mkdir -p "$L/sub"; printf 'x\n' > "$L/sub/x.sh"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 2 ]
}
