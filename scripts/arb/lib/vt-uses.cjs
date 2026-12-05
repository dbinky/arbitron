// vt-uses.cjs <file> <Name> [<qualifier>]: does a Vitest root test use the
// plan's entry point at run time? Run by gates.sh inside the gate container,
// with the dashboard's own TypeScript (resolved from the working directory,
// the snapshot's dashboard/), never the host's. Prints one JSON line:
//   {"uses": true|false, "reason": "..."}
// and exits 0; any other exit, or other output, is an error to the caller.
//
// A use is a call (Name(...), q.Name(...)) or a JSX element (<Name>,
// <q.Name>, only in a .tsx file) in the parsed program, so types are never
// uses (interfaces, type aliases, method signatures, type arguments and
// assertions are not calls or elements). The name must be bound by a value
// import of this file (import { Name }, import Name, import * as q; never
// `import type` or a type-only specifier), must not be declared again in the
// file (a local function, variable, class or parameter of the same name
// would shadow it), and its module must not be replaced with vi.mock or
// jest.mock (the same specifier). Reasons when false: parse_error,
// not_imported, shadowed, mocked, no_use.
'use strict';
const fs = require('fs');
let ts;
try {
  ts = require(require.resolve('typescript', { paths: [process.cwd()] }));
} catch (e) {
  process.stderr.write('vt-uses: no typescript in the dashboard dependencies\n');
  process.exit(2);
}
const [file, name, qual] = process.argv.slice(2);
if (!file || !name) { process.stderr.write('usage: vt-uses.cjs <file> <Name> [<qualifier>]\n'); process.exit(2); }
const text = fs.readFileSync(file, 'utf8');
const tsx = file.endsWith('.tsx');
const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, tsx ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
const out = (uses, reason) => { process.stdout.write(JSON.stringify({ uses, reason }) + '\n'); process.exit(0); };
if (sf.parseDiagnostics && sf.parseDiagnostics.length > 0) out(false, 'parse_error');

// The binding the use goes through: the qualifier when there is one.
const bound = qual || name;
let specifier = null;
for (const st of sf.statements) {
  if (!ts.isImportDeclaration(st) || !st.importClause || st.importClause.isTypeOnly) continue;
  const c = st.importClause;
  const spec = ts.isStringLiteral(st.moduleSpecifier) ? st.moduleSpecifier.text : null;
  if (c.name && c.name.text === bound) specifier = spec;
  const nb = c.namedBindings;
  if (nb && ts.isNamespaceImport(nb) && nb.name.text === bound) specifier = spec;
  if (nb && ts.isNamedImports(nb)) {
    for (const el of nb.elements) if (!el.isTypeOnly && el.name.text === bound) specifier = spec;
  }
}
if (specifier === null) out(false, 'not_imported');

let shadowed = false, mocked = false, used = false;
const declares = (n) => n && ts.isIdentifier(n) && n.text === bound;
const bindingNames = (b, f) => {
  if (ts.isIdentifier(b)) f(b);
  else if (ts.isObjectBindingPattern(b) || ts.isArrayBindingPattern(b)) {
    for (const el of b.elements) if (!ts.isOmittedExpression(el)) bindingNames(el.name, f);
  }
};
const isName = (e) => {
  if (!qual) return ts.isIdentifier(e) && e.text === name;
  return ts.isPropertyAccessExpression(e) && ts.isIdentifier(e.expression) && e.expression.text === qual &&
    e.name.text === name;
};
const isMock = (e) => ts.isPropertyAccessExpression(e) && ts.isIdentifier(e.expression) &&
  (e.expression.text === 'vi' || e.expression.text === 'jest') && (e.name.text === 'mock' || e.name.text === 'doMock');
function visit(x) {
  if ((ts.isFunctionDeclaration(x) || ts.isClassDeclaration(x) || ts.isFunctionExpression(x) ||
       ts.isClassExpression(x)) && declares(x.name)) shadowed = true;
  if ((ts.isVariableDeclaration(x) || ts.isParameter(x) || ts.isCatchClause(x)) && x.name) {
    bindingNames(x.name, (id) => { if (id.text === bound) shadowed = true; });
  }
  if (ts.isCatchClause(x) && x.variableDeclaration) {
    bindingNames(x.variableDeclaration.name, (id) => { if (id.text === bound) shadowed = true; });
  }
  if (ts.isEnumDeclaration(x) && declares(x.name)) shadowed = true;
  if (ts.isCallExpression(x)) {
    if (isName(x.expression)) used = true;
    if (isMock(x.expression) && x.arguments.length > 0 && ts.isStringLiteralLike(x.arguments[0]) &&
        x.arguments[0].text === specifier) mocked = true;
  }
  if (tsx && (ts.isJsxOpeningElement(x) || ts.isJsxSelfClosingElement(x)) && isName(x.tagName)) used = true;
  ts.forEachChild(x, visit);
}
visit(sf);
if (shadowed) out(false, 'shadowed');
if (mocked) out(false, 'mocked');
out(used, used ? 'uses' : 'no_use');
