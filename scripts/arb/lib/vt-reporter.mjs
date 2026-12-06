// vt-reporter.mjs: a Vitest reporter the gates add to every dashboard run
// (copied in as .arb-vt-reporter.mjs after the snapshot is written, so
// HEAD's tree cannot replace it; decision 0033). After the run it writes
// .arb-vt-tasks.json in the working directory:
//   {"v": 4,
//    "cases": [{"file": <module id>, "titles": [suite..., name], "id": <task id>,
//               "fails": bool, "state": "passed"|"failed"|..., "body": bool|null,
//               "hit": bool, "attempts": n, "concurrent": bool}],
//    "edges": [[<importer>, <module>, <query>], ...], "globs": [<module>, ...],
//    "probed": <count>}
// one case per test case Vitest reported a result for:
//   fails  the case's own effective `fails` option as Vitest collected it
//          (it.fails, test.fails, a suite's fails option, or { fails: true }),
//          whatever spelling produced it;
//   state  the result Vitest recorded;
//   body   for a failed case: true when one of the errors the case had when
//          its callback ended (vt-runner.mjs: before any afterEach, cleanup
//          or onTestFinished hook) has a source-mapped stack frame inside the
//          case's own test callback (found with the dashboard's TypeScript at
//          the case's location, compared by line and column); false when
//          none has; null when the callback or the runner's record cannot be
//          found. A fixture, hook or teardown failure is not in it;
//   hit    the probed entry declaration ran during the case's last attempt
//          (its beforeEach hooks or callback; vt-runner.mjs);
//   attempts  how many attempts the runner recorded (a retry or repeat
//          makes more than one; a concurrent case may get none; the gate
//          takes evidence only from a case with exactly one);
//   concurrent  the case ran concurrently (its options: test.concurrent,
//          describe.concurrent, or the config's sequence.concurrent).
// edges, globs and probed come from vt-config.mjs (paths relative to the
// working directory). A case Vitest failed without running it (a focused
// test under CI) gets no result here, so the gate never takes it as
// evidence.
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'

const ROOT = process.cwd()
let ts = null
try { ts = createRequire(path.join(ROOT, 'package.json'))('typescript') } catch { ts = null }
const rel = (p) => path.relative(ROOT, p)
const parsed = new Map()
function sourceOf(file) {
  if (!ts) return null
  if (!parsed.has(file)) {
    let sf = null
    try {
      sf = ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest, true,
        /\.(tsx|jsx)$/.test(file) ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
    } catch { sf = null }
    parsed.set(file, sf)
  }
  return parsed.get(file)
}
// callback <file> <loc>: the [start, end] positions ({line, column}, 1-based)
// of the function argument of the call that starts at loc, or null.
function callback(file, loc) {
  const sf = sourceOf(file)
  if (!sf || !loc) return null
  const pos = (n) => { const p = sf.getLineAndCharacterOfPosition(n); return { line: p.line + 1, column: p.character + 1 } }
  let found = null
  const visit = (n) => {
    if (found) return
    if (ts.isCallExpression(n)) {
      const s = pos(n.getStart(sf))
      if (s.line === loc.line && s.column === loc.column) {
        const fns = n.arguments.filter((a) => ts.isArrowFunction(a) || ts.isFunctionExpression(a))
        if (fns.length === 1) { found = [pos(fns[0].body.getStart(sf)), pos(fns[0].body.getEnd())]; return }
      }
    }
    ts.forEachChild(n, visit)
  }
  visit(sf)
  return found
}
const within = (f, r) => {
  const a = (f.line > r[0].line) || (f.line === r[0].line && f.column >= r[0].column)
  const b = (f.line < r[1].line) || (f.line === r[1].line && f.column <= r[1].column)
  return a && b
}

const lines = (f) => {
  const out = []
  if (!fs.existsSync(f)) return out
  for (const l of fs.readFileSync(f, 'utf8').split('\n')) {
    try { const r = JSON.parse(l); if (r && typeof r.id === 'string') out.push(r) } catch { /* not a record */ }
  }
  return out
}

export default class ArbTasks {
  constructor() { this.cases = [] }
  onTestRunStart() { this.runs = null }
  runsOf(id) {
    if (!this.runs) {
      this.runs = new Map()
      for (const r of lines(path.join(ROOT, '.arb-vt-runs.jsonl'))) {
        if (!this.runs.has(r.id)) this.runs.set(r.id, [])
        this.runs.get(r.id).push(r)
      }
    }
    return this.runs.get(id) || []
  }
  onTestCaseResult(t) {
    const titles = [t.name]
    for (let p = t.parent; p && p.type === 'suite'; p = p.parent) titles.unshift(p.name)
    const r = t.result()
    const file = t.module.moduleId
    const runs = this.runsOf(String(t.id))
    const last = runs.length ? runs[runs.length - 1] : null
    let body = null
    if (r && r.state === 'failed' && last && Number.isInteger(last.errs)) {
      const cb = callback(file, t.location)
      if (cb) {
        body = false
        for (const e of (r.errors || []).slice(0, last.errs)) {
          for (const s of (e && e.stacks) || []) {
            if (s && s.file === file && Number.isInteger(s.line) && Number.isInteger(s.column) &&
                within({ line: s.line, column: s.column }, cb)) body = true
          }
        }
      }
    }
    this.cases.push({ file, titles, id: String(t.id), fails: t.options.fails === true,
      state: r ? String(r.state) : 'unknown', body, attempts: runs.length,
      concurrent: t.options.concurrent === true,
      last: last ? { retry: last.retry, repeat: last.repeat } : null })
  }
  onTestRunEnd() {
    // A hit counts for the attempt it was made in: only the last one's.
    const hits = new Set(lines(path.join(ROOT, '.arb-vt-hits.jsonl')).map((h) => `${h.id}/${h.retry}/${h.repeat}`))
    const G = globalThis.__arbGate || { edges: [], globs: new Set(), probed: 0 }
    const out = {
      v: 4,
      cases: this.cases.map(({ last, ...c }) => ({ ...c, hit: last !== null && hits.has(`${c.id}/${last.retry}/${last.repeat}`) })),
      edges: G.edges.filter(([a, b]) => path.isAbsolute(a) && path.isAbsolute(b)).map(([a, b, q]) => [rel(a), rel(b), q || '']),
      globs: [...G.globs].filter((g) => path.isAbsolute(g)).map(rel),
      probed: G.probed,
    }
    fs.writeFileSync('.arb-vt-tasks.json', JSON.stringify(out) + '\n')
  }
}
