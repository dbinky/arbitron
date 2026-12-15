#!/usr/bin/env bats
# promote-prod.sh, decision 0074: the drain ignores the server's own layout
# browser, and only it. layout_browser_child is checked against a fake proc
# tree: the server (pid 100, TMPDIR in its environment) and one child.

setup() {
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  P="$BATS_TEST_TMPDIR/proc"
  BIN="$BATS_TEST_TMPDIR/bin"
  TMP="$BATS_TEST_TMPDIR/srvtmp"
  mkdir -p "$P/100" "$P/200" "$BIN" "$TMP"
  printf '#!/bin/sh\n' > "$BIN/chrome"; chmod +x "$BIN/chrome"
  printf '#!/bin/sh\n' > "$BIN/other"; chmod +x "$BIN/other"
  printf 'PATH=/usr/bin\0TMPDIR=%s\0HOME=/x\0' "$TMP" > "$P/100/environ"
}

# child <exe> <args...>: pid 200 runs <exe> with <args>, its fds 3 and 4 the
# automation pipes whose other ends the server (pid 100) holds.
child() {
  ln -sfn "$1" "$P/200/exe"
  printf '%s\0' "$@" > "$P/200/cmdline"
  mkdir -p "$P/200/fd" "$P/100/fd"
  ln -sfn 'pipe:[501]' "$P/200/fd/3"; ln -sfn 'pipe:[502]' "$P/200/fd/4"
  ln -sfn 'pipe:[501]' "$P/100/fd/7"; ln -sfn 'pipe:[502]' "$P/100/fd/8"
  # The browser reads commands on 3 and writes on 4; the server, the reverse.
  mkdir -p "$P/200/fdinfo" "$P/100/fdinfo"
  mode 200 3 0; mode 200 4 1; mode 100 7 1; mode 100 8 0
}

# mode <pid> <fd> <0|1|2>: the descriptor's access mode (read, write, both).
mode() { printf 'pos:\t0\nflags:\t0200%s\nmnt_id:\t15\n' "$3" > "$P/$1/fdinfo/$2"; }

ours() { layout_browser_child "$P" 100 200 "$BIN/chrome"; }
not_ours() { run ours; [ "$status" -ne 0 ]; }

@test "the server's layout browser is recognised" {
  child "$BIN/chrome" --headless --user-data-dir="$TMP/chromedp-runner123" --remote-debugging-pipe about:blank
  ours
}

@test "the browser through a link to the same file is recognised" {
  ln -s "$BIN/chrome" "$BIN/chrome-link"
  child "$BIN/chrome-link" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner9"
  ours
}

@test "another executable with the same flags is not" {
  child "$BIN/other" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  not_ours
}

@test "the browser without the automation pipe flag is not" {
  child "$BIN/chrome" --remote-debugging-port=9222 --user-data-dir="$TMP/chromedp-runner123"
  not_ours
}

@test "a profile directory the automation library did not create is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/profile"
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner12x"
  not_ours
}

@test "a profile directory outside the server's temporary directory is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="/elsewhere/chromedp-runner123"
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/x/chromedp-runner123"
  not_ours
}

@test "two profile directories are not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner1" --user-data-dir=/elsewhere/p
  not_ours
}

@test "without TMPDIR the server's temporary directory is /tmp" {
  printf 'PATH=/usr/bin\0' > "$P/100/environ"
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir=/tmp/chromedp-runner5
  ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner5"
  not_ours
}

@test "the first TMPDIR in the server's environment is the one it uses" {
  printf 'TMPDIR=%s\0TMPDIR=/tmp\0' "$TMP" > "$P/100/environ"
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir=/tmp/chromedp-runner5
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner5"
  ours
}

@test "no layout browser means no child is recognised" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  run layout_browser_child "$P" 100 200 ""
  [ "$status" -ne 0 ]
}

@test "an unreadable child is not recognised" {
  rm -f "$P/200/exe" "$P/200/cmdline"
  not_ours
}

@test "a browser whose automation pipes the server does not hold is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  rm "$P/100/fd/8"
  not_ours
  ln -sfn 'pipe:[502]' "$P/100/fd/8"; ln -sfn 'pipe:[777]' "$P/200/fd/3"
  not_ours
  ln -sfn 'socket:[501]' "$P/200/fd/3"; ln -sfn 'socket:[501]' "$P/100/fd/7"
  not_ours
  rm "$P/200/fd/3"
  not_ours
  ln -sfn 'pipe:[501]' "$P/200/fd/3"; ln -sfn 'pipe:[501]' "$P/100/fd/7"
  ours
}

@test "flags after the option terminator are not flags" {
  child "$BIN/chrome" --user-data-dir="$TMP/chromedp-runner123" -- --remote-debugging-pipe
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe -- --user-data-dir="$TMP/chromedp-runner123"
  not_ours
}

@test "a browser whose two pipes are one, or run the wrong way, is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  ln -sfn 'pipe:[501]' "$P/200/fd/4"; mode 200 4 1
  ln -sfn 'pipe:[501]' "$P/100/fd/9"; mode 100 9 0 # the server holds both ends of that one pipe
  not_ours
  rm "$P/100/fd/9" "$P/100/fdinfo/9"
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  mode 200 3 1
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  mode 100 7 0
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  rm "$P/200/fdinfo/4"
  not_ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  ours
}
