// vt-scan.cjs <list>: flags dashboard source files that can make Vitest
// evidence lie. <list> names one path per line, relative to the working
// directory (the snapshot's dashboard/). Run by gates.sh inside the gate
// container with the dashboard's own TypeScript. Prints one JSON object,
// {path: [flag, ...]} for each flagged file, and exits 0; any other exit or
// output is an error to the caller.
//
// Flags:
//   suppresses     the file turns type checking off or down: a ts-nocheck
//                  pragma or a ts-ignore / ts-expect-error directive, as the
//                  compiler reads them (pragma names are case-insensitive),
//                  or that text in any case anywhere in the file (a
//                  superset, so a spelling the parser drops still counts).
//   expected_fail  a property or element named `fails` (it.fails,
//                  test.fails, describe.fails, aliased or not): Vitest
//                  inverts such a case before its report is written.
//   file_snapshot  toMatchFileSnapshot, anywhere: its target is an ordinary
//                  file, and adding it turns a failing case green.
//   cleanup_hooks  the file names onTestFailed or onTestFinished (as an
//                  identifier, property or string): a cleanup registered in
//                  a test body that throws fails the case after its body
//                  passed, with a frame inside the body. Other hooks fail
//                  outside the body, which the reporter already tells apart.
//   fs             the file loads fs (fs, fs/promises, with or without
//                  node:): its reads are inputs the run's module graph does
//                  not show.
//   native_load    the file loads Node's module loader (module or
//                  node:module, for createRequire) or calls require on
//                  anything but fs: what it loads that way never passes
//                  through Vite, so the run's module graph does not show it.
//   reserved       the file mentions a name reserved for the gates (__arb,
//                  .arb-): evidence only the gates may write (decision 0034).
//   unreadable     the file could not be read.
'use strict';
const fs = require('fs');
let ts;
try {
  ts = require(require.resolve('typescript', { paths: [process.cwd()] }));
} catch (e) {
  process.stderr.write('vt-scan: no typescript in the dashboard dependencies\n');
  process.exit(2);
}
const list = process.argv[2];
if (!list) { process.stderr.write('usage: vt-scan.cjs <list>\n'); process.exit(2); }
const files = fs.readFileSync(list, 'utf8').split('\n').filter((l) => l !== '');
const result = {};
for (const file of files) {
  const flags = new Set();
  let text;
  try { text = fs.readFileSync(file, 'utf8'); } catch (e) { result[file] = ['unreadable']; continue; }
  const kind = /\.(tsx|jsx)$/.test(file) ? ts.ScriptKind.TSX : (/\.(js|mjs|cjs)$/.test(file) ? ts.ScriptKind.JS : ts.ScriptKind.TS);
  const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, kind);
  if (/@ts-(nocheck|ignore|expect-error)/i.test(text)) flags.add('suppresses');
  if (sf.pragmas && sf.pragmas.has('ts-nocheck')) flags.add('suppresses');
  if (sf.commentDirectives && sf.commentDirectives.length > 0) flags.add('suppresses');
  if (/toMatchFileSnapshot/.test(text)) flags.add('file_snapshot');
  if (/__arb|\.arb-/.test(text)) flags.add('reserved');
  const fsMod = (t) => /^(node:)?fs(\/promises)?$/.test(t);
  const modMod = (t) => /^(node:)?module$/.test(t);
  const named = (n) => n === 'fails';
  const hook = /^(onTestFailed|onTestFinished)$/;
  const visit = (x) => {
    if (ts.isPropertyAccessExpression(x) && named(x.name.text)) flags.add('expected_fail');
    if (ts.isElementAccessExpression(x) && x.argumentExpression &&
        ts.isStringLiteralLike(x.argumentExpression) && named(x.argumentExpression.text)) flags.add('expected_fail');
    if (ts.isElementAccessExpression(x) && x.argumentExpression && !ts.isStringLiteralLike(x.argumentExpression) &&
        !ts.isNumericLiteral(x.argumentExpression) && ts.isIdentifier(x.expression) &&
        /^(it|test|describe|suite|bench)$/.test(x.expression.text)) flags.add('expected_fail');
    if (ts.isIdentifier(x) && hook.test(x.text)) flags.add('cleanup_hooks');
    if (ts.isStringLiteralLike(x) && hook.test(x.text)) flags.add('cleanup_hooks');
    if ((ts.isImportDeclaration(x) || ts.isExportDeclaration(x)) && x.moduleSpecifier &&
        ts.isStringLiteralLike(x.moduleSpecifier) && fsMod(x.moduleSpecifier.text)) flags.add('fs');
    if (ts.isImportEqualsDeclaration(x) && ts.isExternalModuleReference(x.moduleReference) &&
        ts.isStringLiteralLike(x.moduleReference.expression) && fsMod(x.moduleReference.expression.text)) flags.add('fs');
    if ((ts.isImportDeclaration(x) || ts.isExportDeclaration(x)) && x.moduleSpecifier &&
        ts.isStringLiteralLike(x.moduleSpecifier) && modMod(x.moduleSpecifier.text)) flags.add('native_load');
    // `import x = require(...)` compiles to a native require, whatever it
    // names: classified like a require call (fs, else native_load).
    if (ts.isImportEqualsDeclaration(x) && ts.isExternalModuleReference(x.moduleReference) &&
        !(ts.isStringLiteralLike(x.moduleReference.expression) && fsMod(x.moduleReference.expression.text))) flags.add('native_load');
    if (ts.isCallExpression(x) && x.expression.kind === ts.SyntaxKind.ImportKeyword && x.arguments.length > 0 &&
        ts.isStringLiteralLike(x.arguments[0]) && modMod(x.arguments[0].text)) flags.add('native_load');
    if (ts.isCallExpression(x) && ts.isIdentifier(x.expression) && x.expression.text === 'require' &&
        !(x.arguments.length > 0 && ts.isStringLiteralLike(x.arguments[0]) && fsMod(x.arguments[0].text))) flags.add('native_load');
    if (ts.isCallExpression(x) && x.arguments.length > 0 && ts.isStringLiteralLike(x.arguments[0]) && fsMod(x.arguments[0].text) &&
        (x.expression.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(x.expression) && x.expression.text === 'require'))) flags.add('fs');
    if ((ts.isPropertyAssignment(x) || ts.isShorthandPropertyAssignment(x) || ts.isMethodDeclaration(x)) && x.name &&
        (ts.isIdentifier(x.name) || ts.isStringLiteralLike(x.name)) && named(x.name.text)) flags.add('expected_fail');
    if (ts.isBindingElement(x) && named(((x.propertyName || x.name) && (x.propertyName || x.name).text) || '')) flags.add('expected_fail');
    ts.forEachChild(x, visit);
  };
  visit(sf);
  if (flags.size > 0) result[file] = [...flags].sort();
}
process.stdout.write(JSON.stringify(result) + '\n');
