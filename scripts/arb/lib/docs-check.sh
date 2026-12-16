#!/bin/sh
# docs-check.sh: ARB-docfix's link and format check (ARB design §9). It judges
# the work tree's HEAD against the init base, from the trusted repo.
#
#   docs-check.sh --init-key <key>
#
# TRUSTED (trust.sh): the init output at --init-key. Everything else on stdin
# is ignored. The init base must still be the merge-base of HEAD and the
# target.
#
# Rules (each failure is one reason {rule, file, line, detail}):
#   uncommitted    the work tree differs from HEAD (judged before anything
#                  else; nothing else is checked until it is clean).
#   no_change      base..HEAD changes nothing.
#   scope          a changed path, or a path any outgoing commit touches
#                  (even if reverted since), outside docs/ or a top-level
#                  *.md file, holding a control character, or
#                  a .git* file anywhere (it could change how git writes
#                  conflict markers, so only the base may set their width).
#   format         a changed *.md file at HEAD: not valid UTF-8, no final
#                  newline, a bare CR line ending, a conflict marker line (7
#                  or more <, > or | by default; the width is the base's
#                  conflict-marker-size; outside fenced and indented code), or
#                  one that cannot be fully inspected: over 2 MiB, nested too
#                  deeply (about 1000 levels), or not parsed within
#                  ARB_DOCS_PARSE_SECONDS (10) or the run's
#                  ARB_DOCS_TOTAL_SECONDS (300). An unchanged *.md file over
#                  2 MiB, or not parsed in time, also fails: it could hide a
#                  dangling link.
#   broken_link    a relative link, image or reference definition in a
#                  changed *.md file, as markdown-it-py parses it (CommonMark
#                  plus tables and strikethrough: code, HTML and titles are
#                  not links), whose target is neither a file nor a directory
#                  in HEAD's tree. A link starting with / resolves from the
#                  repo root; one that climbs above it is broken. #anchors and
#                  ?queries are stripped and not checked; links with a scheme,
#                  // or only an #anchor, and autolinks, are not checked.
#   dangling_link  an unchanged *.md file at HEAD links to a path that
#                  resolved at base and does not at HEAD.
# Everything is read from the trusted repo's trees and blobs (by object id),
# never from a checkout: no attribute or filter of the branch changes the
# bytes judged. Symlinks are followed only within the tree (8 hops; an
# absolute or escaping target does not resolve), and a symlinked *.md file is
# not read. Paths and targets are compared as bytes. Needs python3 with
# markdown-it-py (python3-markdown-it); without it the check fails (exit 1).
#
# The verdict is also recorded, for finalize-pr.sh --docs, at
#   <trusted root>/evidence/<run_id>/<head>/docs.json
#
# stdout: {verdict: pass|fail, base_sha, head_sha, run_id, files (first 200),
#   file_count, reasons (first 50), reason_count, truncated}; strings are cut
#   to 300 characters, so the verdict stays far below the 1 MiB stdout cap.
# Exit 2: bad input (nothing printed). Exit 3: refused (moved base). Exit 1: git failure.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu
die() { echo "docs-check: $*" >&2; exit 2; }
refuse() { echo "docs-check: refusing: $*" >&2; exit 3; }
fail() { echo "docs-check: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key required"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
arb_trusted_root
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM
arb_sync || refuse "$ARB_ERR"
# The run's evidence lock, from here to exit: finalize-pr.sh --docs never
# reads a record while this head is being rechecked, and an earlier record
# for this head is removed first, so a recheck that aborts leaves no pass.
EV="$TR/evidence/$INIT_RUN/$ARB_HEAD"
arb_evidence_lock || fail "$ARB_ERR"
rm -f "$EV/docs.json" || fail "cannot clear the earlier record for $ARB_HEAD"
arb_dirty > "$TMP/dirty" || refuse "$ARB_ERR"
# early_fail <rule> <detail> <NUL-delimited paths> [ctl]: a failing verdict
# for the doer to fix, recorded (so no earlier pass stands), then exit 0.
# With ctl, only the paths holding a control character are named.
early_fail() {
  mkdir -p "$EV" || fail "cannot create $EV"
  jq -Rsc --arg b "$INIT_BASE" --arg h "$ARB_HEAD" --arg run "$INIT_RUN" --arg rule "$1" --arg d "$2" --arg only "${4:-}" '
    [split("\u0000")[] | select(length > 0)
     | select($only != "ctl" or test("[\\u0001-\\u001f\\u007f]")) | .[0:300]] | unique as $p
    | {verdict: "fail", base_sha: $b, head_sha: $h, run_id: $run, files: [], file_count: 0,
       reasons: [$p[0:50][] | {rule: $rule, file: ., line: 0, detail: $d}],
       reason_count: ($p | length), truncated: (($p | length) > 50)}' < "$3" > "$TMP/verdict" ||
    fail "cannot write the verdict"
  cp "$TMP/verdict" "$EV/docs.json.tmp.$$" && mv -f "$EV/docs.json.tmp.$$" "$EV/docs.json" || fail "cannot record the verdict"
  cat "$TMP/verdict"
  exit 0
}
if [ -s "$TMP/dirty" ]; then
  # Uncommitted work is the doer's to fix, not a refusal that ends the run.
  tr '\n' '\000' < "$TMP/dirty" > "$TMP/dirty.z"
  early_fail uncommitted "not committed: commit it or remove it" "$TMP/dirty.z"
fi
arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$ARB_HEAD" || refuse "$ARB_ERR"

_nrc=0
arb_names "$TMP/changed" --no-renames "$INIT_BASE" "$ARB_HEAD" || _nrc=$?
if [ "$_nrc" = 2 ]; then
  # A name holding a control character is the doer's to fix (rename it and
  # rewrite the commits that hold it), not an error that ends the run.
  early_fail scope "a path holding a control character: rename it, and rewrite the branch so no outgoing commit holds the old name" "$TMP/changed.z" ctl
fi
[ "$_nrc" = 0 ] || fail "${ARB_ERR:-git diff failed}"
# Every path any outgoing commit touches (merges against each parent): a
# change made and reverted is still published, so it is judged for scope too.
tg log -z --format= --name-only --no-renames -m "$INIT_BASE..$ARB_HEAD" -- > "$TMP/history.z" ||
  fail "cannot list the outgoing commits' paths"
tg ls-tree -r -z -l --full-tree "$INIT_BASE" > "$TMP/base.z" || fail "cannot list the tree at $INIT_BASE"
tg ls-tree -r -z -l --full-tree "$ARB_HEAD" > "$TMP/head.z" || fail "cannot list the tree at $ARB_HEAD"

# The checker runs twice: "plan" lists the blobs it needs (every symlink
# target of both trees, which are small, and every regular markdown file at
# HEAD under the size cap), read in one batch from the trusted repo by object
# id and never from a checkout, so no attribute or filter of the branch
# changes the bytes judged; "check" judges them. Markdown is parsed by
# markdown-it-py (CommonMark plus tables and strikethrough), each file once,
# under a time limit; a missing parser fails closed.
cat > "$TMP/check.py" <<'PY'
import json, os, re, signal, sys
from urllib.parse import unquote_to_bytes
from markdown_it import MarkdownIt

mode, tmp = sys.argv[1], sys.argv[2]
MAXLINK = 4096                  # a relative path longer than this is broken
MAXBYTES = 2 << 20              # a markdown file larger than this is not read
MAXLINKBLOB = 4096              # a symlink target longer than this does not resolve
PER_FILE = float(os.environ.get("ARB_DOCS_PARSE_SECONDS") or 10)
TOTAL = float(os.environ.get("ARB_DOCS_TOTAL_SECONDS") or 300)

def tree(name):
    t = {}
    for e in open(f"{tmp}/{name}.z", "rb").read().split(b"\0"):
        if not e:
            continue
        meta, path = e.split(b"\t", 1)
        mode_, typ, oid, size = meta.split()
        t[path] = (mode_, typ, oid, int(size) if size != b"-" else 0)
    return t

def dirs(t):
    d = {b""}
    for p in t:
        c = p.split(b"/")[:-1]
        while c:
            d.add(b"/".join(c)); c.pop()
    return d

changed = [l for l in open(f"{tmp}/changed", "rb").read().split(b"\n") if l]
history = sorted({h for h in open(f"{tmp}/history.z", "rb").read().split(b"\0") if h})
_w = open(f"{tmp}/widths.z", "rb").read().split(b"\0")
width = {}
for k in range(0, len(_w) - 2, 3):
    v = _w[k + 2]
    v = v.lstrip(b" \t\n\v\f\r")             # git parses with strtol:
    d = v[1:] if v[:1] in (b"+", b"-") else v   # leading space, a sign
    d = d.lstrip(b"0") or (b"0" if d else b"")
    n = int(d) if d.isdigit() and len(d) <= 10 else 0
    n = n if v[:1] != b"-" and n <= 2**31 - 1 else 0
    width[_w[k]] = n if n > 0 else 7
base, head = tree("base"), tree("head")
bdirs, hdirs = dirs(base), dirs(head)

def is_md(t, p):
    e = t.get(p)
    return e is not None and p.endswith(b".md") and e[1] == b"blob" and e[0] in (b"100644", b"100755")

if mode == "plan":
    want = set()
    for t in (base, head):
        for e in t.values():
            if e[0] == b"120000" and e[3] <= MAXLINKBLOB:
                want.add(e[2])
    for p, e in head.items():
        if is_md(head, p) and e[3] <= MAXBYTES:
            want.add(e[2])
    for oid in sorted(want):
        sys.stdout.buffer.write(oid + b"\n")
    sys.exit(0)

blobs = {}
with open(f"{tmp}/blobs", "rb") as f:
    while True:
        hdr = f.readline()
        if not hdr:
            break
        h = hdr.split()
        if len(h) != 3 or h[1] != b"blob":
            sys.exit(f"missing blob {hdr!r}")
        n = int(h[2]); blobs[h[0]] = f.read(n); f.read(1)

def exists(t, d, path, must_dir=False):
    """path (components, dot segments already removed as a URL) names a file or
    directory of tree t (a directory when must_dir). Symlinks are followed
    within the tree with filesystem semantics, component by component, so
    "missing/.." does not resolve; at most 8 symlinks; absolute, escaping or
    oversized targets do not resolve."""
    if path is None:
        return False
    todo = list(path); cur = []; hops = 0
    while todo:
        c = todo.pop(0)
        if c in (b"", b"."):
            continue
        if c == b"..":
            if not cur:
                return False
            cur.pop(); continue
        cand = b"/".join(cur + [c]); e = t.get(cand)
        if e is not None and e[0] == b"120000":
            hops += 1
            tgt = blobs.get(e[2])
            if hops > 8 or tgt is None or tgt.startswith(b"/"):
                return False
            todo = tgt.split(b"/") + todo
            continue
        if cand in d:
            cur.append(c)
        elif e is not None and e[1] == b"blob" and not todo and not must_dir:
            return True
        else:
            return False
    return True

# No nesting limit: markdown-it silently drops what lies past its limit, so it
# is lifted and nesting too deep for the recursion limit is reported instead.
md = MarkdownIt("commonmark", {"maxNesting": 10**9}).enable(["table", "strikethrough"])
# The destination as written (entities and escapes decoded, nothing trimmed or
# re-encoded): resolve() applies the browser's rules to it.
md.normalizeLink = lambda url: url
sys.setrecursionlimit(4000)
SCHEME = re.compile(rb"^[A-Za-z][A-Za-z0-9+.-]*:")

class Unparsed(Exception):
    """The file cannot be inspected (deterministic: same at base)."""
class OutOfTime(Exception):
    """The file was not inspected in time."""

def alarm(*_):
    raise OutOfTime()
signal.signal(signal.SIGALRM, alarm)
spent = 0.0
parsed = {}

def links(oid):
    """([(line, href)], code lines): each link, image and reference
    definition (duplicates included), and the 1-based lines inside fenced or
    indented code, as markdown-it parses them; parsed once per blob."""
    global spent
    if oid in parsed:
        r = parsed[oid]
        if isinstance(r, Exception):
            raise r
        return r
    left = min(PER_FILE, TOTAL - spent)
    if left <= 0:
        parsed[oid] = OutOfTime(); raise parsed[oid]
    text = blobs[oid].decode("utf-8", "replace")
    env = {}
    t0 = os.times().elapsed
    signal.setitimer(signal.ITIMER_REAL, left)
    try:
        toks = md.parse(text, env)
    except RecursionError:
        parsed[oid] = Unparsed(b"nested too deeply to check"); raise parsed[oid]
    except OutOfTime:
        parsed[oid] = OutOfTime(); raise parsed[oid]
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        spent += os.times().elapsed - t0
    out = []; code = set()
    for tok in toks:
        if tok.type in ("fence", "code_block") and tok.map:
            code.update(range(tok.map[0] + 1, tok.map[1] + 1))
        if tok.type != "inline" or not tok.children:
            continue
        line = tok.map[0] + 1 if tok.map else 0
        for c in tok.children:
            if c.type in ("softbreak", "hardbreak"):
                line += 1
            elif c.type in ("link_open", "image"):
                h = c.attrGet("href" if c.type == "link_open" else "src")
                if h is not None and c.markup != "autolink":
                    out.append((line, h))
    for ref in list(env.get("references", {}).values()) + list(env.get("duplicate_refs", [])):
        m = ref.get("map")
        out.append((m[0] + 1 if m else 0, ref.get("href", "")))
    parsed[oid] = (out, code)
    return parsed[oid]

def resolve(frm, href):
    """(components or None, must be a directory?, checked?) for a link from
    repo path frm, by the browser's URL rules (WHATWG): tab, CR and LF are
    dropped, C0 controls and spaces trimmed from both ends, and a backslash
    is a slash; dot segments are removed lexically."""
    h = re.sub(rb"[\t\r\n]", b"", href.encode("utf-8")).strip(bytes(range(0x21))).replace(b"\\", b"/")
    if h == b"" or SCHEME.match(h) or h.startswith(b"//") or h.startswith(b"#"):
        return None, False, False
    h = re.split(rb"[#?]", h, maxsplit=1)[0]
    if h == b"":
        return None, False, False
    if len(h) > MAXLINK:
        return None, False, True
    # Dot-segment removal on the raw (still encoded) segments as browsers do
    # it (WHATWG: %2e counts as a dot, so the rendered link opens what this
    # checks), empty
    # ones kept; only then is each remaining segment decoded and mapped to a
    # git path component. A decoded slash inside a segment names nothing.
    out = [] if h.startswith(b"/") else [(c, False) for c in frm.split(b"/")[:-1]]
    raw = h.split(b"/")
    if h.startswith(b"/"):
        raw = raw[1:]
    must_dir = False
    for k, seg in enumerate(raw):
        d = unquote_to_bytes(seg) if b"%" in seg else seg
        last = k == len(raw) - 1
        if d == b".":
            must_dir = last
        elif d == b"..":
            if not out:
                return None, False, True
            out.pop(); must_dir = last
        else:
            out.append((seg, True)); must_dir = last and seg == b""
    comps = []
    for c, encoded in out:
        c = unquote_to_bytes(c) if encoded else c
        if b"/" in c:
            return None, False, True
        comps.append(c)
    # The href's own trailing slash leaves one empty segment that only marks a
    # directory; any other empty segment names no git path.
    if raw and raw[-1] == b"" and comps and comps[-1] == b"":
        comps.pop()
    if b"" in comps:
        return None, False, True
    return comps, must_dir, True

def shown_href(href):
    return unquote_to_bytes(href.encode("utf-8")[:MAXLINK])

reasons = []
def reason(rule, f, line, detail):
    reasons.append((rule, f, line, detail))

if not changed:
    reason("no_change", b"", 0, b"base..HEAD changes nothing")
def out_of_scope(p):
    if not (p.startswith(b"docs/") and len(p) > 5 or (b"/" not in p and len(p) > 3 and p.endswith(b".md"))):
        return b"outside docs/ and top-level *.md"
    if p.split(b"/")[-1].startswith(b".git"):
        return b"a .git* file (attributes, ignores, modules) is not documentation"
    return None
for p in changed:
    why = out_of_scope(p)
    if why:
        reason("scope", p, 0, why)
REWRITE = b"; it is published with the history even though HEAD no longer changes it: rewrite the branch so no outgoing commit touches it"
changed_once = set(changed)
for p in history:
    if p in changed_once:
        continue
    if any(c < 0x20 or c == 0x7f for c in p):
        reason("scope", p, 0, b"an outgoing commit touches a path holding a control character" + REWRITE)
        continue
    why = out_of_scope(p)
    if why:
        reason("scope", p, 0, b"touched by an outgoing commit, " + why + REWRITE)

TIMEMSG = b"could not be checked in time"
changed_set = set(changed)
for p in changed:
    if not is_md(head, p):
        continue
    e = head[p]
    if e[3] > MAXBYTES:
        reason("format", p, 0, b"too large to check (over 2 MiB)"); continue
    raw = blobs[e[2]]
    try:
        raw.decode("utf-8")
    except UnicodeDecodeError:
        reason("format", p, 0, b"not valid UTF-8"); continue
    if raw and not raw.endswith(b"\n"):
        reason("format", p, 0, b"no final newline")
    if re.search(rb"\r(?!\n)", raw):
        reason("format", p, 0, b"bare CR line ending")
    try:
        found, code = links(e[2])
    except Unparsed as x:
        reason("format", p, 0, x.args[0]); continue
    except OutOfTime:
        reason("format", p, 0, TIMEMSG); continue
    # Conflict markers at least the base's width for this path (git's
    # conflict-marker-size, default 7), outside fenced and indented code,
    # where they would be document content.
    w = width.get(p, 7)
    marker = re.compile(rb"^(?:<{%d,}|>{%d,}|\|{%d,})(?:[ \t]|$)" % (w, w, w))
    for n, l in enumerate(re.split(rb"\r\n|\r|\n", raw), 1):
        if n not in code and marker.match(l):
            reason("format", p, n, b"conflict marker")
    for line, href in found:
        comp, must_dir, chk = resolve(p, href)
        if chk and not exists(head, hdirs, comp, must_dir):
            reason("broken_link", p, line, shown_href(href))

# Every unchanged markdown file is read for links that resolved at base and
# no longer resolve at HEAD (a deletion, a type change, a retargeted symlink).
# One that cannot be read or checked in time fails the check; one that cannot
# be parsed (the same at base) is skipped.
for p in sorted(head):
    if p in changed_set or not is_md(head, p):
        continue
    e = head[p]
    if e[3] > MAXBYTES:
        reason("format", p, 0, b"too large to check for dangling links (over 2 MiB)"); continue
    try:
        found, _ = links(e[2])
    except Unparsed:
        continue
    except OutOfTime:
        reason("format", p, 0, TIMEMSG); continue
    for line, href in found:
        comp, must_dir, chk = resolve(p, href)
        if chk and comp is not None and exists(base, bdirs, comp, must_dir) and not exists(head, hdirs, comp, must_dir):
            reason("dangling_link", p, line, shown_href(href))

def show(b):
    s = b.decode("utf-8", "replace")
    return s if len(s) <= 300 else s[:300] + "..."
shown = [{"rule": r, "file": show(f), "line": n, "detail": show(d)} for r, f, n, d in reasons[:50]]
json.dump({"reasons": shown, "reason_count": len(reasons), "files": [show(f) for f in changed[:200]],
           "file_count": len(changed), "truncated": len(reasons) > 50 or len(changed) > 200},
          sys.stdout, ensure_ascii=False, sort_keys=True)
sys.stdout.write("\n")
PY

# Conflict-marker width per changed path, from the base's attributes only (a
# .git* file in the change is out of scope).
tg check-attr --source="$INIT_BASE" -z --stdin conflict-marker-size < "$TMP/changed.z" > "$TMP/widths.z" ||
  fail "cannot read the base's attributes"
python3 -I "$TMP/check.py" plan "$TMP" > "$TMP/need" || fail "the checker failed (plan)"
tg cat-file --batch < "$TMP/need" > "$TMP/blobs" || fail "cannot read the needed blobs"
python3 -I "$TMP/check.py" check "$TMP" > "$TMP/out" || fail "the checker failed"

jq -c --arg b "$INIT_BASE" --arg h "$ARB_HEAD" --arg run "$INIT_RUN" '
  {verdict: (if .reason_count == 0 then "pass" else "fail" end), base_sha: $b, head_sha: $h, run_id: $run,
   files, file_count, reasons, reason_count, truncated}' "$TMP/out" > "$TMP/verdict" || fail "cannot write the verdict"

# The verdict is evidence: finalize-pr.sh --docs pushes only a commit with a
# passing record here (still under the lock taken above).
mkdir -p "$EV" || fail "cannot create $EV"
cp "$TMP/verdict" "$EV/docs.json.tmp.$$" && mv -f "$EV/docs.json.tmp.$$" "$EV/docs.json" || fail "cannot record the verdict"
cat "$TMP/verdict"
