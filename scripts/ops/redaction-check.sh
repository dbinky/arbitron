#!/bin/bash
# redaction-check.sh: fail when text about to be published from the
# orchestrator's books carries something that must stay private (design §11).
#
#   redaction-check.sh [opts] --diff <base> [--head <ref>] [-- <path>...]
#       for EVERY commit from the merge-base of <base> and <head> (default
#       HEAD) up to <head>: the lines it adds in the given paths (default: the
#       books) against its first parent, the names of the files it changes,
#       and its message. Content added in one commit and removed in a later
#       one is still caught: every commit is published. Binary changes fail.
#       A merge commit is scanned only for what it adds against EVERY parent
#       (its own resolution); what a parent brought in is scanned on the
#       commits that made it.
#   redaction-check.sh [opts] --files <file>...
#       every line of each file, and the file names
#   redaction-check.sh [opts] --stdin <label>
#       every line of stdin, reported as <label>:<line>
#
# Options:
#   --denylist <file>    private names, one per line (# comments). Default:
#                        $ARB_REDACT_DENYLIST, /etc/arbitron/redaction-denylist,
#                        then ~/.arbitron/redaction-denylist. The list never
#                        lives in this repo: it is what the repo must not say.
#   --require-denylist   exit 2 when no denylist is found (CI uses this)
#   --history            instead of --diff: scan every commit reachable from
#                        --head except those reachable from a --published
#                        commit. For a ref whose destination base cannot be
#                        trusted (a new branch); with no --published it
#                        scans the whole history.
#   --object <sha>       scan one raw commit or tag object: its headers
#                        (author, committer, tagger) and its message
#   --published <sha>    with --diff or --history, repeatable: skip commits reachable from
#                        this commit, which the caller has verified is on
#                        the public destination already (the pre-push hook
#                        passes the branch tips `git ls-remote` reports). A
#                        local ref is never taken as proof. CI passes none
#                        and scans every commit.
#
# Categories: secret, webhook, ip, hostname, home-path, email, denylist,
# binary. Findings print as <file>[@<commit>]:<line>: <category>, never with
# the matched text: CI logs of a public repo are public too. A file whose
# name has a finding, or holds a control character, is reported only as
# file#<n> (its order in the scan); line 0 is the name itself.
# Exit: 0 clean, 1 findings, 2 usage or input error.
#
# Allowed on purpose: loopback (127.0.0.0/8, ::1), 0.0.0.0, 255.255.255.255,
# the documentation ranges 192.0.2/24, 198.51.100/24, 203.0.113/24,
# example.com/.org/.net and localhost URLs, /home/arbitron (the dev
# container's user), noreply@anthropic.com and GitHub noreply addresses, and
# key values that are named placeholders (FOO_API_KEY, ${VAR}, {{var}},
# <your-key>).
#
# Limits: the patterns are heuristics. They catch the shapes that leak in
# practice, not every encoding of a secret (base64 of a name, a split string,
# an image). Review still matters. There is no inline waiver: a false
# positive is fixed here, with a test.
#
# Run it BEFORE anything is public: before the first push of a books branch
# (scripts/ops/hooks/pre-push) and on a PR's title and body before creating
# it. CI (books.yml) is the backstop, not the first line.
set -euo pipefail

BOOKS=(docs/state docs/decision-requests docs/decisions)

usage() {
  echo "usage: redaction-check.sh [--denylist f] [--require-denylist] (--diff base [--head ref] [-- paths] | --files f... | --stdin label)" >&2
  exit 2
}

denylist="" require=0 mode="" base="" head="HEAD" label=""
files=() paths=()
published=()   # never read from the environment
while [ $# -gt 0 ]; do
  case "$1" in
    --denylist) denylist="${2:?}"; shift 2 ;;
    --require-denylist) require=1; shift ;;
    --published) [ -n "${2:-}" ] || usage; published+=("$2"); shift 2 ;;
    --diff) mode="diff"; base="${2:-}"; [ -n "$base" ] || usage; shift 2 ;;
    --history) mode="diff"; base=""; shift ;;
    --object) mode="object"; base="${2:-}"; [ -n "$base" ] || usage; shift 2 ;;
    --head) head="${2:-}"; [ -n "$head" ] || usage; shift 2 ;;
    --) shift; paths=("$@"); set -- ;;
    --files) mode="files"; shift; files=("$@"); set -- ;;
    --stdin) mode="stdin"; label="${2:-}"; [ -n "$label" ] || usage; shift 2 ;;
    -h|--help) sed -n '2,51p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "redaction-check: unknown argument: $1" >&2; usage ;;
  esac
done
[ -n "$mode" ] || usage

if [ -z "$denylist" ]; then
  if [ -n "${ARB_REDACT_DENYLIST:-}" ]; then
    # An explicitly named list that is missing is not silently replaced.
    if [ -r "$ARB_REDACT_DENYLIST" ]; then denylist="$ARB_REDACT_DENYLIST"; fi
  else
    for c in /etc/arbitron/redaction-denylist "$HOME/.arbitron/redaction-denylist"; do
      if [ -r "$c" ]; then denylist="$c"; break; fi
    done
  fi
elif [ ! -r "$denylist" ]; then
  denylist=""
fi
if [ -z "$denylist" ]; then
  if [ "$require" = 1 ]; then echo "redaction-check: no denylist found (required)" >&2; exit 2; fi
  echo "redaction-check: warning: no denylist; private names are not checked" >&2
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
rec="$work/records"
: > "$rec"

# Records, tab-separated:
#   F <fid> <hex path>               a file; its name is scanned too
#   L <fid> <commit|-> <line> <text> a line of that file
#   B <fid> <commit>                 a binary change to that file
#   M <label> <line> <text>          a line of stdin or of a commit message
declare -A fid_of=()
nf=0
fid() { # fid <path>: print the file's id, declaring it on first sight
  if [ -z "${fid_of[$1]+x}" ]; then
    nf=$((nf + 1)); fid_of[$1]=$nf
    printf 'F\t%s\t%s\n' "$nf" "$(printf '%s' "$1" | od -An -tx1 | tr -d ' \n')" >> "$rec"
  fi
}
fail_git() { echo "redaction-check: git $1 failed" >&2; exit 2; }

# A file's name is scanned as the path inside its git repo, or its basename
# outside one: where the caller's checkout lives is not what gets published.
repo_name() { # repo_name <path>
  local top abs
  abs="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
  if top="$(git -C "$(dirname "$abs")" rev-parse --show-toplevel 2>/dev/null)"; then
    top="$(cd "$top" && pwd -P)"
    printf '%s' "${abs#"$top"/}"
  else
    basename "$1"
  fi
}

# added_lines <fid> <commit> <unified=0 diff of ONE file>: a state machine,
# so content starting "++ " or "--- " is content, not a header.
added_lines() {
  awk -v id="$1" -v c="$2" '
    inhunk == 0 && /^@@ / {
      split($3, a, ","); n = substr(a[1], 2) + 0; nnew = (a[2] == "" ? 1 : a[2] + 0)
      split($2, b, ","); nold = (b[2] == "" ? 1 : b[2] + 0)
      inhunk = (nnew + nold > 0); next }
    inhunk == 1 {
      t = substr($0, 1, 1)
      if (t == "+") { printf "L\t%s\t%s\t%d\t%s\n", id, c, n, substr($0, 2); n++; nnew-- }
      else if (t == "-") { nold-- }
      if (nnew <= 0 && nold <= 0) inhunk = 0
      next }' "$3" >> "$rec"
}

# merge_lines <sha> <commit12>: the paths a merge changes against every
# parent, and the lines it adds against every parent (combined diff, --cc:
# a line is new only when every prefix column is "+").
# blob_binary <commit> <path>: the file as committed holds a NUL byte or is
# not valid UTF-8 anywhere. Git decides "binary" from a sample of the start
# only, so the whole blob is read. A path absent at <commit> is not binary.
blob_binary() {
  local b
  b="$(GIT_LITERAL_PATHSPECS=1 git ls-tree -z "$1" -- "$2" | awk -v RS='\0' '$2 == "blob" { print $3; exit }')" || fail_git ls-tree
  [ -n "$b" ] || return 1
  # Strict UTF-8 (Encode's "UTF-8", not the lax utf8::decode): surrogates and
  # code points above U+10FFFF are invalid.
  git cat-file blob "$b" | perl -MEncode -e 'local $/; my $d = <STDIN> // "";
    exit 0 if index($d, "\0") >= 0;
    exit(eval { Encode::decode("UTF-8", $d, Encode::FB_CROAK); 1 } ? 1 : 0)'
}

merge_lines() {
  local p
  git -c core.quotePath=false diff-tree -c --no-commit-id --name-only -z -r "$1" -- "${paths[@]}" > "$work/names" ||
    fail_git diff-tree
  while IFS= read -r -d '' p; do
    fid "$p"
    GIT_LITERAL_PATHSPECS=1 git -c core.quotePath=false diff-tree --cc -U0 --no-color --no-ext-diff --no-commit-id -r "$1" -- "$p" > "$work/diff" ||
      fail_git diff-tree
    if grep -q '^Binary files ' "$work/diff" || blob_binary "$1" "$p"; then
      printf 'B\t%s\t%s\n' "${fid_of[$p]}" "$2" >> "$rec"; continue
    fi
    awk -v id="${fid_of[$p]}" -v c="$2" '
      /^@@@+ / {
        k = 0; while (substr($0, k + 1, 1) == "@") k++; np = k - 1
        # "@@@ -a,b -c,d +e,f @@@ text": the result range is field np + 2,
        # just before the closing marker; trailing text is ignored.
        split(substr($(np + 2), 2), a, ","); n = a[1] + 0
        inhunk = 1; next }
      /^diff / { inhunk = 0; next }
      inhunk == 1 {
        pre = substr($0, 1, np)
        if (index(pre, "-") > 0) next
        if (pre == sprintf("%" np "s", "") ) { n++; next }
        all = 1; for (i = 1; i <= np; i++) if (substr(pre, i, 1) != "+") all = 0
        if (all) printf "L\t%s\t%s\t%d\t%s\n", id, c, n, substr($0, np + 1)
        n++ }' "$work/diff" >> "$rec"
  done < "$work/names"
}

# Replacement refs would let a local object stand in for the one pushed.
export GIT_NO_REPLACE_OBJECTS=1

# object_lines <sha> <label>: a raw commit or tag object. Its author,
# committer and tagger lines become identity records, scanned with only their
# trailing <address> removed (an author's own address is part of every
# commit). Every other line, other headers (an embedded mergetag message
# among them) and the message, is scanned in full.
object_lines() {
  git cat-file -p "$1" > "$work/obj" 2>/dev/null || { echo "redaction-check: cannot read object" >&2; exit 2; }
  local type; type="$(git cat-file -t "$1")" || { echo "redaction-check: cannot read object" >&2; exit 2; }
  # The identity fields are the first author and committer of a commit, or
  # the first tagger of a tag; any other header is scanned in full.
  awk -v f="$2" -v t="$type" 'h == 0 && $0 == "" { h = 1; next }
    { k = $1
      ok = (t == "commit" && (k == "author" || k == "committer")) || (t == "tag" && k == "tagger")
      id = (!h && ok && !(k in seen) && $0 ~ /^[a-z]+ .* <[^<>]*> [0-9]+ [+-][0-9][0-9][0-9][0-9]$/)
      if (!h) seen[k] = 1
      printf "%s\t%s\t%d\t%s\n", (id ? "I" : "M"), f, NR, $0 }' "$work/obj" >> "$rec"
}

case "$mode" in
  files)
    [ "${#files[@]}" -gt 0 ] || usage
    for f in "${files[@]}"; do
      if [ ! -f "$f" ] || [ ! -r "$f" ]; then echo "redaction-check: cannot read a file argument" >&2; exit 2; fi
    done
    for f in "${files[@]}"; do
      name="$(repo_name "$f")"
      fid "$name"
      awk -v id="${fid_of[$name]}" '{ printf "L\t%s\t-\t%d\t%s\n", id, NR, $0 }' "$f" >> "$rec"
    done ;;
  stdin)
    cat > "$work/stdin"
    awk -v f="$label" '{ printf "M\t%s\t%d\t%s\n", f, NR, $0 }' "$work/stdin" >> "$rec" ;;
  object)
    object_lines "$base" "object:${base:0:12}" ;;
  diff)
    [ "${#paths[@]}" -gt 0 ] || paths=("${BOOKS[@]}")
    git rev-parse -q --verify "$head^{commit}" >/dev/null || { echo "redaction-check: unknown head" >&2; exit 2; }
    if [ -n "$base" ]; then
      git rev-parse -q --verify "$base^{commit}" >/dev/null || { echo "redaction-check: unknown base" >&2; exit 2; }
      mb="$(git merge-base "$base" "$head")" || { echo "redaction-check: no merge base" >&2; exit 2; }
      range=("$mb..$head")
    else
      range=("$head")
    fi
    empty_tree="$(git hash-object -t tree /dev/null)"
    g=(git -c core.quotePath=false diff --no-renames --no-color --no-ext-diff --no-textconv --diff-filter=d)
    for p in "${published[@]}"; do
      git rev-parse -q --verify "$p^{commit}" >/dev/null || { echo "redaction-check: --published is not a known commit" >&2; exit 2; }
    done
    git rev-list --reverse "${range[@]}" ${published[@]+--not "${published[@]}"} > "$work/revs" || fail_git rev-list
    while read -r sha; do
      c="${sha:0:12}"
      parent="$(git rev-parse -q --verify "$sha^1" 2>/dev/null || echo "$empty_tree")"
      object_lines "$sha" "commit:$c"
      if git rev-parse -q --verify "$sha^2" >/dev/null 2>&1; then
        merge_lines "$sha" "$c"
        continue
      fi
      # Changed paths, NUL-delimited so no name is quoted or split.
      "${g[@]}" --name-only -z "$parent" "$sha" -- "${paths[@]}" > "$work/names" || fail_git diff
      "${g[@]}" --numstat -z "$parent" "$sha" -- "${paths[@]}" > "$work/numstat" || fail_git diff
      # numstat -z: "<added>\t<deleted>\t<path>\0"; a binary change is "-\t-\t".
      declare -A is_bin=()
      while IFS= read -r -d '' entry; do
        case "$entry" in -$'\t'-$'\t'*) is_bin["${entry#-$'\t'-$'\t'}"]=1 ;; esac
      done < "$work/numstat"
      while IFS= read -r -d '' p; do
        fid "$p"
        if [ -n "${is_bin[$p]+x}" ] || blob_binary "$sha" "$p"; then
          printf 'B\t%s\t%s\n' "${fid_of[$p]}" "$c" >> "$rec"; continue
        fi
        GIT_LITERAL_PATHSPECS=1 "${g[@]}" --unified=0 "$parent" "$sha" -- "$p" > "$work/diff" || fail_git diff
        added_lines "${fid_of[$p]}" "$c" "$work/diff"
      done < "$work/names"
    done < "$work/revs" ;;
esac

DENYLIST="$denylist" perl -e '
use strict; use warnings;
my @deny;
if ($ENV{DENYLIST}) {
  open my $d, "<", $ENV{DENYLIST} or die "redaction-check: cannot read denylist\n";
  while (<$d>) { chomp; s/^\s+|\s+$//g; next if $_ eq "" || /^#/;
    my $t = join q{[\s_-]+}, map { quotemeta } split /\s+/;
    push @deny, qr/(?<![A-Za-z0-9])$t(?![A-Za-z0-9])/i; }
}
my @secret = (
  qr/-----BEGIN [A-Z ]*PRIVATE KEY-----/,
  qr/\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/,
  qr/\bgh[pousr]_[A-Za-z0-9]{30,}/,
  qr/\bgithub_pat_[A-Za-z0-9_]{30,}/,
  qr/\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}/,
  qr/\bxox[abposr]-[A-Za-z0-9-]{10,}/,
  qr/\blr_[A-Za-z0-9]{16,}/,
  qr/\bAIza[0-9A-Za-z_-]{35}\b/,
  qr/\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/,
  qr/(?i)\bauthorization:\s*bearer\s+[A-Za-z0-9._\-]{16,}/,
);
# key = value: 16+ chars for keys and tokens, 6+ for passwords.
my $kv = qr/(?i)\b(api[_-]?key|apikey|secret|token|password|passwd|pwd|master[_-]?key|client[_-]?secret|access[_-]?key)\b["\x27]?\s*[:=]\s*(?:(["\x27])((?:\\.|(?!\2).)+)\2|()([^\s"\x27,;]+))/;
sub placeholder { my $v = shift;
  return 1 if $v =~ /^\$\{?[A-Za-z_][A-Za-z0-9_]*\}?$/ || $v =~ /^\{\{.*\}\}$/ || $v =~ /^<[^>]*>$/;
  return 1 if $v =~ /^[A-Z][A-Z0-9_]*_(?:KEY|TOKEN|SECRET|PASSWORD|PASS)$/;
  return 0; }
my $example = qr/(?:^|\.)(?:example\.(?:com|org|net)|localhost)$/i;
my %seen; my $n = 0;
sub hit { my ($w, $l, $c) = @_; my $k = "$w:$l: $c"; return if $seen{$k}++; print "$k\n"; $n++; }
sub scan {
  my $t = shift; my %c;
  for my $re (@secret) { if ($t =~ $re) { $c{secret} = 1; last } }
  if (!$c{secret}) {
    while ($t =~ /$kv/g) {
      # A quoted value is taken whole, spaces and escaped quotes included, up to
      # its closing quote.
      my ($k, $q, $v) = ($1, $2 // "", defined $3 ? $3 : $5);
      next if !$q && $v =~ /^[A-Za-z_][A-Za-z0-9_.]*\(/;   # an unquoted call, not a value
      $v =~ s/\)+$// unless $q;
      my $min = $k =~ /pass|pwd/i ? 6 : 16;
      next if length($v) < $min || placeholder($v);
      $c{secret} = 1; last;
    }
  }
  while ($t =~ m{https?://([^/\s"\x27<>)]+)([^\s"\x27<>)]*)}gi) {
    my ($h, $p) = ($1, $2); $h =~ s/^.*@//; $h =~ s/:\d+$//;
    next if $h =~ $example || $h =~ /^127\./ || $h eq "[::1]";
    if ("$h$p" =~ /webhook|hooks\.slack\.com|discord(?:app)?\.com\/api\/webhooks|logic\.azure\.com|powerplatform\.com|powerautomate/i) { $c{webhook} = 1; last }
  }
  while ($t =~ /(?<![\d.])(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?![\d]|\.\d)/g) {
    my @o = ($1, $2, $3, $4);
    next if grep { $_ > 255 } @o;
    my $ip = join ".", @o;
    next if $o[0] == 127 || $ip eq "0.0.0.0" || $ip eq "255.255.255.255"
         || $ip =~ /^(?:192\.0\.2|198\.51\.100|203\.0\.113)\./;
    $c{ip} = 1; last;
  }
  if (!$c{ip}) {
    while ($t =~ /(?<![0-9A-Za-z:])((?:[0-9A-Fa-f]{1,4})?(?::[0-9A-Fa-f]{0,4}){2,7})(?![0-9A-Za-z:])/g) {
      my $a = $1;
      next unless $a =~ /::/ || ($a =~ tr/:/:/) >= 7;
      next if $a eq "::" || $a eq "::1";
      my @g = grep { length } split /:/, $a;
      # One hextet beside "::" counts when it has a digit (as in a link-local
      # prefix) or the "::" leads (even before letters only); "word::" alone is
      # too common in prose and code.
      next unless @g >= 2 || (@g == 1 && ($g[0] =~ /\d/ || $a =~ /^::/));
      $c{ip} = 1; last;
    }
  }
  $c{hostname} = 1 if $t =~ /(?i)\b[a-z0-9][a-z0-9-]*\.(?:local|lan|internal|home\.arpa|localdomain|ts\.net)\b(?![A-Za-z0-9-]|\.[A-Za-z0-9])/;
  $c{"home-path"} = 1 if $t =~ m{(?:^|[^A-Za-z0-9_~.])(?:/home/(?!arbitron\b)[A-Za-z_][A-Za-z0-9_.-]*|/Users/(?!Shared\b)[A-Za-z][^/\s]*|[/]root(?:/|(?![A-Za-z0-9_.-])))}
                       || $t =~ /(?i)\b[A-Z]:\\\\?Users\\\\?[^\\\s]+/;
  while ($t =~ /([A-Za-z0-9._%+-]+)@([A-Za-z0-9.-]+\.[A-Za-z]{2,})\b/g) {
    my ($u, $d) = ($1, $2);
    next if $d =~ $example || $d =~ /(?:^|\.)users\.noreply\.github\.com$/i || lc("$u\@$d") eq "noreply\@anthropic.com";
    $c{email} = 1; last;
  }
  for my $re (@deny) { if ($t =~ $re) { $c{denylist} = 1; last } }
  return sort keys %c;
}
my %disp;
while (my $rec = <STDIN>) {
  chomp $rec;
  my $kind = substr($rec, 0, 1);
  if ($kind eq "F") {
    my (undef, $id, $hex) = split /\t/, $rec, 3;
    my $name = pack("H*", $hex);
    my @c = scan($name);
    $disp{$id} = (@c || $name =~ /[\x00-\x1f\x7f]/) ? "file#$id" : $name;
    hit($disp{$id}, 0, $_) for @c;
    next;
  }
  if ($kind eq "B") { my (undef, $id, $c) = split /\t/, $rec, 3; hit("$disp{$id}\@$c", 0, "binary"); next }
  if ($kind eq "L") {
    my (undef, $id, $c, $l, $t) = split /\t/, $rec, 5; $t //= "";
    my $w = $c eq "-" ? $disp{$id} : "$disp{$id}\@$c";
    hit($w, $l, $_) for scan($t);
    next;
  }
  my (undef, $w, $l, $t) = split /\t/, $rec, 4; $t //= "";
  # Identity lines are scanned without their <address>: it is the authors
  # own git identity, published with every commit they make.
  # Only an address (local@domain) is removed; any other value is scanned.
  if ($kind eq "I") {
    # The address is exempt from the address-shaped checks (email, the
    # denylist, hostnames ...) but never from secret and webhook checks,
    # which run on the full field.
    my $full = $t;
    $t =~ s/<[A-Za-z0-9._%+-]+\@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+>( [0-9]+ [+-][0-9]{4})$/<>$1/;
    my %c = map { $_ => 1 } scan($t);
    $c{$_} = 1 for grep { $_ eq "secret" || $_ eq "webhook" } scan($full);
    hit($w, $l, $_) for sort keys %c;
    next;
  }
  hit($w, $l, $_) for scan($t);
}
if ($n) { print "redaction-check: $n finding(s); nothing above may be published\n"; exit 1 }
print "redaction-check: clean\n";
' < "$rec"
