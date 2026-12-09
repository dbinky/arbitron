package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// G-41 — the failure sibling of G-40. instance.failed is the watch's terminal
// failure signal, so the engine may publish it only after the failed state is
// durable. Here the failed write is refused by a SQLite trigger: the run's
// canonical state stays running, so neither the plain nor the --subtree watch
// may report a terminal failure.
func TestWatchLifecycleSeam_FailedFailureWriteNeverReportsFailure(t *testing.T) {
	for _, subtree := range []bool{false, true} {
		name := "plain"
		if subtree {
			name = "subtree"
		}
		t.Run(name, func(t *testing.T) {
			ds, srv := bootWatchStack(t, map[string]string{"arb-watch-fail": arbWatchFailManifest})
			_, err := ds.db.Exec(`CREATE TRIGGER test_refuse_failed BEFORE UPDATE OF state ON instances
WHEN NEW.state = 'failed' BEGIN SELECT RAISE(FAIL, 'injected failed write failure'); END`)
			require.NoError(t, err)
			id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-fail", map[string]any{}, "normal")
			require.NoError(t, err)

			args := []string{"instance", "watch", id.String(), "--timeout", "6s"}
			if subtree {
				args = append(args, "--subtree")
			}
			stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)

			lines := arbNDJSON(t, stdout)
			reachedFailure := false
			for _, l := range lines {
				assert.NotEqual(t, engine.EventTypeInstanceFailed, l["type"],
					"a terminal failure must not be announced for a failed write that was not stored")
				if l["type"] == engine.EventTypeNodeFailed {
					if d, ok := l["data"].(map[string]any); ok && d["nodeId"] == "boom" {
						reachedFailure = true
					}
				}
			}
			require.True(t, reachedFailure, "the run must reach its failed write within the watch; stdout: %s", stdout)
			require.Equal(t, 8, code, "a run whose failure was not stored is still live; stderr: %s", stderr)
			assert.Equal(t, "TIMEOUT", arbStderrCode(t, stderr))

			saved, err := ds.instanceRepo.Get(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, instance.StateRunning, saved.State)
		})
	}
}
