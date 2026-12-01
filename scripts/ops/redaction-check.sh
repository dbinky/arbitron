#!/bin/bash
# redaction-check.sh: fail when text about to be published from the
# orchestrator's books carries something that must stay private (design §11).
#
#   redaction-check.sh [opts] --diff <base> [-- <path>...]
#       added lines of <base>...HEAD in the given paths (default: the books),
#       plus every commit message in <base>..HEAD
#   redaction-check.sh [opts] --files <file>...
#       every line of each file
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
# Categories: secret, webhook, ip, hostname, home-path, email, denylist.
# Findings print as <where>:<line>: <category>, never with the matched text:
# CI logs of a public repo are public too.
# Exit: 0 clean, 1 findings, 2 usage or input error.
#
# There is no inline waiver. A false positive is fixed here, with a test.
set -euo pipefail

BOOKS=(docs/state docs/decision-requests docs/decisions)

usage() {
  sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//' >&2
  echo "usage: redaction-check.sh [--denylist f] [--require-denylist] (--diff base [-- paths] | --files f... | --stdin label)" >&2
  exit 2
}

denylist="" require=0 mode="" base="" label=""
files=() paths=()
while [ $# -gt 0 ]; do
  case "$1" in
    --denylist) denylist="${2:?}"; shift 2 ;;
    --require-denylist) require=1; shift ;;
    --diff) mode="diff"; base="${2:-}"; [ -n "$base" ] || usage; shift 2
            if [ "${1:-}" = "--" ]; then shift; paths=("$@"); set --; fi ;;
    --files) mode="files"; shift; files=("$@"); set -- ;;
    --stdin) mode="stdin"; label="${2:-}"; [ -n "$label" ] || usage; shift 2 ;;
    -h|--help) usage ;;
    *) echo "redaction-check: unknown argument: $1" >&2; usage ;;
  esac
done
[ -n "$mode" ] || usage

if [ -z "$denylist" ]; then
  for c in "${ARB_REDACT_DENYLIST:-}" /etc/arbitron/redaction-denylist "$HOME/.arbitron/redaction-denylist"; do
    if [ -n "$c" ] && [ -r "$c" ]; then denylist="$c"; break; fi
  done
  # An explicitly named list that is missing is not silently replaced.
  if [ -n "${ARB_REDACT_DENYLIST:-}" ] && [ ! -r "$ARB_REDACT_DENYLIST" ]; then denylist=""; fi
elif [ ! -r "$denylist" ]; then
  denylist=""
fi
if [ -z "$denylist" ]; then
  if [ "$require" = 1 ]; then echo "redaction-check: no denylist found (required)" >&2; exit 2; fi
  echo "redaction-check: warning: no denylist; private names are not checked" >&2
fi

# records: "<where>\t<line>\t<text>" on stdout, one per scanned line.
records() {
  case "$mode" in
    files)
      [ "${#files[@]}" -gt 0 ] || usage
      for f in "${files[@]}"; do
        [ -r "$f" ] && [ -f "$f" ] || { echo "redaction-check: cannot read $f" >&2; return 2; }
      done
      for f in "${files[@]}"; do awk -v f="$f" '{ printf "%s\t%d\t%s\n", f, NR, $0 }' "$f"; done ;;
    stdin)
      awk -v f="$label" '{ printf "%s\t%d\t%s\n", f, NR, $0 }' ;;
    diff)
      [ "${#paths[@]}" -gt 0 ] || paths=("${BOOKS[@]}")
      git rev-parse -q --verify "$base^{commit}" >/dev/null || { echo "redaction-check: unknown base: $base" >&2; return 2; }
      git diff --unified=0 --no-color --no-ext-diff --diff-filter=d "$base...HEAD" -- "${paths[@]}" | awk '
        /^\+\+\+ / { f = substr($0, 5); sub(/^b\//, "", f); next }
        /^--- / { next }
        /^@@ / { split($3, a, ","); n = substr(a[1], 2) + 0; next }
        /^\+/ { printf "%s\t%d\t%s\n", f, n, substr($0, 2); n++ }'
      local sha
      for sha in $(git rev-list "$base..HEAD"); do
        git log -1 --format=%B "$sha" | awk -v f="commit:${sha:0:12}" '{ printf "%s\t%d\t%s\n", f, NR, $0 }'
      done ;;
  esac
}

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
records > "$tmp" || exit 2

DENYLIST="$denylist" perl -e '
use strict; use warnings;
my @deny;
if ($ENV{DENYLIST}) {
  open my $d, "<", $ENV{DENYLIST} or die "redaction-check: cannot read denylist\n";
  while (<$d>) { chomp; s/^\s+|\s+$//g; next if $_ eq "" || /^#/;
    my $t = join q{\s+}, map { quotemeta } split /\s+/;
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
my $example = qr/(?:^|\.)(?:example\.(?:com|org|net)|localhost)$/i;
my %seen; my $n = 0;
sub hit { my ($w, $l, $c) = @_; my $k = "$w:$l: $c"; return if $seen{$k}++; print "$k\n"; $n++; }
while (my $rec = <STDIN>) {
  chomp $rec;
  my ($w, $l, $t) = split /\t/, $rec, 3; $t //= "";
  for my $re (@secret) { if ($t =~ $re) { hit($w, $l, "secret"); last } }
  # The generic key=value rule skips a value that is only an env var NAME.
  while (!$seen{"$w:$l: secret"} && $t =~ /(?i)\b(?:api[_-]?key|apikey|secret|token|password|passwd|master[_-]?key|client[_-]?secret|access[_-]?key)\b["\x27]?\s*[:=]\s*["\x27]?([A-Za-z0-9+\/_.\-]{16,})(\(?)/g) {
    my ($v, $call) = ($1, $2); next if $call;   # a function call, not a value
    next if $v =~ /^[A-Z][A-Z0-9_]*$/ && $v =~ /_/;
    hit($w, $l, "secret"); last;
  }
  while ($t =~ m{https?://([^/\s"\x27<>)]+)([^\s"\x27<>)]*)}gi) {
    my ($h, $p) = ($1, $2); $h =~ s/:\d+$//;
    next if $h =~ $example || $h =~ /^127\./;
    if ("$h$p" =~ /webhook|hooks\.slack\.com|discord(?:app)?\.com\/api\/webhooks|logic\.azure\.com|powerplatform\.com|powerautomate/i) { hit($w, $l, "webhook") }
  }
  while ($t =~ /(?<![\d.])(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?![\d]|\.\d)/g) {
    my @o = ($1, $2, $3, $4);
    next if grep { $_ > 255 } @o;
    my $ip = join ".", @o;
    next if $o[0] == 127 || $ip eq "0.0.0.0" || $ip eq "255.255.255.255"
         || $ip =~ /^(?:192\.0\.2|198\.51\.100|203\.0\.113)\./;
    hit($w, $l, "ip"); last;
  }
  while ($t =~ /(?<![0-9A-Za-z:])((?:[0-9A-Fa-f]{1,4}:){2,7}[0-9A-Fa-f]{0,4}|(?:[0-9A-Fa-f]{1,4}:)+:(?:[0-9A-Fa-f]{1,4}:?)*)(?![0-9A-Za-z:])/g) {
    my $a = $1;
    next unless $a =~ /::/ || ($a =~ tr/:/:/) >= 7;
    next unless $a =~ /\d/ && $a =~ /[0-9A-Fa-f]{1,4}:+[0-9A-Fa-f]{1,4}/;
    hit($w, $l, "ip"); last;
  }
  hit($w, $l, "hostname") if $t =~ /(?i)\b[a-z0-9][a-z0-9-]*\.(?:local|lan|internal|home\.arpa|localdomain|ts\.net)\b(?![.\/-]?[a-z0-9])/;
  hit($w, $l, "home-path") if $t =~ m{(?:^|[^A-Za-z0-9_~.])(?:/home/(?!arbitron\b)[A-Za-z_][A-Za-z0-9_.-]*|/Users/(?!Shared\b)[A-Za-z][^/\s]*|/root(?:/|(?![A-Za-z0-9_.-])))}
                           || $t =~ /(?i)\b[A-Z]:\\\\?Users\\\\?[^\\\s]+/;
  while ($t =~ /([A-Za-z0-9._%+-]+)@([A-Za-z0-9.-]+\.[A-Za-z]{2,})\b/g) {
    my ($u, $d) = ($1, $2);
    next if $d =~ $example || $d =~ /(?:^|\.)users\.noreply\.github\.com$/i || lc("$u\@$d") eq "noreply\@anthropic.com";
    hit($w, $l, "email"); last;
  }
  for my $re (@deny) { if ($t =~ $re) { hit($w, $l, "denylist"); last } }
}
if ($n) { print "redaction-check: $n finding(s); nothing above may be published\n"; exit 1 }
print "redaction-check: clean\n";
' < "$tmp"
