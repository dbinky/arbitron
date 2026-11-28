package runner_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Pause only the drained event, retaining the real SQLite log underneath.
type heldDrainEventLog struct {
	runner.EventLog
	entered chan struct{}
	release chan struct{}
}

func (l heldDrainEventLog) Append(ctx context.Context, ev runner.PoolEvent) error {
	if ev.Kind == runner.EventRunnerDrained {
		close(l.entered)
		select {
		case <-l.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return l.EventLog.Append(ctx, ev)
}

func TestDrainController_ProgressWaitsForCompletionAnnouncement(t *testing.T) {
	ctx := context.Background()
	r := newDrainRig(t)
	r.online(t, "mac-1")
	r.online(t, "mac-2")
	run, a := r.homedRun(t)
	require.NoError(t, r.pool.Ledger.Complete(ctx, a.Fence, "result"))
	log := heldDrainEventLog{EventLog: r.pool.Log, entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(log.release) }) }
	defer release()
	var err error
	r.ctrl, err = runner.NewDrainController(runner.DrainDeps{
		Pulls: r.puller, Sessions: r.sessions, Leases: r.leases,
		Registry: r.pool.Registry, Ledger: r.pool.Ledger, Requirements: r.pool.Ledger,
		Checkpoints: r.cps, Telemetry: r.hub, Homes: r.homes, Store: r.store,
		Events:   runner.NewEventRecorder(log, r.pool.Bus, 1000, r.pool.Clock.Now),
		Notifier: r.pool.Notifier, Clock: r.pool.Clock.Now,
	})
	require.NoError(t, err)
	r.startDrain(t, "mac-1")
	type result struct {
		progress runner.DrainProgress
		err      error
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		p, err := r.ctrl.Step(ctx, "mac-1")
		done <- result{p, err}
	}()
	defer func() {
		release()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("drain pass did not stop after releasing event persistence")
		}
	}()
	select {
	case <-log.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("drain never reached the completion announcement")
	}
	home, err := r.repo.GetHome(ctx, run)
	require.NoError(t, err)
	require.Equal(t, runner.RunnerID("mac-2"), home.RunnerID)
	require.Len(t, r.puller.pulls(), 1)
	assert.Empty(t, r.pool.EventsOf(t, runner.EventRunnerDrained))

	// Progress must remain readable while the pass is finishing, but must
	// not expose completion before its announcement reaches the real log.
	read := make(chan result, 1)
	go func() {
		p, err := r.ctrl.Progress(ctx, "mac-1")
		read <- result{p, err}
	}()
	select {
	case got := <-read:
		require.NoError(t, got.err)
		assert.Zero(t, got.progress.HomedWorkspaces)
		assert.False(t, got.progress.Complete, "completion must not precede runner.drained")
	case <-time.After(5 * time.Second):
		t.Fatal("progress blocked behind the in-flight drain pass")
	}
	release()
	got := <-done
	require.NoError(t, got.err)
	assert.True(t, got.progress.Complete)
	require.Len(t, r.pool.EventsOf(t, runner.EventRunnerDrained), 1)
	p, err := r.ctrl.Progress(ctx, "mac-1")
	require.NoError(t, err)
	assert.True(t, p.Complete)
}
