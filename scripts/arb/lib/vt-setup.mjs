// vt-setup.mjs: the setup file vt-config.mjs adds after the repository's own
// (copied in as .arb-vt-setup.mjs). It defines the recorder the arb-probe
// transform calls from the entry declaration. A call counts only inside a
// case's own lifetime: from this file's beforeEach to its afterEach (the
// runner's hooks around that one case), never in a suite's beforeAll or
// afterAll. Each counted call appends the case's task id to ARB_HITS, a
// file in the snapshot's dashboard/ the reporter reads after the run, which
// joins it to that case's own result. The wiring run passes --retry=0 and
// --maxConcurrency=1, so one case runs at a time and has one attempt.
import fs from 'node:fs'
import { beforeEach, afterEach } from 'vitest'

const OUT = process.env.ARB_HITS
let current = null
beforeEach((ctx) => { current = ctx && ctx.task ? ctx.task.id : null })
afterEach(() => { current = null })
globalThis.__arbGateHit = () => {
  if (OUT && current) fs.appendFileSync(OUT, JSON.stringify({ id: current }) + '\n')
}
