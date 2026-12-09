package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// paired:3 / G-40 — lifecycle → watch ordering. instance.completed is the
// watch's success signal (instance_watch.go:runOutcome exits 0 on it without
// re-reading the snapshot), so the engine may publish it only after the
// completed state is durable. Here the completion write is refused by a
// SQLite trigger: the run's canonical state stays running, so neither the
// plain nor the --subtree watch may report success.
func TestWatchLifecycleSeam_FailedCompletionWriteNeverReportsSuccess(t *testing.T) {
	for _, subtree := range []bool{false, true} {
		name := "plain"
		if subtree {
			name = "subtree"
		}
		t.Run(name, func(t *testing.T) {
			ds, srv := bootWatchStack(t, map[string]string{"arb-watch-ok": arbWatchOKManifest})
			_, err := ds.db.Exec(`CREATE TRIGGER test_refuse_completed BEFORE UPDATE OF state ON instances
WHEN NEW.state = 'completed' BEGIN SELECT RAISE(FAIL, 'injected completion write failure'); END`)
			require.NoError(t, err)
			id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-ok", map[string]any{}, "normal")
			require.NoError(t, err)

			args := []string{"instance", "watch", id.String(), "--timeout", "6s"}
			if subtree {
				args = append(args, "--subtree")
			}
			stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)

			lines := arbNDJSON(t, stdout)
			reachedEnd := false
			for _, l := range lines {
				assert.NotEqual(t, engine.EventTypeInstanceCompleted, l["type"],
					"success must not be announced for a completion that was not stored")
				if l["type"] == engine.EventTypeNodeCompleted {
					if d, ok := l["data"].(map[string]any); ok && d["nodeId"] == "done" {
						reachedEnd = true
					}
				}
			}
			require.True(t, reachedEnd, "the run must reach its completion write within the watch; stdout: %s", stdout)
			require.Equal(t, 8, code, "a run whose completion was not stored is still live; stderr: %s", stderr)
			assert.Equal(t, "TIMEOUT", arbStderrCode(t, stderr))

			saved, err := ds.instanceRepo.Get(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, instance.StateRunning, saved.State)
		})
	}
}
