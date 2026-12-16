package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityFixtures_PopulatedRecordAndLibraryWindows(t *testing.T) {
	pinParityWorldEnv(t)
	w := bootParityWorld(t)
	for _, tool := range []string{"trace_get", "variables_history", "trace_interventions", "workflow_list_files"} {
		for _, label := range []string{"populated-window", "past-end-window"} {
			t.Run(tool+"/"+label, func(t *testing.T) {
				c := parityFixtureNamed(t, tool+"/"+label)
				require.False(t, c.Mutates)
				in, cp := runParityCase(t, c, w, w)
				require.Empty(t, validateParityExpected(c, in, cp))
				require.NotNil(t, in.Check, "window fixture must assert ordered values from both surfaces")
				in.Check(t, cp)
			})
		}
	}
}
