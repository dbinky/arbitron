package runner_test

import (
	"context"
	"errors"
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

// streamAdoptHub is the fence-checking Hub port for the adopted live stream.
type streamAdoptHub struct {
	mu      sync.Mutex
	fence   runner.Fence
	calls   []runner.Fence
	stream  <-chan engine.ChatChunk
	checked chan struct{}
}

func (h *streamAdoptHub) Adopt(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error) {
	h.mu.Lock()
	h.calls = append(h.calls, a.Fence)
	h.mu.Unlock()
	if a.Fence != h.fence || a.Job.Fence() != h.fence || job.Op != runner.OpStream {
		return runner.StepOutput{}, errors.New("adoption fence mismatch")
	}
	if h.checked != nil {
		select {
		case h.checked <- struct{}{}:
		default:
		}
	}
	return runner.StepOutput{Stream: h.stream}, nil
}

func (h *streamAdoptHub) callList() []runner.Fence {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]runner.Fence(nil), h.calls...)
}

type adoptRegFixture struct {
	pool   *memPool
	reg    *regReader
	hub    *streamAdoptHub
	d      *runner.StepDispatcher
	bus    *recordingBus
	notify *runner.PoolNotifier
	mac2   *scriptedRunner
	mac1   *scriptedRunner
	oldJob runner.Job
	ctx    context.Context
	run    uuid.UUID
	oldSrc runner.Source
	newSrc runner.Source
}

func newAdoptRegFixture(t *testing.T, reg *regReader, oldStream <-chan engine.ChatChunk, newStream runStep) *adoptRegFixture {
	t.Helper()
	clock := &fakeClock{now: placeNow}
	oldSrc := withEvidenceFor(anthropicSub("mac-1"), chatReq(uuid.Nil, runner.OpStream, runner.AffinityNone))
	newSrc := withEvidenceFor(anthropicSub("mac-2"), chatReq(uuid.Nil, runner.OpStream, runner.AffinityNone))
	pool := newMemPool(clock.Now, []runner.Runner{online("mac-1"), online("mac-2")}, []runner.Source{oldSrc, newSrc})
	bus, log := &recordingBus{}, &memoryEventLog{}
	notifier := runner.NewPoolNotifier()
	wake, cancelWake := notifier.Subscribe()
	t.Cleanup(cancelWake)
	mac1 := &scriptedRunner{id: "mac-1"}
	mac2 := &scriptedRunner{id: "mac-2", fallback: newStream}
	set := runner.StaticRunnerSet{"mac-1": mac1, "mac-2": mac2}
	status := runner.NewExecutionStatusProjector(pool)
	status.AttachBus(bus)
	d := runner.NewStepDispatcher(runner.DispatcherDeps{
		Registry: pool, Ledger: pool, Runners: set,
		Events: runner.NewEventRecorder(log, bus, 1000, clock.Now), Status: status,
		Health: &fakeHealth{pool: pool}, Telemetry: runner.EmptyTelemetry{}, Clock: clock.Now,
		TransientMaxAttempts: 3, BackoffMin: time.Millisecond, BackoffMax: time.Second,
		Wake: wake, Sleep: func(context.Context, time.Duration) error { return nil },
		Registration: reg,
	})
	t.Cleanup(d.Close)

	hub := &streamAdoptHub{stream: oldStream}
	leases := newP3Leases(pool, "boot-2", nil)
	ad, err := runner.NewJobAdopter(runner.AdoptDeps{Ledger: pool, Registry: pool, Hub: hub, Leases: leases,
		Stopper: &recordingStopper{leases: leases}, Events: runner.NewEventRecorder(log, bus, 1000, clock.Now),
		Status: status, Audit: &recAudit{}, Clock: clock.Now, Poll: 5 * time.Millisecond})
	require.NoError(t, err)
	d.SetAdopter(ad)

	run := uuid.New()
	ctx, _, _ := stamped(run, 1)
	// Seed a real running intent on mac-1 at generation 1.
	stepID, _ := engine.StepIdentityFromContext(ctx)
	req := chatReq(run, runner.OpStream, runner.AffinityNone)
	j, err := pool.EnsureIntent(ctx, runner.JobKey{RunID: run, InvocationID: stepID.InvocationID, OperationID: stepID.OperationID, Attempt: stepID.Attempt}, stepID.NodeID, req)
	require.NoError(t, err)
	j, err = pool.Reserve(ctx, j.ID, runner.Decision{Placed: true, Runner: "mac-1", Source: oldSrc.ID, Reason: "seed"}, 8, clock.Now().Add(time.Minute))
	require.NoError(t, err)
	require.NoError(t, pool.MarkRunning(ctx, j.Fence()))
	hub.fence = j.Fence()
	return &adoptRegFixture{pool: pool, reg: reg, hub: hub, d: d, bus: bus, notify: notifier, mac1: mac1, mac2: mac2,
		oldJob: j, ctx: ctx, run: run, oldSrc: oldSrc, newSrc: newSrc}
}

func (f *adoptRegFixture) markOldRunnerLost() {
	f.pool.mu.Lock()
	defer f.pool.mu.Unlock()
	for i := range f.pool.runners {
		if f.pool.runners[i].ID == "mac-1" {
			f.pool.runners[i].Liveness = runner.LivenessLost
		}
	}
}

func (f *adoptRegFixture) waitQueued(t *testing.T) runner.Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		j := f.pool.jobFor(f.run)
		if j.State == runner.JobQueued && j.Wait != nil && j.Wait.Detail != "" {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("rerouted job never waited for registration: %+v", j)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDispatcherAdoptedStreamRerouteWaitsForRegistration(t *testing.T) {
	t.Run("adopt promptly then pump waits and completes after ready", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		oldStream := make(chan engine.ChatChunk, 1)
		f := newAdoptRegFixture(t, reg, oldStream, streamOf(engine.ChatChunk{Token: "replacement"}, engine.ChatChunk{Done: true, TokensOut: 1}))
		job := chatJob(runner.OpStream)
		job.RegistrationTimeout = 5 * time.Second
		start := time.Now()
		out, err := f.d.Dispatch(f.ctx, chatReq(f.run, runner.OpStream, runner.AffinityNone), job)
		require.NoError(t, err)
		require.NotNil(t, out.Stream)
		assert.Less(t, time.Since(start), 500*time.Millisecond, "adoption never waits on registration")
		require.Len(t, f.hub.callList(), 1)
		assert.Equal(t, f.oldJob.Fence(), f.hub.callList()[0], "adopter used the exact original fence")
		assert.Empty(t, f.mac2.callList(), "no replacement is offered before the adopted stream fails")

		f.markOldRunnerLost()
		oldStream <- engine.ChatChunk{Error: runner.WithOutcome(errors.New("lost"), runner.SourceOutcome{Class: runner.OutcomeRunnerLost}), Done: true}
		close(oldStream)

		queued := f.waitQueued(t)
		assert.True(t, queued.Generation > f.oldJob.Generation, "requeue assigns a new generation")
		assert.Equal(t, runner.WaitCapacity, queued.Wait.Kind)
		assert.Contains(t, queued.Wait.Detail, "registration")
		require.Eventually(t, func() bool {
			st, ok := rwRegStatus(f.bus, f.run)
			return ok && st == instance.ExecWaitingCapacity
		}, 2*time.Second, 5*time.Millisecond)
		snap, err := f.pool.Snapshot(context.Background())
		require.NoError(t, err)
		assert.Zero(t, snap.SlotsInUse["mac-1"], "the old slot is released before waiting")
		assert.Empty(t, f.pool.attemptsOf(queued.ID)[1:], "no replacement reservation exists")
		assert.Empty(t, f.mac2.callList(), "replacement runner receives no call while registration is incomplete")

		// Pending then failing retries continue to withhold replacement offers.
		reg.set(runner.RegistrationFailing, "runner registration failed")
		f.notify.Notify()
		time.Sleep(60 * time.Millisecond)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		f.notify.Notify()
		time.Sleep(60 * time.Millisecond)
		assert.Empty(t, f.mac2.callList())
		assert.Equal(t, runner.JobQueued, f.pool.jobFor(f.run).State)

		reg.markReady()
		f.notify.Notify()
		chunks := collect(t, out.Stream)
		require.NotEmpty(t, chunks)
		assert.Equal(t, "replacement", chunks[0].Token)
		assert.True(t, chunks[len(chunks)-1].Done)
		calls := f.mac2.callList()
		require.Len(t, calls, 1)
		assert.NotEqual(t, f.oldJob.Fence(), calls[0].a.Fence, "replacement has its new fence")
		assert.Equal(t, f.pool.jobFor(f.run).ID, calls[0].a.Job.ID)
		assert.True(t, calls[0].a.Fence.Generation > f.oldJob.Generation)
		assert.Equal(t, runner.JobCompleted, f.pool.jobFor(f.run).State)
		assert.Empty(t, f.mac1.callList(), "old runner never re-executes the adopted job")
	})

	for _, tc := range []struct {
		name        string
		cancel      bool
		timeout     time.Duration
		wantErr     error
		timeoutWait bool
	}{
		{name: "cancel abandons only requeued intent", cancel: true, wantErr: context.Canceled},
		{name: "registration timeout abandons only requeued intent", timeout: 100 * time.Millisecond, wantErr: context.DeadlineExceeded, timeoutWait: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegReader(runner.RegistrationPending)
			reg.set(runner.RegistrationFailing, "runner registration failed")
			oldStream := make(chan engine.ChatChunk, 1)
			f := newAdoptRegFixture(t, reg, oldStream, streamOf(engine.ChatChunk{Token: "never"}, engine.ChatChunk{Done: true}))
			base := context.Background()
			// Simpler explicit build: the Dispatch context is the seeded identity
			// wrapped with cancellation when testing cancel, or plain when timeout.
			origID, _ := engine.StepIdentityFromContext(f.ctx)
			dispatchCtx := engine.ContextWithStepIdentity(base, origID)
			var cancel context.CancelFunc
			dispatchCtx, cancel = context.WithCancel(dispatchCtx)
			t.Cleanup(cancel)
			job := chatJob(runner.OpStream)
			job.RegistrationTimeout = tc.timeout
			out, err := f.d.Dispatch(dispatchCtx, chatReq(f.run, runner.OpStream, runner.AffinityNone), job)
			require.NoError(t, err)
			require.NotNil(t, out.Stream)
			f.markOldRunnerLost()
			oldStream <- engine.ChatChunk{Error: runner.WithOutcome(errors.New("lost"), runner.SourceOutcome{Class: runner.OutcomeRunnerLost}), Done: true}
			close(oldStream)
			f.waitQueued(t)
			if tc.cancel {
				cancel()
			}
			chunks := collect(t, out.Stream)
			if tc.timeoutWait {
				require.NotEmpty(t, chunks)
				assert.ErrorIs(t, chunks[len(chunks)-1].Error, tc.wantErr)
			} else if len(chunks) > 0 {
				// Existing pump behavior on parent cancellation: the canceled context
				// prevents delivering a terminal error chunk, and the channel closes.
				assert.ErrorIs(t, chunks[len(chunks)-1].Error, tc.wantErr)
			}
			assert.Empty(t, f.mac2.callList(), "no replacement offer on canceled/timed-out wait")
			jobAfter := f.pool.jobFor(f.run)
			assert.NotEqual(t, runner.JobOffered, jobAfter.State)
			assert.NotEqual(t, runner.JobRunning, jobAfter.State)
			assert.Empty(t, f.pool.attemptsOf(jobAfter.ID)[1:], "only the original adopted attempt exists")
		})
	}
}

func TestDispatcherAdoptedStreamRegistrationWaitReleased(t *testing.T) {
	reg := newRegReader(runner.RegistrationPending)
	oldStream := make(chan engine.ChatChunk, 1)
	f := newAdoptRegFixture(t, reg, oldStream, streamOf(engine.ChatChunk{Token: "never"}, engine.ChatChunk{Done: true}))
	job := chatJob(runner.OpStream)
	job.RegistrationTimeout = 5 * time.Second
	out, err := f.d.Dispatch(f.ctx, chatReq(f.run, runner.OpStream, runner.AffinityNone), job)
	require.NoError(t, err)
	require.NotNil(t, out.Stream)
	require.Len(t, f.hub.callList(), 1)
	assert.Empty(t, f.mac2.callList(), "no replacement is offered before the adopted stream fails")

	f.markOldRunnerLost()
	oldStream <- engine.ChatChunk{Error: runner.WithOutcome(errors.New("lost"), runner.SourceOutcome{Class: runner.OutcomeRunnerLost}), Done: true}
	close(oldStream)

	queued := f.waitQueued(t)
	assert.Equal(t, runner.WaitCapacity, queued.Wait.Kind)
	assert.Contains(t, queued.Wait.Detail, "registration")
	requeuedGeneration := queued.Generation
	beforeAttempts := f.pool.attemptsOf(queued.ID)
	require.NotEmpty(t, beforeAttempts)
	assert.Equal(t, "runner_lost", beforeAttempts[len(beforeAttempts)-1].Outcome, "precondition: the lost assignment history is retained")

	f.d.ReleaseRegistrationWaits()
	f.d.ReleaseRegistrationWaits()
	chunks := collect(t, out.Stream)
	require.NotEmpty(t, chunks)
	last := chunks[len(chunks)-1]
	assert.True(t, last.Done)
	assert.ErrorIs(t, last.Error, engine.ErrRegistrationWaitReleased, "the adopted pump forwards the release sentinel")

	after := f.pool.jobFor(f.run)
	assert.Equal(t, runner.JobQueued, after.State, "release leaves the requeued intent waiting for re-entry")
	assert.Equal(t, requeuedGeneration, after.Generation, "release does not advance the requeued generation")
	require.NotNil(t, after.Wait)
	assert.Contains(t, after.Wait.Detail, "registration")
	assert.Empty(t, f.mac2.callList(), "no replacement runner is called on release")
	assert.Empty(t, f.pool.abandoned, "release records no new abandonment")
	assert.Equal(t, beforeAttempts, f.pool.attemptsOf(queued.ID), "the original lost assignment history is unchanged")
}
