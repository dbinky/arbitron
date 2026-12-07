// vt-config.mjs: the Vitest config the gates run the dashboard with
// (decision 0033). Copied into the snapshot's dashboard/ as
// .arb-vt-config.mjs after the snapshot is written, beside
// .arb-vt-runner.mjs and .arb-vt-reporter.mjs, so HEAD's tree cannot replace
// any of them. It loads the repository's own config, found as Vitest finds
// it (vitest.config.* before vite.config.*, each in Vitest's extension
// order), evaluates it as Vitest would for `vitest run`, and adds:
//
//   arb-graph  every module edge the run resolves ([importer, id, query],
//              the id without its query, the query without its "?") and
//              every module whose source calls import.meta.glob or imports a
//              computed specifier (import(`...${x}`), import(x)), kept in
//              this (main) process for the reporter;
//   arb-probe  with ARB_ENTRY (a dashboard-relative module path) and
//              ARB_ENTRY_NAME set: a call to the runner's recorder at the
//              start of the body of the one top-level declaration of that
//              name in that module (a function declaration, or a const
//              arrow function or function expression). None, or more than
//              one, fails the run. No newline is inserted, so line numbers
//              hold. Hits go to .arb-vt-hits.jsonl in the working directory;
//   the runner (vt-runner.mjs), replacing any the repository sets;
//   with ARB_ONLY set (a dashboard-relative test file): that file alone
//   is collected. Vitest's positional filters match substrings
//   (src/routes/Q.test.ts also selects src/legacy/src/routes/Q.test.ts), so
//   the include list is replaced, glob characters escaped, and in-source
//   tests are off.
//
// The repository's plugins and setup files run first (mergeConfig appends).
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'
import { mergeConfig } from 'vitest/config'

const ROOT = process.cwd()
const ts = createRequire(path.join(ROOT, 'package.json'))('typescript')
const EXTS = ['.ts', '.mts', '.cts', '.js', '.mjs', '.cjs']
let baseFile = null
for (const b of ['vitest.config', 'vite.config']) {
  for (const e of EXTS) {
    const f = path.join(ROOT, b + e)
    if (fs.existsSync(f)) { baseFile = f; break }
  }
  if (baseFile) break
}
let base = {}
if (baseFile) {
  const m = (await import(baseFile)).default
  base = typeof m === 'function' ? await m({ mode: 'test', command: 'serve', isSsrBuild: false, isPreview: false }) : (m || {})
}

const strip = (id) => id.split('?')[0]
const query = (id) => (id.includes('?') ? id.slice(id.indexOf('?') + 1) : '')
const G = (globalThis.__arbGate ??= { edges: [], globs: new Set(), probed: 0 })
const graph = {
  name: 'arb-graph',
  enforce: 'pre',
  async resolveId(source, importer, opts) {
    const r = await this.resolve(source, importer, { ...opts, skipSelf: true })
    if (r && importer && typeof r.id === 'string') G.edges.push([strip(importer), strip(r.id), query(r.id)])
    return r
  },
  transform(code, id) {
    if (!id.includes('/node_modules/') &&
        (/import\.meta\.glob/.test(code) || /\bimport\s*\(\s*(?!['"]\S*['"]\s*[,)])/.test(code))) G.globs.add(strip(id))
    return null
  },
}

const ENTRY = process.env.ARB_ENTRY ? path.resolve(ROOT, process.env.ARB_ENTRY) : null
// Hits from an earlier run never count in this one (task ids repeat across
// runs of the same file).
if (ENTRY) fs.rmSync(path.join(ROOT, '.arb-vt-hits.jsonl'), { force: true })
fs.rmSync(path.join(ROOT, '.arb-vt-runs.jsonl'), { force: true })
const NAME = process.env.ARB_ENTRY_NAME || ''
const HIT = 'globalThis.__arbGateHit?.();'
const probe = {
  name: 'arb-probe',
  enforce: 'pre',
  transform(code, id) {
    if (!ENTRY || strip(id) !== ENTRY) return null
    const sf = ts.createSourceFile(id, code, ts.ScriptTarget.Latest, true,
      /\.(tsx|jsx)$/.test(strip(id)) ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
    const edits = []
    for (const st of sf.statements) {
      if (ts.isFunctionDeclaration(st) && st.name && st.name.text === NAME && st.body) {
        edits.push([st.body.getStart(sf) + 1, 0, HIT])
      }
      if (ts.isVariableStatement(st)) {
        for (const d of st.declarationList.declarations) {
          if (!ts.isIdentifier(d.name) || d.name.text !== NAME || !d.initializer) continue
          const f = d.initializer
          if ((ts.isArrowFunction(f) || ts.isFunctionExpression(f)) && ts.isBlock(f.body)) {
            edits.push([f.body.getStart(sf) + 1, 0, HIT])
          } else if (ts.isArrowFunction(f)) {
            const b = f.body
            edits.push([b.getStart(sf), b.getEnd() - b.getStart(sf), `{ ${HIT} return (${b.getText(sf)}); }`])
          } else {
            edits.push(null)
          }
        }
      }
    }
    if (edits.length !== 1 || edits[0] === null) {
      throw new Error(`arb-probe: ${NAME} is not one top-level function in ${path.relative(ROOT, ENTRY)}`)
    }
    G.probed++
    const [at, len, txt] = edits[0]
    return { code: code.slice(0, at) + txt + code.slice(at + len), map: null }
  },
}

// The workers learn where to record hits through Vitest's own env option
// (the gate container forwards no host environment).
const merged = mergeConfig(base, {
  plugins: [graph, probe],
  test: {
    runner: path.join(ROOT, '.arb-vt-runner.mjs'),
    env: ENTRY ? { ARB_HITS: path.join(ROOT, '.arb-vt-hits.jsonl') } : {},
  },
})
const ONLY = process.env.ARB_ONLY || ''
if (ONLY) {
  merged.test = { ...merged.test, include: [ONLY.replace(/[*?[\]{}()!+@\\]/g, '\\$&')], includeSource: [] }
}
export default merged
