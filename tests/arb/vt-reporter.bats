#!/usr/bin/env bats
# The gates' Vitest config, runner and reporter (vt-config.mjs,
# vt-runner.mjs, vt-reporter.mjs; decision 0033) with the dashboard's own
# Vitest: each case's effective fails option, whether a failure came from the
# case's own body, which passing case ran the probed entry declaration, and
# the run's module graph. Needs dashboard/node_modules (the scripts gate
# links them).

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  DASH="$ROOT/dashboard"
  [ -e "$DASH/node_modules/vitest/vitest.mjs" ] || { echo "no dashboard/node_modules/vitest" >&2; return 1; }
  T="$(mktemp -d)"; mkdir -p "$T/d/src"; ln -s "$DASH/node_modules" "$T/d/node_modules"
  printf '{"name": "t", "private": true, "type": "module"}\n' > "$T/d/package.json"
  cat > "$T/d/vitest.config.ts" <<'S'
import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
export default defineConfig({ plugins: [react()], test: { environment: 'jsdom', setupFiles: ['./src/repo-setup.ts'] } })
S
  printf "(globalThis as any).repoSetupRan = true\n" > "$T/d/src/repo-setup.ts"
  for f in config runner reporter; do cp "$ROOT/scripts/arb/lib/vt-$f.mjs" "$T/d/.arb-vt-$f.mjs"; done
}
teardown() { rm -rf "$T"; }

# vt [env...] -- <files>: the gates' run (CI=1), as gates.sh starts it.
vt() {
  local envs=()
  while [ $# -gt 0 ] && [ "$1" != -- ]; do envs+=("$1"); shift; done
  shift
  (cd "$T/d" && env CI=1 "${envs[@]}" timeout 120 node node_modules/vitest/vitest.mjs run --config ./.arb-vt-config.mjs \
     --reporter=default --reporter=json --reporter=./.arb-vt-reporter.mjs --includeTaskLocation --retry=0 --maxConcurrency=1 \
     --outputFile.json=.arb-vitest.json "$@" > "$T/out.log" 2>&1) && echo 0 > "$T/rc" || echo $? > "$T/rc"
}
cases() { jq -c "[.cases[] | $1]" "$T/d/.arb-vt-tasks.json"; }

@test "fails in every spelling is recorded; a plain case is not" {
  cat > "$T/d/src/a.test.ts" <<'S'
import { it, expect, describe, test } from 'vitest'
describe('outer', () => { describe('inner', () => { it.fails('f1', () => { expect(1).toBe(1) }) }) })
const t = test
t('opt', { fails: true }, () => {})
it('plain', () => {})
describe('sf', { fails: true }, () => { it('in a failing suite', () => { expect(1).toBe(2) }) })
S
  vt -- src/a.test.ts
  [ "$(jq -c '[.cases[] | [(.titles | join(">")), .fails]]' "$T/d/.arb-vt-tasks.json")" = \
    '[["outer>inner>f1",true],["opt",true],["plain",false],["sf>in a failing suite",true]]' ]
  [[ "$(jq -r '.cases[0].file' "$T/d/.arb-vt-tasks.json")" == */src/a.test.ts ]]
}

@test "Vitest inverts a fails case before its JSON report: the report alone says failed for a passing assertion" {
  printf "import { it, expect } from 'vitest'\nit('x', { fails: true }, () => { expect(1).toBe(1) })\n" > "$T/d/src/b.test.ts"
  vt -- src/b.test.ts
  [ "$(jq -r '.testResults[0].assertionResults[0].status' "$T/d/.arb-vitest.json")" = failed ]
  [ "$(jq -r '.cases[0].fails' "$T/d/.arb-vt-tasks.json")" = true ]
}

@test "the record is written even when a file fails to collect" {
  printf "throw new Error('boom')\n" > "$T/d/src/c.test.ts"
  vt -- src/c.test.ts
  [ "$(jq -c '.cases' "$T/d/.arb-vt-tasks.json")" = '[]' ]
  [ "$(jq -r '.v' "$T/d/.arb-vt-tasks.json")" = 4 ]
}

@test "a failure counts as the body's only with a frame inside the case's own callback" {
  cat > "$T/d/src/b.test.ts" <<'S'
import { test, expect, beforeEach, describe } from 'vitest'
const fx = test.extend<{ v: number }>({ v: async ({}, use) => { throw new Error('fixture'); await use(1) } })
test('body', () => {
  expect(1).toBe(2)
})
fx('fixture', ({ v }) => { expect(v).toBe(1) })
describe('hook', () => { beforeEach(() => { throw new Error('hook') }); test('same line', () => { expect(1).toBe(1) }) })
test('awaited', async () => {
  await new Promise((r) => setTimeout(r, 1))
  expect(1).toBe(2)
})
test('passes', () => {})
S
  vt -- src/b.test.ts
  [ "$(cases '[.titles[-1], .state, .body]')" = '[["body","failed",true],["fixture","failed",false],["same line","failed",false],["awaited","failed",true],["passes","passed",null]]' ]
}

@test "a focused test under CI, failed without running, has no record" {
  printf "import { it, expect } from 'vitest'\nit.only('focused', () => { expect(1).toBe(1) })\nit('other', () => {})\n" > "$T/d/src/f.test.ts"
  vt -- src/f.test.ts
  [ "$(jq -r '[.testResults[0].assertionResults[] | select(.title == "focused") | .status] | join(",")' "$T/d/.arb-vitest.json")" = failed ]
  [ "$(cases 'select(.titles[-1] == "focused")')" = '[]' ]
}

@test "the probe records only a passing case that ran the entry declaration in its own lifetime" {
  cat > "$T/d/src/Comp.tsx" <<'S'
export function Comp({ n }: { n: number }) { return <span>{n + 1}</span> }
export const Arrow = (n: number) => n * 2
S
  cat > "$T/d/src/c.test.tsx" <<'S'
import { test, expect, afterAll } from 'vitest'
import { render } from '@testing-library/react'
import { Comp, Arrow } from './Comp'
test('renders', () => { render(<Comp n={1} />); expect((globalThis as any).repoSetupRan).toBe(true) })
test('returns only', () => <Comp n={1} />)
function helper() { return render(<Comp n={5} />) }
test('helper unused', () => { expect(typeof helper).toBe('function'); expect(Arrow(1)).toBe(2) })
afterAll(() => { render(<Comp n={9} />) })
S
  vt ARB_ENTRY=src/Comp.tsx ARB_ENTRY_NAME=Comp -- src/c.test.tsx
  [ "$(cat "$T/rc")" = 0 ]
  [ "$(cases '[.titles[-1], .state, .hit]')" = '[["renders","passed",true],["returns only","passed",false],["helper unused","passed",false]]' ]
  [ "$(jq .probed "$T/d/.arb-vt-tasks.json")" -ge 1 ]
  # An expression-bodied arrow is probed too.
  vt ARB_ENTRY=src/Comp.tsx ARB_ENTRY_NAME=Arrow -- src/c.test.tsx
  [ "$(cases 'select(.hit) | .titles[-1]')" = '["helper unused"]' ]
}

@test "a probe that finds no one top-level function of the name fails the run" {
  printf "export const Comp = 1\nexport function Two() { return 2 }\n" > "$T/d/src/m.ts"
  printf "import { it, expect } from 'vitest'\nimport { Comp } from './m'\nit('x', () => { expect(Comp).toBe(1) })\n" > "$T/d/src/m.test.ts"
  for n in Comp Missing; do
    vt ARB_ENTRY=src/m.ts ARB_ENTRY_NAME=$n -- src/m.test.ts
    [ "$(cat "$T/rc")" != 0 ] || { echo "$n" >&3; false; }
    grep -q 'arb-probe:' "$T/out.log"
  done
}

@test "the module graph records what each module loads, a glob's user, and a raw import" {
  mkdir -p "$T/d/src/expected"; printf 'two\n' > "$T/d/src/expected/a.txt"; printf '.q{}\n' > "$T/d/src/q.css"
  cat > "$T/d/src/g.test.ts" <<'S'
import { test, expect } from 'vitest'
import './q.css'
const exp = import.meta.glob('./expected/*.txt', { eager: true, query: '?raw', import: 'default' })
test('glob', () => { expect(Object.keys(exp).length).toBe(1) })
S
  vt -- src/g.test.ts
  [ "$(jq -c '.globs' "$T/d/.arb-vt-tasks.json")" = '["src/g.test.ts"]' ]
  jq -e '[.edges[] | select(.[0] == "src/g.test.ts") | .[1]] | index("src/q.css") != null and index("src/expected/a.txt") != null' "$T/d/.arb-vt-tasks.json" >/dev/null
}

@test "an afterEach, cleanup or onTestFinished error after a passing body is not the body's" {
  cat > "$T/d/src/t.test.ts" <<'S'
import { test, expect, afterEach, onTestFinished } from 'vitest'
let n = 0
afterEach(() => { n++; if (n === 1) throw new Error('teardown') })
test('after each', () => {
  expect(1).toBe(1)
})
test('cleanup', () => {
  onTestFinished(() => { throw new Error('finished') })
  expect(1).toBe(1)
})
test('body then teardown', () => {
  expect(1).toBe(2)
})
S
  vt -- src/t.test.ts
  [ "$(cases '[.titles[-1], .state, .body, .attempts]')" = '[["after each","failed",false,1],["cleanup","failed",false,1],["body then teardown","failed",true,1]]' ]
}

@test "a case retried by its own retry option records every attempt; a hit counts for the last attempt only" {
  cat > "$T/d/src/Comp.ts" <<'S'
export function comp() { return 1 }
S
  cat > "$T/d/src/r.test.ts" <<'S'
import { test, expect } from 'vitest'
import { comp } from './Comp'
let k = 0
test('retried', { retry: 2 }, () => {
  k++
  if (k === 1) { comp(); throw new Error('first') }
  expect(1).toBe(1)
})
test('once', () => { expect(comp()).toBe(1) })
S
  vt ARB_ENTRY=src/Comp.ts ARB_ENTRY_NAME=comp -- src/r.test.ts
  [ "$(cases '[.titles[-1], .state, .attempts, .hit]')" = '[["retried","passed",2,false],["once","passed",1,true]]' ]
}

@test "a delayed retry after a finished case: the join waits for the run's end, so the failed attempt's hit never counts" {
  cat > "$T/d/src/Comp.ts" <<'S'
export function comp() { return 1 }
S
  cat > "$T/d/src/dr.test.ts" <<'S'
import { test, expect } from 'vitest'
import { comp } from './Comp'
test('smoke', () => { expect(1).toBe(1) })
let k = 0
test('late', { retry: 1 }, async () => {
  k++
  if (k === 1) { comp(); await new Promise((r) => setTimeout(r, 350)); throw new Error('first') }
  expect(1).toBe(1)
})
test('slow', async () => { await new Promise((r) => setTimeout(r, 350)); expect(comp()).toBe(1) })
S
  vt ARB_ENTRY=src/Comp.ts ARB_ENTRY_NAME=comp -- src/dr.test.ts
  [ "$(cases '[.titles[-1], .state, .attempts, .hit]')" = '[["smoke","passed",1,false],["late","passed",2,false],["slow","passed",1,true]]' ]
}

@test "an attempt that failed in an aroundEach hook before the runner saw it still makes the case retried" {
  cat > "$T/d/src/ae.test.ts" <<'S'
import { test, expect, aroundEach } from 'vitest'
let k = 0
aroundEach(async (run) => { k++; if (k === 1) throw new Error('setup'); await run() })
test('a', { retry: 1 }, () => { expect(1).toBe(1) })
S
  vt -- src/ae.test.ts
  [ "$(cases '[.titles[-1], .state, (.attempts >= 2)]')" = '[["a","passed",true]]' ]
}

@test "a sequential case inside a concurrent suite is recorded concurrent" {
  cat > "$T/d/src/cs.test.ts" <<'S'
import { test, describe } from 'vitest'
describe.concurrent('outer', () => { describe('inner', () => { test.sequential('a', async () => {}) }) })
test('b', () => {})
S
  vt -- src/cs.test.ts
  [ "$(cases '[.titles[-1], .concurrent]')" = '[["a",true],["b",false]]' ]
}

@test "an assertion-count failure leaves the body unknown; a failed assertion is the body's" {
  cat > "$T/d/src/ha.test.ts" <<'S'
import { test, expect } from 'vitest'
function check(x: number) { expect(x).toBe(1) }
test('forgot', () => { expect.hasAssertions(); const f = () => check(1); void f })
test('counted', () => { expect.assertions(2); expect.soft(2).toBe(1) })
test('real', () => { expect(2).toBe(1) })
S
  vt -- src/ha.test.ts
  [ "$(cases '[.titles[-1], .state, .body]')" = '[["forgot","failed",null],["counted","failed",null],["real","failed",true]]' ]
}

@test "an unreadable attempt log leaves every case with no attempts" {
  cat > "$T/d/src/u.test.ts" <<'S'
import { test, expect } from 'vitest'
import fs from 'node:fs'
test('a', () => { fs.appendFileSync('.arb-vt-runs.jsonl', 'garbage\n'); expect(1).toBe(1) })
S
  vt -- src/u.test.ts
  [ "$(cases '[.titles[-1], .attempts]')" = '[["a",0]]' ]
}

@test "a concurrent case is recorded as such" {
  cat > "$T/d/src/k.test.ts" <<'S'
import { test, describe } from 'vitest'
test.concurrent('a', async () => {})
describe.concurrent('s', () => { test('b', async () => {}) })
test('c', () => {})
S
  vt -- src/k.test.ts
  [ "$(cases '[.titles[-1], .concurrent]')" = '[["a",true],["b",true],["c",false]]' ]
  # The config's sequence.concurrent sets every case's option too.
  sed -i "s/setupFiles:/sequence: { concurrent: true }, setupFiles:/" "$T/d/vitest.config.ts"
  vt -- src/k.test.ts
  [ "$(cases '.concurrent')" = '[true,true,true]' ]
}

@test "a raw import of a script module is an edge with its query" {
  mkdir -p "$T/d/src/expected"; printf 'export const g = 1\n' > "$T/d/src/expected/gen.ts"
  cat > "$T/d/src/w.test.ts" <<'S'
import { test, expect } from 'vitest'
import gen from './expected/gen.ts?raw'
test('raw', () => { expect(gen).toContain('g = 1') })
S
  vt -- src/w.test.ts
  [ "$(cat "$T/rc")" = 0 ]
  jq -e '[.edges[] | select(.[0] == "src/w.test.ts" and .[1] == "src/expected/gen.ts")] | any(.[2] == "raw")' "$T/d/.arb-vt-tasks.json" >/dev/null
  jq -e 'all(.edges[]; length == 3)' "$T/d/.arb-vt-tasks.json" >/dev/null
}

@test "a computed dynamic import marks its module like a glob; a literal one does not" {
  printf 'export const v = 1\n' > "$T/d/src/m1.ts"
  cat > "$T/d/src/d.test.ts" <<'S'
import { test, expect } from 'vitest'
const name = 'm1'
test('computed', async () => { const m = await import(`./${name}.ts`).catch(() => ({ v: 1 })); expect(m.v).toBe(1) })
S
  cat > "$T/d/src/l.test.ts" <<'S'
import { test, expect } from 'vitest'
test('literal', async () => { const m = await import('./m1'); expect(m.v).toBe(1) })
S
  vt -- src/d.test.ts src/l.test.ts
  [ "$(jq -c '.globs' "$T/d/.arb-vt-tasks.json")" = '["src/d.test.ts"]' ]
}
