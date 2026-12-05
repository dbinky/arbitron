// vt-uses.cjs <file> <Name> [<qualifier>] [--module <path>]: does a Vitest
// root test use the plan's entry point at run time? Run by gates.sh inside
// the gate container, with the dashboard's own TypeScript (resolved from the
// working directory, the snapshot's dashboard/), never the host's. <file>
// and <path> are relative to that directory. Prints one JSON line:
//   {"uses": true|false, "reason": "..."}
// and exits 0; any other exit, or other output, is an error to the caller.
//
// The entry point is a module identity, not a name: the production module
// that declares Name (following `export { Name } from` and `export * from`
// re-exports to the declaration). With --module (the plan's entry_module),
// that is the module; without it, exactly one production module under src/
// may declare an exported Name, or the entry is ambiguous.
//
// A use is a call (Name(...), q.Name(...)) or a JSX element (<Name>,
// <q.Name>, only in a .tsx file) in the parsed program, so types are never
// uses. The binding must be a value import of the entry itself:
// import { Name } (no alias of another export), import Name from (when the
// module's default export is the declaration named Name), or import * as q
// for q.Name; never `import type` or a type-only specifier. Its module must
// resolve, through relative paths, to the entry's declaring module. The
// binding must not be declared again in the file, and its module must not
// be replaced by vi.mock or jest.mock (a string or import('...') that
// resolves to the same file or names the same specifier; a mock argument it
// cannot read counts as a mock).
//
// Reasons when false: parse_error, not_imported, not_production,
// not_exported, ambiguous_entry, not_entry_module, shadowed, mocked, no_use.
'use strict';
const fs = require('fs');
const path = require('path');
let ts;
try {
  ts = require(require.resolve('typescript', { paths: [process.cwd()] }));
} catch (e) {
  process.stderr.write('vt-uses: no typescript in the dashboard dependencies\n');
  process.exit(2);
}
const args = process.argv.slice(2);
let modArg = null;
const pos = [];
for (let i = 0; i < args.length; i++) {
  if (args[i] === '--module') { modArg = args[++i]; if (!modArg) { process.stderr.write('vt-uses: --module needs a path\n'); process.exit(2); } }
  else pos.push(args[i]);
}
const [file, name, qual] = pos;
if (!file || !name) { process.stderr.write('usage: vt-uses.cjs <file> <Name> [<qualifier>] [--module <path>]\n'); process.exit(2); }
const out = (uses, reason) => { process.stdout.write(JSON.stringify({ uses, reason }) + '\n'); process.exit(0); };

const kindOf = (f) => (/\.(tsx|jsx)$/.test(f) ? ts.ScriptKind.TSX : (/\.(js|mjs|cjs)$/.test(f) ? ts.ScriptKind.JS : ts.ScriptKind.TS));
const parse = (f) => ts.createSourceFile(f, fs.readFileSync(f, 'utf8'), ts.ScriptTarget.Latest, true, kindOf(f));
const srcRoot = path.resolve('src') + path.sep;
const isTestish = (f) => /\.(test|spec)\.|\.fixtures\.|Fixtures\.|(^|\/)(fixtures|__snapshots__|__mocks__)\//.test(f);
const isProduction = (abs) => abs.startsWith(srcRoot) && !isTestish(path.relative(process.cwd(), abs)) &&
  !path.relative(srcRoot, abs).split(path.sep).some((c) => c.startsWith('.'));
// resolve <from file> <specifier>: the file a relative import loads, as Vite
// tries them (files before directory indexes), or null.
const EXTS = ['.mjs', '.js', '.mts', '.ts', '.jsx', '.tsx'];
function resolve(from, spec) {
  if (!(spec.startsWith('./') || spec.startsWith('../'))) return null;
  const base = path.resolve(path.dirname(path.resolve(from)), spec);
  const cands = [base, ...EXTS.map((e) => base + e), ...EXTS.map((e) => path.join(base, 'index' + e))];
  for (const c of cands) {
    if (/\.(mjs|js|mts|ts|jsx|tsx)$/.test(c) && fs.existsSync(c) && fs.statSync(c).isFile()) return c;
  }
  return null;
}
const exported = (st) => (ts.getCombinedModifierFlags(st) & ts.ModifierFlags.Export) !== 0;
const isDefault = (st) => (ts.getCombinedModifierFlags(st) & ts.ModifierFlags.Default) !== 0;
// declares <abs> <Name> [default] -> the declaring module (abs path) of the
// export Name (or of the default export when it is the declaration named
// Name), following re-exports; null when it is not exported.
function declares(abs, nm, wantDefault, depth) {
  if (depth > 16 || !abs) return null;
  let sf;
  try { sf = parse(abs); } catch (e) { return null; }
  const topLevel = new Set();
  for (const st of sf.statements) {
    if ((ts.isFunctionDeclaration(st) || ts.isClassDeclaration(st)) && st.name) topLevel.add(st.name.text);
    if (ts.isVariableStatement(st)) for (const d of st.declarationList.declarations) if (ts.isIdentifier(d.name)) topLevel.add(d.name.text);
  }
  for (const st of sf.statements) {
    if ((ts.isFunctionDeclaration(st) || ts.isClassDeclaration(st)) && st.name && st.name.text === nm && exported(st) &&
        isDefault(st) === wantDefault) return abs;
    if (!wantDefault && ts.isVariableStatement(st) && exported(st)) {
      for (const d of st.declarationList.declarations) if (ts.isIdentifier(d.name) && d.name.text === nm) return abs;
    }
    if (wantDefault && ts.isExportAssignment(st) && !st.isExportEquals && ts.isIdentifier(st.expression) &&
        st.expression.text === nm && topLevel.has(nm)) return abs;
    if (ts.isExportDeclaration(st) && !st.isTypeOnly) {
      const from = st.moduleSpecifier && ts.isStringLiteral(st.moduleSpecifier) ? st.moduleSpecifier.text : null;
      if (st.exportClause && ts.isNamedExports(st.exportClause)) {
        for (const el of st.exportClause.elements) {
          if (el.isTypeOnly) continue;
          const exportedAs = el.name.text, local = (el.propertyName || el.name).text;
          if (exportedAs !== (wantDefault ? 'default' : nm) || local !== nm) continue;
          if (from) return declares(resolve(abs, from), nm, false, depth + 1);
          if (topLevel.has(nm)) return abs;
        }
      } else if (!st.exportClause && from && !wantDefault) {
        const r = declares(resolve(abs, from), nm, false, depth + 1);
        if (r) return r;
      }
    }
  }
  return null;
}

const text = fs.readFileSync(file, 'utf8');
const tsx = file.endsWith('.tsx');
const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, tsx ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
if (sf.parseDiagnostics && sf.parseDiagnostics.length > 0) out(false, 'parse_error');

// The binding the use goes through: the qualifier when there is one.
const bound = qual || name;
let specifier = null, viaDefault = false;
for (const st of sf.statements) {
  if (!ts.isImportDeclaration(st) || !st.importClause || st.importClause.isTypeOnly) continue;
  const c = st.importClause;
  const spec = ts.isStringLiteral(st.moduleSpecifier) ? st.moduleSpecifier.text : null;
  const nb = c.namedBindings;
  if (qual) {
    if (nb && ts.isNamespaceImport(nb) && nb.name.text === qual) { specifier = spec; viaDefault = false; }
  } else {
    if (c.name && c.name.text === name) { specifier = spec; viaDefault = true; }
    if (nb && ts.isNamedImports(nb)) {
      for (const el of nb.elements) {
        const imported = (el.propertyName || el.name).text;
        if (!el.isTypeOnly && el.name.text === name && imported === name) { specifier = spec; viaDefault = false; }
      }
    }
  }
}
if (specifier === null) out(false, 'not_imported');

const target = resolve(file, specifier);
if (target === null || !isProduction(target)) out(false, 'not_production');
const decl = declares(target, name, viaDefault, 0);
if (decl === null || !isProduction(decl)) out(false, 'not_exported');

// The entry's identity: the plan's module, or the one production module
// under src/ that declares an exported Name.
if (modArg !== null) {
  const m = path.resolve(modArg);
  if (decl !== m) out(false, 'not_entry_module');
} else {
  const decls = new Set();
  const walk = (d) => {
    for (const e of fs.readdirSync(d, { withFileTypes: true })) {
      if (e.name.startsWith('.') || e.name === 'node_modules') continue;
      const p = path.join(d, e.name);
      if (e.isDirectory()) walk(p);
      else if (/\.(mjs|js|mts|ts|jsx|tsx)$/.test(e.name) && isProduction(p)) {
        for (const dflt of [false, true]) {
          const r = declares(p, name, dflt, 0);
          if (r && isProduction(r)) decls.add(r);
        }
      }
    }
  };
  walk(path.resolve('src'));
  if (decls.size !== 1) out(false, 'ambiguous_entry');
}

let shadowed = false, mocked = false, used = false;
const declaresName = (n) => n && ts.isIdentifier(n) && n.text === bound;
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
const mocksEntry = (s) => s === specifier || (resolve(file, s) !== null && resolve(file, s) === target);
function visit(x) {
  if ((ts.isFunctionDeclaration(x) || ts.isClassDeclaration(x) || ts.isFunctionExpression(x) ||
       ts.isClassExpression(x)) && declaresName(x.name)) shadowed = true;
  if ((ts.isVariableDeclaration(x) || ts.isParameter(x)) && x.name) {
    bindingNames(x.name, (id) => { if (id.text === bound) shadowed = true; });
  }
  if (ts.isCatchClause(x) && x.variableDeclaration) {
    bindingNames(x.variableDeclaration.name, (id) => { if (id.text === bound) shadowed = true; });
  }
  if (ts.isEnumDeclaration(x) && declaresName(x.name)) shadowed = true;
  if (ts.isCallExpression(x)) {
    if (isName(x.expression)) used = true;
    if (isMock(x.expression) && x.arguments.length > 0) {
      const a = x.arguments[0];
      if (ts.isStringLiteralLike(a)) { if (mocksEntry(a.text)) mocked = true; }
      else if (ts.isCallExpression(a) && a.expression.kind === ts.SyntaxKind.ImportKeyword && a.arguments.length > 0 &&
               ts.isStringLiteralLike(a.arguments[0])) { if (mocksEntry(a.arguments[0].text)) mocked = true; }
      else mocked = true;
    }
  }
  if (tsx && (ts.isJsxOpeningElement(x) || ts.isJsxSelfClosingElement(x)) && isName(x.tagName)) used = true;
  ts.forEachChild(x, visit);
}
visit(sf);
if (shadowed) out(false, 'shadowed');
if (mocked) out(false, 'mocked');
out(used, used ? 'uses' : 'no_use');
