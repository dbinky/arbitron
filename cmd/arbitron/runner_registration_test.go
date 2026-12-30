package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runner"
)

func TestRunnerRegistrationCoordinator_StatusSanitizationAndRetryEdges(t *testing.T) {
	assert.Panics(t, func() { newRunnerRegistration(nil, nil) })

	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	notifier := runner.NewPoolNotifier()
	wake, stop := notifier.Subscribe()
	defer stop()

	var syncErr error
	reg := newRunnerRegistrationWithClock(func(context.Context) error { return syncErr }, nil, clock)
	reg.setNotifier(notifier)

	status := reg.Status()
	assert.Equal(t, runner.RegistrationPending, status.State)
	assert.Equal(t, now, status.Since)

	// An unclassified dependency error is preserved for the caller but never
	// exposed in status, and a failure does not wake placement waiters.
	syncErr = errors.New("external dependency marker")
	err := reg.resync(context.Background())
	require.ErrorContains(t, err, "external dependency marker")
	status = reg.Status()
	assert.Equal(t, runner.RegistrationFailing, status.State)
	assert.Equal(t, "runner registration failed", status.LastError)
	assert.Equal(t, now, status.Since)
	select {
	case <-wake:
		t.Fatal("a failed Sync must not notify placement waiters")
	default:
	}

	// Repeated failures keep the state-entry timestamp and extract a wrapped
	// stage-specific safe message.
	now = now.Add(time.Minute)
	underlying := errors.New("saved connection marker")
	syncErr = fmt.Errorf("outer: %w", newRegistrationSyncError("could not list saved connections", underlying))
	err = reg.resync(context.Background())
	require.ErrorIs(t, err, underlying)
	status = reg.Status()
	assert.Equal(t, runner.RegistrationFailing, status.State)
	assert.Equal(t, "could not list saved connections", status.LastError)
	assert.Equal(t, now.Add(-time.Minute), status.Since)
	assert.NotContains(t, status.LastError, "marker")

	// First success publishes ready before closing the one-way signal and wakes
	// waiters.
	now = now.Add(time.Minute)
	syncErr = nil
	require.NoError(t, reg.resync(context.Background()))
	status = reg.Status()
	assert.Equal(t, runner.RegistrationStatus{State: runner.RegistrationReady, Since: now}, status)
	select {
	case <-reg.FirstSuccess():
	default:
		t.Fatal("first success did not close the one-way signal")
	}
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("successful Sync did not notify placement waiters")
	}

	// Repeated success keeps the ready timestamp and notifies again.
	now = now.Add(time.Minute)
	require.NoError(t, reg.resync(context.Background()))
	status = reg.Status()
	assert.Equal(t, runner.RegistrationStatus{State: runner.RegistrationReady, Since: now.Add(-time.Minute)}, status)
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("later successful Sync did not notify placement waiters")
	}

	// A later refresh failure changes only status; the first-success signal
	// remains closed and no failure notification fires.
	now = now.Add(time.Minute)
	syncErr = errors.New("refresh marker")
	require.Error(t, reg.resync(context.Background()))
	status = reg.Status()
	assert.Equal(t, runner.RegistrationStatus{State: runner.RegistrationFailing, LastError: "runner registration failed", Since: now}, status)
	select {
	case <-reg.FirstSuccess():
	default:
		t.Fatal("first-success signal must remain closed after a later refresh failure")
	}
	select {
	case <-wake:
		t.Fatal("a post-success refresh failure must not notify as success")
	default:
	}

	// A successful retry restores ready and notifies again.
	now = now.Add(time.Minute)
	syncErr = nil
	require.NoError(t, reg.resync(context.Background()))
	status = reg.Status()
	assert.Equal(t, runner.RegistrationStatus{State: runner.RegistrationReady, Since: now}, status)
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("successful retry did not notify placement waiters")
	}
}

func TestRunnerRegistrationCoordinator_DefersBeforeAdmissionAndSerializesAfter(t *testing.T) {
	admission := newReadinessState()
	var mu sync.Mutex
	calls, active, maxActive := 0, 0, 0
	started := make(chan int, 2)
	release := make(chan struct{})
	reg := newRunnerRegistration(func(context.Context) error {
		mu.Lock()
		calls++
		n := calls
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		started <- n
		<-release
		mu.Lock()
		active--
		mu.Unlock()
		return nil
	}, admission)

	require.NoError(t, reg.resync(context.Background()))
	assert.Zero(t, calls, "the pre-admission write callback performs no Sync")
	assert.Equal(t, runner.RegistrationPending, reg.Status().State)

	admission.Signal()
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- reg.resync(context.Background())
		}()
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the admitted resync never started")
	}
	select {
	case n := <-started:
		t.Fatalf("a second Sync started before the first completed: %d", n)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, calls, "both admitted writes run their resync")
	assert.Equal(t, 1, maxActive, "Sync attempts are serialized")
}
