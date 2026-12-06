#!/usr/bin/perl
# plan-strict.pl: a strict, lossless reader of a slice plan, run by
# epic-plans.sh before slice-check.sh. slice-check's own reader is lenient (a
# tab truncates a value, a repeated key overwrites, a list id reads as its
# first item, a fenced example counts as a task: RESIDUAL-RISKS.md entry 15)
# and does work in proportion to the plan's tasks and markers. So the epic
# check reads every plan here first and refuses, before slice-check runs,
# anything this reader cannot take exactly or that would cost slice-check
# unbounded work; slice-check must then read the same structural fields.
#
#   perl plan-strict.pl < plan.md
#
# stdout: one JSON object, either
#   {"ok": true, "slice": "...", "depends_on": [...], "scope_paths": [...],
#    "entry_point": "..." | null, "produces": [...], "consumes": [...],
#    "contract": "absent" | "true" | "false"}
# or
#   {"ok": false, "rule": "format" | "contract", "detail": "<why, at most 300
#    characters>"}
# Exit 0 either way; 1 only when stdin cannot be read.
#
# THE WHOLE PLAN: valid UTF-8 without noncharacters, no NUL, no carriage
# return.
#
# FRONT MATTER: the first line is "---" and a later line "---" closes it,
# at most 16 KiB with both fence lines (slice-check rereads a dependency's).
# Inside it no control character (Unicode Cc: C0, DEL and C1, tab included)
# and no U+2028 or U+2029. Each line is blank (spaces only), a comment ("#" at column 0),
# "key: value" at column 0, or " - item" (indented by spaces) under a key
# with an empty value (a block list). A value is a scalar or an inline list
# "[a, b]" with no empty slot; a block list has no empty item. Only spaces
# are trimmed. An item or scalar may be wrapped in matching quotes. Only
# these keys, each at most once:
#   slice        one id, [A-Za-z0-9][A-Za-z0-9._-]{0,59}, never a list
#   title        one scalar, at most 300 characters (prose; quotes allowed)
#   depends_on   ids as above, at most 64 (a scalar is one item)
#   root_test    1 to 8 of [A-Za-z0-9._/:-]{1,300}
#   entry_point  one name: Identifier or pkg.Identifier ([A-Za-z_][A-Za-z0-9_]*
#                each side), at most 200 characters
#   scope_paths  1 to 32 entries of [A-Za-z0-9._/-]{1,200}, each a normalised
#                relative path (no leading "/"; no empty, "." or ".."
#                component; a trailing "/" is allowed)
#   entry_module optional: the dashboard module that declares the entry
#                point, dashboard/src/<path>.ts or .tsx, a normalised relative
#                path of [A-Za-z0-9._/-], at most 200 characters
#   produces     names as entry_point, at most 64
#   consumes     names as entry_point, at most 64 (the epic bounds the total)
#   contract     bare true or false (unquoted); absent is "absent"
#
# BODY (slice-check rules 1 and 4, held fail-closed). slice-check reads tasks
# line by line, blind to Markdown blocks. So the body is an allowlist
# dialect in which every line reads the same to slice-check and to Markdown,
# and any other line is refused:
#   - Fences open at column 0 ("```" plus an info string with no backtick,
#     or "~~~" plus anything) and close at column 0 with the same character,
#     at least as many, then only spaces or tabs; an unclosed fence runs to
#     the end. Inside a fence: no heading line, no checkbox line, and no
#     indented fence-like line.
#   - Outside fences, no line indented by 4+ spaces or by a tab, no Setext
#     underline (only "=" or "-"), no heading after indentation or after a
#     list or quote marker, no fence after indentation or a marker, no line
#     whose content (after markers) opens HTML ("<" then a letter, "/", "!"
#     or "?"), no "```" line that is not a fence, and no HTML comment.
#   - No empty ATX heading (only "#"s), and no GFM table delimiter row
#     ("--- | ---", "|:-|-:|", or a single column ":---:" without
#     pipes), so no line is ever a table header.
#   - A list item (any bullet, any number, in or out of a quote) starting
#     "[" is exactly "- [ ]", "- [x]" or "- [n/a]" ("*" alike; up to 3
#     spaces, one space after the bullet, then a space or the end of the
#     line), or a link in this narrow grammar, every form of which is a
#     CommonMark inline link: "[text](dest)" or "[text](dest "title")" (or
#     'title'), the text without brackets, angle brackets, backslashes or
#     backticks, dest
#     without whitespace, parentheses, angle brackets, backslashes or
#     backticks, the title without its quote, a backslash or a backtick, and
#     none of them with a control character; a title needs a non-empty
#     dest. Other link forms are refused.
#   - The list item that owns a line's content is decided by the marker
#     ending its prefix (so "- > [note]" is quoted prose); ordered markers
#     are ASCII digits; an empty list item (a marker alone on its line) is
#     refused, since its content would start on a later line. Only a "-"
#     or "*" bullet makes a checkbox, so reading a line as a list item can
#     only refuse it, never admit work: "2. [note]" after prose (prose to
#     CommonMark, which lets no ordered list but 1 interrupt a paragraph) is
#     refused all the same, a deliberate narrowing.
#   - At most 32 task headings ("##"-"####" then "Task"), 500 checkbox lines,
#     each at most 500 characters, and 32 KiB (UTF-8 bytes) of them in all.
#   - GAP:/DECISION: lines, over the whole file, counted with any Unicode
#     whitespace before them (a superset of slice-check's locale-dependent
#     [[:space:]]): at most 32, and none over 500 characters.
use strict;
use warnings;
use Encode qw(decode FB_CROAK);
use JSON::PP;

my $J = JSON::PP->new->canonical->ascii;

sub bad {
  my ($why, $rule) = @_;
  $why = substr($why, 0, 300);
  print $J->encode({ ok => JSON::PP::false, rule => ($rule // 'format'), detail => $why }), "\n";
  exit 0;
}

binmode STDIN;
local $/;
my $bytes = <STDIN>;
defined $bytes or exit 1;

bad("the plan holds a NUL byte") if $bytes =~ /\0/;
bad("the plan holds a carriage return") if $bytes =~ /\r/;
my $text = eval { decode('UTF-8', $bytes, FB_CROAK | Encode::LEAVE_SRC) };
unless (defined $text) {
  # Perl's strict decoder also refuses noncharacters (U+FDD0..U+FDEF and
  # U+xFFFE/U+xFFFF), which are well-formed: tell the two apart.
  my $wf = 1;
  pos($bytes) = 0;
  while (pos($bytes) < length $bytes) {
    $bytes =~ /\G(?:[\x00-\x7F]+|[\xC2-\xDF][\x80-\xBF]|\xE0[\xA0-\xBF][\x80-\xBF]|[\xE1-\xEC\xEE\xEF][\x80-\xBF]{2}
                 |\xED[\x80-\x9F][\x80-\xBF]|\xF0[\x90-\xBF][\x80-\xBF]{2}|[\xF1-\xF3][\x80-\xBF]{3}|\xF4[\x80-\x8F][\x80-\xBF]{2})/gcx
      or do { $wf = 0; last };
  }
  bad($wf ? "the plan holds a Unicode noncharacter (U+FDD0..U+FDEF, U+xFFFE or U+xFFFF), which plans may not use"
          : "the plan is not valid UTF-8");
}

my @lines = split /\n/, $text, -1;
bad("the plan does not begin with a front-matter line \"---\"") unless @lines && $lines[0] eq '---';
my $close;
for my $i (1 .. $#lines) { if ($lines[$i] eq '---') { $close = $i; last } }
bad("the front matter is not closed by a line \"---\"") unless defined $close;
my $fmbytes = 0;
$fmbytes += length(Encode::encode('UTF-8', $lines[$_])) + 1 for 0 .. $close;
bad("the front matter is over 16 KiB") if $fmbytes > 16384;

my %KEYS = map { $_ => 1 } qw(slice title depends_on root_test entry_point entry_module scope_paths produces consumes contract);
my %raw;      # key => scalar string or array ref
my %bare;     # key => 1 when its scalar was unquoted
my $block;    # key whose block list is being read
for my $i (1 .. $close - 1) {
  my $l = $lines[$i];
  my $n = $i + 1;
  bad("line $n: a control character in the front matter") if $l =~ /[\p{Cc}\x{2028}\x{2029}]/;
  if ($l =~ /\A *\z/ || $l =~ /\A#/) { next }
  if ($l =~ /\A +- +(.*?) *\z/) {
    bad("line $n: a list item outside a block list") unless defined $block;
    my $v = unquote($1);
    bad("line $n: an empty list item") if $v eq '';
    push @{ $raw{$block} }, $v;
    next;
  }
  if ($l =~ /\A([A-Za-z_][A-Za-z0-9_]*):(.*)\z/) {
    my ($k, $v) = ($1, $2);
    bad("line $n: the key \"$k\" is not one a slice plan uses") unless $KEYS{$k};
    bad("line $n: the key \"$k\" appears twice", $k eq 'contract' ? 'contract' : 'format') if exists $raw{$k};
    $v =~ s/\A +//;
    $v =~ s/ +\z//;
    $block = undef;
    if ($k eq 'contract') {
      bad("contract must be bare true or false", 'contract') unless $v eq 'true' || $v eq 'false';
      $raw{$k} = $v;
      $bare{$k} = 1;
      next;
    }
    if ($v eq '') { $raw{$k} = []; $block = $k; next }
    if ($v =~ /\A\[(.*)\]\z/) {
      my @items;
      for my $x (split /,/, $1, -1) {
        $x =~ s/\A +//;
        $x =~ s/ +\z//;
        $x = unquote($x);
        bad("line $n: an empty slot in the list") if $x eq '';
        push @items, $x;
      }
      bad("line $n: an empty slot in the list") if !@items && $1 =~ /,/;
      $raw{$k} = \@items;
      next;
    }
    bad("line $n: an unclosed inline list") if $v =~ /\A\[/;
    $bare{$k} = 1 if $v !~ /\A["']/;
    $raw{$k} = unquote($v);
    next;
  }
  bad("line $n: not a \"key: value\", a \" - item\", a comment or a blank line");
}

sub unquote {
  my ($v) = @_;
  if ($v =~ /\A"(.*)"\z/ || $v =~ /\A'(.*)'\z/) { $v = $1 }
  return $v;
}

sub scalar_of {
  my ($k) = @_;
  return undef unless exists $raw{$k};
  bad("\"$k\" must be one value, not a list") if ref $raw{$k};
  return $raw{$k};
}

sub list_of {
  my ($k, $max, $re, $what) = @_;
  return [] unless exists $raw{$k};
  my $v = ref $raw{$k} ? $raw{$k} : [ $raw{$k} ];
  bad("\"$k\" has more than $max items") if @$v > $max;
  for (@$v) { bad("a $k entry is not $what") unless $_ =~ $re }
  return $v;
}

my $ID = qr/\A[A-Za-z0-9][A-Za-z0-9._-]{0,59}\z/;
my $NAME = qr/\A(?=.{1,200}\z)[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)?\z/;

my $slice = scalar_of('slice');
bad("no slice id") unless defined $slice;
bad("the slice id is not [A-Za-z0-9][A-Za-z0-9._-]{0,59}") unless $slice =~ $ID;

my $title = scalar_of('title');
bad("the title is over 300 characters") if defined $title && length($title) > 300;

my $deps = list_of('depends_on', 64, $ID, 'a slice id');

my $roots = list_of('root_test', 8, qr/\A[A-Za-z0-9._\/:-]{1,300}\z/, '[A-Za-z0-9._/:-]{1,300}');
bad("no root_test") unless @$roots;

my $scope = list_of('scope_paths', 32, qr{\A[A-Za-z0-9._/-]{1,200}\z}, '[A-Za-z0-9._/-]{1,200}');
bad("no scope_paths") unless @$scope;
for my $s (@$scope) {
  my $t = $s;
  $t =~ s{/\z}{};
  bad("a scope_paths entry is not a normalised relative path") if $t eq '' || $s =~ m{\A/};
  for my $c (split m{/}, $t, -1) {
    bad("a scope_paths entry is not a normalised relative path") if $c eq '' || $c eq '.' || $c eq '..';
  }
}

my $entry = scalar_of('entry_point');
bad("entry_point is not a name") if defined $entry && $entry !~ $NAME;
my $emod = scalar_of('entry_module');
if (defined $emod) {
  bad("entry_module is not a dashboard/src .ts or .tsx path")
    unless length($emod) <= 200 && $emod =~ m{\Adashboard/src/[A-Za-z0-9._/-]+\.tsx?\z}
      && !grep { $_ eq '' || $_ eq '.' || $_ eq '..' } split m{/}, $emod, -1;
}

my $produces = list_of('produces', 64, $NAME, 'a name');
my $consumes = list_of('consumes', 64, $NAME, 'a name');

my $contract = 'absent';
if (exists $raw{contract}) {
  my $c = $raw{contract};
  bad("contract must be bare true or false", 'contract')
    unless !ref $c && $bare{contract} && ($c eq 'true' || $c eq 'false');
  $contract = $c;
}

# --- body --------------------------------------------------------------------
my ($tasks, $boxes, $halts, $boxbytes) = (0, 0, 0, 0);
my $fence;    # [char, length] of the open fence
my $LINK = qr/\[[^\[\]\\`<>\p{Cc}]*\]\((?:[^\s()<>\\`\p{Cc}]+(?: (?:"[^"\\`\p{Cc}]*"|'[^'\\`\p{Cc}]*'))?)?\)/;
for my $i (0 .. $#lines) {
  my $l = $lines[$i];
  my $n = $i + 1;
  if ($l =~ /\A[\s\p{Zs}]*(?:[-*][\s\p{Zs}]+)?(?:GAP|DECISION):/) {
    $halts++;
    bad("line $n: a GAP: or DECISION: line over 500 characters") if length($l) > 500;
  }
  next if $i <= $close;
  bad("line $n: an HTML comment in the body") if $l =~ /<!--/;
  if (defined $fence) {
    my ($c, $len) = @$fence;
    if ($l =~ /\A\Q$c\E{$len,}[ \t]*\z/) { $fence = undef; next }
    bad("line $n: an indented fence-like line inside a fence") if $l =~ /\A[ \t]+(?:`{3,}|~{3,})/;
    bad("line $n: a heading line inside a fenced block (slice-check ends a task there)") if $l =~ /\A[ \t]*#{1,6}(?:[ \t]|\z)/;
    bad("line $n: a checkbox inside a fenced block") if $l =~ /\A[ \t]*[-*+][ \t]+\[/;
    next;
  }
  if ($l =~ /\A(`{3,})[^`]*\z/ || $l =~ /\A(~{3,})/) {
    $fence = [ substr($1, 0, 1), length $1 ];
    next;
  }
  bad("line $n: a \"```\" line that is not a fence") if $l =~ /\A`{3,}/;
  bad("line $n: an empty heading") if $l =~ /\A#{1,6}[ \t]*\z/;
  next if $l =~ /\A[ \t]*\z/;
  bad("line $n: indented by 4 or more spaces or by a tab") if $l =~ /\A(?: {4,}| *\t)/;
  bad("line $n: a Setext heading underline") if $l =~ /\A {0,3}(?:=+|-+)[ \t]*\z/;
  bad("line $n: a table delimiter row (a table header would hide a step)")
    if $l =~ /\A[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*\z/;
  # a thematic break ("* * *", "- - -", "_ _ _"; "***" and "___" too) is
  # neither a list item nor a heading underline when spaced
  if ($l =~ /\A {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]+){2,}-[ \t]*|(?:_[ \t]*){3,})\z/) { next }
  my ($pre, $content) = $l =~ /\A( {0,3}(?:>[ \t]*|(?:[-*+]|[0-9]{1,9}[.)])(?:[ \t]+|\z))*)(.*)\z/;
  # the container that directly owns the content: a list item when the
  # prefix ends in a list marker
  my $item = $pre =~ /(?:[-*+]|[0-9]{1,9}[.)])[ \t]*\z/;
  bad("line $n: an empty list item (its content would start on a later line)") if $item && $content =~ /\A[ \t]*\z/;
  if ($pre ne '') {
    bad("line $n: a heading after indentation or a list or quote marker") if $content =~ /\A#{1,6}(?:[ \t]|\z)/;
    bad("line $n: a fence after indentation or a list or quote marker") if $content =~ /\A(?:`{3,}|~{3,})/;
    bad("line $n: a Setext heading underline") if $content =~ /\A(?:=+|-+)[ \t]*\z/;
  }
  bad("line $n: a line that opens HTML") if $content =~ /\A<[A-Za-z\/!?]/;
  $tasks++ if $l =~ /\A#{2,4}[ \t]+Task(?:[^A-Za-z0-9_]|\z)/;
  if ($item && $content =~ /\A\[/) {
    $boxes++;
    bad("line $n: a checkbox line over 500 characters") if length($l) > 500;
    $boxbytes += length(Encode::encode('UTF-8', $l)) + 1;
    bad("more than 32 KiB of checkbox lines") if $boxbytes > 32768;
    next if $l =~ /\A {0,3}[-*] \[(?: |x|n\/a)\](?: |\z)/;
    next if $content =~ /\A$LINK/;
    bad("line $n: a list item starting \"[\" that is neither exactly \"- [ ]\", \"- [x]\" or \"- [n/a]\" nor a complete link");
  }
}
bad("more than 32 task headings") if $tasks > 32;
bad("more than 500 checkbox lines") if $boxes > 500;
bad("more than 32 GAP: or DECISION: lines") if $halts > 32;

print $J->encode({
  ok => JSON::PP::true, slice => $slice, depends_on => $deps, scope_paths => $scope,
  entry_point => $entry, entry_module => $emod, produces => $produces, consumes => $consumes, contract => $contract,
}), "\n";
exit 0;
