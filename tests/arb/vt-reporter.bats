#!/usr/bin/env bats
# vt-reporter.mjs with the dashboard's own Vitest: each case's effective
# fails option, whatever spelling produced it.
# needs dashboard/node_modules (the scripts gate links them).

setup() {
  ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  DASH="$ROOT/dashboard"
  [ -e "$DASH/node_modules/vitest/vitest.mjs" ] || { echo "no dashboard/node_modules/vitest" >&2; return 1; }
  T="$(mktemp -d)"; mkdir -p "$T/d/src"; ln -s "$DASH/node_modules" "$T/d/node_modules"
  cp "$ROOT/scripts/arb/lib/vt-reporter.mjs" "$T/d/.arb-vt-reporter.mjs"
}
teardown() { rm -rf "$T"; }

vt() {
  (cd "$T/d" && timeout 120 node node_modules/vitest/vitest.mjs run --root . --reporter=json \
     --reporter=./.arb-vt-reporter.mjs --outputFile.json=.arb-vitest.json "$@" >/dev/null 2>&1) || true
}

@test "fails in every spelling is recorded; a plain case is not" {
  cat > "$T/d/src/a.test.ts" <<'S'
import { it, expect, describe, test } from 'vitest'
describe('outer', () => { describe('inner', () => { it.fails('f1', () => { expect(1).toBe(1) }) }) })
const t = test
t('opt', { fails: true }, () => {})
it('plain', () => {})
describe('sf', { fails: true }, () => { it('in a failing suite', () => { expect(1).toBe(2) }) })
S
  vt src/a.test.ts
  [ "$(jq -c '[.cases[] | [(.titles | join(">")), .fails]]' "$T/d/.arb-vt-tasks.json")" = \
    '[["outer>inner>f1",true],["opt",true],["plain",false],["sf>in a failing suite",true]]' ]
  [[ "$(jq -r '.cases[0].file' "$T/d/.arb-vt-tasks.json")" == */src/a.test.ts ]]
}

@test "Vitest inverts a fails case before its JSON report: the report alone says failed for a passing assertion" {
  printf "import { it, expect } from 'vitest'\nit('x', { fails: true }, () => { expect(1).toBe(1) })\n" > "$T/d/src/b.test.ts"
  vt src/b.test.ts
  [ "$(jq -r '.testResults[0].assertionResults[0].status' "$T/d/.arb-vitest.json")" = failed ]
  [ "$(jq -r '.cases[0].fails' "$T/d/.arb-vt-tasks.json")" = true ]
}

@test "the record is written even when a file fails to collect" {
  printf "throw new Error('boom')\n" > "$T/d/src/c.test.ts"
  vt src/c.test.ts
  [ "$(jq -c '.cases' "$T/d/.arb-vt-tasks.json")" = '[]' ]
}
