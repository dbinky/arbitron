#!/bin/bash
# redaction-check.sh: fail when text about to be published from the
# orchestrator's books carries something that must stay private (design §11).
#
#   redaction-check.sh [opts] --diff <base> [--head <ref>] [-- <path>...]
#       added lines of <base>...<head> (default HEAD) in the given paths
#       (default: the books), the changed file names, and every commit
#       message in <base>..<head>. Binary changes in those paths fail.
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
#
# Categories: secret, webhook, ip, hostname, home-path, email, denylist,
# binary. Findings print as <where>:<line>: <category>, never with the
# matched text: CI logs of a public repo are public too. A file whose NAME has
# a finding is reported as file#<n> (its order in the scan), line 0 for the
# name itself. Exit: 0 clean, 1 findings, 2 usage or input error.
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
while [ $# -gt 0 ]; do
  case "$1" in
    --denylist) denylist="${2:?}"; shift 2 ;;
    --require-denylist) require=1; shift ;;
    --diff) mode="diff"; base="${2:-}"; [ -n "$base" ] || usage; shift 2 ;;
    --head) head="${2:-}"; [ -n "$head" ] || usage; shift 2 ;;
    --) shift; paths=("$@"); set -- ;;
    --files) mode="files"; shift; files=("$@"); set -- ;;
    --stdin) mode="stdin"; label="${2:-}"; [ -n "$label" ] || usage; shift 2 ;;
    -h|--help) sed -n '2,42p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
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

# Records are "<kind>\t<where>\t<line>\t<text>": kind N = a file name (its
# text is the name), L = a line, B = a binary change.
# A file's name is scanned as the path inside its git repo, or its basename
# outside one: where the caller's checkout lives is not what gets published.
emit_file() { # emit_file <path>
  local name top abs
  abs="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
  if top="$(git -C "$(dirname "$abs")" rev-parse --show-toplevel 2>/dev/null)"; then
    top="$(cd "$top" && pwd -P)"
    name="${abs#"$top"/}"
  else
    name="$(basename "$1")"
  fi
  printf 'N\t%s\t0\t%s\n' "$name" "$name" >> "$rec"
  awk -v f="$name" '{ printf "L\t%s\t%d\t%s\n", f, NR, $0 }' "$1" >> "$rec"
}
fail_git() { echo "redaction-check: git $1 failed" >&2; exit 2; }

case "$mode" in
  files)
    [ "${#files[@]}" -gt 0 ] || usage
    for f in "${files[@]}"; do
      if [ ! -f "$f" ] || [ ! -r "$f" ]; then echo "redaction-check: cannot read a file argument" >&2; exit 2; fi
    done
    for f in "${files[@]}"; do emit_file "$f"; done ;;
  stdin)
    cat > "$work/stdin"
    awk -v f="$label" '{ printf "L\t%s\t%d\t%s\n", f, NR, $0 }' "$work/stdin" >> "$rec" ;;
  diff)
    [ "${#paths[@]}" -gt 0 ] || paths=("${BOOKS[@]}")
    git rev-parse -q --verify "$base^{commit}" >/dev/null || { echo "redaction-check: unknown base" >&2; exit 2; }
    git rev-parse -q --verify "$head^{commit}" >/dev/null || { echo "redaction-check: unknown head" >&2; exit 2; }
    mb="$(git merge-base "$base" "$head")" || { echo "redaction-check: no merge base" >&2; exit 2; }
    g=(git -c core.quotePath=false diff --no-renames --no-color --no-ext-diff --diff-filter=d)
    # Every changed path, NUL-delimited so no name is quoted or split.
    "${g[@]}" --name-only -z "$mb" "$head" -- "${paths[@]}" > "$work/names" || fail_git diff
    "${g[@]}" --numstat -z "$mb" "$head" -- "${paths[@]}" > "$work/numstat" || fail_git diff
    while IFS= read -r -d '' p; do
      printf 'N\t%s\t0\t%s\n' "$p" "$p" >> "$rec"
    done < "$work/names"
    # numstat -z: "<added>\t<deleted>\t<path>\0"; a binary change is "-\t-\t".
    while IFS= read -r -d '' entry; do
      case "$entry" in -$'\t'-$'\t'*) printf 'B\t%s\t0\t\n' "${entry#-$'\t'-$'\t'}" >> "$rec" ;; esac
    done < "$work/numstat"
    "${g[@]}" --unified=0 "$mb" "$head" -- "${paths[@]}" > "$work/diff" || fail_git diff
    # A state machine: headers only between hunks; inside a hunk, count the
    # new- and old-side lines, so content starting "++ " or "--- " is content.
    awk '
      function startfile(l) { f = substr(l, 5); if (f ~ /^"/) { f = substr(f, 2, length(f) - 2) } sub(/^b\//, "", f) }
      inhunk == 0 && /^\+\+\+ / { startfile($0); next }
      inhunk == 0 && /^@@ / {
        split($3, a, ","); n = substr(a[1], 2) + 0; nnew = (a[2] == "" ? 1 : a[2] + 0)
        split($2, b, ","); nold = (b[2] == "" ? 1 : b[2] + 0)
        inhunk = (nnew + nold > 0); next }
      inhunk == 1 {
        c = substr($0, 1, 1)
        if (c == "+") { printf "L\t%s\t%d\t%s\n", f, n, substr($0, 2); n++; nnew-- }
        else if (c == "-") { nold-- }
        if (nnew <= 0 && nold <= 0) inhunk = 0
        next }' "$work/diff" >> "$rec"
    git rev-list "$mb..$head" > "$work/revs" || fail_git rev-list
    while read -r sha; do
      git log -1 --format=%B "$sha" > "$work/msg" || fail_git log
      awk -v f="commit:${sha:0:12}" '{ printf "L\t%s\t%d\t%s\n", f, NR, $0 }' "$work/msg" >> "$rec"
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
my $kv = qr/(?i)\b(api[_-]?key|apikey|secret|token|password|passwd|pwd|master[_-]?key|client[_-]?secret|access[_-]?key)\b["\x27]?\s*[:=]\s*["\x27]?([^\s"\x27,;]+)/;
sub placeholder { my $v = shift;
  return 1 if $v =~ /^\$\{?[A-Za-z_][A-Za-z0-9_]*\}?$/ || $v =~ /^\{\{.*\}\}$/ || $v =~ /^<[^>]*>$/;
  return 1 if $v =~ /^[A-Z][A-Z0-9_]*_(?:KEY|TOKEN|SECRET|PASSWORD|PASS)$/;
  return 0; }
my $example = qr/(?:^|\.)(?:example\.(?:com|org|net)|localhost)$/i;
my (%seen, %alias); my ($n, $nfiles) = (0, 0);
sub where { my $w = shift; return exists $alias{$w} ? $alias{$w} : $w }
sub hit { my ($w, $l, $c) = @_; my $k = where($w) . ":$l: $c"; return if $seen{$k}++; print "$k\n"; $n++; }
sub scan {
  my $t = shift; my %c;
  for my $re (@secret) { if ($t =~ $re) { $c{secret} = 1; last } }
  if (!$c{secret}) {
    while ($t =~ /$kv/g) {
      my ($k, $v) = ($1, $2);
      next if $v =~ /\(/;                      # a function call, not a value
      $v =~ s/\)+$//;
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
      next unless @g >= 2;
      $c{ip} = 1; last;
    }
  }
  $c{hostname} = 1 if $t =~ /(?i)\b[a-z0-9][a-z0-9-]*\.(?:local|lan|internal|home\.arpa|localdomain|ts\.net)\b(?![A-Za-z0-9-]|\.[A-Za-z0-9])/;
  $c{"home-path"} = 1 if $t =~ m{(?:^|[^A-Za-z0-9_~.])(?:/home/(?!arbitron\b)[A-Za-z_][A-Za-z0-9_.-]*|/Users/(?!Shared\b)[A-Za-z][^/\s]*|/root(?:/|(?![A-Za-z0-9_.-])))}
                       || $t =~ /(?i)\b[A-Z]:\\\\?Users\\\\?[^\\\s]+/;
  while ($t =~ /([A-Za-z0-9._%+-]+)@([A-Za-z0-9.-]+\.[A-Za-z]{2,})\b/g) {
    my ($u, $d) = ($1, $2);
    next if $d =~ $example || $d =~ /(?:^|\.)users\.noreply\.github\.com$/i || lc("$u\@$d") eq "noreply\@anthropic.com";
    $c{email} = 1; last;
  }
  for my $re (@deny) { if ($t =~ $re) { $c{denylist} = 1; last } }
  return sort keys %c;
}
while (my $rec = <STDIN>) {
  chomp $rec;
  my ($kind, $w, $l, $t) = split /\t/, $rec, 4; $t //= "";
  if ($kind eq "N") {
    next if exists $alias{$w};
    $nfiles++;
    my @c = scan($t);
    if (@c) { $alias{$w} = "file#$nfiles"; hit($w, 0, $_) for @c; }
    next;
  }
  if ($kind eq "B") { hit($w, 0, "binary"); next }
  hit($w, $l, $_) for scan($t);
}
if ($n) { print "redaction-check: $n finding(s); nothing above may be published\n"; exit 1 }
print "redaction-check: clean\n";
' < "$rec"
