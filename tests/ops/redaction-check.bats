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
  # A neutral committer identity for every repo a test builds, as config (not
  # GIT_AUTHOR_* env), so a test's own -c user.* still wins. CI runners have no
  # global identity.
  export GIT_CONFIG_GLOBAL="$BATS_TEST_TMPDIR/gitconfig"
  printf '[user]\n\tname = Test\n\temail = test@example.org\n' > "$GIT_CONFIG_GLOBAL"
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

@test "explicit placeholders as key values are not secrets" {
  scan_text '"apiKey": "PROVIDER_API_KEY" and secret: MY_SERVICE_CLIENT_SECRET'
  [ "$status" -eq 0 ]
  scan_text 'token: {{teams_webhook_token_var}} password: <your-password> key=${ARB_KEY_VALUE_HERE}'
  [ "$status" -eq 0 ]
}

@test "an upper-case value that is not a named placeholder is a secret" {
  scan_text 'token=ABCDEFGH_IJKLMNOPQ'
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
}

@test "a quoted password containing a parenthesis is a secret" {
  scan_text 'password: "hunter(22x"'
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
}

@test "a quoted passphrase with spaces is judged on its whole value" {
  scan_text 'password: "the long horse battery"'
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
  scan_text "secret = 'a b c d e f g h i j k'"
  [ "$status" -eq 1 ]
}

@test "an escaped quote does not end a quoted value" {
  scan_text 'password: "a\"long horse battery"'
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
}

@test "flags a short password" {
  scan_text 'password: hunter22'
  [ "$status" -eq 1 ]
  [[ "$output" == *": secret"* ]]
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

@test "flags compressed and letter-only IPv6, allows ::1" {
  scan_text "bound to ::ffff:a00:1 here"
  [ "$status" -eq 1 ]
  scan_text "addr dead:beef::cafe end"
  [ "$status" -eq 1 ]
  scan_text "listen on [::1]:9090"
  [ "$status" -eq 0 ]
  scan_text "prefix fe80:: on the link"
  [ "$status" -eq 1 ]
  scan_text "peer ::2 answered"
  [ "$status" -eq 1 ]
  scan_text "peer ::abcd answered"
  [ "$status" -eq 1 ]
}

@test "does not flag a three-part version as an IP" {
  scan_text "Go 1.25.5 and node 22.4.1"
  [ "$status" -eq 0 ]
}

@test "flags LAN hostnames, in prose and in URLs" {
  scan_text "ssh to buildbox.local or nas.lan"
  [ "$status" -eq 1 ]
  [[ "$output" == *": hostname"* ]]
  scan_text "open http://nas.local:8080/api/v1/health"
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

# --- file names ---------------------------------------------------------------

@test "a sensitive file name is flagged and never printed" {
  git init -q "$W"
  mkdir -p "$W/acmesecretproj"
  printf 'clean\nat 10.2.2.2\n' > "$W/acmesecretproj/notes.md"
  run "$SCRIPT" --files "$W/acmesecretproj/notes.md"
  [ "$status" -eq 1 ]
  [[ "$output" != *"cmesecretproj"* ]]
  [[ "$output" == *"file#1:0: denylist"* ]]
  [[ "$output" == *"file#1:2: ip"* ]]
}

@test "an absolute path to the file is not scanned as part of its name" {
  case "$HOME" in /home/*|/Users/*) ;; *) skip "HOME is not a home-path shape" ;; esac
  R2="$(mktemp -d "$HOME/.redaction-check-test.XXXXXX")"
  mkdir -p "$R2/docs"
  git init -q "$R2"
  echo clean > "$R2/docs/a.md"
  run "$SCRIPT" --files "$R2/docs/a.md"
  rm -rf "$R2"
  [ "$status" -eq 0 ]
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
  [[ "$output" == *"docs/state/STATUS.md@"*":3: ip"* ]]
  [[ "$output" != *"STATUS.md@"*":1:"* ]]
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
  [[ "$output" == *"src/a.go@"*":1: ip"* ]]
}

@test "--diff ignores deleted files" {
  git_repo
  git -C "$R" rm -q docs/state/STATUS.md
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "drop"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 0 ]
}

@test "--diff scans an added line that starts with ++" {
  git_repo
  printf 'old line 10.0.0.9\n++ 172.16.9.9\n' > "$R/docs/state/STATUS.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "plus"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/STATUS.md@"*":2: ip"* ]]
}

@test "--diff refuses binary book changes" {
  git_repo
  printf 'a\0b\0c' > "$R/docs/state/blob.bin"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "bin"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/blob.bin@"*":0: binary"* ]]
}

@test "--diff flags a move out of the books and a move into them" {
  git_repo
  git -C "$R" mv docs/state/STATUS.md src/STATUS.md
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "move out"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 0 ]   # a removal from the books publishes nothing new
  git -C "$R" mv src/a.go docs/state/a.go
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m "move in"
  echo "10.4.4.4" >> "$R/docs/state/a.go"; git -C "$R" commit -qam "ip" --author "t <t@t>" -c user.email=t@t 2>/dev/null || git -C "$R" -c user.email=t@t -c user.name=t commit -qam ip
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/a.go@"*": ip"* ]]
}

@test "--diff with --head scans another ref without checking it out" {
  git_repo
  echo "new 10.5.5.5" >> "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "x"
  git -C "$R" checkout -q main
  cd "$R"
  run "$SCRIPT" --diff main --head feat
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/STATUS.md@"*":2: ip"* ]]
}

@test "--diff fails when git cannot diff (no merge base)" {
  git_repo
  git -C "$R" checkout -q --orphan lonely
  git -C "$R" -c user.email=t@t -c user.name=t commit -q -m orphan
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 2 ]
}

@test "--diff catches content added in one commit and removed in the next" {
  git_repo
  echo "leak 10.6.6.6" >> "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "add"
  printf 'old line 10.0.0.9\n' > "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "remove"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/state/STATUS.md@"*":2: ip"* ]]
}

@test "--diff reports a sensitive or odd path by an opaque id" {
  git_repo
  printf 'at 10.7.7.7\n' > "$R/docs/state/acmesecretproj \"q\".md"
  printf 'at 10.8.8.8\n' > "$R/docs/state/tab$(printf '\t')name.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "odd names"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" != *"cmesecretproj"* ]]
  [[ "$output" != *"tab"* ]]
  [ "$(grep -c '^file#[0-9]*@[0-9a-f]*:1: ip' <<<"$output")" -eq 2 ]
}

@test "--diff refuses a binary file whose name holds a newline" {
  git_repo
  printf 'a\0b' > "$R/docs/state/bin
ary.bin"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "odd binary"
  cd "$R"
  run "$SCRIPT" --diff main
  [ "$status" -eq 1 ]
  [[ "$output" == *"file#"*": binary"* ]]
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

# --- merges and published history ---------------------------------------------

@test "--diff scans a merge only for lines new against every parent" {
  git_repo
  git -C "$R" checkout -q -b side
  echo "side note 10.9.9.9" >> "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "side"
  git -C "$R" update-ref refs/remotes/origin/side side      # already published
  git -C "$R" checkout -q -b work main
  echo "work clean" > "$R/docs/state/WORK.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "work"
  git -C "$R" -c user.email=t@t -c user.name=t merge -q --no-edit side
  cd "$R"
  # The merge brings in side's (published) line; scanning from side's tip,
  # only the merge itself and "work" are new, and neither adds a finding.
  run "$SCRIPT" --diff side --head work
  [ "$status" -eq 0 ]
}

@test "--diff still flags a line a merge resolution adds itself" {
  git_repo
  git -C "$R" checkout -q -b side
  echo "side" > "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "side"
  git -C "$R" checkout -q -b work main
  echo "work" > "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "work"
  git -C "$R" -c user.email=t@t -c user.name=t merge -q side >/dev/null 2>&1 || true
  echo "resolved at 10.7.7.7" > "$R/docs/state/STATUS.md"
  git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "merge side"
  cd "$R"
  run "$SCRIPT" --diff side --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"STATUS.md@"*": ip"* ]]
}

@test "--published skips commits reachable from a given published commit" {
  git_repo
  git -C "$R" checkout -q -b old
  git -C "$R" commit -q --allow-empty -m "published long ago: AcmeSecretProj"
  git -C "$R" checkout -q -b work main
  git -C "$R" -c user.email=t@t -c user.name=t merge -q --no-edit old
  echo ok >> "$R/docs/state/STATUS.md"
  git -C "$R" -c user.email=t@t -c user.name=t commit -qam "clean"
  cd "$R"
  run "$SCRIPT" --diff main --head work
  [ "$status" -eq 1 ]                                  # by default every commit counts
  run "$SCRIPT" --published "$(git rev-parse old)" --diff main --head work
  [ "$status" -eq 0 ]
}

@test "--published still scans commits not reachable from it" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" commit -q --allow-empty -m "new: AcmeSecretProj"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
}

@test "a remote-tracking ref alone is not proof of publication" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" commit -q --allow-empty -m "new: AcmeSecretProj"
  git -C "$R" update-ref refs/remotes/origin/work work
  cd "$R"
  run "$SCRIPT" --diff main --head work
  [ "$status" -eq 1 ]
}

@test "skipping is never inherited from the environment" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" commit -q --allow-empty -m "new: AcmeSecretProj"
  cd "$R"
  skip_published=1 published="$(git rev-parse work)" run "$SCRIPT" --diff main --head work
  [ "$status" -eq 1 ]
}

@test "--published rejects something that is not a commit" {
  git_repo
  cd "$R"
  run "$SCRIPT" --published nope --diff main
  [ "$status" -eq 2 ]
}

@test "a combined hunk header's trailing text does not move line numbers" {
  git_repo
  git -C "$R" checkout -q -b side
  printf 'a\nb\n' > "$R/docs/state/X.md"; git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "side"
  git -C "$R" checkout -q -b work main
  printf 'c\nd\n' > "$R/docs/state/X.md"; git -C "$R" add -A
  git -C "$R" -c user.email=t@t -c user.name=t commit -qm "work"
  git -C "$R" -c user.email=t@t -c user.name=t merge -q side >/dev/null 2>&1 || true
  printf 'line one\nline two at 10.7.7.7\n' > "$R/docs/state/X.md"
  git -C "$R" add -A; git -C "$R" -c user.email=t@t -c user.name=t commit -qm "merge"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse side)" --diff side --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"X.md@"*":2: ip"* ]]
}

@test "--history scans every commit reachable from head, minus --published" {
  git_repo
  git -C "$R" commit -q --allow-empty -m "AcmeSecretProj in old history"
  git -C "$R" commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --history --head feat
  [ "$status" -eq 1 ]
  run "$SCRIPT" --history --published "$(git rev-parse feat~0)" --head feat
  [ "$status" -eq 0 ]
  run "$SCRIPT" --history --published "$(git rev-parse feat~2)" --head feat
  [ "$status" -eq 1 ]
}

@test "a commit's author name is scanned; its address is not" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email=owner@example.org -c user.name="AcmeSecretProj Bot" commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"denylist"* ]]
}

@test "an ordinary author email is not a finding" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email=someone@realmail.org -c user.name="Some One" commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 0 ]
}

@test "replacement refs do not change what is scanned" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email=t@t -c user.name=t commit -q --allow-empty -m "AcmeSecretProj"
  bad="$(git -C "$R" rev-parse HEAD)"
  git -C "$R" -c user.email=t@t -c user.name=t commit -q --allow-empty -m "clean decoy"
  git -C "$R" replace "$bad" HEAD
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head "$bad"
  [ "$status" -eq 1 ]
}

@test "--object scans a tag's tagger and message" {
  git_repo
  git -C "$R" -c user.email=t@t -c user.name="AcmeSecretProj" tag -a v1 -m "fine" main
  cd "$R"
  run "$SCRIPT" --object "$(git rev-parse v1)"
  [ "$status" -eq 1 ]
  git -C "$R" -c user.email=a@realmail.org -c user.name="Owner" tag -a v2 -m "fine" main
  run "$SCRIPT" --object "$(git rev-parse v2)"
  [ "$status" -eq 0 ]
}

@test "a denylisted word inside an author's address is not a finding" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email=me@acmesecretproj.com -c user.name="Owner" commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 0 ]
}

@test "a merged tag's message inside a merge commit is scanned in full" {
  git_repo
  cd "$R"
  tree="$(git rev-parse main^{tree})"; parent="$(git rev-parse main)"
  obj="$(printf 'tree %s\nparent %s\nauthor Owner <a@realmail.org> 1700000000 +0000\ncommitter Owner <a@realmail.org> 1700000000 +0000\nmergetag object %s\n type commit\n tag v1\n tagger Owner <a@realmail.org> 1700000000 +0000\n \n Release notes for <AcmeSecretProj>\n\nmerge v1\n' "$tree" "$parent" "$parent" | git hash-object -t commit -w --stdin)"
  git update-ref refs/heads/work "$obj"
  run "$SCRIPT" --published "$parent" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"denylist"* ]]
}

@test "only a commit's own author and committer lines are identities" {
  git_repo
  cd "$R"
  tree="$(git rev-parse main^{tree})"; parent="$(git rev-parse main)"
  obj="$(printf 'tree %s\nparent %s\nauthor Owner <a@realmail.org> 1700000000 +0000\ncommitter Owner <a@realmail.org> 1700000000 +0000\ntagger X <AcmeSecretProj> 1700000000 +0000\nauthor Y <AcmeSecretProj> 1700000000 +0000\n\nmsg\n' "$tree" "$parent" | git hash-object -t commit -w --stdin --literally)"
  git update-ref refs/heads/work "$obj"
  run "$SCRIPT" --published "$parent" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"denylist"* ]]
}

@test "a diff driver's text conversion does not hide content" {
  git_repo
  git -C "$R" checkout -q -b work
  printf 'AcmeSecretProj\n' > "$R/docs/state/X.md"
  printf '*.md diff=hide\n' > "$R/.gitattributes"
  git -C "$R" add -A; git -C "$R" -c user.email=t@t -c user.name=t commit -qm "x"
  git -C "$R" config diff.hide.textconv "sed d"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
}

@test "an identity field that is not an address is scanned in full" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email=AcmeSecretProj -c user.name=Owner commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"denylist"* ]]
}

@test "a URL in an identity field is scanned, not exempt as an address" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email='https://u:p@hooks.slack.com/services/T000/B000/XXXX' -c user.name=Owner commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
}

@test "a credential shaped like an address in an identity is still a secret" {
  git_repo
  git -C "$R" checkout -q -b work
  git -C "$R" -c user.email="ghp_$(printf 'a%.0s' {1..36})@example.org" -c user.name=Owner commit -q --allow-empty -m "clean"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"secret"* ]]
}

@test "a binary book file with a long text header is refused as binary" {
  git_repo
  git -C "$R" checkout -q -b work
  { for i in $(seq 1 2000); do echo "header line $i"; done; printf 'tail\000\001\002\n'; } > "$R/docs/state/blob.md"
  git -C "$R" add -A; git -C "$R" -c user.email=t@t -c user.name=t commit -qm "blob"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"binary"* ]]
}

@test "invalid UTF-8 in a book file is refused as binary" {
  git_repo
  git -C "$R" checkout -q -b work
  printf 'ok\n\377\376 bytes\n' > "$R/docs/state/bad.md"
  git -C "$R" add -A; git -C "$R" -c user.email=t@t -c user.name=t commit -qm "bad"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [[ "$output" == *"binary"* ]]
}

@test "encoded surrogates and code points above U+10FFFF are not valid UTF-8" {
  git_repo
  git -C "$R" checkout -q -b work
  printf 'a\n\355\240\200 surrogate\n' > "$R/docs/state/s.md"
  printf 'b\n\364\220\200\200 too high\n' > "$R/docs/state/h.md"
  git -C "$R" add -A; git -C "$R" -c user.email=t@t -c user.name=t commit -qm "odd"
  cd "$R"
  run "$SCRIPT" --published "$(git rev-parse main)" --diff main --head work
  [ "$status" -eq 1 ]
  [ "$(grep -c binary <<< "$output")" -eq 2 ]
}
