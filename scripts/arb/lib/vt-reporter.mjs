// vt-reporter.mjs: a Vitest reporter the gates add to the dashboard run
// (copied in after the snapshot is written, so HEAD's tree cannot replace
// it). After the run it writes .arb-vt-tasks.json in the working directory:
//   {"v": 1, "cases": [{"file": <module id>, "titles": [suite..., name],
//                       "fails": true|false}]}
// one entry per test case, with the case's own effective `fails` option as
// Vitest collected it (it.fails, test.fails, describe.fails, or
// { fails: true } in the options), whatever spelling produced it.
import fs from 'node:fs'

export default class ArbTasks {
  constructor() { this.cases = [] }
  onTestCaseResult(t) {
    const titles = [t.name]
    for (let p = t.parent; p && p.type === 'suite'; p = p.parent) titles.unshift(p.name)
    this.cases.push({ file: t.module.moduleId, titles, fails: t.options.fails === true })
  }
  onTestRunEnd() {
    fs.writeFileSync('.arb-vt-tasks.json', JSON.stringify({ v: 1, cases: this.cases }) + '\n')
  }
}
