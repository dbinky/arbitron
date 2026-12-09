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
//   config reads  every path the repository's config reads, probes or lists
//              while it is evaluated, or while one of its plugins' apply
//              or config hooks runs (before arb-graph exists): a file read,
//              probed or copied from
//              or probed is an edge [config, path, "raw"] (an input, frozen
//              like any other; a script read is module loading, the
//              config's own code, and not recorded); a directory listed is an edge
//              [config, dir, "dir"] (no freeze covers a listing).
//
// The repository's plugins and setup files run first (mergeConfig appends).
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { createRequire, syncBuiltinESMExports } from 'node:module'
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
const strip = (id) => id.split('?')[0]
const query = (id) => (id.includes('?') ? id.slice(id.indexOf('?') + 1) : '')
const G = (globalThis.__arbGate ??= { edges: [], globs: new Set(), probed: 0 })

// What the repository's config reads while it is evaluated (node:fs and
// node:fs/promises, their named exports included), recorded as edges from
// the config; the originals are back before Vitest reads anything itself.
// Content reads (a script read is module loading: not recorded), metadata
// probes (whatever the path names, a script included: adding the file
// changes the answer) and copies (the source is what is read).
const READ_FNS = ['readFileSync', 'readFile', 'createReadStream', 'openSync', 'open']
const PROBE_FNS = ['existsSync', 'exists', 'statSync', 'stat', 'lstatSync', 'lstat', 'accessSync', 'access',
  'realpathSync', 'realpath']
const COPY_FNS = ['copyFileSync', 'copyFile', 'cpSync', 'cp']
const DIR_FNS = ['readdirSync', 'readdir', 'opendirSync', 'opendir', 'globSync', 'glob', 'watch', 'watchFile']
const asPath = (p) => {
  if (typeof p === 'string') return path.resolve(ROOT, p)
  if (Buffer.isBuffer(p)) return path.resolve(ROOT, p.toString())
  if (p instanceof URL && p.protocol === 'file:') return fileURLToPath(p)
  return null
}
// Module loading reads scripts through the same functions (the config and
// what it imports): a script is the config's code, never its data.
const SCRIPT = /\.(ts|tsx|js|jsx|mjs|cjs|mts|cts)$/
// The wrappers stay installed for the whole process and record only while
// REC > 0: while the config is evaluated, and while a repository plugin's
// config-phase hook (config, configResolved, configureVitest) runs, since
// those run before the graph exists and can read an expectation from disk.
let REC = 0
const hook = (obj, names, kind) => {
  for (const n of names) {
    const f = obj[n]
    if (typeof f !== 'function') continue
    obj[n] = function (p, ...rest) {
      if (REC > 0) {
        const a = asPath(p)
        if (a && baseFile && a !== baseFile && !(kind === 'read' && SCRIPT.test(a))) {
          // A probed script is frozen, never a loaded module of the run.
          G.edges.push([baseFile, a, kind === 'dir' ? 'dir' : kind === 'probe' && SCRIPT.test(a) ? 'probe' : 'raw'])
        }
      }
      return f.call(this, p, ...rest)
    }
  }
}
const recording = async (fn) => { REC++; try { return await fn() } finally { REC-- } }
const CONFIG_HOOKS = ['config', 'configResolved', 'configureVitest']
const flatPlugins = async (ps) => {
  const out = []
  for (const p of await ps) {
    const v = await p
    if (Array.isArray(v)) out.push(...await flatPlugins(v))
    else if (v) out.push(v)
  }
  return out
}
const wrapHooks = (pl) => {
  // apply() is asked before config(), and must stay synchronous.
  if (typeof pl.apply === 'function') {
    const f = pl.apply
    pl.apply = function (...a) { REC++; try { return f.apply(this, a) } finally { REC-- } }
  }
  for (const h of CONFIG_HOOKS) {
    const d = pl[h]
    if (typeof d === 'function') pl[h] = function (...a) { return recording(() => d.apply(this, a)) }
    else if (d && typeof d.handler === 'function') {
      const f = d.handler
      pl[h] = { ...d, handler(...a) { return recording(() => f.apply(this, a)) } }
    }
  }
  return pl
}
let base = {}
if (baseFile) {
  for (const o of [fs, fs.promises]) {
    hook(o, READ_FNS, 'read'); hook(o, PROBE_FNS, 'probe'); hook(o, COPY_FNS, 'copy'); hook(o, DIR_FNS, 'dir')
  }
  syncBuiltinESMExports()
  base = await recording(async () => {
    const m = (await import(baseFile)).default
    return typeof m === 'function' ? await m({ mode: 'test', command: 'serve', isSsrBuild: false, isPreview: false }) : (m || {})
  })
  if (base.plugins) base = { ...base, plugins: (await flatPlugins([base.plugins])).map(wrapHooks) }
}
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
    // The declaration probed is the committed one: code another plugin
    // loaded or changed under this id (a test stub) fails the run.
    if (code !== fs.readFileSync(ENTRY, 'utf8')) {
      throw new Error(`arb-probe: ${path.relative(ROOT, ENTRY)} is not the committed source under its id`)
    }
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
  // Vitest resolves include against test.dir: pinned to the dashboard root,
  // so a repository test.dir can never point the root's path at another file.
  merged.test = { ...merged.test, dir: ROOT, include: [ONLY.replace(/[*?[\]{}()!+@\\]/g, '\\$&')], includeSource: [] }
}
export default merged
