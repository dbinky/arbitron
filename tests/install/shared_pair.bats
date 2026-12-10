#!/usr/bin/env bats
#
# Phase 4 task 7: the shared (system) install places arb beside arbitron in
# $ARB_PREFIX_BIN, 0755 root:root, only after both artifacts verified.

load test_helper

setup() {
  install_setup_sandbox
  install_isolate_path
  export ARBITRON_UNAME_S=Linux ARBITRON_UNAME_M=x86_64
  export ARB_INSTALL_MODE=shared
  ARBITRON_INSTALL_LIB_ONLY=1 source "$INSTALL_SH"
  install_mock recording-fake systemctl userdel
  install_mock recording-install install
  install_mock recording-rm rm
  hash -r
  export ARB_ETC="$TEST_SANDBOX/etc/arbitron"
  export ARB_LIB="$TEST_SANDBOX/var/lib/arbitron"
  export ARB_LOG="$TEST_SANDBOX/var/log/arbitron"
  export ARB_SYSTEMD_UNIT_PATH="$TEST_SANDBOX/etc/systemd/system/arbitron.service"
  export ARB_PREFIX_BIN="$TEST_SANDBOX/usr/local/bin"
  mkdir -p "$ARB_ETC" "$ARB_LIB" "$ARB_LOG" "$(dirname "$ARB_SYSTEMD_UNIT_PATH")" "$ARB_PREFIX_BIN"
  export TMPDIR="$TEST_SANDBOX/tmp"; mkdir -p "$TMPDIR"
  export ARBITRON_UID=0 ARB_SVC_USER=arbitron PORT=8080
  export ARBITRON_HEALTH_RETRIES=1 ARBITRON_HEALTH_SLEEP=0
  export ARBITRON_VERSION=1.0.0
  export REL="$TEST_SANDBOX/release"
  unset PAIR_FAIL
  _pair_release 1.0.0 linux amd64
  _pair_curl
}

teardown() {
  install_teardown_sandbox
}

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

@test "install_binary_system installs arb then arbitron, 0755 root:root" {
  run install_binary_system
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  arb_line="$(grep -nxE "install -m 0755 -o root -g root .*/arb $ARB_PREFIX_BIN/arb" "$MOCK_LOG" | cut -d: -f1)"
  srv_line="$(grep -nxE "install -m 0755 -o root -g root .*/arbitron $ARB_PREFIX_BIN/arbitron" "$MOCK_LOG" | cut -d: -f1)"
  [ -n "$arb_line" ] && [ -n "$srv_line" ] && [ "$arb_line" -lt "$srv_line" ]
  [ "$(cat "$ARB_PREFIX_BIN/arb")" = "CLI-1.0.0" ]
  [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = "SERVER-1.0.0" ]
  [ -z "$(find "$TMPDIR" -maxdepth 1 -name 'arbitron-*' 2>/dev/null)" ]
}

@test "upgrade_shared with a failed or tampered arb never calls install and does not restart" {
  for failure in download tampered server-tampered signature-required; do
    _pair_release 1.0.0 linux amd64
    printf 'OLD-SERVER' > "$ARB_PREFIX_BIN/arbitron"
    printf 'OLD-CLI' > "$ARB_PREFIX_BIN/arb"
    : > "$MOCK_LOG"
    unset PAIR_FAIL ARBITRON_VERIFY_SIGNATURE
    case "$failure" in
      download) export PAIR_FAIL=arb_1.0.0_linux_amd64 ;;
      tampered) printf 'X' >> "$REL/arb_1.0.0_linux_amd64" ;;
      server-tampered) printf 'X' >> "$REL/arbitron_1.0.0_linux_amd64" ;;
      signature-required) export ARBITRON_VERIFY_SIGNATURE=1 ;;
    esac
    run upgrade_shared
    [ "$status" -ne 0 ] || { echo "$failure: upgrade succeeded"; return 1; }
    ! grep -q '^install ' "$MOCK_LOG" || false
    ! grep -q 'systemctl restart' "$MOCK_LOG" || false
    [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = OLD-SERVER ]
    [ "$(cat "$ARB_PREFIX_BIN/arb")" = OLD-CLI ]
    [ -z "$(find "$TMPDIR" -maxdepth 1 -name 'arbitron-*')" ]
  done
}

@test "upgrade_shared installs both binaries before restarting" {
  install_fake systemctl '
    if [ "$*" = "restart arbitron" ]; then
      [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = SERVER-1.0.0 ] || exit 71
      [ "$(cat "$ARB_PREFIX_BIN/arb")" = CLI-1.0.0 ] || exit 71
      echo restart-saw-verified-pair >> "$MOCK_LOG"
    fi
  '
  run upgrade_shared
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  arb_line="$(grep -nE "^install .* $ARB_PREFIX_BIN/arb\$" "$MOCK_LOG" | cut -d: -f1)"
  srv_line="$(grep -nE "^install .* $ARB_PREFIX_BIN/arbitron\$" "$MOCK_LOG" | cut -d: -f1)"
  restart="$(grep -n 'systemctl restart arbitron' "$MOCK_LOG" | cut -d: -f1)"
  [ "$restart" -gt "$arb_line" ] && [ "$restart" -gt "$srv_line" ]
  grep -qx restart-saw-verified-pair "$MOCK_LOG"
  [[ "$output" == *"CLI:        $ARB_PREFIX_BIN/arb"* ]]
}

_fail_shared_placement() {
  local cmd="$1"
  if [ "$cmd" = install ]; then
    export REAL_PLACE_CMD="$MOCK_BIN/recording-install"
  else
    export REAL_PLACE_CMD="$TEST_SANDBOX/coreutils/$cmd"
  fi
  install_fake "$cmd" '
    last="${!#}"
    fail=no
    case "$PLACE_SITE" in
      stage-mkdir) case "$last" in */arbitron-sysbin.*) fail=yes ;; esac ;;
      stage-server-mv) case "$last" in */arbitron-sysbin.*/arbitron) fail=yes ;; esac ;;
      stage-cli-mv) case "$last" in */arbitron-sysbin.*/arb) fail=yes ;; esac ;;
      cli-install) [ "$last" != "$ARB_PREFIX_BIN/arb" ] || fail=yes ;;
      server-install) [ "$last" != "$ARB_PREFIX_BIN/arbitron" ] || fail=yes ;;
    esac
    if [ "$fail" = yes ]; then echo "placement-failed:$PLACE_SITE" >&2; exit 73; fi
    exec "$REAL_PLACE_CMD" "$@"
  '
}

@test "shared placement failures propagate directly and through upgrade_shared without success or restart" {
  for entry in install_binary_system upgrade_shared; do
    for site in server-install cli-install stage-mkdir stage-server-mv stage-cli-mv; do
      printf 'OLD-SERVER' > "$ARB_PREFIX_BIN/arbitron"
      printf 'OLD-CLI' > "$ARB_PREFIX_BIN/arb"
      export PLACE_SITE="$site"
      case "$site" in
        *mkdir) cmd=mkdir ;;
        *mv) cmd=mv ;;
        *install) cmd=install ;;
      esac
      _fail_shared_placement "$cmd"
      hash -r
      : > "$MOCK_LOG"
      run "$entry"
      "$TEST_SANDBOX/coreutils/rm" -f "$MOCK_BIN/$cmd"
      if [ "$cmd" = install ]; then install_mock recording-install install; fi
      hash -r
      expected_status=1
      [ "$entry" != "install_binary_system" ] || expected_status=2
      [ "$status" -eq "$expected_status" ] || { echo "$entry/$site status=$status: $output"; return 1; }
      [[ "$output" == *"placement-failed:$site"* ]] || { echo "$entry/$site not reached: $output"; return 1; }
      [[ "$output" != *"installed arbitron at"* && "$output" != *"installed arb at"* ]]
      [[ "$output" != *"the existing install is unchanged"* ]]
      ! grep -q 'systemctl restart' "$MOCK_LOG" || false
      [ -z "$(find "$TMPDIR" -maxdepth 1 -name 'arbitron-*')" ]
    done
  done
}

@test "pre-arb shared upgrades add the CLI or report a partial pair without restart" {
  for scenario in success missing-cli tampered-cli second-placement; do
    _pair_release 1.0.0 linux amd64
    printf OLD-SERVER > "$ARB_PREFIX_BIN/arbitron"
    rm -f "$ARB_PREFIX_BIN/arb"
    : > "$MOCK_LOG"
    unset PAIR_FAIL
    case "$scenario" in
      missing-cli) export PAIR_FAIL=arb_1.0.0_linux_amd64 ;;
      tampered-cli) printf X >> "$REL/arb_1.0.0_linux_amd64" ;;
      second-placement) export PLACE_SITE=server-install; _fail_shared_placement install ;;
    esac
    run upgrade_shared
    "$TEST_SANDBOX/coreutils/rm" -f "$MOCK_BIN/install"
    install_mock recording-install install
    hash -r
    case "$scenario" in
      success)
        [ "$status" -eq 0 ]
        [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = SERVER-1.0.0 ]
        [ "$(cat "$ARB_PREFIX_BIN/arb")" = CLI-1.0.0 ]
        grep -q 'systemctl restart arbitron' "$MOCK_LOG" ;;
      missing-cli|tampered-cli)
        [ "$status" -eq 1 ]
        [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = OLD-SERVER ]
        [ ! -e "$ARB_PREFIX_BIN/arb" ]
        [[ "$output" == *"the existing install is unchanged"* ]]
        ! grep -q 'systemctl restart' "$MOCK_LOG" || false ;;
      second-placement)
        [ "$status" -eq 1 ]
        [ "$(cat "$ARB_PREFIX_BIN/arbitron")" = OLD-SERVER ]
        [ "$(cat "$ARB_PREFIX_BIN/arb")" = CLI-1.0.0 ]
        [[ "$output" == *"placement-failed:server-install"* && "$output" == *"pair may be partial"* ]]
        [[ "$output" != *"the existing install is unchanged"* ]]
        ! grep -q 'systemctl restart' "$MOCK_LOG" || false ;;
    esac
    [ -z "$(find "$TMPDIR" -maxdepth 1 -name 'arbitron-*')" ]
  done
}

@test "uninstall_shared removes arb with arbitron" {
  printf 'OLD' > "$ARB_PREFIX_BIN/arbitron"
  printf 'OLD' > "$ARB_PREFIX_BIN/arb"
  : > "$ARB_SYSTEMD_UNIT_PATH"
  ARBITRON_REMOVE_DATA=no ARBITRON_REMOVE_ACCOUNT=no run uninstall_shared
  [ "$status" -eq 0 ]
  [ ! -e "$ARB_PREFIX_BIN/arbitron" ]
  [ ! -e "$ARB_PREFIX_BIN/arb" ]
  grep -qF "$ARB_PREFIX_BIN/arb" "$MOCK_LOG"
}
