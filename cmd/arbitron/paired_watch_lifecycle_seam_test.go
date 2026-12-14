package main

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// paired:3 — Area 10 instance watch ↔ Area 4 instance lifecycle states.
//
// Watch → lifecycle: arb ends only on the domain's terminal vocabulary
// (instance.State.IsTerminal) and maps completed → 0, failed/cancelled → 7.
// Lifecycle → watch: paused and waiting runs stay live, so neither the first
// snapshot, the 5 s reconcile re-read nor the (subtree) server stream may end
// the watch for them. The --timeout here outlasts one production
// watchReconcileInterval so the periodic re-read of a live state is exercised.

// seamHoldManifest runs long enough to be paused, observed across one
// reconcile tick and cancelled, but no longer (shutdown waits for the tool).
const seamHoldManifest = `{
  "name": "seam-watch-hold",
  "description": "runs until paused and cancelled",
  "inputs": [],
  "nodes": [
    {"id": "hold", "type": "tool_call", "entrypoint": true,
     "config": {"command": "sh", "args": ["-c", "sleep 15; echo '{}'"]}}
  ],
  "edges": []
}`

// seamWatchTimeout spans one production reconcile tick (5 s) plus margin.
const seamWatchTimeout = "6500ms"

func TestWatchLifecycleSeam_EveryStateMapsByTheDomainVocabulary(t *testing.T) {
	ds, srv := bootWatchStack(t, nil)

	// queued is omitted: a seeded queued row would be admitted by the real
	// queue evaluator and stop being queued. Every other State constant is here.
	states := []instance.State{
		instance.StateRunning, instance.StateWaiting, instance.StatePaused,
		instance.StateCompleted, instance.StateFailed, instance.StateCancelled,
	}
	for _, subtree := range []bool{false, true} {
		for _, st := range states {
			st, subtree := st, subtree
			name := string(st)
			if subtree {
				name += "/subtree"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				id := ssSeed(t, ds, nil, st)
				args := []string{"instance", "watch", id.String(), "--timeout", seamWatchTimeout}
				if subtree {
					args = append(args, "--subtree")
				}

				stdout, stderr, code := runArb(t, srv.URL, "", nil, args...)

				if !st.IsTerminal() {
					require.Equal(t, 8, code, "a live %s run must not end the watch; stderr: %s stdout: %s", st, stderr, stdout)
					assert.Equal(t, "TIMEOUT", arbStderrCode(t, stderr))
					for _, l := range arbNDJSON(t, stdout) {
						assert.NotEqual(t, "arb.state", l["type"], "no outcome line for a live %s run", st)
					}
					return
				}
				want := 7
				if st == instance.StateCompleted {
					want = 0
				}
				require.Equal(t, want, code, "terminal %s; stderr: %s", st, stderr)
				lines := arbNDJSON(t, stdout)
				require.NotEmpty(t, lines)
				assert.Equal(t, string(st), arbFinalState(t, lines[len(lines)-1]))
			})
		}
	}
}

func TestWatchLifecycleSeam_RealPauseKeepsTheWatchUntilCancelExits7(t *testing.T) {
	ds, srv := bootWatchStack(t, map[string]string{"seam-watch-hold": seamHoldManifest})
	ctx := context.Background()
	id, _, err := ds.eng.Trigger(ctx, "seam-watch-hold", map[string]any{}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, e := ds.instanceRepo.Get(ctx, id)
		return e == nil && inst.State == instance.StateRunning
	}, 20*time.Second, 50*time.Millisecond)

	type result struct {
		stdout, stderr string
		code           int
	}
	done := make(chan result, 1)
	go func() {
		o, e, c := runArb(t, srv.URL, "", nil, "instance", "watch", id.String(), "--timeout", "60s")
		done <- result{o, e, c}
	}()
	time.Sleep(300 * time.Millisecond)

	post := func(action string) {
		resp, err := http.Post(srv.URL+"/api/v1/instances/"+id.String()+"/"+action, "application/json", nil)
		require.NoError(t, err)
		resp.Body.Close()
		require.Less(t, resp.StatusCode, 300, action)
	}
	post("pause")
	require.Eventually(t, func() bool {
		inst, e := ds.instanceRepo.Get(ctx, id)
		return e == nil && inst.State == instance.StatePaused
	}, 10*time.Second, 50*time.Millisecond)

	// The paused run must survive the pause event and one reconcile re-read.
	select {
	case r := <-done:
		t.Fatalf("watch ended on a paused run: code %d stdout %s stderr %s", r.code, r.stdout, r.stderr)
	case <-time.After(6 * time.Second):
	}

	cancelAt := time.Now()
	post("cancel")
	select {
	case r := <-done:
		t.Logf("watch ended %s after cancel", time.Since(cancelAt))
		require.Equal(t, 7, r.code, "stderr: %s", r.stderr)
		lines := arbNDJSON(t, r.stdout)
		require.NotEmpty(t, lines)
		sawPaused := false
		for _, l := range lines {
			if l["type"] == "instance.paused" {
				sawPaused = true
			}
		}
		assert.True(t, sawPaused, "the live pause event reached the watch without ending it: %v", lines)
		assert.Equal(t, "cancelled", arbFinalState(t, lines[len(lines)-1]))
		if last := lines[len(lines)-1]; last["type"] != "arb.state" {
			assert.Equal(t, engine.EventTypeInstanceCancelled, last["type"])
		}
	case <-time.After(30 * time.Second):
		t.Fatal("watch did not end after the paused run was cancelled")
	}
}
