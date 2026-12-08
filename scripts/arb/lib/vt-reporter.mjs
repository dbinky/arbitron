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
//          found, or when any of those errors is Vitest's assertion-count
//          check (expect.assertions / hasAssertions), which it raises after
//          the callback with the callback's own frame. A fixture, hook or
//          teardown failure is not in it;
//   hit    the probed entry declaration ran during the case's last attempt
//          (its beforeEach hooks or callback; vt-runner.mjs);
//   attempts  how many attempts ran: the runner's records, and at least 2
//          when Vitest's own diagnostic counts a retry or repeat, or the one
//          record is not attempt 0 of repeat 0 (an attempt that failed in an
//          aroundEach hook before the runner saw it leaves no record); 0 when
//          a concurrent case got none, or when a log line cannot be read.
//          The gate takes evidence only from a case with exactly one;
//   concurrent  the case, or any suite above it, runs concurrently (its
//          options: test.concurrent, describe.concurrent, or the config's
//          sequence.concurrent).
// Cases are joined with the attempt and hit logs only when the run ends, so
// a case that finished first never reads a log another case is still
// writing (a delayed retry).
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

// lines <file>: its records, and whether every non-empty line was one.
const lines = (f) => {
  const out = []
  let ok = true
  if (!fs.existsSync(f)) return { out, ok }
  for (const l of fs.readFileSync(f, 'utf8').split('\n')) {
    if (l.trim() === '') continue
    try {
      const r = JSON.parse(l)
      if (r && typeof r.id === 'string' && Number.isInteger(r.retry) && Number.isInteger(r.repeat)) out.push(r)
      else ok = false
    } catch { ok = false }
  }
  return { out, ok }
}
// The pinned Vitest's two assertion-count messages (expect.hasAssertions,
// expect.assertions(n)), as its runner words them.
const COUNT = /^expected (any number of assertion, but got none|number of assertions to be \d+, but got \d+)/

export default class ArbTasks {
  constructor() { this.raw = [] }
  onTestCaseResult(t) {
    const titles = [t.name]
    let concurrent = t.options.concurrent === true
    for (let p = t.parent; p && p.type === 'suite'; p = p.parent) {
      titles.unshift(p.name)
      if (p.options && p.options.concurrent === true) concurrent = true
    }
    const r = t.result()
    const d = (typeof t.diagnostic === 'function' && t.diagnostic()) || null
    this.raw.push({ file: t.module.moduleId, titles, id: String(t.id), fails: t.options.fails === true,
      state: r ? String(r.state) : 'unknown', errors: (r && r.errors) || [], location: t.location, concurrent,
      native: d ? (d.retryCount || 0) + (d.repeatCount || 0) : 0 })
  }
  onTestRunEnd() {
    const runs = lines(path.join(ROOT, '.arb-vt-runs.jsonl'))
    const hitl = lines(path.join(ROOT, '.arb-vt-hits.jsonl'))
    const ok = runs.ok && hitl.ok
    const byId = new Map()
    for (const r of runs.out) { if (!byId.has(r.id)) byId.set(r.id, []); byId.get(r.id).push(r) }
    // A hit counts for the attempt it was made in: only the last one's.
    const hits = new Set(hitl.out.map((h) => `${h.id}/${h.retry}/${h.repeat}`))
    const cases = this.raw.map((c) => {
      const rs = ok ? (byId.get(c.id) || []) : []
      const last = rs.length ? rs[rs.length - 1] : null
      let attempts = rs.length
      if (c.native > 0 || (rs.length === 1 && (last.retry !== 0 || last.repeat !== 0))) attempts = Math.max(attempts, 2)
      let body = null
      if (c.state === 'failed' && last && Number.isInteger(last.errs)) {
        const errs = c.errors.slice(0, last.errs)
        const cb = callback(c.file, c.location)
        if (cb && !errs.some((e) => COUNT.test(String((e && e.message) || '')))) {
          body = false
          for (const e of errs) {
            for (const s of (e && e.stacks) || []) {
              if (s && s.file === c.file && Number.isInteger(s.line) && Number.isInteger(s.column) &&
                  within({ line: s.line, column: s.column }, cb)) body = true
            }
          }
        }
      }
      return { file: c.file, titles: c.titles, id: c.id, fails: c.fails, state: c.state, body,
        hit: last !== null && hits.has(`${c.id}/${last.retry}/${last.repeat}`), attempts, concurrent: c.concurrent }
    })
    const G = globalThis.__arbGate || { edges: [], globs: new Set(), probed: 0 }
    const out = {
      v: 4,
      cases,
      // Every edge to a real file is kept, with its query; an importer that
      // is no file (a virtual module) is recorded as "".
      edges: G.edges.filter(([, b]) => path.isAbsolute(b)).map(([a, b, q]) => [path.isAbsolute(a) ? rel(a) : '', rel(b), q || '']),
      globs: [...G.globs].filter((g) => path.isAbsolute(g)).map(rel),
      probed: G.probed,
    }
    fs.writeFileSync('.arb-vt-tasks.json', JSON.stringify(out) + '\n')
  }
}
