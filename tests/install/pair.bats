#!/usr/bin/env bats
#
# Phase 4 task 7: the per-user install places the arb CLI beside the arbitron
# server. Both artifacts are downloaded and verified against one SHA256SUMS
# before either is placed; a failure keeps the old pair and skips the restart.

load test_helper

setup() {
  install_setup_sandbox
  install_isolate_path
  export ARBITRON_HEALTH_RETRIES=1 ARBITRON_HEALTH_SLEEP=0
  export ARBITRON_PORT=8080 ARBITRON_LLM_ACCESS=subscription
  export ARBITRON_SKIP_PERMS=no ARBITRON_DATA_DIR="$HOME/.arbitron/data"
  export ARBITRON_INSTALL_OPENCODE=no ARBITRON_SKIP_CLAUDE_LOGIN=1
  export ARBITRON_UNAME_S=Linux ARBITRON_UNAME_M=x86_64 USER=tester
  export TMPDIR="$TEST_SANDBOX/tmp"; mkdir -p "$TMPDIR"
  export REL="$TEST_SANDBOX/release"
  unset PAIR_FAIL ARBITRON_VERIFY_SIGNATURE
  ARBITRON_INSTALL_LIB_ONLY=1 source "$INSTALL_SH"
}

teardown() {
  install_teardown_sandbox
}

# _pair_release <version> <os> <arch>: a fake release with distinct server and
# CLI bytes and one SHA256SUMS listing both (hashed with install.sh's own tool).
_pair_release() {
  local v="$1" os="$2" arch="$3" s c
  s="arbitron_${v}_${os}_${arch}"; c="arb_${v}_${os}_${arch}"
  rm -rf "$REL"; mkdir -p "$REL"
  printf 'SERVER-%s' "$v" > "$REL/$s"
  printf 'CLI-%s' "$v" > "$REL/$c"
  {
    printf '%s  %s\n' "$(sha256_tool < "$REL/$s")" "$s"
    printf '%s  %s\n' "$(sha256_tool < "$REL/$c")" "$c"
  } > "$REL/SHA256SUMS"
}

# _pair_curl: serves $REL/<basename of URL> to -o, exactly like a release; an
# unknown name (or the one named by $PAIR_FAIL) exits 22 like `curl -f` on 404.
# The loopback health probe answers 200.
_pair_curl() {
  install_fake curl '
    for a in "$@"; do prev="$last"; last="$a"; if [ "$prev" = "-o" ]; then dest="$a"; fi; done
    case "$last" in http://127.0.0.1:*) echo 200; exit 0 ;; esac
    name="${last##*/}"
    if [ -n "${PAIR_FAIL:-}" ] && [ "$name" = "$PAIR_FAIL" ]; then exit 22; fi
    [ -f "$REL/$name" ] || exit 22
    cp "$REL/$name" "$dest"
  '
}

# _old_pair: an installed pair from the previous release.
_old_pair() {
  mkdir -p "$(layout_bin)"
  printf 'OLD-SERVER' > "$(layout_bin)/arbitron"
  printf 'OLD-CLI' > "$(layout_bin)/arb"
  chmod 0755 "$(layout_bin)/arbitron" "$(layout_bin)/arb"
}

_no_debris() {
  [ -z "$(find "$(layout_bin)" -maxdepth 1 -name '.arbitron-stage.*' 2>/dev/null)" ] || { echo "staging dir left behind"; return 1; }
  [ -z "$(find "$TMPDIR" -maxdepth 1 -name 'arbitron-bin.*' 2>/dev/null)" ] || { echo "temp dir left behind"; return 1; }
}

@test "arb_artifact_name builds arb_<version>_<os>_<arch>" {
  run arb_artifact_name 1.2.3 linux arm64
  [ "$status" -eq 0 ]
  [ "$output" = "arb_1.2.3_linux_arm64" ]
}

@test "download_binary installs both verified binaries on every platform from the exact release URLs" {
  export ARBITRON_VERSION=1.2.3
  _pair_curl
  for row in "Darwin arm64 darwin arm64" "Darwin x86_64 darwin amd64" "Linux x86_64 linux amd64" "Linux aarch64 linux arm64"; do
    IFS=' ' read -r uname_s uname_m os arch <<<"$row"
    export ARBITRON_UNAME_S="$uname_s" ARBITRON_UNAME_M="$uname_m"
    _pair_release 1.2.3 "$os" "$arch"
    rm -rf "$(layout_bin)"; : > "$MOCK_LOG"
    run download_binary
    [ "$status" -eq 0 ] || { echo "$row: $output"; return 1; }
    [ "$(cat "$(layout_bin)/arbitron")" = "SERVER-1.2.3" ]
    [ "$(cat "$(layout_bin)/arb")" = "CLI-1.2.3" ]
    [ "$(file_mode "$(layout_bin)/arbitron")" = 755 ]
    [ "$(file_mode "$(layout_bin)/arb")" = 755 ]
    base="https://github.com/${ARBITRON_REPO}/releases/download/v1.2.3"
    mock_log_has "-o "
    grep -qE "^curl .* ${base}/arbitron_1\.2\.3_${os}_${arch}\$" "$MOCK_LOG"
    grep -qE "^curl .* ${base}/arb_1\.2\.3_${os}_${arch}\$" "$MOCK_LOG"
    # SHA256SUMS is fetched once for the pair.
    [ "$(grep -cE "^curl .* ${base}/SHA256SUMS\$" "$MOCK_LOG")" -eq 1 ]
    [[ "$output" == *"installed arb at $(layout_bin)/arb"* ]]
  done
}

@test "download_binary leaves no staging or temp directory behind" {
  export ARBITRON_VERSION=1.2.3
  _pair_release 1.2.3 linux amd64
  _pair_curl
  download_binary
  _no_debris
  export PAIR_FAIL=arb_1.2.3_linux_amd64
  run download_binary
  [ "$status" -ne 0 ]
  _no_debris
}

@test "a release whose SHA256SUMS lacks arb installs neither binary" {
  export ARBITRON_VERSION=1.2.3
  _pair_release 1.2.3 linux amd64
  grep -v '  arb_' "$REL/SHA256SUMS" > "$REL/SHA256SUMS.new"; mv "$REL/SHA256SUMS.new" "$REL/SHA256SUMS"
  _pair_curl
  run download_binary
  [ "$status" -ne 0 ]
  [[ "$output" == *"no checksum for arb_1.2.3_linux_amd64"* ]]
  [ ! -e "$(layout_bin)/arbitron" ]
  [ ! -e "$(layout_bin)/arb" ]
  _no_debris
}

@test "upgrade keeps the old pair and does not restart when either artifact fails" {
  export ARBITRON_VERSION=2.0.0
  install_mock recording-fake systemctl loginctl
  _pair_curl
  for failure in arb-download arb-tampered server-tampered signature-required; do
    _pair_release 2.0.0 linux amd64
    _old_pair
    : > "$MOCK_LOG"
    unset PAIR_FAIL ARBITRON_VERIFY_SIGNATURE
    case "$failure" in
      arb-download)       export PAIR_FAIL=arb_2.0.0_linux_amd64 ;;
      arb-tampered)       printf 'X' >> "$REL/arb_2.0.0_linux_amd64" ;;
      server-tampered)    printf 'X' >> "$REL/arbitron_2.0.0_linux_amd64" ;;
      signature-required) export ARBITRON_VERIFY_SIGNATURE=1 ;;   # cosign is not on the isolated PATH
    esac
    run run_upgrade
    [ "$status" -ne 0 ] || { echo "$failure: upgrade succeeded"; return 1; }
    [[ "$output" == *"the existing install is unchanged"* ]]
    [ "$(cat "$(layout_bin)/arbitron")" = "OLD-SERVER" ] || { echo "$failure: server replaced"; return 1; }
    [ "$(cat "$(layout_bin)/arb")" = "OLD-CLI" ] || { echo "$failure: arb replaced"; return 1; }
    ! grep -q "systemctl --user restart" "$MOCK_LOG" || false
    _no_debris
  done
}

@test "upgrade replaces both binaries before it restarts the service" {
  export ARBITRON_VERSION=2.0.0
  install_mock recording-fake loginctl
  install_fake systemctl '
    if [ "$*" = "--user restart arbitron" ]; then
      [ "$(cat "$HOME/.arbitron/bin/arbitron")" = SERVER-2.0.0 ] || exit 71
      [ "$(cat "$HOME/.arbitron/bin/arb")" = CLI-2.0.0 ] || exit 71
      echo restart-saw-verified-pair >> "$MOCK_LOG"
    fi
  '
  _pair_release 2.0.0 linux amd64
  _pair_curl
  _old_pair
  mkdir -p "$(arbitron_home)"
  printf 'server:\n  host: "127.0.0.1"\n  port: 8080\n' > "$(layout_config)"
  : > "$MOCK_LOG"
  run run_upgrade
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  [ "$(cat "$(layout_bin)/arbitron")" = "SERVER-2.0.0" ]
  [ "$(cat "$(layout_bin)/arb")" = "CLI-2.0.0" ]
  arb_dl="$(grep -nE '^curl .*/arb_2\.0\.0_linux_amd64$' "$MOCK_LOG" | cut -d: -f1)"
  restart="$(grep -n 'systemctl --user restart arbitron' "$MOCK_LOG" | cut -d: -f1)"
  [ -n "$arb_dl" ] && [ -n "$restart" ] && [ "$restart" -gt "$arb_dl" ]
  grep -qx restart-saw-verified-pair "$MOCK_LOG"
  [[ "$output" == *"CLI:"*"$(layout_bin)/arb"* ]]
}

@test "run_fresh installs both binaries and the summary names the CLI" {
  export ARBITRON_VERSION=1.0.0
  install_mock recording-fake brew npm git gh systemctl loginctl
  install_fake node 'echo v20.0.0'
  install_fake claude 'echo 1.2.3'
  _pair_release 1.0.0 linux amd64
  _pair_curl
  run run_fresh
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  [ "$(cat "$(layout_bin)/arbitron")" = "SERVER-1.0.0" ]
  [ "$(cat "$(layout_bin)/arb")" = "CLI-1.0.0" ]
  [[ "$output" == *"CLI:       $(layout_bin)/arb  (export ARB_SERVER=http://127.0.0.1:8080)"* ]]
}

# Fail only the named placement operation; all other calls use the real
# sandbox coreutils. The marker proves refusal was at this operation, not fetch.
_fail_placement() {
  local cmd="$1"
  export REAL_PLACE_CMD="$TEST_SANDBOX/coreutils/$cmd"
  install_fake "$cmd" '
    last="${!#}"
    fail=no
    case "$PLACE_SITE" in
      bindir-mkdir) [ "$last" != "$HOME/.arbitron/bin" ] || fail=yes ;;
      stage-mkdir) case "$last" in */.arbitron-stage.*) fail=yes ;; esac ;;
      stage-server-mv) case "$last" in */.arbitron-stage.*/arbitron) fail=yes ;; esac ;;
      stage-cli-mv) case "$last" in */.arbitron-stage.*/arb) fail=yes ;; esac ;;
      chmod) case "$*" in *"/.arbitron-stage."*) fail=yes ;; esac ;;
      cli-mv) [ "$last" != "$HOME/.arbitron/bin/arb" ] || fail=yes ;;
      server-mv) [ "$last" != "$HOME/.arbitron/bin/arbitron" ] || fail=yes ;;
    esac
    if [ "$fail" = yes ]; then echo "placement-failed:$PLACE_SITE" >&2; exit 73; fi
    exec "$REAL_PLACE_CMD" "$@"
  '
}

@test "local placement failures propagate directly and through run_upgrade without success or restart" {
  export ARBITRON_VERSION=2.0.0
  _pair_release 2.0.0 linux amd64
  _pair_curl
  install_mock recording-fake systemctl loginctl
  for entry in download_binary run_upgrade; do
    for site in bindir-mkdir stage-mkdir stage-server-mv stage-cli-mv chmod cli-mv server-mv; do
      _old_pair
      export PLACE_SITE="$site"
      case "$site" in
        *mkdir) cmd=mkdir ;;
        *mv) cmd=mv ;;
        chmod) cmd=chmod ;;
      esac
      _fail_placement "$cmd"
      hash -r
      : > "$MOCK_LOG"
      run "$entry"
      "$TEST_SANDBOX/coreutils/rm" -f "$MOCK_BIN/$cmd"
      hash -r
      expected_status=1
      [ "$entry" != "download_binary" ] || expected_status=2
      [ "$status" -eq "$expected_status" ] || { echo "$entry/$site status=$status: $output"; return 1; }
      [[ "$output" == *"placement-failed:$site"* ]] || { echo "$entry/$site not reached: $output"; return 1; }
      [[ "$output" != *"installed arbitron at"* && "$output" != *"installed arb at"* ]]
      [[ "$output" != *"the existing install is unchanged"* ]]
      ! grep -q 'systemctl --user restart' "$MOCK_LOG" || false
      _no_debris
    done
  done
}

@test "pre-arb local upgrades add the CLI or report a partial pair without restart" {
  export ARBITRON_VERSION=2.0.0
  _pair_release 2.0.0 linux amd64
  _pair_curl
  install_mock recording-fake systemctl loginctl
  for scenario in success missing-cli tampered-cli second-placement; do
    _pair_release 2.0.0 linux amd64
    _old_pair
    rm "$(layout_bin)/arb"
    : > "$MOCK_LOG"
    unset PAIR_FAIL
    case "$scenario" in
      missing-cli) export PAIR_FAIL=arb_2.0.0_linux_amd64 ;;
      tampered-cli) printf X >> "$REL/arb_2.0.0_linux_amd64" ;;
      second-placement) export PLACE_SITE=server-mv; _fail_placement mv ;;
    esac
    run run_upgrade
    "$TEST_SANDBOX/coreutils/rm" -f "$MOCK_BIN/mv"
    hash -r
    case "$scenario" in
      success)
        [ "$status" -eq 0 ]
        [ "$(cat "$(layout_bin)/arbitron")" = SERVER-2.0.0 ]
        [ "$(cat "$(layout_bin)/arb")" = CLI-2.0.0 ]
        grep -q 'systemctl --user restart arbitron' "$MOCK_LOG" ;;
      missing-cli|tampered-cli)
        [ "$status" -eq 1 ]
        [ "$(cat "$(layout_bin)/arbitron")" = OLD-SERVER ]
        [ ! -e "$(layout_bin)/arb" ]
        [[ "$output" == *"the existing install is unchanged"* ]]
        ! grep -q 'systemctl --user restart' "$MOCK_LOG" || false ;;
      second-placement)
        [ "$status" -eq 1 ]
        [ "$(cat "$(layout_bin)/arbitron")" = OLD-SERVER ]
        [ "$(cat "$(layout_bin)/arb")" = CLI-2.0.0 ]
        [[ "$output" == *"placement-failed:server-mv"* && "$output" == *"pair may be partial"* ]]
        [[ "$output" != *"the existing install is unchanged"* ]]
        ! grep -q 'systemctl --user restart' "$MOCK_LOG" || false ;;
    esac
    _no_debris
  done
}

@test "run_uninstall removes arb with arbitron" {
  install_mock recording-fake systemctl loginctl
  _old_pair
  mkdir -p "$(arbitron_home)"
  printf 'server:\n  port: 8080\n' > "$(layout_config)"
  ARBITRON_REMOVE_DATA=no run run_uninstall
  [ "$status" -eq 0 ]
  [ ! -e "$(layout_bin)/arbitron" ]
  [ ! -e "$(layout_bin)/arb" ]
}
