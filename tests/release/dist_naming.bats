#!/usr/bin/env bats
#
# Release artifact naming, SHA256SUMS self-consistency, determinism and version
# round-trip for `make dist`: four arbitron_* server binaries, four arb_* CLI
# binaries, two darwin arbitron-runner_* binaries and the samples tarball, all in
# one basename-only SHA256SUMS.
#
# Runs on macOS (shasum) and Linux (sha256sum) — the checksum tool is detected.

REPO_ROOT="${BATS_TEST_DIRNAME}/../.."
TEST_VERSION="0.0.0-test"
PLATFORMS="darwin_amd64 darwin_arm64 linux_amd64 linux_arm64"

# sha_check <SHA256SUMS-file-in-cwd> : verify all checksums, tool-agnostic.
sha_check() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c "$1"
  else
    shasum -a 256 -c "$1"
  fi
}

setup() {
  cd "$REPO_ROOT" || return 1
  make dist VERSION="$TEST_VERSION" >/dev/null 2>&1
}

teardown() {
  cd "$REPO_ROOT" || return 1
  make clean-dist >/dev/null 2>&1 || true
}

@test "dist produces exactly the 8 server and CLI binaries, the 2 darwin runner binaries and SHA256SUMS" {
  for arch in amd64 arm64; do
    name="arbitron-runner_${TEST_VERSION}_darwin_${arch}"
    [ -f "${REPO_ROOT}/dist/${name}" ] || { echo "missing artifact: ${name}"; return 1; }
  done
  for p in $PLATFORMS; do
    for family in arbitron arb; do
      name="${family}_${TEST_VERSION}_${p}"
      [ -f "${REPO_ROOT}/dist/${name}" ] || { echo "missing artifact: ${name}"; return 1; }
    done
  done
  [ -f "${REPO_ROOT}/dist/SHA256SUMS" ]
  # Nothing else: 10 binaries + samples tarball + SHA256SUMS.
  [ "$(ls "${REPO_ROOT}/dist" | wc -l | tr -d ' ')" -eq 12 ]
}

@test "dist ships no Windows artifacts (support removed before v0.1.0)" {
  run sh -c 'ls "$1"/dist | grep -E "windows|\.exe$"' _ "${REPO_ROOT}"
  [ "$status" -ne 0 ]
}

@test "dist ships no Linux runner (remote runners are macOS-only)" {
  run sh -c 'ls "$1"/dist | grep -E "^arbitron-runner_.*_linux_"' _ "${REPO_ROOT}"
  [ "$status" -ne 0 ]
}

@test "SHA256SUMS has 11 well-formed basename-only lines, each artifact exactly once" {
  sums="${REPO_ROOT}/dist/SHA256SUMS"
  [ "$(wc -l < "$sums" | tr -d ' ')" -eq 11 ]
  while IFS= read -r line; do
    [[ "$line" =~ ^[0-9a-f]{64}\ \ (arbitron_${TEST_VERSION}_[a-z0-9]+_[a-z0-9]+|arb_${TEST_VERSION}_[a-z0-9]+_[a-z0-9]+|arbitron-runner_${TEST_VERSION}_darwin_[a-z0-9]+|arbitron_samples_${TEST_VERSION}\.tar\.gz)$ ]] || {
      echo "malformed or path-prefixed line: $line"; return 1
    }
  done < "$sums"
  [ "$(grep -cE "  arbitron_${TEST_VERSION}_(darwin|linux)_(amd64|arm64)\$" "$sums")" -eq 4 ]
  [ "$(grep -cE "  arb_${TEST_VERSION}_(darwin|linux)_(amd64|arm64)\$" "$sums")" -eq 4 ]
  [ "$(grep -cE "  arbitron-runner_${TEST_VERSION}_darwin_(amd64|arm64)\$" "$sums")" -eq 2 ]
  [ "$(grep -c "  arbitron_samples_${TEST_VERSION}\.tar\.gz$" "$sums")" -eq 1 ]
  # No name appears twice (a double-matching glob would repeat a line).
  [ -z "$(cut -c67- "$sums" | LC_ALL=C sort | uniq -d)" ]
  # Every file in dist except SHA256SUMS is listed.
  for f in "${REPO_ROOT}"/dist/*; do
    b="$(basename "$f")"
    [ "$b" = SHA256SUMS ] && continue
    grep -qE "  ${b//./\\.}\$" "$sums" || { echo "not checksummed: $b"; return 1; }
  done
}

@test "the release upload globs partition dist with no double match" {
  # release.yml uploads dist/arbitron_*, dist/arbitron-runner_* and dist/arb_*
  # (plus the SHA256SUMS set).
  cd "${REPO_ROOT}/dist" || return 1
  for f in *; do
    case "$f" in SHA256SUMS|SHA256SUMS.sig|SHA256SUMS.pem) continue ;; esac
    n=0
    case "$f" in arbitron_*) n=$((n + 1)) ;; esac
    case "$f" in arbitron-runner_*) n=$((n + 1)) ;; esac
    case "$f" in arb_*) n=$((n + 1)) ;; esac
    [ "$n" -eq 1 ] || { echo "$f matched $n upload globs"; return 1; }
  done
}

@test "the host-native darwin runner artifact reports the stamped version" {
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  if [ "$hostos" != "darwin" ]; then skip "runner artifacts are darwin-only"; fi
  bin="${REPO_ROOT}/dist/arbitron-runner_${TEST_VERSION}_darwin_${hostarch}"
  [ -x "$bin" ]
  run "$bin" version
  [ "$status" -eq 0 ]
  [[ "$output" == "arbitron-runner ${TEST_VERSION} "* ]]
}

@test "samples tarball ships the _lib library folder" {
  run tar -tzf "${REPO_ROOT}/dist/arbitron_samples_${TEST_VERSION}.tar.gz"
  [ "$status" -eq 0 ]
  echo "$output" | grep -qx './_lib/README.md'
}

@test "checksums verify from inside dist/" {
  cd "${REPO_ROOT}/dist" || return 1
  run sha_check SHA256SUMS
  [ "$status" -eq 0 ]
}

@test "host-native artifact reports the stamped version" {
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  bin="${REPO_ROOT}/dist/arbitron_${TEST_VERSION}_${hostos}_${hostarch}"
  [ -x "$bin" ]
  run "$bin" version
  [ "$status" -eq 0 ]
  [[ "$output" == *"${TEST_VERSION}"* ]]
}

@test "host-native arb reports the stamped version and commit" {
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  bin="${REPO_ROOT}/dist/arb_${TEST_VERSION}_${hostos}_${hostarch}"
  [ -x "$bin" ] || { echo "arb not built: $bin"; return 1; }
  commit="$(git -C "$REPO_ROOT" rev-parse --short HEAD)"
  # A closed loopback port: arb version prints its own build metadata on stdout
  # and exits 6 (unreachable). No config file or token is read from the host.
  cfg="${BATS_TEST_TMPDIR}/xdg"; mkdir -p "$cfg"
  run sh -c 'env -i PATH="$PATH" HOME="$2" XDG_CONFIG_HOME="$2" ARB_SERVER=http://127.0.0.1:1 "$1" version 2>/dev/null' _ "$bin" "$cfg"
  [ "$status" -eq 6 ] || { echo "status=$status output=$output"; return 1; }
  [[ "$output" == *"${TEST_VERSION}"* ]] || { echo "no stamped version in: $output"; return 1; }
  [[ "$output" == *"${commit}"* ]] || { echo "no stamped commit in: $output"; return 1; }
  [[ "$output" != *'"dev"'* ]]
}

@test "arbitron version output format is parseable with the documented extraction pattern (cross-seam)" {
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  bin="${REPO_ROOT}/dist/arbitron_${TEST_VERSION}_${hostos}_${hostarch}"
  [ -x "$bin" ] || { echo "binary not found: $bin"; return 1; }
  out="$("$bin" version)"
  extracted="$(printf '%s' "$out" | sed 's/^arbitron \([^ ]*\) .*/\1/')"
  [ -n "$extracted" ] || { echo "sed pattern returned empty; output was: $out"; return 1; }
  [ "$extracted" = "$TEST_VERSION" ] || {
    echo "extracted='$extracted' expected='$TEST_VERSION'; output was: $out"
    return 1
  }
}

@test "arbitron version dev sentinel is non-empty and parseable (graceful degradation)" {
  tmpdir="${BATS_TEST_TMPDIR}/dev-binary"
  mkdir -p "$tmpdir"
  tmpbin="$tmpdir/arbitron"
  cd "$REPO_ROOT" || return 1
  CGO_ENABLED=0 go build -o "$tmpbin" ./cmd/arbitron >/dev/null 2>&1
  [ -x "$tmpbin" ] || { echo "go build failed"; return 1; }
  out="$("$tmpbin" version)"
  extracted="$(printf '%s' "$out" | sed 's/^arbitron \([^ ]*\) .*/\1/')"
  [ -n "$extracted" ] || { echo "dev sentinel produced empty version token; output: $out"; return 1; }
  [ "$extracted" = "dev" ] || { echo "expected 'dev' sentinel, got '$extracted'; output: $out"; return 1; }
}

@test "two dist runs of the same commit yield byte-identical SHA256SUMS" {
  cp "${REPO_ROOT}/dist/SHA256SUMS" "${BATS_TEST_TMPDIR}/SHA256SUMS.first"
  cd "$REPO_ROOT" || return 1
  make dist VERSION="$TEST_VERSION" >/dev/null 2>&1
  run diff "${BATS_TEST_TMPDIR}/SHA256SUMS.first" "${REPO_ROOT}/dist/SHA256SUMS"
  [ "$status" -eq 0 ]
}

@test "make release without a prior make dist still produces all artifacts" {
  cd "$REPO_ROOT" || return 1
  make clean-dist >/dev/null 2>&1 || true
  make release VERSION="$TEST_VERSION" >/dev/null 2>&1
  [ -f "${REPO_ROOT}/dist/SHA256SUMS" ]
  for name in \
    "arbitron_${TEST_VERSION}_darwin_amd64" \
    "arbitron_${TEST_VERSION}_linux_amd64" \
    "arb_${TEST_VERSION}_darwin_amd64" \
    "arb_${TEST_VERSION}_linux_amd64"; do
    [ -f "${REPO_ROOT}/dist/${name}" ] || { echo "missing: $name"; return 1; }
  done
}

@test "verify_download awk pattern parses the SHA256SUMS produced by make dist (cross-seam)" {
  # The EXACT awk line from install.sh verify_download:
  #   awk -v a="$name" '$2==a || $2=="*"a {print $1; exit}'
  # applied to both families of the real dist output.
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  sumsfile="${REPO_ROOT}/dist/SHA256SUMS"
  [ -f "$sumsfile" ] || { echo "SHA256SUMS not found"; return 1; }
  for family in arbitron arb; do
    artifact="${family}_${TEST_VERSION}_${hostos}_${hostarch}"
    binfile="${REPO_ROOT}/dist/${artifact}"
    [ -f "$binfile" ] || { echo "artifact not built: $artifact"; return 1; }
    extracted="$(awk -v a="$artifact" '$2==a || $2=="*"a {print $1; exit}' "$sumsfile")"
    [[ "$extracted" =~ ^[0-9a-f]{64}$ ]] || { echo "no/malformed hash for $artifact: $extracted"; return 1; }
    if command -v sha256sum >/dev/null 2>&1; then
      actual="$(sha256sum "$binfile" | awk '{print $1}')"
    else
      actual="$(shasum -a 256 "$binfile" | awk '{print $1}')"
    fi
    [ "$extracted" = "$actual" ] || { echo "hash mismatch for $artifact"; return 1; }
  done
}

@test "SHA256SUMS can be spot-checked for a single artifact of each family via grep+sha256sum" {
  # Mirrors the verify-release CI job: only the linux_amd64 pair is downloaded
  # alongside SHA256SUMS; each family is checked with an anchored grep.
  hostos="$(go env GOOS)"
  hostarch="$(go env GOARCH)"
  local tmpdir
  tmpdir="$(mktemp -d)"
  for family in arbitron arb; do
    cp "${REPO_ROOT}/dist/${family}_${TEST_VERSION}_${hostos}_${hostarch}" "${tmpdir}/"
  done
  cp "${REPO_ROOT}/dist/SHA256SUMS" "${tmpdir}/"
  cd "$tmpdir" || return 1
  for family in arbitron arb; do
    if command -v sha256sum >/dev/null 2>&1; then
      run bash -c "grep -E '  ${family}_[^ ]+_${hostos}_${hostarch}\$' SHA256SUMS | sha256sum -c -"
    else
      run bash -c "grep -E '  ${family}_[^ ]+_${hostos}_${hostarch}\$' SHA256SUMS | shasum -a 256 -c -"
    fi
    [ "$status" -eq 0 ] || { echo "$family: $output"; return 1; }
    [ "$(printf '%s\n' "$output" | grep -c ': OK$')" -eq 1 ]
  done
  rm -rf "$tmpdir"
}

# Not darwin-only: the runner reads the same build-info package the server
# stamps, so the Makefile's own ldflags must reach it on any host. A runner
# left on "dev" is refused by its server's version range.
@test "the runner reads the version the Makefile's dist ldflags stamp" {
  # A supplemental makefile, not --eval: macOS ships GNU Make 3.81.
  # shellcheck disable=SC2016 # $(DIST_LDFLAGS) is for make, not the shell
  printf 'print-dist-ldflags:\n\t@echo $(DIST_LDFLAGS)\n' > "$BATS_TEST_TMPDIR/print.mk"
  flags="$(make -s -C "$REPO_ROOT" -f Makefile -f "$BATS_TEST_TMPDIR/print.mk" print-dist-ldflags VERSION=9.8.7 COMMIT=abc1234 DATE=2026-01-02)"
  [ -n "$flags" ]
  out="$BATS_TEST_TMPDIR/arbitron-runner"
  ( cd "$REPO_ROOT" && go build -trimpath -ldflags "$flags" -o "$out" ./cmd/arbitron-runner )
  run "$out" version
  [ "$status" -eq 0 ]
  [[ "$output" == "arbitron-runner 9.8.7 (commit abc1234, built 2026-01-02)" ]] || { echo "$output"; return 1; }
}
