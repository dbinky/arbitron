# shellcheck shell=bash disable=SC1078,SC1079,SC2016 # plans are quoted text over many lines
# The slice plans that plan-strict.pl is tested on, each with what the reader
# must make of it. Two suites use them: plan-strict.bats gives each plan to the
# reader alone, and epic-plans.bats sends them all through epic-plans.sh. So a case
# added to a table here is in both, and each suite says how many cases it expects, so
# none is lost unseen: raise both numbers. A new table also needs a test in
# plan-strict.bats; name it cases_*, which is how epic-plans.bats finds it.
#
# Each cases_* function is a table: one line per case, led by the case's name. A
# case leaves its plan in $T/plan.md and calls one of these, which the suite defines:
#   is_read <case> <json>          the plan is accepted and read as exactly this
#   is_refused <case> <rule> <why> refused by exactly this rule, for this reason (a
#                                  part of the detail)

# plan_cases_setup [id]: the plans the cases start from, with S01 and S02, or the id
# given, as their slice ids. Call it again between two cases to change the id.
#
# The parts of a plan must agree as in a real one: its steps name its own root test
# and entry point, its scope_paths hold its own file. A reader that lets a line off for
# naming the plan's own test is caught only so. So a table takes them from here, when
# the case is built: a value kept from an earlier case may have another id.
plan_cases_setup() {
  # S01's plan. Cases about the body change what follows FRONT or GOOD.
  ID="${1:-S01}"
  FRONT=$'---\nslice: '"$ID"$'\ndepends_on: []\nroot_test: adapter/runner:TestRegistry_Root\nentry_point: Registry\nscope_paths: '
  FRONT+="[adapter/runner/, docs/slices/ep/$ID.md]"$'\nproduces: [Registry]\nconsumes: []\n---\n\n# Slice '"$ID"$'\n\n'
  GOOD="$FRONT"$'## Task 1: build it\n- [ ] write adapter/runner:TestRegistry_Root driving Registry\n- [ ] make it pass\n'
  # What the reader makes of GOOD, and of any plan that differs only in its body.
  READ='{"ok": true, "slice": "'"$ID"'", "depends_on": [], "scope_paths": ["adapter/runner/", "docs/slices/ep/'"$ID"'.md"],
    "entry_point": "Registry", "produces": ["Registry"], "consumes": [], "contract": "absent"}'
  STEP='- [ ] adapter/runner:TestRegistry_Root driving Registry'
  # S02's plan, which depends on S01. Cases about the front matter change a line of it.
  ID2="${1:-S02}"
  SCOPE2="scope_paths: [adapter/runner/, docs/slices/ep/$ID2.md]"
  GOOD2=$'---\nslice: '"$ID2"$'\ndepends_on: [S01]\nroot_test: adapter/runner:TestDispatcher_Root\nentry_point: Dispatcher\n'
  GOOD2+="$SCOPE2"$'\nproduces: [Dispatcher]\nconsumes: []\n---\n\n# Slice '"$ID2"$'\n\n'
  GOOD2+=$'## Task 1: build it\n- [ ] write adapter/runner:TestDispatcher_Root driving Dispatcher\n- [ ] make it pass\n'
  READ2='{"ok": true, "slice": "'"$ID2"'", "depends_on": ["S01"], "scope_paths": ["adapter/runner/", "docs/slices/ep/'"$ID2"'.md"],
    "entry_point": "Dispatcher", "produces": ["Dispatcher"], "consumes": [], "contract": "absent"}'
}

# reads <case> <json> <plan>
reads() {
  printf '%s' "$3" > "$T/plan.md"
  is_read "$1" "$2"
}

# refused <case> <rule> <why> <plan>
refused() {
  printf '%s' "$4" > "$T/plan.md"
  is_refused "$1" "$2" "$3"
}

# front <case> <rule> <why> <line> <new>: GOOD2 is refused once <line> of its
# front matter is <new>.
front() { changed "$GOOD2" "$@"; }

# first <case> <rule> <why> <line> <new>: the same with S01's plan, GOOD.
first() { changed "$GOOD" "$@"; }

# changed <plan> <case> <rule> <why> <line> <new>
changed() {
  local plan="${1/$'\n'"$5"$'\n'/$'\n'"$6"$'\n'}"
  if [ "$plan" = "$1" ]; then FAILED+="$2: the plan has no line $5"$'\n'; return; fi
  refused "$2" "$3" "$4" "$plan"
}

# adding <case> <why> <body>: GOOD is refused with <body> after its task.
adding() { refused "$1" format "$2" "$GOOD$3"$'\n'; }

# only <case> <why> <body>: the plan is refused with <body> as its whole body.
only() { refused "$1" format "$2" "$FRONT$3"$'\n'; }

# task <case> <why> <lines>: refused with one task that holds only <lines>.
task() { only "$1" "$2" $'## Task 1: t\n'"$3"; }

# beside <case> <why> <lines>: refused with <lines> after a good step.
beside() { task "$1" "$2" "$STEP"$'\n'"$3"; }

# times <n> <text>: the text n times over.
times() { perl -e 'print $ARGV[1] x $ARGV[0]' "$1" "$2"; }

# a good plan is read whole: every field, exactly
cases_whole() {
  reads 'every key, in every form' \
    '{"ok": true, "slice": "S02.b_c-d", "depends_on": ["S01", "S00"], "scope_paths": ["adapter/runner/", "docs/x.md"],
      "entry_point": "runner.Dispatcher", "produces": ["Dispatcher", "Lease"], "consumes": ["thing.Existing", "Registry"],
      "contract": "true"}' \
    $'---\n# a comment\nslice: "S02.b_c-d"\ntitle: Any: prose, [at] all\ndepends_on:\n  - S01\n  - \'S00\'\n\nroot_test: adapter/runner:TestDispatcher_Root
entry_point: runner.Dispatcher  \nscope_paths: [adapter/runner/, "docs/x.md"]\nproduces: [Dispatcher,Lease]\nconsumes: [ thing.Existing , Registry ]\ncontract: true\n---\n## Task 1: t\n- [ ] a step\n'
  reads 'the plan most tables below start from' "$READ" "$GOOD"
  reads 'only the keys a plan must have' \
    '{"ok": true, "slice": "S02", "depends_on": [], "scope_paths": ["adapter/"], "entry_point": null, "produces": [], "consumes": [],
      "contract": "absent"}' \
    $'---\nslice: S02\nroot_test: adapter/runner:TestDispatcher_Root\nscope_paths: adapter/\n---\n'
}

# front matter is read exactly or refused
cases_front_matter() {
  front 'a tab in the slice id' format 'a control character' "slice: $ID2" "slice: $ID2"$'\tsuffix'
  front 'a carriage return' format 'a carriage return' "slice: $ID2" "slice: $ID2"$'\r'
  front 'a list of slice ids' format 'must be one value, not a list' "slice: $ID2" "slice: [$ID2, S09]"
  front 'depends_on twice' format 'appears twice' 'depends_on: [S01]' $'depends_on: [S01]\ndepends_on: []'
  front 'scope_paths twice' format 'appears twice' "$SCOPE2" \
    "$SCOPE2"$'\n'"${SCOPE2%]}, .github/]"
  front 'an unknown key' format 'line 3: the key "extra_key" is not one a slice plan uses' "slice: $ID2" "slice: $ID2"$'\nextra_key: x'
  front 'empty slots around an item' format 'an empty slot' 'depends_on: [S01]' 'depends_on: [, S01, ,]'
  front 'an empty last slot' format 'an empty slot' 'produces: [Dispatcher]' 'produces: [Dispatcher, ]'
  front 'an empty block list item' format 'an empty list item' 'depends_on: [S01]' $'depends_on:\n  - S01\n  - '
  front 'a vertical tab' format 'a control character' "slice: $ID2" "slice: $ID2"$'\ncontract: \vtrue'
  front 'a form feed' format 'a control character' "slice: $ID2" "slice: $ID2"$'\ncontract: true\f'
  front 'a no-break space is not trimmed' contract 'bare true or false' "slice: $ID2" "slice: $ID2"$'\ncontract: true\xc2\xa0'
  front 'an escape in the title' format 'a control character' "slice: $ID2" "slice: $ID2"$'\ntitle: a\x1b''b'
  front 'a C1 control in the title' format 'a control character' "slice: $ID2" "slice: $ID2"$'\ntitle: a\xc2\x9b''b'
  front 'an entry point without its package' format 'entry_point is not a name' 'entry_point: Dispatcher' 'entry_point: .Existing'
  front 'a consumed name without its package' format 'a consumes entry is not a name' 'consumes: []' 'consumes: [.Existing]'
  front 'a consumed package without a name' format 'a consumes entry is not a name' 'consumes: []' 'consumes: [thing.]'
  front 'a consumed name of three parts' format 'a consumes entry is not a name' 'consumes: []' 'consumes: [a.b.c]'
  front 'no slice id' format 'no slice id' "slice: $ID2" '# no slice'
  front 'no root test' format 'no root_test' 'root_test: adapter/runner:TestDispatcher_Root' '# no root test'
  front 'no scope' format 'no scope_paths' "$SCOPE2" '# no scope'
  front 'an unclosed inline list' format 'an unclosed inline list' 'depends_on: [S01]' 'depends_on: [S01'
  front 'a list item under no key' format 'a list item outside a block list' "slice: $ID2" $'  - S01\n'"slice: $ID2"
  front 'a line of prose' format 'not a "key: value"' "slice: $ID2" "slice: $ID2"$'\nprose'
  refused 'no opening line' format 'does not begin with a front-matter line' "${GOOD2#$'---\n'}"
  refused 'no closing line' format 'the front matter is not closed' "${GOOD2/$'---\n\n# Slice'/'# Slice'}"
  local plan="${GOOD2/"slice: $ID2"/"slice: $ID2"$'\ntitle: Fix the user\'s workflow'}"
  reads 'an apostrophe in the title, a block list' "$READ2" "${plan/'depends_on: [S01]'/$'depends_on:\n  - S01'}"
}

# every field, and the front matter as a whole, is bounded
cases_bounds() {
  local long whole='the front matter is over 16 KiB' root='root_test: adapter/runner:TestDispatcher_Root'
  long="$(times 200000 c)"
  front 'a huge consumed name' format "$whole" 'consumes: []' "consumes: [$long]"
  front 'a huge root test' format "$whole" "$root" "root_test: adapter/runner:T$long"
  front 'a huge title' format "$whole" "slice: $ID2" "slice: $ID2"$'\ntitle: '"$long"
  front 'a huge dependency' format "$whole" 'depends_on: [S01]' "depends_on: [S01, $(times 300000 d)]"
  first '400 comment lines' format "$whole" "slice: $ID" "$(times 400 "# $(times 60 c)"$'\n')"$'\n'"slice: $ID"
  # Within the 16 KiB, each field has its own limit; these are one over it.
  front 'a consumed name of 201 characters' format 'a consumes entry is not a name' 'consumes: []' "consumes: [$(times 201 c)]"
  front 'a root test of 301 characters' format 'a root_test entry is not' "$root" "root_test: a:$(times 299 T)"
  front 'a title of 301 characters' format 'the title is over 300 characters' "slice: $ID2" "slice: $ID2"$'\ntitle: '"$(times 301 t)"
  front 'a dependency of 61 characters' format 'a depends_on entry is not a slice id' 'depends_on: [S01]' "depends_on: [$(times 61 d)]"
  # So has each list, counted in items.
  front '65 dependencies' format '"depends_on" has more than 64 items' 'depends_on: [S01]' "depends_on: [S0$(times 64 ',S1')]"
  front '9 root tests' format '"root_test" has more than 8 items' "$root" "root_test: [a:T0$(times 8 ',a:T1')]"
  front '33 scope entries' format '"scope_paths" has more than 32 items' "$SCOPE2" \
    "scope_paths: [a/$(times 32 ',b/')]"
  front '65 produced names' format '"produces" has more than 64 items' 'produces: [Dispatcher]' "produces: [A$(times 64 ,B)]"
  front '65 consumed names' format '"consumes" has more than 64 items' 'consumes: []' "consumes: [A$(times 64 ,B)]"
  # Exactly at the limits.
  local n200 id60 s200 deps scopes names
  n200="$(times 200 n)" id60="$(times 60 i)" s200="$(times 199 s)/"
  reads 'every value as long as it may be' \
    "{\"ok\": true, \"slice\": \"$id60\", \"depends_on\": [\"$id60\"], \"scope_paths\": [\"$s200\"], \"entry_point\": \"$n200\",
      \"produces\": [\"$n200\"], \"consumes\": [\"$n200\"], \"contract\": \"absent\"}" \
    "---"$'\n'"slice: $id60"$'\n'"title: $(times 300 t)"$'\n'"depends_on: [$id60]"$'\n'"root_test: a:$(times 298 T)
scope_paths: [$s200]"$'\n'"entry_point: $n200"$'\n'"produces: [$n200]"$'\n'"consumes: [$n200]"$'\n'"---"$'\n'
  deps="$(seq -s, -f 'S%g' 64)" scopes="$(seq -s, -f 'a%g/' 32)" names="$(seq -s, -f 'N%g' 64)"
  reads 'every list as long as it may be' \
    "{\"ok\": true, \"slice\": \"S02\", \"depends_on\": [\"${deps//,/\",\"}\"], \"scope_paths\": [\"${scopes//,/\",\"}\"], \"entry_point\": null,
      \"produces\": [\"${names//,/\",\"}\"], \"consumes\": [\"${names//,/\",\"}\"], \"contract\": \"absent\"}" \
    $'---\nslice: S02\n'"depends_on: [$deps]"$'\n'"root_test: [$(seq -s, -f 'a:T%g' 8)]"$'\n'"scope_paths: [$scopes]
produces: [$names]"$'\n'"consumes: [$names]"$'\n---\n'
  # 16384 bytes from the first "---" to the end of the second.
  local head="${FRONT%$'---\n\n# Slice'*}"
  reads 'front matter of exactly 16 KiB' "$READ" "$head#$(times $((16384 - ${#head} - 6)) c)"$'\n---\n'
  head="${FRONT%$'---\n\n# Slice'*}"
  refused 'front matter of 16 KiB and a byte' format "$whole" "$head#$(times $((16384 - ${#head} - 5)) c)"$'\n---\n'
}

# contract is bare true or false, once; anything else breaks the contract rule
cases_contract() {
  first 'another word' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: maybe'
  first 'no value' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract:'
  first 'a list' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: [true]'
  first 'quoted' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: "true"'
  first 'given twice' contract 'appears twice' "slice: $ID" "slice: $ID"$'\ncontract: false\ncontract: true'
  first '2000 characters' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: '"$(times 2000 x)"
  first 'a list with an empty slot' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: [true,]'
  first 'an unclosed list' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract: [true'
  first 'a list with no space before it' contract 'bare true or false' "slice: $ID" "slice: $ID"$'\ncontract:[true]'
  first 'an unknown key that names contract' format 'not one a slice plan uses' "slice: $ID" "slice: $ID"$'\nsubcontract: true'
}

# a plan that is not clean UTF-8 is refused, saying which
cases_encoding() {
  adding 'a noncharacter' 'a Unicode noncharacter' $'text \xef\xbf\xbf here'
  adding 'a bad byte in prose' 'not valid UTF-8' $'text \xff here'
  adding 'a bad byte in a halt line' 'not valid UTF-8' $'GAP: \xff undecided'
  # A bash string cannot hold a NUL byte, so this plan is written directly.
  printf '%stext \0 here\n' "$GOOD" > "$T/plan.md"
  is_refused 'a NUL byte' format 'the plan holds a NUL byte'
}

# too many task headings, checkboxes or halt lines are refused
cases_counts() {
  adding '40 tasks' 'more than 32 task headings' "$(for i in $(seq 40); do printf '## Task %s\n- [ ] s\n' "$i"; done)"
  adding '600 checkboxes' 'more than 500 checkbox lines' "$(for i in $(seq 600); do printf -- '- [ ] s%s\n' "$i"; done)"
  adding '40 halt lines' 'more than 32 GAP: or DECISION: lines' "$(for i in $(seq 40); do printf 'GAP: g%s\n' "$i"; done)"
  adding '33 halt lines indented with em spaces' 'more than 32 GAP: or DECISION: lines' \
    "$(for i in $(seq 33); do printf '\xe2\x80\x83GAP: g%s\n' "$i"; done)"
  reads '32 tasks' "$READ" "$FRONT$(times 32 $'## Task 1: t\n- [ ] s\n')"$'\n'
  reads '500 checkboxes' "$READ" "$FRONT"$'## Task 1: t\n'"$(times 500 $'- [ ] s\n')"$'\n'
  reads '32 halt lines' "$READ" "$GOOD$(times 32 $'GAP: g\n')"$'\n'
}

# a step or halt line that is too long, or too much step text, is refused
cases_text_length() {
  adding 'a step line of over a million characters' 'a checkbox line over 500 characters' \
    "- [ ] $(times 40000 'xadapter/runner:TestRegistry_Rootx ')"
  adding 'a step line of 606 characters' 'a checkbox line over 500 characters' "- [ ] $(times 600 z)"
  adding '400 step lines of 106 characters' 'more than 32 KiB of checkbox lines' "$(times 400 "- [ ] $(times 100 y)"$'\n')"
  adding '30 step lines over 32 KiB only in bytes' 'more than 32 KiB of checkbox lines' "$(times 30 "- [ ] $(times 400 $'\xe2\x82\xac')"$'\n')"
  adding 'a halt line of 100000 characters' 'line over 500 characters' "GAP: $(times 100000 h)"
  reads 'a halt line of 455 characters' "$READ" "${GOOD}GAP: $(times 450 h)"$'\n'
  reads 'a halt line of 500 characters' "$READ" "${GOOD}GAP: $(times 495 h)"$'\n'
  reads 'a step line of 500 characters' "$READ" "$GOOD- [ ] $(times 494 z)"$'\n'
  reads 'exactly 32 KiB of step lines' "$READ" "$FRONT"$'## Task 1: t\n'"$(times 128 "- [ ] $(times 249 y)"$'\n')"$'\n'
}

# a task or step inside a fence is refused, and a fence closes only as Markdown closes it
cases_fences() {
  adding 'a task and its step' 'a heading line inside a fenced block' $'```\n## Task 2: fenced\n- [ ] adapter/runner:TestRegistry_Root\n```'
  adding 'backticks do not close tildes' 'a checkbox inside a fenced block' $'~~~~\n```\n- [x] inner\n~~~~'
  adding 'three backticks do not close four' 'a checkbox inside a fenced block' $'````\n```\n- [x] inner\n````'
  adding 'a fenced task, its step outside' 'a heading line inside a fenced block' \
    $'```\n## Task 2: fenced heading\n```\n- [ ] a step slice-check gives the fenced task'
  adding 'an unterminated fence' 'a checkbox inside a fenced block' $'```go\n- [ ] unterminated fence'
  adding 'a fence in a list item' 'indented by 4 or more spaces' $'- item\n    ```\n    - [ ] adapter/runner:TestRegistry_Root nested\n    ```'
  adding 'an HTML comment' 'an HTML comment' $'<!--\n## Task 2: hidden\n- [ ] hidden step\n-->'
  adding 'a fenced shell comment that reads as a heading' 'a heading line inside a fenced block' $'```sh\n# sample\n```\n- [ ] after'
  reads 'a plain fence' "$READ" "$GOOD"$'```sh\n#a comment, not a heading\necho ok\n```\n'
  reads 'a tab after the closing backticks' "$READ" "$GOOD"$'```sh\necho ok\n```\t\n- [ ] a step after the fence\n'
}

# a checkbox is exactly [ ], [x] or [n/a]; a bracket that is no link is refused
cases_checkboxes() {
  local box='neither exactly'
  adding 'upper case X' "line 16: a list item starting" '- [X] upper'
  adding 'two letters' "$box" '- [xx] long'
  adding 'two spaces' "$box" '- [  ] wide'
  adding 'upper case N/A' "$box" '- [N/A] caps'
  adding 'two spaces after the bullet' "$box" '-  [ ] spaced'
  adding 'another word' "$box" '* [nope] five'
  adding 'no closing bracket' "$box" '- [ unclosed'
  adding 'a link cut at its parenthesis' "$box" '- [X]('
  adding 'a link never closed' "$box" '- [X](no close'
  reads 'exact boxes and whole links' "$READ" \
    "$GOOD"$'- [n/a] skipped\n- [a link](https://example.com)\n- [guide](guide.md "Guide")\n- [g2](g.md \'T\')\n- [x] done\n1. [a](b.md)\n- [ ]\n'
}

# a step that Markdown could hide or read otherwise is refused
cases_hidden_steps() {
  local box='neither exactly'
  # Hidden in a block.
  task 'in a fence in a list item' 'a fence after indentation' $'- ```text\n  '"$STEP"$'\n  ```'
  task 'in indented code' 'indented by 4 or more spaces' $'prose\n\n    '"$STEP"
  task 'after a tab' 'indented by 4 or more spaces' $'\t'"$STEP"
  only 'in a pre block' 'a line that opens HTML' $'<pre>\n## Task 1: t\n'"$STEP"$'\n</pre>'
  task 'after an indented div' 'a line that opens HTML' $'  <div>\n'"$STEP"
  task 'in a fence whose closing line is indented by four' 'an indented fence-like line' $'```\ncode\n    ```\n## Task 2: u\n'"$STEP"$'\n```'
  task 'in a fence whose closing line is indented by two' 'an indented fence-like line' $'```\ncode\n  ```\nprose\n```\n'"$STEP"
  task 'in a pre block in a list item' 'a line that opens HTML' $'- <pre>\n  '"$STEP"
  task 'in an indented fence' 'a fence after indentation' $'  ```\n'"$STEP"$'\n  ```'
  task 'after backticks that open no fence' 'line that is not a fence' $'```a`b\n'"$STEP"
  # Under a heading that ends the task for only one of the two.
  task 'under a heading underlined with -' 'a Setext heading underline' $'Notes\n-----\n'"$STEP"
  task 'under a heading underlined with =' 'a Setext heading underline' $'Notes\n=====\n'"$STEP"
  task 'under an indented heading' 'a heading after indentation' $'  ## Notes\n'"$STEP"
  task 'under a heading in a list item' 'a heading after indentation' $'- ## Notes\n'"$STEP"
  task 'under an empty heading' 'an empty heading' $'#\n'"$STEP"
  # In the header row of a table.
  task 'above --- | ---' 'a table delimiter row' "$STEP"$' | notes\n--- | ---'
  task 'above |:-|-:|' 'a table delimiter row' "$STEP"$'\n|:-|-:|'
  task 'above :---:' 'a table delimiter row' "$STEP"$' |\n:---:'
  task 'above an indented ---:' 'a table delimiter row' "$STEP"$' |\n  ---:'
  # A list item that is almost a checkbox.
  task 'no space after the box' "$box" '- [ ]adapter/runner:TestRegistry_Root driving Registry'
  task 'a tab after the box' "$box" $'- [ ]\tadapter/runner:TestRegistry_Root driving Registry'
  beside 'a plus bullet' "$box" '+ [ ] plus bullet'
  beside 'a quoted plus bullet' "$box" '> + [ ] quoted'
  beside 'a nested plus bullet' "$box" '  + [ ] nested plus'
  beside 'an ordered item' "$box" '1. [X] ordered'
  beside 'an ordered item 2 after prose' "$box" $'some prose\n2. [X] after a paragraph'
  beside 'an ordered item 2 after a continued one' "$box" $'1. a\n   more\n2. [X] after a continuation'
  beside 'a bullet alone on its line' 'an empty list item' $'+\n  [X] another item'
  beside 'a number alone on its line' 'an empty list item' $'1.\n   [X] another item'
  # A list item that is almost a link.
  beside 'cut at its parenthesis' "$box" '- [x]('
  beside 'an unclosed angle bracket' "$box" '- [X](<missing)'
  beside 'parentheses in the destination' "$box" '- [g](a(b).md)'
  beside 'a title in parentheses' "$box" '- [g](guide.md (Guide))'
  beside 'a backslash in the text' "$box" '- [X\](guide.md)'
  beside 'a backtick in the text' "$box" '- [a`](x.md)`'
  beside 'a control character in the destination' "$box" $'- [g](a\x01''b.md)'
  beside 'an autolink in the text' "$box" '- [<https://example.test/](guide.md)>'
  beside 'an HTML tag in the text' "$box" '- [<span a="](guide.md)">'
  beside 'a title and no destination' "$box" '- [X]( "two words")'
  reads 'a nested step, a<b in prose' "$READ" "$FRONT"$'## Task 1: t\n'"$STEP"$'\n   - [ ] a sub-step where a<b\n'
  reads 'every plain form' "$READ" "$FRONT"$'## Task 1: t\n'"$STEP"$'\n- [a](guide.md)\nRun ``go test`` here, then `x`.\n***\n> a quote\n1. a numbered item\n- > [note] quoted prose\n\xef\xbc\x91. [note] prose\n\n* * *\n- - -\n_ _ _\n1. [a](b.md)\n2. [c](d.md)\n\n3. [e](f.md)\nprose\n\n4. [g](h.md)\n```\nx\n```\n5. [i](j.md)\n- [empty]()\n'
}

# Large plans, each refused only for something a reader of part of it would miss.
cases_large() {
  local head prose step
  adding 'a fault only after 1.5 MB' 'line 1516: a list item starting' "$(times 1500 "$(times 999 p)"$'\n')"$'\n- [X] late'
  adding 'a fault only after a line of 1.5 MB' 'neither exactly' "$(times 1500000 p)"$'\n- [X] late'
  adding 'a fault only on the last of 30000 lines' 'line 30016: a list item starting' "$(times 30000 $'prose\n')"$'\n- [X] late'
  # Two plans of 2 MiB, the most a plan may be.
  head="$GOOD$(times 30000 $'prose\n')"$'\n- [ ] '
  step="$(times $((2097152 - ${#head})) z)"
  refused 'a step line of over 1.9 MB' format 'line 30016: a checkbox line over 500 characters' "$head$step"
  # Without its last byte, this one would be accepted.
  prose="$(times 2097152 p)"
  head="$GOOD"$'\n- [ ] '"$(times 495 z)"
  refused 'a fault only in the last byte of 2 MiB' format 'a checkbox line over 500 characters' \
    "$GOOD${prose:0:$((2097152 - ${#head}))}"$'\n- [ ] '"$(times 495 z)"
}
