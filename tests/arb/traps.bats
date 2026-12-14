#!/usr/bin/env bats

# A script with cleanup on EXIT must also stop on HUP, INT and TERM. In sh, a
# trap that only cleans up on a signal returns to the script, which then runs
# on without its working files (an ARB node's timeout signals the script).

ROOT="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"

scripts() { find "$ROOT/scripts/arb" -name '*.sh' -type f | sort; }

@test "traps: no trap on a signal only cleans up; every signal trap exits" {
  bad=""
  for f in $(scripts); do
    while IFS= read -r l; do
      case "$l" in *HUP*|*INT*|*TERM*) ;; *) continue ;; esac
      case "$l" in "trap 'exit 1' HUP INT TERM") ;; *) bad="$bad $f:$l" ;; esac
    done < <(grep -E "^[[:space:]]*trap " "$f")
  done
  [ -z "$bad" ] || { echo "signal traps that do not exit:$bad"; false; }
}

@test "traps: every script with an EXIT cleanup also exits on HUP, INT and TERM" {
  bad=""
  for f in $(scripts); do
    grep -qE "^[[:space:]]*trap .* EXIT\$" "$f" || continue
    grep -qxE "[[:space:]]*trap 'exit 1' HUP INT TERM" "$f" || bad="$bad $f"
  done
  [ -z "$bad" ] || { echo "no signal trap:$bad"; false; }
}
