package lunaroute_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPiControlsVersionVerdict(t *testing.T) {
	for _, tc := range []struct {
		name        string
		installed   string
		releaseGate bool
		want        string
	}{
		{"the reviewed version runs", piControlsVersion, false, "run"},
		{"the reviewed version runs under the release gate", piControlsVersion, true, "run"},
		{"another installed version skips outside the release gate", "1.7.0", false, "skip"},
		{"another installed version fails the release gate", "1.7.0", true, "fail"},
		{"an unreadable version skips outside the release gate", "", false, "skip"},
		{"an unreadable version fails the release gate", "", true, "fail"},
		{"surrounding whitespace is not a different version", " " + piControlsVersion + "\n", false, "run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, piControlsVersionVerdict(tc.installed, tc.releaseGate))
		})
	}
}
