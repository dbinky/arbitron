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
#                  newline, or a conflict marker line (<<<<<<< or >>>>>>>).
#   broken_link    a relative link in a changed *.md file (inline, image or
#                  reference-style; outside code fences and inline code) whose
#                  target is not a file or directory in HEAD's tree. A link
#                  starting with / resolves from the repo root; one that climbs
#                  above it is broken. #anchors and ?queries are stripped and
#                  not checked; links with a scheme, // or only #anchor are
#                  external and not checked.
#   dangling_link  an unchanged *.md file at HEAD links to a path the change
#                  deleted.
# Existence is read from the git tree, never the filesystem, so a symlink in
# the branch cannot point a link outside it; symlinked *.md files are skipped.
#
# stdout: {verdict: pass|fail, base_sha, head_sha, files, reasons (first 50),
#   reason_count, truncated}.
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
arb_names "$TMP/deleted" --no-renames --diff-filter=D "$INIT_BASE" "$ARB_HEAD" || fail "${ARB_ERR:-git diff failed}"
tg ls-tree -r -z --name-only "$ARB_HEAD" > "$TMP/tree.z" || fail "cannot list the tree at $ARB_HEAD"
tg ls-tree -r -z "$ARB_HEAD" | tr '\000' '\n' | awk -F'\t' '$1 ~ /^120000 / {print $2}' > "$TMP/symlinks" ||
  fail "cannot list the tree at $ARB_HEAD"
arb_snapshot "$ARB_HEAD" "$TMP/snap" || fail "cannot snapshot $ARB_HEAD"

# shellcheck disable=SC2016 # a Perl program, not shell
perl -e '
use strict; use warnings; use Encode (); use JSON::PP ();
my ($tmp) = @ARGV;
sub lines { my ($f) = @_; open my $h, "<", $f or die "$f: $!"; my @l = <$h>; chomp @l; return grep { length } @l; }
my @changed = lines("$tmp/changed");
my %deleted = map { $_ => 1 } lines("$tmp/deleted");
my %symlink = map { $_ => 1 } lines("$tmp/symlinks");
open my $tz, "<", "$tmp/tree.z" or die; local $/; my $tz_all = <$tz>; close $tz; $/ = "\n";
my %file = map { $_ => 1 } grep { length } split /\0/, $tz_all;
my %dir = ("" => 1);
for my $p (keys %file) { my @c = split m{/}, $p; pop @c; while (@c) { $dir{join "/", @c} = 1; pop @c; } }
my @reasons;
sub reason { push @reasons, {rule => $_[0], file => $_[1], line => $_[2], detail => $_[3]}; }
reason("no_change", "", 0, "base..HEAD changes nothing") unless @changed;
for my $p (@changed) {
  reason("scope", $p, 0, "outside docs/ and top-level *.md") unless $p =~ m{^docs/} || $p =~ m{^[^/]+\.md$};
}
# links <rel path> <text>: [line, target] for each relative link outside code.
sub links {
  my ($text) = @_; my @out; my $fence = ""; my $n = 0;
  for my $l (split /\n/, $text, -1) {
    $n++;
    if ($fence eq "") { if ($l =~ /^ {0,3}(`{3,}|~{3,})/) { $fence = $1; next; } }
    else { if ($l =~ /^ {0,3}(`{3,}|~{3,})\s*$/ && substr($1,0,1) eq substr($fence,0,1) && length($1) >= length($fence)) { $fence = ""; } next; }
    (my $s = $l) =~ s/(`+).*?\1//g;
    while ($s =~ /!?\[[^\]\n]*\]\(\s*(?:<([^>\n]*)>|([^\s)]+))(?:\s+(?:"[^"]*"|\x27[^\x27]*\x27))?\s*\)/g) { push @out, [$n, defined $1 ? $1 : $2]; }
    if ($s =~ /^ {0,3}\[[^\]\n]+\]:\s*(?:<([^>\n]*)>|(\S+))/) { push @out, [$n, defined $1 ? $1 : $2]; }
  }
  return @out;
}
# resolve <from file> <target>: [repo path or undef (escapes), checked?]
sub resolve {
  my ($from, $t) = @_;
  return (undef, 0) if $t =~ m{^[A-Za-z][A-Za-z0-9+.-]*:} || $t =~ m{^//} || $t =~ m{^#} || $t eq "";
  $t =~ s/[#?].*//s; return (undef, 0) if $t eq "";
  $t =~ s/%([0-9A-Fa-f]{2})/chr(hex $1)/ge;
  my @base = $t =~ m{^/} ? () : split m{/}, $from; pop @base unless $t =~ m{^/};
  for my $c (split m{/}, $t) {
    next if $c eq "" || $c eq ".";
    if ($c eq "..") { return (undef, 1) unless @base; pop @base; } else { push @base, $c; }
  }
  return (join("/", @base), 1);
}
# A path that climbed above the root resolves to undef: never present.
sub exists_at_head { my ($p) = @_; return 0 unless defined $p; return $file{$p} || $dir{$p} ? 1 : 0; }
sub read_md { my ($p) = @_; open my $h, "<:raw", "$tmp/snap/$p" or return undef; local $/; my $d = <$h>; close $h; return $d; }
my %changed = map { $_ => 1 } @changed;
my @md = grep { /\.md$/ && $file{$_} && !$symlink{$_} } @changed;
for my $p (@md) {
  my $raw = read_md($p); next unless defined $raw;
  my $text = eval { Encode::decode("UTF-8", $raw, Encode::FB_CROAK | Encode::LEAVE_SRC) };
  if (!defined $text) { reason("format", $p, 0, "not valid UTF-8"); next; }
  reason("format", $p, 0, "no final newline") if length $raw && substr($raw, -1) ne "\n";
  my $n = 0;
  for my $l (split /\n/, $text, -1) { $n++; reason("format", $p, $n, "conflict marker") if $l =~ /^(?:<{7}|>{7})(?: |$)/; }
  for my $lk (links($text)) {
    my ($rp, $checked) = resolve($p, $lk->[1]);
    next unless $checked;
    reason("broken_link", $p, $lk->[0], $lk->[1]) unless exists_at_head($rp);
  }
}
if (%deleted) {
  for my $p (sort grep { /\.md$/ && !$changed{$_} && !$symlink{$_} } keys %file) {
    my $raw = read_md($p); next unless defined $raw;
    my $text = eval { Encode::decode("UTF-8", $raw, Encode::FB_CROAK | Encode::LEAVE_SRC) } // next;
    for my $lk (links($text)) {
      my ($rp, $checked) = resolve($p, $lk->[1]);
      reason("dangling_link", $p, $lk->[0], $lk->[1]) if $checked && defined $rp && $deleted{$rp};
    }
  }
}
my $count = @reasons;
my @shown = map { { %$_, detail => substr($_->{detail}, 0, 300) } } @reasons[0 .. ($count > 50 ? 49 : $count - 1)];
print JSON::PP->new->canonical->encode({reasons => \@shown, reason_count => $count, truncated => ($count > 50 ? JSON::PP::true : JSON::PP::false), files => \@changed}), "\n";
' "$TMP" > "$TMP/out" || fail "the checker failed"

jq -c --arg b "$INIT_BASE" --arg h "$ARB_HEAD" '
  {verdict: (if .reason_count == 0 then "pass" else "fail" end), base_sha: $b, head_sha: $h,
   files, reasons, reason_count, truncated}' "$TMP/out"
