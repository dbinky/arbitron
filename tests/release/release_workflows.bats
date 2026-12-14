#!/usr/bin/env bats
#
# Phase 4 task 6: the release and dev-build workflows ship the arb CLI beside the
# server. Static checks pin the exact lines release.yml/build.yml/installers.yml
# must carry; one executable check runs the real build.yml build step and binds
# its output to the file set deploy/dev/arbdev.sh pull accepts.

REPO_ROOT="${BATS_TEST_DIRNAME}/../.."
RELEASE_YML="${REPO_ROOT}/.github/workflows/release.yml"
BUILD_YML="${REPO_ROOT}/.github/workflows/build.yml"
INSTALLERS_YML="${REPO_ROOT}/.github/workflows/installers.yml"
ARBDEV="${REPO_ROOT}/deploy/dev/arbdev.sh"

# expect_line <file>: every stdin line must appear as a WHOLE line of <file>.
expect_line() {
  local file="$1" line missing=0
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    grep -qxF -- "$line" "$file" || { echo "missing in ${file#"$REPO_ROOT"/}: [$line]"; missing=1; }
  done
  return "$missing"
}

# _files_block: the entries of the upload step's `files: |` block in release.yml.
_files_block() {
  awk '
    $0 == "          files: |" { inside = 1; next }
    inside && /^            [^ ]/ { sub(/^            /, ""); print; next }
    inside { exit }
  ' "$RELEASE_YML"
}

# _build_script: the run: block of build.yml's build step, dedented.
_build_script() {
  awk '
    $0 == "      - name: Build the server and CLI binaries, samples and canary set" { step = 1; next }
    step && $0 == "        run: |" { body = 1; next }
    body && /^      - name:/ { exit }
    body { sub(/^          /, ""); print }
  ' "$BUILD_YML"
}

@test "release.yml uploads exactly arbitron_*, arbitron-runner_*, arb_* and the signature set" {
  run _files_block
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '%s\n' 'dist/arbitron_*' 'dist/arbitron-runner_*' 'dist/arb_*' 'dist/SHA256SUMS' 'dist/SHA256SUMS.sig' 'dist/SHA256SUMS.pem')" ] || {
    echo "files block was:"; echo "$output"; return 1
  }
}

@test "release.yml self-verify counts both binary families before checking signatures" {
  expect_line "$RELEASE_YML" <<'EOF'
          test "$(wc -l < SHA256SUMS)" -eq 11
          test "$(grep -cE '  arbitron_[^ ]+_(darwin|linux)_(amd64|arm64)$' SHA256SUMS)" -eq 4
          test "$(grep -cE '  arb_[^ ]+_(darwin|linux)_(amd64|arm64)$' SHA256SUMS)" -eq 4
          test "$(grep -cE '  arbitron-runner_[^ ]+_darwin_(amd64|arm64)$' SHA256SUMS)" -eq 2
EOF
  # Both the build job and verify-release carry the count checks.
  [ "$(grep -cxF '          test "$(wc -l < SHA256SUMS)" -eq 11' "$RELEASE_YML")" -eq 2 ]
}

@test "verify-release downloads, checks and runs the published arb" {
  expect_line "$RELEASE_YML" <<'EOF'
            --pattern 'arbitron_*_linux_amd64' \
            --pattern 'arb_*_linux_amd64'
          grep -E '  arbitron_[^ ]+_linux_amd64$' SHA256SUMS | sha256sum -c -
          grep -E '  arb_[^ ]+_linux_amd64$' SHA256SUMS | sha256sum -c -
          arb_bin="$(ls arb_*_linux_amd64)"
          chmod +x "$arb_bin"
          "./$arb_bin" commands --json > /dev/null
EOF
  # The unanchored pre-arb grep is gone.
  ! grep -qF "grep 'arbitron_.*_linux_amd64\$' SHA256SUMS" "$RELEASE_YML" || false
  # arb runs only after cosign verified SHA256SUMS.
  cosign_line="$(grep -nF 'release.yml@refs/tags/v.*' "$RELEASE_YML" | cut -d: -f1)"
  run_line="$(grep -nF '"./$arb_bin" commands --json > /dev/null' "$RELEASE_YML" | cut -d: -f1)"
  [ "$run_line" -gt "$cosign_line" ]
}

@test "build.yml builds arb with the buildinfo ldflags and checksums five files" {
  expect_line "$BUILD_YML" <<'EOF'
      - name: Build the server and CLI binaries, samples and canary set
          pkg=github.com/arbitron/arbitron/adapter/buildinfo
          ldflags="-s -w -buildid= -X $pkg.Version=main-${GITHUB_SHA:0:12} -X $pkg.Commit=$GITHUB_SHA -X $pkg.Date=$date"
          CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$ldflags" -o "$out/arbitron" ./cmd/arbitron
          CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$ldflags" -o "$out/arb" ./cmd/arb
          (cd "$out" && sha256sum arbitron arb samples.tar.gz canary.tar.gz BUILD.json > SHA256SUMS && cat SHA256SUMS)
          test "$(wc -l < "$out/SHA256SUMS")" -eq 5
EOF
  ! grep -qF 'main.version' "$BUILD_YML" || false
}

@test "build.yml step builds the six-file artifact that arbdev.sh accepts" {
  command -v go >/dev/null || { echo "go is required"; return 1; }
  command -v jq >/dev/null || { echo "jq is required"; return 1; }
  command -v sha256sum >/dev/null || skip "build.yml runs on ubuntu; GNU sha256sum is not on this host"
  script="$(_build_script)"
  [ -n "$script" ] || { echo "build step not found in build.yml"; return 1; }
  cd "$REPO_ROOT" || return 1
  sha="$(git rev-parse HEAD)"
  run env RUNNER_TEMP="$BATS_TEST_TMPDIR" GITHUB_SHA="$sha" GITHUB_RUN_ID=101 GITHUB_RUN_ATTEMPT=1 bash -c "$script"
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  out="$BATS_TEST_TMPDIR/artifact"
  names="$(ls "$out" | LC_ALL=C sort | tr '\n' ' ')"
  [ "$names" = "BUILD.json SHA256SUMS arb arbitron canary.tar.gz samples.tar.gz " ] || { echo "file set: $names"; return 1; }
  # Producer == consumer: the set equals arbdev.sh's ART_FILES.
  art_files="$(sed -n 's/^ART_FILES="\(.*\)"$/\1/p' "$ARBDEV")"
  [ "$names" = "$art_files " ] || { echo "arbdev.sh ART_FILES='$art_files' but build.yml produced '$names'"; return 1; }
  [ "$(wc -l < "$out/SHA256SUMS")" -eq 5 ]
  [ -z "$(cut -c67- "$out/SHA256SUMS" | LC_ALL=C sort | uniq -d)" ]
  (cd "$out" && sha256sum --quiet --strict -c SHA256SUMS)
  jq -e --arg sha "$sha" '.sha == $sha and .run_id == 101 and .run_attempt == 1' "$out/BUILD.json" >/dev/null
  if [ "$(go env GOOS)/$(go env GOARCH)" = linux/amd64 ]; then
    "$out/arb" commands --json | jq -e 'length > 0' >/dev/null
    cfg="$BATS_TEST_TMPDIR/xdg"; mkdir -p "$cfg"
    run sh -c 'env -i PATH="$PATH" HOME="$2" XDG_CONFIG_HOME="$2" ARB_SERVER=http://127.0.0.1:1 "$1" version 2>/dev/null' _ "$out/arb" "$cfg"
    [ "$status" -eq 6 ]
    [[ "$output" == *"main-${sha:0:12}"* ]] || { echo "arb not stamped: $output"; return 1; }
  fi
}

@test "installers.yml reruns the release tests when the CLI or a workflow changes" {
  for p in "'cmd/arb/**'" "'adapter/arbcli/**'" "'adapter/restclient/**'" "'adapter/buildinfo/**'" \
           "'adapter/apidto/**'" "'adapter/apiparity/**'" "'.github/workflows/release.yml'" \
           "'.github/workflows/build.yml'" "'deploy/dev/arbdev.sh'"; do
    [ "$(grep -cxF "      - $p" "$INSTALLERS_YML")" -eq 2 ] || { echo "path filter $p not in both push and pull_request"; return 1; }
  done
  expect_line "$INSTALLERS_YML" <<'EOF'
          sudo apt-get install -y bats jq
EOF
}
