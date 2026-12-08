#!/usr/bin/env bats
# vt-scan.cjs: flags read through the dashboard's own TypeScript.
# needs dashboard/node_modules (the scripts gate links them).

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  SCRIPT="$ROOT/scripts/arb/lib/vt-scan.cjs"
  DASH="$ROOT/dashboard"
  [ -d "$DASH/node_modules/typescript" ] || { echo "no dashboard/node_modules/typescript" >&2; return 1; }
  T="$(mktemp -d)"; mkdir -p "$T/d/src"; ln -s "$DASH/node_modules" "$T/d/node_modules"
}
teardown() { rm -rf "$T"; }

# sc <name> <source>: the flags for one file, joined by commas ("" when none).
sc() {
  printf '%s\n' "$2" > "$T/d/src/$1"
  printf 'src/%s\n' "$1" > "$T/list"
  (cd "$T/d" && node "$SCRIPT" "$T/list") | jq -r --arg f "src/$1" '(.[$f] // []) | join(",")'
}

@test "suppression directives in any case are flagged; ordinary code is not" {
  [ "$(sc a.test.ts "it('x', () => { expect(1).toBe(1) })")" = "" ]
  [ "$(sc a.test.ts "// @ts-nocheck
it('x', () => {})")" = suppresses ]
  [ "$(sc a.test.ts "// @TS-NOCHECK
it('x', () => {})")" = suppresses ]
  [ "$(sc a.test.ts "/* @Ts-Ignore */ const x: number = 'a'")" = suppresses ]
  [ "$(sc a.test.ts "// @ts-expect-error
const x: number = 'a'")" = suppresses ]
}

@test "fails in any spelling is an expected failure" {
  for src in "it.fails('x', () => {})" "test.fails('x', () => {})" "describe.fails('s', () => {})" \
             "const f = it.fails; f('x', () => {})" "it['fails']('x', () => {})" "const { fails } = it; fails('x', () => {})" \
             "const k = 'fa' + 'ils'; it[k]('x', () => {})" "it.each([1]).fails('x', () => {})"; do
    [ "$(sc a.test.ts "$src")" = expected_fail ] || { echo "$src" >&3; false; }
  done
  [ "$(sc a.test.ts "it('fails when empty', () => { expect(fails).toBe(1) })")" = "" ]
}

@test "toMatchFileSnapshot is flagged" {
  [ "$(sc a.test.ts "it('x', async () => { await expect('a').toMatchFileSnapshot('./expected/q.css') })")" = file_snapshot ]
  [ "$(sc a.test.ts "it('x', () => { expect('a').toMatchSnapshot() })")" = "" ]
}

@test "several files; an unreadable one is flagged unreadable" {
  printf 'it.fails("x", () => {})\n' > "$T/d/src/b.test.ts"
  printf 'export const a = 1\n' > "$T/d/src/a.ts"
  printf 'src/a.ts\nsrc/b.test.ts\nsrc/gone.ts\n' > "$T/list"
  run sh -c "cd '$T/d' && node '$SCRIPT' '$T/list'"
  [ "$status" -eq 0 ]
  [ "$(printf '%s' "$output" | jq -c .)" = '{"src/b.test.ts":["expected_fail"],"src/gone.ts":["unreadable"]}' ]
}

@test "without the dashboard's TypeScript it fails, printing nothing" {
  rm "$T/d/node_modules"; : > "$T/list"
  run sh -c "cd '$T/d' && node '$SCRIPT' '$T/list' 2>/dev/null"
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}

@test "the fails option in an options object is an expected failure" {
  [ "$(sc a.test.ts "it('x', { fails: true }, () => {})")" = expected_fail ]
  [ "$(sc a.test.ts "const fails = true; it('x', { fails }, () => {})")" = expected_fail ]
  [ "$(sc a.test.ts "it('x', { 'fails': true }, () => {})")" = expected_fail ]
}

@test "a cleanup hook named anywhere is flagged cleanup_hooks; setup hooks are not flagged" {
  for src in "it('x', () => { onTestFinished(() => {}) })" "import { onTestFailed as f } from 'vitest'" \
             "const h = { onTestFailed }" "const k = 'onTestFinished'"; do
    [ "$(sc a.test.ts "$src")" = cleanup_hooks ] || { echo "$src" >&3; false; }
  done
  for src in "beforeEach(() => {})" "afterAll(() => {})" "import { beforeAll as b } from 'vitest'"; do
    [ "$(sc a.test.ts "$src")" = "" ] || { echo "$src" >&3; false; }
  done
}

@test "a file that loads fs is flagged fs, however it loads it" {
  for src in "import fs from 'fs'" "import { readFileSync } from 'node:fs'" "import * as p from 'fs/promises'" \
             "export { readFile } from 'node:fs/promises'" "const fs = require('fs')" "const fs = await import('node:fs')" \
             "import fs = require('fs')"; do
    [ "$(sc a.test.ts "$src")" = fs ] || { echo "$src" >&3; false; }
  done
  [ "$(sc a.test.ts "import path from 'node:path'; const f = 'fs'")" = "" ]
}

@test "a file that loads Node's module loader, or requires anything but fs, is flagged native_load" {
  for src in "import { createRequire } from 'node:module'" "import m from 'module'" "const m = await import('node:module')" \
             "import m = require('module')" "const h = require('./readExpected.cjs')" "const h = require(name)" \
             "const m = require('node:module')" "import h = require('./local.cjs')" "import h = require('../x/data.json')"; do
    [ "$(sc a.test.ts "$src")" = native_load ] || { echo "$src: $(sc a.test.ts "$src")" >&3; false; }
  done
  [ "$(sc a.test.ts "const r = createRequire; import x from './x'")" = "" ]
  [ "$(sc a.test.ts "const fs = require('node:fs')")" = fs ]
  [ "$(sc a.test.ts "import fs = require('node:fs')")" = fs ]
}

@test "a file that mentions a name reserved for the gates is flagged reserved" {
  for src in "globalThis.__arbGateHit?.()" "const f = '.arb-vt-hits.jsonl'" "// __arb"; do
    [ "$(sc a.test.ts "$src")" = reserved ] || { echo "$src" >&3; false; }
  done
  [ "$(sc a.test.ts "const arbitron = 1")" = "" ]
}
