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

# child <exe> <args...>: pid 200 runs <exe> with <args>.
child() {
  ln -sfn "$1" "$P/200/exe"
  printf '%s\0' "$@" > "$P/200/cmdline"
}

ours() { layout_browser_child "$P" 100 200 "$BIN/chrome"; }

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
  ! ours
}

@test "the browser without the automation pipe flag is not" {
  child "$BIN/chrome" --remote-debugging-port=9222 --user-data-dir="$TMP/chromedp-runner123"
  ! ours
}

@test "a profile directory the automation library did not create is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/profile"
  ! ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner12x"
  ! ours
}

@test "a profile directory outside the server's temporary directory is not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="/elsewhere/chromedp-runner123"
  ! ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/x/chromedp-runner123"
  ! ours
}

@test "two profile directories are not" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner1" --user-data-dir=/elsewhere/p
  ! ours
}

@test "without TMPDIR the server's temporary directory is /tmp" {
  printf 'PATH=/usr/bin\0' > "$P/100/environ"
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir=/tmp/chromedp-runner5
  ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner5"
  ! ours
}

@test "the first TMPDIR in the server's environment is the one it uses" {
  printf 'TMPDIR=%s\0TMPDIR=/tmp\0' "$TMP" > "$P/100/environ"
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir=/tmp/chromedp-runner5
  ! ours
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner5"
  ours
}

@test "no layout browser means no child is recognised" {
  child "$BIN/chrome" --remote-debugging-pipe --user-data-dir="$TMP/chromedp-runner123"
  ! layout_browser_child "$P" 100 200 ""
}

@test "an unreadable child is not recognised" {
  rm -f "$P/200/exe" "$P/200/cmdline"
  ! ours
}
