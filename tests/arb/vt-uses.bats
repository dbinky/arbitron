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

# A dashboard of its own: production modules the roots import, and the
# repository's dependencies.
mkdash() {
  mkdir -p "$T/d/src/views" "$T/d/src/fixtures"
  ln -s "$DASH/node_modules" "$T/d/node_modules"
  printf 'export function QueueView() { return null }\n' > "$T/d/src/QueueView.tsx"
  printf 'export async function fetchQueue(n?: number) { return n }\nexport const other = 1\n' > "$T/d/src/api.ts"
  printf 'export function fetchOther() { return 2 }\n' > "$T/d/src/other.ts"
  printf 'function Board() { return null }\nexport default Board\n' > "$T/d/src/Board.tsx"
  printf 'export { QueueView } from "../QueueView"\n' > "$T/d/src/views/index.ts"
  printf 'export function QueueView() { return 1 }\n' > "$T/d/src/fixtures/fake.tsx"
  printf 'export type QueueView = { a: 1 }\n' > "$T/d/src/typesOnly.ts"
}

# u <file name> <source> <Name> [qual]: prints "uses reason". UMOD, when
# set, is passed as --module.
u() {
  [ -d "$T/d" ] || mkdash
  printf '%s\n' "$2" > "$T/d/src/$1"
  (cd "$T/d" && node "$SCRIPT" "src/$1" "$3" ${4:+"$4"} ${UMOD:+--module "$UMOD"}) | jq -r '"\(.uses) \(.reason)"'
}

@test "a rendered or called import is a use" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
it('x', () => { render(<QueueView tasks={[]} />) })" QueueView)" = "true uses" ]
  [ "$(u q.test.ts "import { fetchQueue } from './api'
it('x', async () => { await fetchQueue(1) })" fetchQueue)" = "true uses" ]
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

@test "an alias of another export never binds the entry point; a default import never does" {
  [ "$(u q.test.ts "import { other as fetchQueue } from './api'
it('x', () => { fetchQueue() })" fetchQueue)" = "false not_imported" ]
  [ "$(u q.test.tsx "import QueueView from './QueueView'
it('x', () => { render(<QueueView/>) })" QueueView)" = "false not_exported" ]
}

@test "a default import counts when the module's default export is the declaration of that name" {
  [ "$(u q.test.tsx "import Board from './Board'
it('x', () => { render(<Board />) })" Board)" = "true uses" ]
  printf 'export default function Board() { return 1 }\n' > "$T/d/src/Board.tsx"
  [ "$(u q.test.tsx "import Board from './Board'
it('x', () => { render(<Board />) })" Board)" = "true uses" ]
  printf 'function Other() { return 1 }\nexport default Other\nexport function Board() { return 2 }\n' > "$T/d/src/Board.tsx"
  [ "$(u q.test.tsx "import Board from './Board'
it('x', () => { render(<Board />) })" Board)" = "false not_exported" ]
}

@test "two production modules declaring the name: ambiguous, unless the plan names the module" {
  mkdash
  printf 'export function fetchQueue() { return 3 }\n' > "$T/d/src/other.ts"
  [ "$(u q.test.ts "import { fetchQueue } from './api'
it('x', () => { fetchQueue() })" fetchQueue)" = "false ambiguous_entry" ]
  [ "$(UMOD=src/api.ts u q.test.ts "import { fetchQueue } from './api'
it('x', () => { fetchQueue() })" fetchQueue)" = "true uses" ]
  [ "$(UMOD=src/api.ts u q.test.ts "import { fetchQueue } from './other'
it('x', () => { fetchQueue() })" fetchQueue)" = "false not_entry_module" ]
  # A re-export is the same declaration, never a second one.
  rm "$T/d/src/other.ts"
  [ "$(u q.test.tsx "import { QueueView } from './views'
it('x', () => { render(<QueueView />) })" QueueView)" = "true uses" ]
}

@test "imports resolve as Vite does: a file before a directory index; a mock naming the file with its extension is the same module" {
  mkdash
  mkdir -p "$T/d/src/q"
  printf 'export function QueueView() { return 2 }\n' > "$T/d/src/q/index.ts"
  printf 'export { QueueView } from "./QueueView"\n' > "$T/d/src/q.ts"
  rm "$T/d/src/views/index.ts"
  [ "$(u x.test.tsx "import { QueueView } from './q'
it('x', () => { render(<QueueView />) })" QueueView)" = "false ambiguous_entry" ]
  [ "$(UMOD=src/QueueView.tsx u x.test.tsx "import { QueueView } from './q'
it('x', () => { render(<QueueView />) })" QueueView)" = "true uses" ]
  [ "$(UMOD=src/QueueView.tsx u x.test.tsx "import { QueueView } from './QueueView'
vi.mock('./QueueView.tsx')
it('x', () => { render(<QueueView />) })" QueueView)" = "false mocked" ]
}

@test "the module must be a production source file that exports the name" {
  [ "$(u q.test.tsx "import { QueueView } from './fixtures/fake'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_production" ]
  [ "$(u q.test.tsx "import { QueueView } from 'some-package'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_production" ]
  [ "$(u q.test.tsx "import { QueueView } from './missing'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_production" ]
  [ "$(u q.test.tsx "import { QueueView } from './api'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_exported" ]
  [ "$(u q.test.tsx "import { QueueView } from './typesOnly'
it('x', () => { render(<QueueView />) })" QueueView)" = "false not_exported" ]
  [ "$(u q.test.tsx "import { QueueView } from './views'
it('x', () => { render(<QueueView />) })" QueueView)" = "true uses" ]
}

@test "vi.mock(import(...)) of the entry module, or a mock of a path it cannot read, is a mock" {
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
vi.mock(import('./QueueView'), () => ({ QueueView: () => null }))
it('x', () => { render(<QueueView />) })" QueueView)" = "false mocked" ]
  [ "$(u q.test.tsx "import { QueueView } from './QueueView'
const p = './QueueView'
vi.mock(p)
it('x', () => { render(<QueueView />) })" QueueView)" = "false mocked" ]
}
