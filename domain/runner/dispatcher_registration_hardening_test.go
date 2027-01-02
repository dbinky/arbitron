package runner_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type setWaitFailLedger struct {
	*memPool
	err error
}

func (l *setWaitFailLedger) SetWait(context.Context, uuid.UUID, *runner.WaitReason) error {
	return l.err
}

func TestDispatcherReleaseRegistrationWaitsHardening(t *testing.T) {
	t.Run("nil receiver and zero-value dispatcher ignore release", func(t *testing.T) {
		var nilDispatcher *runner.StepDispatcher
		assert.NotPanics(t, func() { nilDispatcher.ReleaseRegistrationWaits() })

		zero := &runner.StepDispatcher{}
		assert.NotPanics(t, func() { zero.ReleaseRegistrationWaits() })
	})

	t.Run("release preserves a cancellation already observed at the gate entry", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 30 * time.Second })

		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		cancel()
		f.d.ReleaseRegistrationWaits()

		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
			assert.NotErrorIs(t, err, engine.ErrRegistrationWaitReleased)
		case <-time.After(2 * time.Second):
			t.Fatal("pre-canceled dispatch did not return")
		}
		job := f.pool.jobFor(run)
		assert.Equal(t, runner.JobFailed, job.State, "the existing cancellation path still abandons the intent")
		assert.Len(t, f.pool.abandoned, 1)
		assert.Empty(t, f.pool.attemptsOf(job.ID))
		assert.Empty(t, r.callList())
	})

	t.Run("release does not override an observed in-wait cancellation", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 30 * time.Second })

		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		wait := waitForRegistrationWait(t, f.dispatchFixture, run)
		assert.Contains(t, wait.Detail, "registration")

		cancel()
		f.d.ReleaseRegistrationWaits()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
			assert.NotErrorIs(t, err, engine.ErrRegistrationWaitReleased)
		case <-time.After(2 * time.Second):
			t.Fatal("cancelled waiter did not return after release")
		}
		job := f.pool.jobFor(run)
		assert.Equal(t, runner.JobFailed, job.State)
		assert.Len(t, f.pool.abandoned, 1)
		assert.Empty(t, f.pool.attemptsOf(job.ID))
		assert.Empty(t, r.callList())
	})

	t.Run("close alone does not release and concurrent release is idempotent", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 30 * time.Second })

		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		waitForRegistrationWait(t, f.dispatchFixture, run)

		f.d.Close()
		select {
		case err := <-done:
			t.Fatalf("Close alone released the registration wait: %v", err)
		case <-time.After(120 * time.Millisecond):
		}
		job := f.pool.jobFor(run)
		assert.Equal(t, runner.JobQueued, job.State)
		require.NotNil(t, job.Wait)
		assert.Contains(t, job.Wait.Detail, "registration")
		assert.Empty(t, f.pool.abandoned)
		assert.NoError(t, ctx.Err())

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f.d.ReleaseRegistrationWaits()
			}()
		}
		wg.Wait()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent release did not wake the waiter")
		}
		assert.Equal(t, runner.JobQueued, f.pool.jobFor(run).State)
		assert.Empty(t, f.pool.abandoned)
		assert.Empty(t, r.callList())
	})

	t.Run("release leaves an ordinary capacity wait untouched", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationReady)
		src := anthropicSub(runner.BuiltInRunnerID)
		src.Health = runner.SourceHealth{Auth: runner.AuthOK, Capacity: runner.CapacityExhausted}
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{src},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r})

		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		require.Eventually(t, func() bool {
			j := f.pool.jobFor(run)
			return j.Wait != nil && j.Wait.Kind == runner.WaitCapacity && !strings.Contains(j.Wait.Detail, "registration")
		}, 2*time.Second, 5*time.Millisecond, "the ready boot must enter the ordinary capacity wait")

		f.d.ReleaseRegistrationWaits()
		select {
		case err := <-done:
			t.Fatalf("release ended an ordinary capacity wait: %v", err)
		case <-time.After(120 * time.Millisecond):
		}
		assert.Empty(t, r.callList())
		assert.Empty(t, f.pool.abandoned)
		assert.Equal(t, runner.JobQueued, f.pool.jobFor(run).State)
		st, ok := rwRegStatus(f.bus, run)
		require.True(t, ok)
		assert.Equal(t, instance.ExecWaitingCapacity, st)

		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("cancel did not end the capacity wait")
		}
		assert.Len(t, f.pool.abandoned, 1)
	})

	t.Run("wait persistence failure abandons instead of returning release", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		waitErr := errors.New("wait store unavailable")
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) {
				d.DefaultTimeout = 30 * time.Second
				d.Ledger = &setWaitFailLedger{memPool: d.Ledger.(*memPool), err: waitErr}
			})

		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		select {
		case err := <-done:
			require.ErrorIs(t, err, waitErr)
			assert.NotErrorIs(t, err, engine.ErrRegistrationWaitReleased)
			assert.Contains(t, err.Error(), "record wait")
		case <-time.After(2 * time.Second):
			t.Fatal("wait persistence failure did not return")
		}
		job := f.pool.jobFor(run)
		assert.Equal(t, runner.JobFailed, job.State, "a failed wait write abandons the queued intent")
		assert.Len(t, f.pool.abandoned, 1)
		assert.Empty(t, f.pool.attemptsOf(job.ID))
		assert.Empty(t, r.callList())
	})

	t.Run("release before entry skips wait persistence dependency", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		waitErr := errors.New("wait store unavailable")
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) {
				d.DefaultTimeout = 30 * time.Second
				d.Ledger = &setWaitFailLedger{memPool: d.Ledger.(*memPool), err: waitErr}
			})

		f.d.ReleaseRegistrationWaits()
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)
			assert.NotErrorIs(t, err, waitErr)
		case <-time.After(2 * time.Second):
			t.Fatal("pre-released dispatch did not return")
		}
		job := f.pool.jobFor(run)
		assert.Equal(t, runner.JobQueued, job.State)
		assert.Nil(t, job.Wait, "the pre-entry release never writes a wait detail")
		assert.Empty(t, f.pool.abandoned)
		assert.Empty(t, f.pool.attemptsOf(job.ID))
		assert.Empty(t, r.callList())
	})
}
