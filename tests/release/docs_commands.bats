#!/usr/bin/env bats
#
# P5 Task 3: example-command / URL self-consistency for the install docs.
#
# Asserts that the one-line install commands and version-pin examples documented
# under docs/install/*.md reference the SAME stable URLs and env-var form that
# Task 2 fixed in install.sh, and that the cosign trust root regex
# matches the release workflow. Best-effort shellcheck of the runnable bash
# fences (curl|bash install/upgrade snippets) when shellcheck is on PATH.

REPO_ROOT="${BATS_TEST_DIRNAME}/../.."
DOCS="${REPO_ROOT}/docs/install"

SH_URL="https://raw.githubusercontent.com/dbinky/arbitron/main/install.sh"

# The method idea doc is scanned for phase-5 claims only: its historical text
# names `arb login`.
ARB_DOCS=("${REPO_ROOT}/README.md" "${REPO_ROOT}/AGENTS.md" "${REPO_ROOT}/plugin/skills/workflow-running.md" "${DOCS}"/*.md)
METHOD_DOC="${REPO_ROOT}/docs/ideas/arbitron-method.md"
SUBSCRIBE_CLAIM='(subscribe[^.]*(removed|deleted|gone|no longer|deprecated|retired))|((removed|deleted|deprecated|retired)[^.]*subscribe)'
MCP_CHANGE_CLAIM='mcp[^.]*(shape|response|output)s?[^.]*(changed|have changed|now match|now return)'

@test "docs/install exists with the four expected files" {
  for f in README.md upgrading.md security.md tunnels-and-tls.md; do
    [ -f "${DOCS}/${f}" ] || { echo "missing ${DOCS}/${f}"; return 1; }
  done
}

@test "the unix one-line command uses the exact stable install.sh URL" {
  grep -qF "curl -fsSL ${SH_URL} | bash" "${DOCS}/README.md"
}

@test "every documented raw script URL points at dbinky/arbitron main" {
  # No stray fork/branch URLs crept in.
  run grep -rhoE 'https://raw\.githubusercontent\.com/[^ |`]+/install\.sh' "${DOCS}"
  [ "$status" -eq 0 ]
  while read -r url; do
    [ -n "$url" ] || continue
    case "$url" in
      "$SH_URL") ;;
      *) echo "unexpected script URL: $url"; return 1 ;;
    esac
  done <<< "$output"
}

@test "the same raw URL is the one baked into the script" {
  grep -qF "$SH_URL" "${REPO_ROOT}/install.sh"
}

@test "the ARBITRON_VERSION pin example uses the documented form" {
  grep -qE "ARBITRON_VERSION=[0-9]+\.[0-9]+\.[0-9]+ curl -fsSL ${SH_URL} \| bash" "${DOCS}/README.md"
}

@test "the cosign verify command documents the dbinky/arbitron trust root" {
  grep -qF "token.actions.githubusercontent.com" "${DOCS}/security.md"
  grep -qF "dbinky/arbitron" "${DOCS}/security.md"
  grep -qF "refs/tags/v" "${DOCS}/security.md"
}

@test "installers.yml exercises make test-release in CI" {
  # tests/release/ covers artifact naming, SHA256SUMS self-consistency, version
  # round-trip, and docs URL accuracy. Without CI coverage these tests only run
  # manually; a regression can slip through on any PR that changes the Makefile,
  # Go sources, or docs without being caught.
  grep -qE 'test-release' "${REPO_ROOT}/.github/workflows/installers.yml"
}

@test "runnable bash fences in the install docs are shellcheck-clean" {
  if ! command -v shellcheck >/dev/null 2>&1; then
    skip "shellcheck not on PATH"
  fi
  # Extract every line that is a curl|bash install/upgrade snippet and lint it as
  # a standalone command. (Illustrative non-runnable fences are not extracted.)
  local tmp
  tmp="$(mktemp)"
  {
    printf '#!/usr/bin/env bash\n'
    grep -rhE '^(ARBITRON_VERSION=[^ ]+ )?curl -fsSL https://raw\.githubusercontent\.com/dbinky/arbitron/main/install\.sh \| bash$' "${DOCS}"
  } > "$tmp"
  run shellcheck -S warning "$tmp"
  rm -f "$tmp"
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
}

@test "arb docs make no claim that MCP changed or that the subscribe tools are gone" {
  set -o pipefail
  printf 'The subscribe tools were removed.\n' | grep -qiE "$SUBSCRIBE_CLAIM"
  printf 'instance_subscribe is deprecated in favour of arb.\n' | grep -qiE "$SUBSCRIBE_CLAIM"
  printf 'We deleted system_subscribe.\n' | grep -qiE "$SUBSCRIBE_CLAIM"
  printf 'MCP response shapes have changed.\n' | grep -qiE "$MCP_CHANGE_CLAIM"
  printf 'The MCP output now matches REST.\n' | grep -qiE "$MCP_CHANGE_CLAIM"
  ! printf 'Call `instance_subscribe` to begin streaming events.\n' | grep -qiE "$SUBSCRIBE_CLAIM" || false
  ! printf 'The MCP server stays fully supported for MCP clients.\n' | grep -qiE "$MCP_CHANGE_CLAIM" || false

  run grep -niE "$SUBSCRIBE_CLAIM" "${ARB_DOCS[@]}" "$METHOD_DOC"
  [ "$status" -eq 1 ] || { echo "subscribe-removal claim: $output"; return 1; }
  run grep -niE "$MCP_CHANGE_CLAIM" "${ARB_DOCS[@]}" "$METHOD_DOC"
  [ "$status" -eq 1 ] || { echo "MCP-change claim: $output"; return 1; }
  grep -qF '`instance_subscribe`' "${REPO_ROOT}/plugin/skills/workflow-running.md"
  grep -qF '`system_subscribe`' "${REPO_ROOT}/plugin/skills/workflow-running.md"
  grep -qF 'claude mcp add --transport http arbitron http://localhost:8080/mcp' "${REPO_ROOT}/README.md"
}

@test "every arb command the docs show exists in arb commands --json" {
  set -o pipefail
  command -v go >/dev/null || { echo "go is required"; return 1; }
  command -v jq >/dev/null || { echo "jq is required"; return 1; }
  local IFS=' '
  bin="${BATS_TEST_TMPDIR}/arb"
  (cd "$REPO_ROOT" && CGO_ENABLED=0 go build -o "$bin" ./cmd/arb) || { echo "go build ./cmd/arb failed"; return 1; }
  "$bin" commands --json > "${BATS_TEST_TMPDIR}/inventory.json"
  paths="${BATS_TEST_TMPDIR}/paths"
  jq -r '.[] | .path | if type == "array" then join(" ") else . end | sub("^arb "; "")' \
    "${BATS_TEST_TMPDIR}/inventory.json" | LC_ALL=C sort -u > "$paths"
  grep -qxF 'instance watch' "$paths"
  grep -qxF 'interactive send' "$paths"
  grep -qxF 'workflow check-refs' "$paths"
  # Cobra built-ins and the inventory command itself.
  printf '%s\n' version commands help completion >> "$paths"

  uses="${BATS_TEST_TMPDIR}/uses"; : > "$uses"
  for f in "${ARB_DOCS[@]}"; do
    rel="${f#"$REPO_ROOT"/}"
    grep -oE '`arb [^`]*`' "$f" | sed -E 's/^`arb //; s/`$//' | sed "s|^|${rel}: |" >> "$uses" || true
    grep -E '^[[:space:]]*(\$ )?arb ' "$f" | sed -E 's/^[[:space:]]*(\$ )?arb //' | sed "s|^|${rel}: |" >> "$uses" || true
  done

  found=0; bad=0
  while IFS= read -r line; do
    src="${line%%: *}"; rest="${line#*: }"
    IFS=' ' read -r -a toks <<<"$rest"
    words=()
    for w in "${toks[@]}"; do
      [[ "$w" =~ ^[a-z][a-z0-9-]*$ ]] || break
      words+=("$w")
    done
    [ "${#words[@]}" -gt 0 ] || continue
    found=$((found + 1))
    ok=0
    for ((i = ${#words[@]}; i > 0; i--)); do
      if grep -qxF "${words[*]:0:i}" "$paths"; then ok=1; break; fi
    done
    # A bare group is fine; extra words after a group are not.
    if [ "$ok" -eq 0 ] && grep -q "^${words[*]} " "$paths"; then ok=1; fi
    [ "$ok" -eq 1 ] || { echo "$src: 'arb ${words[*]}' is not a command in arb commands --json"; bad=$((bad + 1)); }
  done < "$uses"
  [ "$found" -ge 10 ] || { echo "only $found arb uses found in the docs"; return 1; }
  [ "$bad" -eq 0 ]
}

@test "the arb guide covers install, server selection, scripting, exit codes 0-8, watch and interactive" {
  guide="${DOCS}/README.md"
  grep -qxF '## The `arb` command-line client' "$guide"
  for h in '### Install' '### Choosing the server' '### Output and scripting contract' '### Exit codes' '### Watching runs' '### Interactive steps' '### Checking workflows for retired references'; do
    grep -qxF "$h" "$guide" || { echo "missing heading: $h"; return 1; }
  done
  for code in 0 1 2 3 4 5 6 7 8 130; do
    grep -qE "^\| ${code} \|" "$guide" || { echo "missing exit code row: $code"; return 1; }
  done
  grep -qF '| CLI | `~/.arbitron/bin/arb` |' "$guide"
  grep -qF '| CLI | `/usr/local/bin/arb` (`0755 root:root`) |' "$guide"
  grep -qF '`arb_<version>_<os>_<arch>`' "${DOCS}/security.md"
  grep -qF '`~/.arbitron/bin/arb`' "${DOCS}/upgrading.md"
  grep -qF '`/usr/local/bin/arb`' "${DOCS}/upgrading.md"
  grep -qiE '`arb`.*recommended' "${REPO_ROOT}/README.md"
  grep -qiE 'MCP server.*(stays|remains) (fully )?supported' "${REPO_ROOT}/README.md"
  grep -qxF '## Driving Arbitron: `arb` first' "${REPO_ROOT}/AGENTS.md"
  grep -qF 'docs/install/README.md#the-arb-command-line-client' "${REPO_ROOT}/AGENTS.md"
  grep -qxF '## Using `arb` (recommended)' "${REPO_ROOT}/plugin/skills/workflow-running.md"
  grep -qF '../install/README.md#the-arb-command-line-client' "$METHOD_DOC"
}

@test "installers.yml reruns the docs tests when an arb doc changes" {
  for p in "'README.md'" "'AGENTS.md'" "'plugin/skills/workflow-running.md'" "'docs/ideas/arbitron-method.md'"; do
    [ "$(grep -cxF "      - $p" "${REPO_ROOT}/.github/workflows/installers.yml")" -eq 2 ] || {
      echo "path filter $p not in both push and pull_request"; return 1
    }
  done
}
