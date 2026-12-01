#!/usr/bin/env bats
# Tests for scripts/ops/redaction-check.sh, the gate every published piece of
# the orchestrator's books passes (design §11). Credential-shaped fixtures are
# assembled at run time so this file never holds a real-looking secret.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh"
  DENY="$BATS_TEST_TMPDIR/deny"
  printf '# private names, one per line\nAcmeSecretProj\nJane Roe\n\n' > "$DENY"
  export ARB_REDACT_DENYLIST="$DENY"
  W="$BATS_TEST_TMPDIR/w"
  mkdir -p "$W"
}

scan_text() { # scan_text <text>: scan one file holding <text>
  printf '%s\n' "$1" > "$W/doc.md"
  run "$SCRIPT" --files "$W/doc.md"
}

# --- clean input -------------------------------------------------------------

@test "clean prose passes" {
  scan_text "The orchestrator dispatched ARB-fix on branch arb/fix-restart."
  [ "$status" -eq 0 ]
  [[ "$output" == *"clean"* ]]
}

@test "allowed addresses, paths and emails pass" {
  scan_text "health on 127.0.0.1:9090 and 0.0.0.0; doc range 192.0.2.10; see ~/.arbitron/maintenance and /home/arbitron/.arbitron; mail noreply@anthropic.com or someone@example.com; https://example.com/webhook"
  [ "$status" -eq 0 ]
}

# --- each category flags ---------------------------------------------------

@test "flags a private key block" {
  scan_text "-----BEGIN OPENSSH PRIV""ATE KEY-----"
  [ "$status" -eq 1 ]
  [[ "$output" == *"doc.md:1: secret"* ]]
}

@test "flags provider tokens" {
  for tok in "gh""p_$(printf 'a%.0s' {1..36})" "sk-""ant-$(printf 'b%.0s' {1..30})" "AK""IA$(printf 'C%.0s' {1..16})" "lr""_$(printf 'd%.0s' {1..24})"; do
    scan_text "token here: $tok"
    [ "$status" -eq 1 ]
    [[ "$output" == *": secret"* ]]
  done
}

@test "flags a key assignment" {
  scan_text "api_key = \"$(printf 'Z9%.0s' {1..12})\""
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
}

@test "an env var name as a key value is not a secret" {
  scan_text '"apiKey": "PROVIDER_API_KEY" and token=SOME_LONG_ENV_NAME_X'
  [ "$status" -eq 0 ]
}

@test "a function call assigned to a key is not a secret" {
  scan_text "token = hex.EncodeToString(buf)"
  [ "$status" -eq 0 ]
}

@test "a URL path segment named root is not a home path" {
  scan_text 'toMatch(/\/api\/v1\/instances\/root-1\/ws/) and /root-cause'
  [ "$status" -eq 0 ]
}

@test "flags webhook URLs" {
  scan_text "alerts go to https://prod-01.westus.logic.azure.com/workflows/abc/triggers"
  [ "$status" -eq 1 ]
  [[ "$output" == *": webhook"* ]]
}

@test "flags private IPv4 and link-local IPv6" {
  scan_text "server at 192.168.1.23"
  [ "$status" -eq 1 ]
  [[ "$output" == *": ip"* ]]
  scan_text "resolves to fe80::1c2b:3aff:fe4d:5e6f first"
  [ "$status" -eq 1 ]
  [[ "$output" == *": ip"* ]]
}

@test "does not flag a three-part version as an IP" {
  scan_text "Go 1.25.5 and node 22.4.1"
  [ "$status" -eq 0 ]
}

@test "flags LAN hostnames" {
  scan_text "ssh to buildbox.local or nas.lan"
  [ "$status" -eq 1 ]
  [[ "$output" == *": hostname"* ]]
}

@test "flags home paths on Linux, macOS and Windows" {
  for p in "/home/alice/Repos" "/Users/alice/Repos" 'C:\Users\alice\x' "/root/.ssh"; do
    scan_text "see $p"
    [ "$status" -eq 1 ]
    [[ "$output" == *": home-path"* ]]
  done
}

@test "flags a person's email address" {
  scan_text "ping alice@corp.example.net"
  [ "$status" -eq 0 ]
  scan_text "ping alice@somecorp.io"
  [ "$status" -eq 1 ]
  [[ "$output" == *": email"* ]]
}

@test "flags denylisted names case-insensitively, as whole words" {
  scan_text "Notes on acmesecretproj-phase runs"
  [ "$status" -eq 1 ]
  [[ "$output" == *": denylist"* ]]
  scan_text "asked jane   roe"   # spacing does not hide a name
  [ "$status" -eq 1 ]
  scan_text "asked JANE ROE today"
  [ "$status" -eq 1 ]
  scan_text "NotAcmeSecretProjects is fine"
  [ "$status" -eq 0 ]
}

# --- output never repeats what it found ---------------------------------------

@test "output never echoes the matched text" {
  scan_text "AcmeSecretProj at 192.168.1.23 key gh""p_$(printf 'q%.0s' {1..36})"
  [ "$status" -eq 1 ]
  [[ "$output" != *"AcmeSecretProj"* ]]
  [[ "$output" != *"192.168"* ]]
  [[ "$output" != *"qqqq"* ]]
  [[ "$output" == *"doc.md:1: denylist"* ]]
  [[ "$output" == *"doc.md:1: ip"* ]]
  [[ "$output" == *"doc.md:1: secret"* ]]
}

# --- denylist handling ----------------------------------------------------

@test "missing denylist warns, and fails with --require-denylist" {
  export ARB_REDACT_DENYLIST="$BATS_TEST_TMPDIR/nope"
  scan_text "clean"
  [ "$status" -eq 0 ]
  [[ "$output" == *"no denylist"* ]]
  run "$SCRIPT" --require-denylist --files "$W/doc.md"
  [ "$status" -eq 2 ]
}

@test "--denylist overrides the environment" {
  printf 'Zorblax\n' > "$BATS_TEST_TMPDIR/d2"
  scan_text "Zorblax was here"
  [ "$status" -eq 0 ]
  run "$SCRIPT" --denylist "$BATS_TEST_TMPDIR/d2" --files "$W/doc.md"
  [ "$status" -eq 1 ]
}

# --- stdin mode --------------------------------------------------------------

@test "--stdin scans piped text under a label" {
  run bash -c "printf 'clean line\nserver 10.0.0.7\n' | '$SCRIPT' --stdin pr-body"
  [ "$status" -eq 1 ]
  [[ "$output" == *"pr-body:2: ip"* ]]
}

# --- diff mode -----------------------------------------------------------

git_repo() {
  R="$BATS_TEST_TMPDIR/repo"
  git init -q -b main "$R"
  mkdir -p "$R/docs/state" "$R/src"
  echo "old line 10.0.0.9" > "$R/docs/state/STATUS.md"   # pre-existing: not the PR's
  echo "x" > "$R/src/a.go"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m base
  git -C "$R" checkout -q -b feat
}

@test "--diff scans only added lines in book paths, with their new line numbers" {
  git_repo
  printf 'old line 10.0.0.9\nnew clean\nnew 172.16.4.4\n' > "$R/docs/state/STATUS.md"
  echo "fixture 10.1.1.1" > "$R/src/a.go"   # outside the book paths
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "update"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/STATUS.md:3: ip"* ]]
  [[ "$output" != *"STATUS.md:1"* ]]
  [[ "$output" != *"a.go"* ]]
}

@test "--diff also scans commit messages" {
  git_repo
  echo "fine" >> "$R/docs/state/STATUS.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "notes from AcmeSecretProj"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"commit:"*": denylist"* ]]
}

@test "--diff with explicit paths widens the scope" {
  git_repo
  echo "fixture 10.1.1.1" > "$R/src/a.go"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "code"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 0 ]
  run "$SCRIPT" --diff main -- src
  [ "$status" -eq 1 ]
  [[ "$output" == *"src/a.go:1: ip"* ]]
}

@test "--diff ignores deleted files" {
  git_repo
  git -C "$R" rm -q docs/state/STATUS.md
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "drop"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 0 ]
}

# --- usage errors ---------------------------------------------------------------

@test "no mode is a usage error" {
  run "$SCRIPT"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage"* ]]
}

@test "unreadable file is an error, not a pass" {
  run "$SCRIPT" --files "$W/missing.md"
  [ "$status" -eq 2 ]
}
