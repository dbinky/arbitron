#!/bin/sh
# docs-check.sh: ARB-docfix's link and format check (ARB design §9). It judges
# the work tree's HEAD against the init base, from the trusted repo.
#
#   docs-check.sh --init-key <key>
#
# TRUSTED (trust.sh): the init output at --init-key. Everything else on stdin
# is ignored. The work tree must be clean and the init base must still be the
# merge-base of HEAD and the target.
#
# Rules (each failure is one reason {rule, file, line, detail}):
#   no_change      base..HEAD changes nothing.
#   scope          a changed path outside docs/ or a top-level *.md file.
#   format         a changed *.md file at HEAD: not valid UTF-8, no final
#                  newline, a conflict marker line (<<<<<<< or >>>>>>>), or
#                  one that cannot be fully parsed: over 2 MiB, over 500
#                  reference definitions, or nested too deeply (about 1000
#                  levels). A file that cannot be inspected never passes.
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
# stdout: {verdict: pass|fail, base_sha, head_sha, files (first 200),
#   file_count, reasons (first 50), reason_count, truncated}; strings are cut
#   to 300 characters, so the verdict stays far below the 1 MiB stdout cap.
# Exit 2: bad input (nothing printed). Exit 3: refused (dirty work tree, moved
# base). Exit 1: git failure.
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
trap 'rm -rf "$TMP"' EXIT
arb_sync || refuse "$ARB_ERR"
arb_dirty > "$TMP/dirty" || refuse "$ARB_ERR"
[ ! -s "$TMP/dirty" ] || refuse "the work tree has uncommitted changes"
arb_fetch_target || fail "$ARB_ERR"
arb_check_base "$ARB_HEAD" || refuse "$ARB_ERR"

arb_names "$TMP/changed" --no-renames "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
tg ls-tree -r -z --full-tree "$INIT_BASE" > "$TMP/base.z" || fail "cannot list the tree at $INIT_BASE"
tg ls-tree -r -z --full-tree "$ARB_HEAD" > "$TMP/head.z" || fail "cannot list the tree at $ARB_HEAD"

# The checker runs twice: "plan" lists the blobs it needs (markdown to judge,
# symlink targets to resolve), read from the trusted repo by object id and
# never from a checkout, so no attribute or filter of the branch changes the
# bytes judged; "check" judges them. Markdown is parsed by markdown-it-py
# (CommonMark plus tables and strikethrough): a missing parser fails closed.
cat > "$TMP/check.py" <<'PY'
import json, re, sys
from urllib.parse import unquote_to_bytes
from markdown_it import MarkdownIt

mode, tmp = sys.argv[1], sys.argv[2]
MAXLINK = 4096

def tree(name):
    t = {}
    for e in open(f"{tmp}/{name}.z", "rb").read().split(b"\0"):
        if not e:
            continue
        meta, path = e.split(b"\t", 1)
        mode_, typ, oid = meta.split(b" ")
        t[path] = (mode_, typ, oid)
    return t

def dirs(t):
    d = {b""}
    for p in t:
        c = p.split(b"/")[:-1]
        while c:
            d.add(b"/".join(c)); c.pop()
    return d

changed = [l for l in open(f"{tmp}/changed", "rb").read().split(b"\n") if l]
base, head = tree("base"), tree("head")
bdirs, hdirs = dirs(base), dirs(head)
blobs = {}
# Both modes read what earlier rounds fetched: plan extends it.
data = open(f"{tmp}/blobs", "rb").read(); i = 0
while i < len(data):
    j = data.index(b"\n", i); hdr = data[i:j].split(b" ")
    if len(hdr) != 3 or hdr[1] != b"blob":
        sys.exit(f"missing blob {hdr[0]!r}")
    n = int(hdr[2]); blobs[hdr[0]] = data[j + 1:j + 1 + n]; i = j + 1 + n + 1

need = set()

def norm(parts):
    out = []
    for c in parts:
        if c in (b"", b"."):
            continue
        if c == b"..":
            if not out:
                return None
            out.pop()
        else:
            out.append(c)
    return out

def exists(t, d, path):
    """path (components, already normalised lexically as a URL) names a file
    or directory of tree t. Symlinks are followed within the tree with
    filesystem semantics: their targets are walked component by component, so
    "missing/.." does not resolve. At most 8 symlinks; absolute or escaping
    targets do not resolve."""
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
            if hops > 8:
                return False
            if e[2] not in blobs:
                need.add(e[2]); return False
            tgt = blobs[e[2]]
            if tgt.startswith(b"/"):
                return False
            todo = tgt.split(b"/") + todo
            continue
        if cand in d:
            cur.append(c)
        elif e is not None and e[1] == b"blob" and not todo:
            return True
        else:
            return False
    return True

def regular_md(p):
    e = head.get(p)
    return e is not None and p.endswith(b".md") and e[1] == b"blob" and e[0] in (b"100644", b"100755")

def md_blob(p):
    oid = head[p][2]
    if oid not in blobs:
        need.add(oid); return None
    return blobs[oid]

# No nesting limit: markdown-it drops what lies past its limit silently, so it
# is lifted and nesting too deep for the recursion limit is reported instead.
md = MarkdownIt("commonmark", {"maxNesting": 10**9}).enable(["table", "strikethrough"])
sys.setrecursionlimit(4000)
MAXREFS = 500        # reference definitions cost markdown-it quadratic time
MAXBYTES = 2 << 20
REFLINE = re.compile(rb"^[ >]*\[[^\n]*\]:", re.M)

class Unparsed(Exception):
    pass
SCHEME = re.compile(rb"^[A-Za-z][A-Za-z0-9+.-]*:")

def links(raw):
    """(line, destination bytes) for each link, image and reference
    definition, as markdown-it parses them."""
    if len(raw) > MAXBYTES:
        raise Unparsed(b"too large to check (over 2 MiB)")
    if len(REFLINE.findall(raw)) > MAXREFS:
        raise Unparsed(b"too many reference definitions to check (over 500)")
    text = raw.decode("utf-8", "replace")
    env = {}
    out = []
    try:
        toks = md.parse(text, env)
    except RecursionError:
        raise Unparsed(b"nested too deeply to check")
    for tok in toks:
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
    for ref in env.get("references", {}).values():
        out.append((0, ref.get("href", "")))
    return out

def resolve(frm, href):
    """(components or None, checked?) for a link from repo path frm."""
    h = href.encode("utf-8")
    if h == b"" or SCHEME.match(h) or h.startswith(b"//") or h.startswith(b"#"):
        return None, False
    h = re.split(rb"[#?]", h, maxsplit=1)[0]
    if h == b"":
        return None, False
    if len(h) > MAXLINK:
        return None, True
    h = unquote_to_bytes(h)
    parts = h.split(b"/")
    start = [] if h.startswith(b"/") else frm.split(b"/")[:-1]
    return norm(start + parts), True

def shown_href(href):
    return unquote_to_bytes(href.encode("utf-8")[:MAXLINK])

reasons = []
def reason(rule, f, line, detail):
    reasons.append((rule, f, line, detail))

if not changed:
    reason("no_change", b"", 0, b"base..HEAD changes nothing")
for p in changed:
    if not (p.startswith(b"docs/") or (b"/" not in p and p.endswith(b".md"))):
        reason("scope", p, 0, b"outside docs/ and top-level *.md")

changed_set = set(changed)
for p in changed:
    if not regular_md(p):
        continue
    raw = md_blob(p)
    if raw is None:
        continue
    try:
        raw.decode("utf-8")
    except UnicodeDecodeError:
        reason("format", p, 0, b"not valid UTF-8"); continue
    if raw and not raw.endswith(b"\n"):
        reason("format", p, 0, b"no final newline")
    for n, l in enumerate(raw.split(b"\n"), 1):
        if re.match(rb"^(?:<{7}|>{7})(?: |\r?$)", l):
            reason("format", p, n, b"conflict marker")
    try:
        found = links(raw)
    except Unparsed as e:
        reason("format", p, 0, e.args[0]); continue
    for line, href in found:
        comp, chk = resolve(p, href)
        if chk and not exists(head, hdirs, comp):
            reason("broken_link", p, line, shown_href(href))

# Every unchanged markdown file is read for links that resolved at base and
# no longer resolve at HEAD (a deletion, a type change, a retargeted symlink).
for p in sorted(head):
    if p in changed_set or not regular_md(p):
        continue
    raw = md_blob(p)
    if raw is None:
        continue
    try:
        found = links(raw)
    except Unparsed:
        continue  # unchanged and unparseable at base too; not this change's
    for line, href in found:
        comp, chk = resolve(p, href)
        if chk and comp is not None and exists(base, bdirs, comp) and not exists(head, hdirs, comp):
            reason("dangling_link", p, line, shown_href(href))

if mode == "plan":
    # One more round of symlink targets may be needed once those are read;
    # the shell repeats plan until the list is stable.
    for oid in sorted(need | set(blobs)):
        sys.stdout.buffer.write(oid + b"\n")
    sys.exit(0)
if need:
    sys.exit("blobs were not read: " + ", ".join(sorted(o.decode() for o in need)))

def show(b):
    s = b.decode("utf-8", "replace")
    return s if len(s) <= 300 else s[:300] + "..."
shown = [{"rule": r, "file": show(f), "line": n, "detail": show(d)} for r, f, n, d in reasons[:50]]
json.dump({"reasons": shown, "reason_count": len(reasons), "files": [show(f) for f in changed[:200]],
           "file_count": len(changed), "truncated": len(reasons) > 50 or len(changed) > 200},
          sys.stdout, ensure_ascii=False, sort_keys=True)
sys.stdout.write("\n")
PY

# plan, read, repeat: each round may reveal symlink targets to read (at most
# 10 rounds, since a resolution follows at most 8 hops).
: > "$TMP/blobs"; : > "$TMP/need.prev"
i=0
while :; do
  python3 -I "$TMP/check.py" plan "$TMP" > "$TMP/need" || fail "the checker failed (plan)"
  cmp -s "$TMP/need" "$TMP/need.prev" && break
  i=$((i + 1)); [ "$i" -le 10 ] || fail "symlink resolution did not settle"
  tg cat-file --batch < "$TMP/need" > "$TMP/blobs" || fail "cannot read the needed blobs"
  cp "$TMP/need" "$TMP/need.prev"
done
python3 -I "$TMP/check.py" check "$TMP" > "$TMP/out" || fail "the checker failed"

jq -c --arg b "$INIT_BASE" --arg h "$ARB_HEAD" '
  {verdict: (if .reason_count == 0 then "pass" else "fail" end), base_sha: $b, head_sha: $h,
   files, file_count, reasons, reason_count, truncated}' "$TMP/out"
