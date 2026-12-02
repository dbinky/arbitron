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
#                  reference-style; outside code fences, blockquoted fences
#                  and inline code) whose target is neither a file nor a
#                  directory in HEAD's tree. A link starting with / resolves
#                  from the repo root; one that climbs above it is broken.
#                  #anchors and ?queries are stripped and not checked; links
#                  with a scheme, // or only an #anchor are not checked. A
#                  destination that starts on the next line is not seen.
#   dangling_link  an unchanged *.md file at HEAD links to a path (file or
#                  directory) that existed at base and is gone at HEAD.
# Everything is read from the trusted repo's trees and blobs (by object id),
# never from a checkout: no attribute or filter of the branch changes the
# bytes judged, and symlinks are never followed (a symlinked *.md file is not
# read). Paths and targets are compared as bytes.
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

# Stage 1: which markdown blobs are needed (changed ones; every unchanged one
# too when a path that existed at base is gone at HEAD). Blobs are read by
# object id from the trusted repo, never from a checkout, so no attribute or
# filter of the branch can change the bytes judged.
# shellcheck disable=SC2016 # a Perl program, not shell
perl -e "$(cat <<'PL'
use strict; use warnings;
my ($tmp) = @ARGV;
sub tree { my ($f) = @_; open my $h, "<:raw", $f or die "$f: $!"; local $/ = "\0"; my %t;
  while (my $e = <$h>) { chomp $e; my ($meta, $path) = split /\t/, $e, 2; next unless defined $path;
    my ($mode, $type, $oid) = split / /, $meta; $t{$path} = {mode => $mode, type => $type, oid => $oid}; } return \%t; }
sub dirs { my ($t) = @_; my %d = ("" => 1); for my $p (keys %$t) { my @c = split m{/}, $p; pop @c; while (@c) { $d{join "/", @c} = 1; pop @c; } } return \%d; }
open my $ch, "<:raw", "$tmp/changed" or die; my @changed = grep { length } map { chomp; $_ } <$ch>;
my ($base, $head) = (tree("$tmp/base.z"), tree("$tmp/head.z"));
my ($bd, $hd) = (dirs($base), dirs($head));
my $gone = grep { !$head->{$_} && !$hd->{$_} } (keys %$base, keys %$bd);
my %changed = map { $_ => 1 } @changed;
my %need;
for my $p (keys %$head) {
  my $e = $head->{$p};
  next unless $p =~ /\.md\z/ && $e->{type} eq "blob" && $e->{mode} =~ /\A1006[0-7]{2}\z/;
  $need{$e->{oid}} = 1 if $changed{$p} || $gone;
}
open my $o, ">", "$tmp/need" or die; print {$o} "$_\n" for sort keys %need; close $o;
PL
)" "$TMP" || fail "cannot plan the blob reads"
tg cat-file --batch < "$TMP/need" > "$TMP/blobs" || fail "cannot read the markdown blobs"

# Stage 2: the checks, on bytes. Paths and link targets are compared as bytes
# (git paths are bytes); text is decoded only to test UTF-8 and to print JSON.
# shellcheck disable=SC2016 # a Perl program, not shell
perl -e "$(cat <<'PL'
use strict; use warnings; use Encode (); use JSON::PP ();
my ($tmp) = @ARGV;
sub tree { my ($f) = @_; open my $h, "<:raw", $f or die "$f: $!"; local $/ = "\0"; my %t;
  while (my $e = <$h>) { chomp $e; my ($meta, $path) = split /\t/, $e, 2; next unless defined $path;
    my ($mode, $type, $oid) = split / /, $meta; $t{$path} = {mode => $mode, type => $type, oid => $oid}; } return \%t; }
sub dirs { my ($t) = @_; my %d = ("" => 1); for my $p (keys %$t) { my @c = split m{/}, $p; pop @c; while (@c) { $d{join "/", @c} = 1; pop @c; } } return \%d; }
open my $ch, "<:raw", "$tmp/changed" or die; my @changed = grep { length } map { chomp; $_ } <$ch>; close $ch;
my ($base, $head) = (tree("$tmp/base.z"), tree("$tmp/head.z"));
my ($bd, $hd) = (dirs($base), dirs($head));
my %blob;
{ open my $b, "<:raw", "$tmp/blobs" or die; local $/ = "\n";
  while (my $hdr = <$b>) { chomp $hdr; my ($oid, $type, $size) = split / /, $hdr;
    die "missing blob $oid\n" if !defined $size || $type ne "blob";
    my $d = ""; my $got = read($b, $d, $size); die "short blob $oid\n" unless defined $got && $got == $size;
    $blob{$oid} = $d; my $nl = <$b>; } }
my @reasons;
sub reason { push @reasons, [@_]; }
reason("no_change", "", 0, "base..HEAD changes nothing") unless @changed;
for my $p (@changed) { reason("scope", $p, 0, "outside docs/ and top-level *.md") unless $p =~ m{\Adocs/} || $p =~ m{\A[^/]+\.md\z}; }
my $FENCE = qr/\A {0,3}(`{3,}|~{3,})/;
# strip_code <line>: the line without inline code spans (a run of n backticks
# up to the next run of exactly n), scanned left to right.
sub strip_code {
  my ($l) = @_; my $out = ""; my $i = 0; my $n = length $l;
  while ($i < $n) {
    my $j = index($l, "`", $i); if ($j < 0) { $out .= substr($l, $i); last; }
    $out .= substr($l, $i, $j - $i);
    my $k = $j; $k++ while $k < $n && substr($l, $k, 1) eq "`"; my $run = $k - $j;
    my $m = $k; my $close = -1;
    while (1) { my $q = index($l, "`", $m); last if $q < 0; my $r = $q; $r++ while $r < $n && substr($l, $r, 1) eq "`";
      if ($r - $q == $run) { $close = $r; last; } $m = $r; }
    if ($close < 0) { $out .= substr($l, $j, $run); $i = $k; } else { $i = $close; }
  }
  return $out;
}
# destination <s> <i>: the link destination starting at index i (just after
# "("), with balanced parentheses; undef if none.
sub destination {
  my ($s, $i) = @_; my $n = length $s;
  $i++ while $i < $n && substr($s, $i, 1) =~ /[ \t]/;
  return undef if $i >= $n;
  if (substr($s, $i, 1) eq "<") { my $e = index($s, ">", $i + 1); return $e < 0 ? undef : substr($s, $i + 1, $e - $i - 1); }
  my $depth = 0; my $st = $i;
  while ($i < $n) { my $c = substr($s, $i, 1);
    last if $c =~ /[ \t]/;
    if ($c eq "\\") { $i += 2; next; }
    if ($c eq "(") { $depth++; return undef if $depth > 32; }
    elsif ($c eq ")") { last if $depth == 0; $depth--; }
    $i++; }
  return $i > $st ? substr($s, $st, $i - $st) : undef;
}
# links <bytes>: [line, target] for each link outside code. Inline and image
# links are found at each "](" in linear time; a destination on the next line
# is not seen (out of scope). Reference definitions: "[label]: target".
sub links {
  my ($text) = @_; my @out; my $fence = ""; my $n = 0;
  for my $l (split /\n/, $text, -1) {
    $n++; $l =~ s/\r\z//;
    (my $c = $l) =~ s/\A(?: {0,3}> ?){1,16}//;
    if ($fence eq "") { if ($c =~ $FENCE) { $fence = $1; next; } }
    else { if ($c =~ /\A {0,3}(`{3,}|~{3,})[ \t]*\z/ && substr($1, 0, 1) eq substr($fence, 0, 1) && length($1) >= length($fence)) { $fence = ""; } next; }
    my $s = strip_code($c); my $from = 0;
    while ((my $k = index($s, "](", $from)) >= 0) { my $d = destination($s, $k + 2); push @out, [$n, $d] if defined $d; $from = $k + 2; }
    push @out, [$n, defined $1 ? $1 : $2] if $s =~ /\A {0,3}\[[^\]\n]{1,999}\]:[ \t]*(?:<([^>\n]{0,4096})>|(\S{1,4096}))/;
  }
  return @out;
}
# resolve <from> <target>: (repo path or undef if it climbs above the root,
# checked?). External links (scheme, //, #only) are not checked.
sub resolve {
  my ($from, $t) = @_;
  return (undef, 0) if $t eq "" || $t =~ m{\A[A-Za-z][A-Za-z0-9+.-]*:} || $t =~ m{\A//} || $t =~ m{\A#};
  $t =~ s/[#?].*//s; return (undef, 0) if $t eq "";
  $t =~ s/\\(.)/$1/g; $t =~ s/%([0-9A-Fa-f]{2})/chr(hex $1)/ge;
  my @p = $t =~ m{\A/} ? () : split m{/}, $from; pop @p unless $t =~ m{\A/};
  for my $c (split m{/}, $t) { next if $c eq "" || $c eq "."; if ($c eq "..") { return (undef, 1) unless @p; pop @p; } else { push @p, $c; } }
  return (join("/", @p), 1);
}
sub at_head { my ($p) = @_; return defined $p && ($head->{$p} || $hd->{$p}) ? 1 : 0; }
sub at_base { my ($p) = @_; return defined $p && ($base->{$p} || $bd->{$p}) ? 1 : 0; }
sub md_blob { my ($p) = @_; my $e = $head->{$p}; return undef unless $e && $p =~ /\.md\z/ && $e->{type} eq "blob" && $e->{mode} =~ /\A1006[0-7]{2}\z/;
  die "blob for $p was not read\n" unless exists $blob{$e->{oid}}; return $blob{$e->{oid}}; }
my %changed = map { $_ => 1 } @changed;
for my $p (@changed) {
  my $raw = md_blob($p); next unless defined $raw;
  my $ok = eval { Encode::decode("UTF-8", $raw, Encode::FB_CROAK | Encode::LEAVE_SRC); 1 };
  if (!$ok) { reason("format", $p, 0, "not valid UTF-8"); next; }
  reason("format", $p, 0, "no final newline") if length($raw) && substr($raw, -1) ne "\n";
  my $n = 0; for my $l (split /\n/, $raw, -1) { $n++; reason("format", $p, $n, "conflict marker") if $l =~ /\A(?:<{7}|>{7})(?: |\r?\z)/; }
  for my $lk (links($raw)) { my ($rp, $chk) = resolve($p, $lk->[1]); reason("broken_link", $p, $lk->[0], $lk->[1]) if $chk && !at_head($rp); }
}
if (grep { !at_head($_) } (keys %$base, keys %$bd)) {
  for my $p (sort keys %$head) {
    next if $changed{$p}; my $raw = md_blob($p); next unless defined $raw;
    for my $lk (links($raw)) { my ($rp, $chk) = resolve($p, $lk->[1]);
      reason("dangling_link", $p, $lk->[0], $lk->[1]) if $chk && defined $rp && at_base($rp) && !at_head($rp); }
  }
}
# Output: bytes decoded leniently for display only; bounded far below 1 MiB.
sub show { my ($b) = @_; my $s = Encode::decode("UTF-8", $b, Encode::FB_DEFAULT | Encode::LEAVE_SRC); return length($s) > 300 ? substr($s, 0, 300) . "..." : $s; }
my $count = @reasons;
my @shown = map { {rule => $_->[0], file => show($_->[1]), line => $_->[2], detail => show($_->[3])} } @reasons[0 .. ($count > 50 ? 49 : $count - 1)];
my @files = map { show($_) } @changed[0 .. ($#changed > 199 ? 199 : $#changed)];
print JSON::PP->new->utf8->canonical->encode({reasons => \@shown, reason_count => $count,
  truncated => ($count > 50 || @changed > 200 ? JSON::PP::true : JSON::PP::false), files => \@files, file_count => scalar @changed}), "\n";
PL
)" "$TMP" > "$TMP/out" || fail "the checker failed"

jq -c --arg b "$INIT_BASE" --arg h "$ARB_HEAD" '
  {verdict: (if .reason_count == 0 then "pass" else "fail" end), base_sha: $b, head_sha: $h,
   files, file_count, reasons, reason_count, truncated}' "$TMP/out"
