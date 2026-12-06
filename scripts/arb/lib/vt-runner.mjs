// vt-runner.mjs: the Vitest runner vt-config.mjs sets for every gate run
// (copied in as .arb-vt-runner.mjs; decision 0033). It extends Vitest's own
// runner and records, from inside the runner itself:
//   .arb-vt-runs.jsonl  one line per attempt of a case, written when the
//                       case's own callback has returned or thrown (before
//                       any afterEach, cleanup or onTestFinished hook):
//                       {id, retry, repeat, errs}, where errs is the number
//                       of errors the case had at that point;
//   .arb-vt-hits.jsonl  with ARB_HITS set, one line per call of the probed
//                       entry declaration made while an attempt's
//                       beforeEach hooks or callback run: {id, retry, repeat}.
// A call from a beforeAll, an afterEach, an afterAll or a cleanup is outside
// every window and never recorded. Concurrent cases' windows overlap: an
// attempt whose window another opened meanwhile gets no record (so no
// attempt count of one, and the gate takes no evidence from it), and the
// gate refuses a root with a concurrent case (the reporter records
// `concurrent` from the case's options, which every way of asking for
// concurrency sets).
import fs from 'node:fs'
import path from 'node:path'
import { VitestTestRunner } from 'vitest/runners'

const RUNS = path.join(process.cwd(), '.arb-vt-runs.jsonl')
let current = null
globalThis.__arbGateHit = () => {
  const out = process.env.ARB_HITS
  if (out && current) fs.appendFileSync(out, JSON.stringify(current) + '\n')
}

export default class ArbRunner extends VitestTestRunner {
  onBeforeTryTask(test, o) {
    current = { id: test.id, retry: (o && o.retry) || 0, repeat: (o && o.repeats) || 0 }
    return super.onBeforeTryTask(test, o)
  }
  async onTaskFinished(test) {
    const c = current
    current = null
    if (c && c.id === test.id) {
      fs.appendFileSync(RUNS, JSON.stringify({ ...c, errs: ((test.result && test.result.errors) || []).length }) + '\n')
    }
    if (super.onTaskFinished) return super.onTaskFinished(test)
  }
}
