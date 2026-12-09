package buildinfo

import (
	"regexp"
	"testing"
)

// stamp sets the three ldflags variables for one test and restores them after.
func stamp(t *testing.T, version, commit, date string) {
	t.Helper()
	oldV, oldC, oldD := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = oldV, oldC, oldD })
	Version, Commit, Date = version, commit, date
}

// Edge: an unstamped build reports the development fallbacks.
func TestDefaults_AreDevSentinels(t *testing.T) {
	if Version != "dev" || Commit != "none" || Date != "unknown" {
		t.Fatalf("unstamped defaults = (%q, %q, %q), want (dev, none, unknown)", Version, Commit, Date)
	}
}

// Happy path: Line renders the stamped values in the fixed format.
func TestLine_RendersStampedValues(t *testing.T) {
	stamp(t, "1.2.3", "abc1234", "2026-12-04T00:00:00Z")
	got := Line("arbitron")
	want := "arbitron 1.2.3 (commit abc1234, built 2026-12-04T00:00:00Z)"
	if got != want {
		t.Fatalf("Line = %q, want %q", got, want)
	}
}

// Success: the binary name is the only per-caller part, so arb and arbitron
// print the same metadata.
func TestLine_BinaryNameIsThePrefix(t *testing.T) {
	stamp(t, "0.9.0", "deadbee", "2026-01-01T00:00:00Z")
	if got, want := Line("arb"), "arb 0.9.0 (commit deadbee, built 2026-01-01T00:00:00Z)"; got != want {
		t.Fatalf("Line(arb) = %q, want %q", got, want)
	}
}

// Edge: the unstamped line still matches the installer extraction pattern
// (tests/release/dist_naming.bats: sed 's/^arbitron \([^ ]*\) .*/\1/').
func TestLine_UnstampedMatchesUpgradeParsePattern(t *testing.T) {
	re := regexp.MustCompile(`^arbitron (\S+) \(commit \S+, built \S+\)$`)
	m := re.FindStringSubmatch(Line("arbitron"))
	if m == nil || m[1] != "dev" {
		t.Fatalf("Line(arbitron) = %q; want the dev sentinel in the parseable format", Line("arbitron"))
	}
}
