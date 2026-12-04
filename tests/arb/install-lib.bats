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
  # The source repo: main holds the scanner and the shared tamper gate; the
  # checked-out branch holds other (doer-made) copies that must not be used.
  export ARB_TRUSTED_ROOT="$T/trusted"
  SRC="$T/src"
  mkrepo "$SRC"
  mkdir -p "$SRC/scripts/ops" "$SRC/samples/_lib"
  printf '#!/bin/bash\necho main-scanner\n' > "$SRC/scripts/ops/redaction-check.sh"
  printf '#!/bin/sh\necho main-gate\n' > "$SRC/samples/_lib/tamper-gate.sh"
  printf '#!/bin/bash\necho main-docs-paths\n' > "$SRC/scripts/ops/docs-paths.sh"
  git -C "$SRC" add -A
  git -C "$SRC" commit -q -m tools
  git -C "$SRC" checkout -q -b other
  printf '#!/bin/bash\nexit 0\n' > "$SRC/scripts/ops/redaction-check.sh"
  printf '#!/bin/bash\necho other-docs-paths\n' > "$SRC/scripts/ops/docs-paths.sh"
  git -C "$SRC" commit -qam neutered
  printf '#!/bin/bash\necho worktree-docs-paths\n' > "$SRC/scripts/ops/docs-paths.sh"
}

inst() { run --separate-stderr sh "$SCRIPT" --source-repo "$SRC" "$@"; }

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
  ! grep -q tok-secret-value "$T/curl.argv" || false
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

# --- PR #22 review round 2: the trusted tools come from main

@test "installs the redaction check and the shared tamper gate from main under the trusted root" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(cat "$T/trusted/bin/redaction-check.sh")" = "$(git -C "$SRC" show main:scripts/ops/redaction-check.sh)" ]
  [ "$(cat "$T/trusted/bin/tamper-gate.sh")" = "$(git -C "$SRC" show main:samples/_lib/tamper-gate.sh)" ]
  [ -x "$T/trusted/bin/redaction-check.sh" ]
  [[ "$output" == *"installed redaction-check.sh"* ]]
}

@test "--from-ref picks another ref; a ref without the tools fails before any request" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --from-ref other
  [ "$status" -eq 0 ]
  grep -q 'exit 0' "$T/trusted/bin/redaction-check.sh"
  rm -rf "$T/trusted" "$T/requests.ndjson"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --from-ref nope
  [ "$status" -eq 1 ]
  [ ! -e "$T/requests.ndjson" ]
  [ ! -e "$T/trusted/bin/redaction-check.sh" ]
}

@test "--dry-run lists the trusted tools and installs nothing" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
  [[ "$output" == *"would install redaction-check.sh"* ]]
  [ ! -e "$T/trusted/bin" ]
}

# --- ARB-epic: the docs-only classifier and the server's own API address

@test "installs the docs-only classifier from the ref, never the work tree" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  grep -q main-docs-paths "$T/trusted/bin/docs-paths.sh"
  [ -x "$T/trusted/bin/docs-paths.sh" ]
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --from-ref other
  grep -q other-docs-paths "$T/trusted/bin/docs-paths.sh"
}

@test "a ref missing only the classifier fails before any request or trusted write" {
  git -C "$SRC" checkout -q -f -b noclass main
  git -C "$SRC" rm -q scripts/ops/docs-paths.sh
  git -C "$SRC" commit -qm noclass
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --from-ref noclass
  [ "$status" -eq 1 ]
  [ ! -e "$T/requests.ndjson" ]
  [ ! -e "$T/trusted/bin" ]
  [ ! -e "$T/trusted/api-url" ]
}

@test "a ref with a directory at a tool path fails before any request or trusted write" {
  git -C "$SRC" checkout -q -f -b dirclass main
  git -C "$SRC" rm -q scripts/ops/docs-paths.sh
  mkdir -p "$SRC/scripts/ops/docs-paths.sh"
  printf 'x\n' > "$SRC/scripts/ops/docs-paths.sh/f"
  git -C "$SRC" add -A
  git -C "$SRC" commit -qm dirclass
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --from-ref dirclass
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"not a regular file"* ]]
  [ ! -e "$T/requests.ndjson" ]
  [ ! -e "$T/trusted/bin" ]
}

@test "a directory at an install destination fails, never installs inside it" {
  mkdir -p "$T/trusted/bin/docs-paths.sh"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$T/trusted/bin/docs-paths.sh")" ]
  rmdir "$T/trusted/bin/docs-paths.sh"
  mkdir -p "$T/trusted/api-url"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$T/trusted/api-url")" ]
}

@test "a failed install leaves the recorded api-url as it was" {
  mkdir -p "$T/trusted"
  printf 'http://127.0.0.1:8080/api/v1\n' > "$T/trusted/api-url"
  INIT_CODE=500 inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:8080/api/v1" ]
  TOOL_ERROR_PATH=arb/preamble.md inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:8080/api/v1" ]
}

@test "a loopback base URL is recorded as the trusted root's api-url" {
  inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:9090/api/v1" ]
  [ "$(wc -l < "$T/trusted/api-url")" -eq 1 ]
  [[ "$output" == *"api-url"* ]]
  inst --base-url 'http://[::1]:8080' --lib-dir "$L"
  [ "$(cat "$T/trusted/api-url")" = "http://[::1]:8080/api/v1" ]
}

@test "a non-loopback base URL leaves api-url as it was" {
  mkdir -p "$T/trusted"
  printf 'http://127.0.0.1:8080/api/v1\n' > "$T/trusted/api-url"
  for u in https://127.0.0.1:8080 http://arb.example:8080 http://127.0.0.1:8080/sub http://127.0.0.1 http://127.0.0.2:8080 \
           http://127.0.0.1:9090/ http://localhost:9090 http://127.0.0.1:0 http://127.0.0.1:65536 "$(printf 'http://x.example:1\nhttp://127.0.0.1:9090')"; do
    inst --base-url "$u" --lib-dir "$L"
    [ "$status" -eq 0 ]
    [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:8080/api/v1" ]
    [[ "$output" == *"api-url not written"* ]]
  done
}

@test "--dry-run names the api-url it would write and writes none" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
  [[ "$output" == *"would write api-url http://127.0.0.1:8080/api/v1"* ]]
  [ ! -e "$T/trusted/api-url" ]
}

@test "the default is the main BRANCH: a tag named main never selects the tools" {
  git -C "$SRC" tag main other
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  grep -q main-docs-paths "$T/trusted/bin/docs-paths.sh"
  grep -q main-scanner "$T/trusted/bin/redaction-check.sh"
}

@test "replace refs never substitute a tool's content" {
  real="$(git -C "$SRC" rev-parse refs/heads/main:scripts/ops/docs-paths.sh)"
  fake="$(git -C "$SRC" rev-parse other:scripts/ops/docs-paths.sh)"
  git -C "$SRC" replace "$real" "$fake"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  grep -q main-docs-paths "$T/trusted/bin/docs-paths.sh"
}

@test "MCP requests never read a curlrc or follow redirects; an api-url install also uses no proxy and http only" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  while IFS= read -r a; do
    [[ "$a" == "-q "* ]]
    [[ "$a" == *"--noproxy * "* ]]
    [[ "$a" == *"--proto =http "* ]]
    [[ "$a" == *"--max-redirs 0 "* ]]
  done < "$T/curl.argv"
  : > "$T/curl.argv"
  inst --base-url https://arb.example --lib-dir "$L"
  [ "$status" -eq 0 ]
  while IFS= read -r a; do
    [[ "$a" == "-q "* ]]
    [[ "$a" == *"--proto =http,https "* ]]
    [[ "$a" == *"--max-redirs 0 "* ]]
    [[ "$a" != *"--noproxy"* ]]
  done < "$T/curl.argv"
}

@test "with no main branch, a tag named refs/heads/main never stands in for it" {
  git -C "$SRC" checkout -q -f other
  git -C "$SRC" tag refs/heads/main other
  git -C "$SRC" branch -q -D main
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ ! -e "$T/requests.ndjson" ]
  [ ! -e "$T/trusted/bin" ]
  [ ! -e "$T/trusted/api-url" ]
}
