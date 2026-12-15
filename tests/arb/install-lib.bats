#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

REPO_ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"

# The stub curl plays the server's REST @lib file route. It records every
# request as one JSON line in $T/requests.ndjson: {url, method, auth,
# contentType, body} where body names a copy of the uploaded bytes in $T. Only
# */api/v1/workflows/@lib/files/* is routed; anything else is a 404 envelope.
# Knobs: WRITE_CODE (HTTP status of a write, default 200), FAIL_PATH/FAIL_CODE
# (that path is refused with that status and an error envelope), REPLY_SCOPE
# (scope echoed back, default the query's), REPLY_RAW (verbatim reply body),
# CURL_EXIT (curl fails like an unreachable host: prints 000, exits non-zero).
setup() {
  arb_setup
  isolate_path
  SCRIPT="$(cd "$BATS_TEST_DIRNAME/../../scripts/arb" && pwd)/install-lib.sh"
  L="$T/lib"
  mkdir -p "$L"
  printf '#!/bin/sh\necho a\n' > "$L/a.sh"
  printf '# Preamble\n\nText with "quotes" and a\ttab.\n' > "$L/preamble.md"
  export WRITE_CODE=200 FAIL_PATH="" FAIL_CODE=403 REPLY_SCOPE="" REPLY_RAW="" CURL_EXIT=""
  unset ARBITRON_TOKEN
  cat > "$T/stubs/curl" <<'EOF'
#!/bin/sh
out=""; data=""; url=""; auth=""; ctype=""; method=""
printf '%s\n' "$*" >> "$STUB_T/curl.argv"
if [ -n "$CURL_EXIT" ]; then printf '000'; exit "$CURL_EXIT"; fi
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -X) method="$2"; shift ;;
    --data-binary) data="${2#@}"; shift ;;
    -H)
      h="$2"
      case "$h" in @*) h="$(cat "${h#@}")" ;; esac
      a="$(printf '%s\n' "$h" | sed -n 's/^Authorization: //p')"; [ -z "$a" ] || auth="$a"
      c="$(printf '%s\n' "$h" | sed -n 's/^Content-Type: //p')"; [ -z "$c" ] || ctype="$c"
      shift ;;
    -w|-D|--max-time|--proto|--max-redirs|--noproxy) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
n=0; [ -f "$STUB_T/requests.ndjson" ] && n="$(wc -l < "$STUB_T/requests.ndjson" | tr -d ' ')"
cp "$data" "$STUB_T/body.$n"
jq -nc --arg u "$url" --arg m "$method" --arg a "$auth" --arg c "$ctype" --arg b "body.$n" \
  '{url:$u, method:$m, auth:$a, contentType:$c, body:$b}' >> "$STUB_T/requests.ndjson"
case "$url" in
  */api/v1/workflows/@lib/files/*) ;;
  *) printf '{"error":"not found","code":"NOT_FOUND"}\n' > "$out"; printf '404'; exit 0 ;;
esac
rest="${url#*/api/v1/workflows/@lib/files/}"
path="${rest%%\?*}"
query=""; case "$rest" in *\?*) query="${rest#*\?}" ;; esac
scope="$(printf '%s' "$query" | sed -n 's/^scope=//p')"
if [ -n "$REPLY_RAW" ]; then printf '%s\n' "$REPLY_RAW" > "$out"; printf '%s' "$WRITE_CODE"; exit 0; fi
if [ -n "$FAIL_PATH" ] && [ "$path" = "$FAIL_PATH" ]; then
  printf '{"error":"private library write denied","code":"FORBIDDEN"}\n' > "$out"; printf '%s' "$FAIL_CODE"; exit 0
fi
jq -nc --arg sc "${REPLY_SCOPE:-$scope}" --arg p "$path" '{status:"written", name:"@lib", scope:$sc, path:$p}' > "$out"
printf '%s' "$WRITE_CODE"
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

@test "writes every lib file to the private @lib under arb/ over REST" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs 'map(.method) | join(",")')" = "PUT,PUT" ]
  [ "$(reqs 'map(.url) | join(",")')" = "http://127.0.0.1:8080/api/v1/workflows/@lib/files/arb/a.sh?scope=private,http://127.0.0.1:8080/api/v1/workflows/@lib/files/arb/preamble.md?scope=private" ]
}

@test "the scope is always explicitly private" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs '[.[] | .url | test("\\?scope=private$")] | unique | map(tostring) | join(",")')" = true ]
}

@test "file content is sent byte for byte as a raw body" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  b="$(reqs '.[] | select(.url | test("/arb/preamble\\.md\\?")) | .body')"
  cmp "$T/$b" "$L/preamble.md"
  b="$(reqs '.[] | select(.url | test("/arb/a\\.sh\\?")) | .body')"
  cmp "$T/$b" "$L/a.sh"
  [ "$(reqs 'map(.contentType) | unique | join(",")')" = "application/octet-stream" ]
}

@test "requests go to <base>/api/v1/workflows/@lib/files and never to the MCP endpoint" {
  inst --base-url http://127.0.0.1:8080/ --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs '[.[] | .url | startswith("http://127.0.0.1:8080/api/v1/workflows/@lib/files/arb/")] | all')" = true ]
  ! grep -q '/mcp' "$T/curl.argv" || false
  ! grep -qE 'initialize|tools/call|Mcp-Session-Id' "$T"/body.* || false
}

@test "ARBITRON_TOKEN is sent as a bearer header and never on the command line" {
  ARBITRON_TOKEN=sk-test-SYNTHETIC-0001 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(reqs 'map(.auth) | unique | join(",")')" = "Bearer sk-test-SYNTHETIC-0001" ]
  ! grep -q sk-test-SYNTHETIC-0001 "$T/curl.argv" || false
  [[ "$output$stderr" != *sk-test-SYNTHETIC-0001* ]]
}

@test "without a token no Authorization header is sent" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$(reqs 'map(.auth) | unique | join(",")')" = "" ]
}

@test "reports each file written" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [[ "$output" == *"wrote @lib/arb/a.sh (private)"* ]]
  [[ "$output" == *"wrote @lib/arb/preamble.md (private)"* ]]
  [[ "$output" == *"installed 2 file(s) into the private @lib/arb/ at http://127.0.0.1:8080"* ]]
}

@test "the default lib dir is scripts/arb/lib and every file there is listed" {
  inst --base-url http://127.0.0.1:8080 --dry-run
  [ "$status" -eq 0 ]
  for f in "$(dirname "$SCRIPT")"/lib/*; do
    [[ "$output" == *"@lib/arb/$(basename "$f") (private)"* ]]
  done
}

# --- Dry run

@test "--dry-run lists the files with their REST target and makes no request" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
  [[ "$output" == *"would write @lib/arb/a.sh (private) via PUT http://127.0.0.1:8080/api/v1/workflows/@lib/files/arb/a.sh?scope=private"* ]]
  [[ "$output" == *"dry run: 2 file(s), nothing sent"* ]]
  [ ! -e "$T/requests.ndjson" ]
  [ ! -e "$T/curl.argv" ]
}

@test "--dry-run needs no curl" {
  rm "$T/stubs/curl"
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L" --dry-run
  [ "$status" -eq 0 ]
}

# --- Errors

@test "a refused write stops the install and names the file and the server's message" {
  FAIL_PATH=arb/a.sh FAIL_CODE=403 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"write of arb/a.sh failed: HTTP 403: private library write denied"* ]]
  [ "$(reqs 'length')" = 1 ]
}

@test "a reply that did not write the private scope fails" {
  REPLY_SCOPE=shared inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(reqs 'length')" = 1 ]
}

@test "a 200 reply that is not a written confirmation fails" {
  for raw in '{"status":"ok"}' 'not json' '[]' '{"status":"written","path":"arb/other.sh"}'; do
    rm -f "$T/requests.ndjson"
    REPLY_RAW="$raw" inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
    [ "$status" -eq 1 ] || { echo "accepted: $raw"; return 1; }
    [[ "$stderr" == *"write of arb/a.sh failed: HTTP 200"* ]]
  done
}

@test "a redirect is never followed and fails the write" {
  WRITE_CODE=302 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"write of arb/a.sh failed: HTTP 302"* ]]
  [ "$(reqs 'length')" = 1 ]
  ! grep -qE '(^| )(-L|--location)( |$)' "$T/curl.argv" || false
}

@test "an unreachable server fails with HTTP 000" {
  CURL_EXIT=7 inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"write of arb/a.sh failed: HTTP 000"* ]]
  [ "$(wc -l < "$T/curl.argv")" -eq 1 ]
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

@test "no shell script in the repository posts to the MCP endpoint" {
  run grep -rlE '(/mcp([^a-z_/]|$)|tools/call|notifications/initialized|Mcp-Session-Id)' \
    --include='*.sh' --include='*.bash' "$REPO_ROOT/scripts" "$REPO_ROOT/deploy" "$REPO_ROOT/test"
  [ "$status" -eq 1 ] || { echo "MCP posting found in: $output"; return 1; }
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
  WRITE_CODE=500 inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:8080/api/v1" ]
  FAIL_PATH=arb/preamble.md inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
  [ "$status" -eq 1 ]
  [ "$(cat "$T/trusted/api-url")" = "http://127.0.0.1:8080/api/v1" ]
  CURL_EXIT=28 inst --base-url http://127.0.0.1:9090 --lib-dir "$L"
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

@test "REST requests never read a curlrc, follow redirects or run unbounded; an api-url install also uses no proxy and http only" {
  inst --base-url http://127.0.0.1:8080 --lib-dir "$L"
  [ "$status" -eq 0 ]
  [ "$(wc -l < "$T/curl.argv")" -eq 2 ]
  while IFS= read -r a; do
    [[ "$a" == "-q "* ]]
    [[ "$a" == *"--noproxy * "* ]]
    [[ "$a" == *"--proto =http "* ]]
    [[ "$a" == *"--max-redirs 0 "* ]]
    [[ "$a" == *"--max-time 60 "* ]]
    [[ "$a" == *"-X PUT "* ]]
  done < "$T/curl.argv"
  : > "$T/curl.argv"
  inst --base-url https://arb.example --lib-dir "$L"
  [ "$status" -eq 0 ]
  while IFS= read -r a; do
    [[ "$a" == "-q "* ]]
    [[ "$a" == *"--proto =http,https "* ]]
    [[ "$a" == *"--max-redirs 0 "* ]]
    [[ "$a" == *"--max-time 60 "* ]]
    [[ "$a" != *"--noproxy"* ]]
    [[ "$a" == *" https://arb.example/api/v1/workflows/@lib/files/arb/"*"?scope=private" ]]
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
