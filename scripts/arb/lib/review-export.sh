#!/bin/sh
# review-export.sh: a trusted copy of a docs change for a judge to read.
#
#   review-export.sh --init-key <key> --sha <full commit id>
#
# A judge that runs git in the doer's work repo can be shown other content
# than the commit holds (replace refs, local config, diff drivers). This
# script reads the commit from the run's trusted repo (trust.sh) instead and
# writes, under <workspace>/arb-review (beside the work tree, never in it):
#   head/            the whole tree at --sha (the judge reads code here too)
#   base/            docs/ and top-level *.md as they were at the init base
#   change.diff      git diff base..sha (no external diff, no textconv)
#   files.txt        git diff --name-status base..sha
#   base-symlinks.txt, head-symlinks.txt
#                    "<path> -> <target>" for each symlink; none is created
# Files are written from blobs by object id: no attribute (export-ignore,
# export-subst, filters) of the branch changes what is written.
#
# Refuses (exit 3, and the earlier export removed, so no stale copy remains)
# unless the work tree's HEAD is exactly --sha, the work tree is clean, and
# the workspace's top level holds only what the ARB scripts create (src/,
# work/, arb-review/): agents start there, and a harness reads instruction
# and config files (AGENTS.md, .codex/ and the like) from its start
# directory, so nothing the doer leaves there may reach the judge.
# Blobs stream to disk one at a time: no file is held in memory whole.
#
# TRUSTED (trust.sh): the init output at --init-key. Everything else on stdin
# is ignored.
#
# stdout: {sha, base_sha, dir, base, head, diff, files}
# Exit 2: bad input. Exit 3: refused. Exit 1: git or write failure.
# shellcheck disable=SC2153 # TREPO, INIT_* and ARB_* are set by trust.sh
set -eu

die() { echo "review-export: $*" >&2; exit 2; }
refuse() { echo "review-export: refusing: $*" >&2; exit 3; }
fail() { echo "review-export: $*" >&2; exit 1; }
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY=""
SHA=""
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "--init-key needs a key"; INIT_KEY="$2"; shift ;;
    --sha) [ $# -ge 2 ] || die "--sha needs a commit id"; SHA="$2"; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key required"
printf '%s' "$SHA" | grep -Eq '^[0-9a-f]{40}([0-9a-f]{24})?$' || die "--sha must be a full commit id"

IN="$(cat)"
printf '%s' "$IN" | jq -e 'type == "object"' >/dev/null 2>&1 || die "stdin is not a JSON object"
arb_trusted_root || die "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || die "$ARB_ERR"

OUT="$INIT_WS/arb-review"
case "$OUT/" in "$INIT_WORK"/*) die "the export would land inside the work tree" ;; esac
# The earlier export, and staging left by an export that was killed (its
# trap never ran), go first: neither may reach the judge or block this run.
rm -rf "$OUT" "$INIT_WS"/.arb-review.tmp.* || fail "cannot remove the earlier export"

TMP="$(mktemp -d)"
NEW=""
trap 'trap "" HUP INT TERM; rm -rf "$TMP" ${NEW:+"$NEW"}' EXIT
trap 'exit 1' HUP INT TERM
arb_sync || fail "$ARB_ERR"
[ "$ARB_HEAD" = "$SHA" ] || refuse "HEAD $ARB_HEAD is not $SHA"
arb_dirty > "$TMP/dirty" || fail "$ARB_ERR"
[ ! -s "$TMP/dirty" ] || refuse "the work tree has uncommitted changes"
EXTRA="$(cd "$INIT_WS" && find . -mindepth 1 -maxdepth 1 ! -name src ! -name work ! -name arb-review -print | sed 's|^\./||' | head -n 20 | tr '\n' ' ')" ||
  fail "cannot list the workspace"
[ -z "$EXTRA" ] || refuse "the workspace holds files outside src/, work/ and arb-review/, where the judge starts: $EXTRA"

NEW="$INIT_WS/.arb-review.tmp.$$"
rm -rf "$NEW"
mkdir -p "$NEW/base" "$NEW/head" || fail "cannot create $NEW"

cat > "$TMP/export.py" <<'PY'
import os, sys
mode, tmp, side, dest, scope = sys.argv[1:6]

def entries():
    for e in open(f"{tmp}/{side}.z", "rb").read().split(b"\0"):
        if not e:
            continue
        meta, path = e.split(b"\t", 1)
        m, kind, oid = meta.split(b" ")[:3]
        if kind != b"blob":
            continue
        if scope == "docs" and not (path.startswith(b"docs/") or (b"/" not in path and path.endswith(b".md") and len(path) > 3)):
            continue
        if any(p in (b"", b".", b"..") for p in path.split(b"/")):
            continue
        yield m, oid, path

todo = list(entries())
if mode == "plan":
    with open(f"{tmp}/{side}.oids", "wb") as f:
        for m, oid, path in todo:
            f.write(oid + b"\n")
    sys.exit(0)

# write: cat-file --batch records on stdin, in the order planned.
src = sys.stdin.buffer
links = []
for m, oid, path in todo:
    head = src.readline().rstrip(b"\n").split(b" ")
    if len(head) != 3 or head[0] != oid or head[1] != b"blob":
        sys.exit(f"unexpected batch record for {path!r}")
    left = int(head[2])
    if m == b"120000":
        links.append(path + b" -> " + src.read(left))
    else:
        target = os.path.join(dest.encode(), path)
        os.makedirs(os.path.dirname(target), exist_ok=True)
        fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o644)
        with os.fdopen(fd, "wb") as f:
            while left:
                chunk = src.read(min(left, 1 << 20))
                if not chunk:
                    sys.exit("short batch read")
                f.write(chunk)
                left -= len(chunk)
    if src.read(1) != b"\n":
        sys.exit("malformed batch stream")
with open(f"{dest}-symlinks.txt", "wb") as f:
    for l in links:
        f.write(l + b"\n")
PY

for side in base head; do
  if [ "$side" = base ]; then C="$INIT_BASE"; SCOPE=docs; else C="$SHA"; SCOPE=all; fi
  tg ls-tree -r -z --full-tree "$C" > "$TMP/$side.z" || fail "cannot list the tree at $C"
  python3 -I "$TMP/export.py" plan "$TMP" "$side" "$NEW/$side" "$SCOPE" || fail "cannot plan the $side export"
  tg cat-file --batch < "$TMP/$side.oids" | python3 -I "$TMP/export.py" write "$TMP" "$side" "$NEW/$side" "$SCOPE" ||
    fail "cannot write the $side export"
done
tg diff --no-ext-diff --no-textconv --no-renames --no-color "$INIT_BASE" "$SHA" -- > "$NEW/change.diff" ||
  fail "cannot write the diff"
tg diff --no-ext-diff --no-renames --name-status "$INIT_BASE" "$SHA" -- > "$NEW/files.txt" ||
  fail "cannot write the changed paths"
mv "$NEW" "$OUT" || fail "cannot move the export into place"
NEW=""

jq -nc --arg s "$SHA" --arg b "$INIT_BASE" --arg d "$OUT" '
  {sha: $s, base_sha: $b, dir: $d, base: ($d + "/base"), head: ($d + "/head"),
   diff: ($d + "/change.diff"), files: ($d + "/files.txt")}'
