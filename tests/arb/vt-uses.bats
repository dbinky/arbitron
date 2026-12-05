#!/usr/bin/env bats
# vt-uses.cjs: whether a Vitest root uses the plan's entry point at run time,
# judged by the dashboard's own TypeScript parser (dashboard/node_modules:
# CI installs it before these tests; run `npm ci --prefix dashboard` locally).

setup() {
  T="$(mktemp -d)"
  SCRIPT="$(cd "$BATS_TEST_DIRNAME/../../scripts/arb/lib" && pwd)/vt-uses.cjs"
  DASH="$(cd "$BATS_TEST_DIRNAME/../../dashboard" && pwd)"
  [ -f "$DASH/node_modules/typescript/package.json" ] || { echo "dashboard/node_modules/typescript is missing (npm ci --prefix dashboard)" >&2; return 1; }
}
teardown() { rm -rf "$T"; }

# u <file name> <source> <Name> [qual]: prints "uses reason".
u() {
  printf '%s\n' "$2" > "$T/$1"
  (cd "$DASH" && node "$SCRIPT" "$T/$1" "$3" ${4:+"$4"}) | jq -r '"\(.uses) \(.reason)"'
}

@test "a rendered or called import is a use" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView tasks={[]} />) })" QueueView)" = "true uses" ]
  [ "$(u q.test.ts "import { fetchQueue } from './api'
it('x', async () => { await fetchQueue(1) })" fetchQueue)" = "true uses" ]
  [ "$(u q.test.tsx "import QueueView from './QueueView'
it('x', () => { render(<QueueView/>) })" QueueView)" = "true uses" ]
}

@test "a qualified entry point needs its namespace import and qualifier" {
  [ "$(u q.test.ts "import * as api from './api'
it('x', () => { api.fetchQueue() })" fetchQueue api)" = "true uses" ]
  [ "$(u q.test.ts "import * as api from './api'
import * as other from './other'
it('x', () => { other.fetchQueue() })" fetchQueue api)" = "false no_use" ]
  [ "$(u q.test.tsx "import * as views from './views'
it('x', () => { render(<views.QueueView />) })" QueueView views)" = "true uses" ]
}

@test "types are never uses: interface and union method signatures, type arguments, assertions" {
  [ "$(u q.test.ts "import { QueueView } from './QueueView'
export interface Routes { QueueView(): void }
export type R = { a: 1 } | { QueueView(): void }
it('x', () => { expectTypeOf <QueueView>().toBeObject(); const v = (<QueueView>value); const a: Array<QueueView> = [] })" QueueView)" = "false no_use" ]
}

@test "JSX only counts in a .tsx file; a .ts file does not parse it as an element" {
  out="$(u q.test.ts "import { QueueView } from './QueueView'
it('x', () => { const v = <QueueView>value })" QueueView)"
  [ "$out" = "false no_use" ]
}

@test "comments, strings and templates are not uses" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
// QueueView()
/* <QueueView /> */
it('x', () => { const s = 'QueueView()'; const t = \`<QueueView />\` })" QueueView)" = "false no_use" ]
}

@test "a type-only import, or none, binds nothing" {
  [ "$(u q.test.tsx "import type { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_imported" ]
  [ "$(u q.test.tsx "import { type QueueView } from './QueueView'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_imported" ]
  [ "$(u q.test.tsx "it('x', () => { render(<QueueView />) })" QueueView)" = "false not_imported" ]
}

@test "a local declaration of the name shadows the import" {
  for d in "function QueueView() { return null }" "const QueueView = () => null" "const { QueueView } = mods" \
           "class QueueView {}" "it('x', (QueueView) => { QueueView() })"; do
    [ "$(u q.test.tsx "import { QueueView } from './QueueView'
$d
it('y', () => { render(<QueueView />) })" QueueView)" = "false shadowed" ] || { echo "$d" >&3; false; }
  done
}

@test "a mocked entry module is not a use; mocking another module is fine" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
vi.mock('./QueueView', () => ({ QueueView: () => null }))
it('x', () => { render(<QueueView />) })" QueueView)" = "false mocked" ]
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
vi.mock('./api')
it('x', () => { render(<QueueView />) })" QueueView)" = "true uses" ]
}

@test "a file that does not parse is no use" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView />) " QueueView)" = "false parse_error" ]
}

@test "without the dashboard's TypeScript it fails, printing nothing" {
  printf 'x\n' > "$T/q.test.ts"
  run sh -c "cd '$T' && node '$SCRIPT' '$T/q.test.ts' QueueView"
  [ "$status" -eq 2 ]
  [ -z "$output" ] || [[ "$output" == *"no typescript"* ]]
}
