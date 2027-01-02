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

// regReader is a controllable passive registration reader for dispatcher tests.
type regReader struct {
	mu    sync.RWMutex
	state runner.RegistrationStatus
	first chan struct{}
	once  sync.Once

	gateMu      sync.Mutex
	calls       int
	gateOnCall  int
	gateEntered chan struct{}
	gateRelease chan struct{}
	gateOnce    sync.Once
}

func newRegReader(state runner.RegistrationState) *regReader {
	r := &regReader{first: make(chan struct{}), state: runner.RegistrationStatus{State: state, Since: placeNow}}
	if state == runner.RegistrationReady {
		r.markReady()
	}
	return r
}

func (r *regReader) Status() runner.RegistrationStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state
}

func (r *regReader) FirstSuccess() <-chan struct{} {
	r.gateMu.Lock()
	r.calls++
	call := r.calls
	gateOn := r.gateOnCall
	entered := r.gateEntered
	release := r.gateRelease
	r.gateMu.Unlock()
	if gateOn > 0 && call == gateOn {
		if entered != nil {
			r.gateOnce.Do(func() { close(entered) })
		}
		if release != nil {
			<-release
		}
	}
	return r.first
}

func (r *regReader) set(state runner.RegistrationState, lastErr string) {
	r.mu.Lock()
	r.state = runner.RegistrationStatus{State: state, LastError: lastErr, Since: placeNow}
	r.mu.Unlock()
}

func (r *regReader) markReady() {
	r.set(runner.RegistrationReady, "")
	r.once.Do(func() { close(r.first) })
}

type regFixture struct {
	*dispatchFixture
	registration *regReader
}

func newRegDispatchFixture(t *testing.T, reg *regReader, runners []runner.Runner, sources []runner.Source, set runner.StaticRunnerSet, opts ...func(*runner.DispatcherDeps)) *regFixture {
	t.Helper()
	base := newDispatchFixture(t, runners, sources, set)
	// Rebuild the dispatcher with the controlled registration reader, preserving
	// the same real pool, notifier, clock and health wiring.
	base.d.Close()
	deps := runner.DispatcherDeps{
		Registry: base.pool, Ledger: base.pool, Runners: set,
		Events: runner.NewEventRecorder(base.log, base.bus, 1000, base.clock.Now), Status: runner.NewExecutionStatusProjector(base.pool),
		Health: base.health, Telemetry: runner.EmptyTelemetry{}, Clock: base.clock.Now,
		TransientMaxAttempts: 3, BackoffMin: time.Second, BackoffMax: 30 * time.Second,
		Wake: wakeForTest(t, base.notifier), Sleep: base.clock.Sleep,
		Registration: reg,
	}
	for _, opt := range opts {
		opt(&deps)
	}
	base.d = runner.NewStepDispatcher(deps)
	t.Cleanup(base.d.Close)
	return &regFixture{dispatchFixture: base, registration: reg}
}

func waitForRegistrationWait(t *testing.T, f *dispatchFixture, run uuid.UUID) runner.WaitReason {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		job := f.pool.jobFor(run)
		if job.Wait != nil && job.Wait.Detail != "" {
			return *job.Wait
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never entered registration wait: %+v", job)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDispatcherRegistrationWaitBudgets(t *testing.T) {
	t.Run("cancel pending registration abandons the queued intent", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r})
		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		wait := waitForRegistrationWait(t, f.dispatchFixture, run)
		assert.Equal(t, runner.WaitCapacity, wait.Kind)
		assert.Contains(t, wait.Detail, "registration")
		require.Eventually(t, func() bool {
			st, ok := rwRegStatus(f.bus, run)
			return ok && st == instance.ExecWaitingCapacity
		}, 2*time.Second, 5*time.Millisecond)
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("cancel did not end the registration wait")
		}
		assert.Empty(t, r.callList(), "nothing is offered or executed")
		assert.Equal(t, runner.JobFailed, f.pool.jobFor(run).State, "the queued intent was abandoned")
		assert.Len(t, f.pool.abandoned, 1)
		assert.Empty(t, f.pool.attemptsOf(f.pool.jobFor(run).ID), "registration expiry consumes no transient attempt")
	})

	t.Run("failing registration times out once without restarting the budget", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 180 * time.Millisecond })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		// Repeated retry state notifications must not wake-spin or reset the budget.
		for i := 0; i < 3; i++ {
			time.Sleep(40 * time.Millisecond)
			reg.set(runner.RegistrationFailing, "runner registration failed")
			f.notifier.Notify()
		}
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(2 * time.Second):
			t.Fatal("registration timeout did not expire")
		}
		elapsed := time.Since(start)
		assert.GreaterOrEqual(t, elapsed, 150*time.Millisecond)
		assert.Less(t, elapsed, 400*time.Millisecond, "failing retries never restart the registration wait budget")
		assert.Empty(t, r.callList())
		assert.Equal(t, runner.JobFailed, f.pool.jobFor(run).State)
		assert.Empty(t, f.pool.attemptsOf(f.pool.jobFor(run).ID))
	})

	for _, tc := range []struct {
		name       string
		gateOnCall int
	}{
		// The fourth call is the recheck after the wake channel snapshot; the
		// third is the in-loop readiness check before that snapshot.
		{"delayed readiness wake after expiry abandons the queued intent", 4},
		{"readiness check after expiry abandons the queued intent", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegReader(runner.RegistrationPending)
			reg.set(runner.RegistrationFailing, "runner registration failed")
			r := &scriptedRunner{id: runner.BuiltInRunnerID}
			f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
				runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 80 * time.Millisecond })
			entered := make(chan struct{})
			release := make(chan struct{})
			reg.gateMu.Lock()
			reg.gateOnCall = tc.gateOnCall
			reg.gateEntered = entered
			reg.gateRelease = release
			reg.gateMu.Unlock()
			run := uuid.New()
			ctx, _, _ := stamped(run, 1)
			done := make(chan error, 1)
			go func() {
				_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("dispatcher never reached the registration readiness recheck")
			}
			wait := waitForRegistrationWait(t, f.dispatchFixture, run)
			assert.Contains(t, wait.Detail, "registration")
			// Hold the readiness recheck past the independent wait budget, then
			// close FirstSuccess before the waiting goroutine resumes.
			time.Sleep(180 * time.Millisecond)
			reg.markReady()
			close(release)
			select {
			case err := <-done:
				assert.ErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(2 * time.Second):
				t.Fatal("delayed readiness wake after expiry did not return")
			}
			assert.Empty(t, r.callList(), "expired registration wait must not place or execute")
			assert.Equal(t, runner.JobFailed, f.pool.jobFor(run).State, "expired registration wait abandons the queued intent")
			assert.Len(t, f.pool.abandoned, 1)
			assert.Empty(t, f.pool.attemptsOf(f.pool.jobFor(run).ID), "registration expiry consumes no transient attempt")
		})
	}

	t.Run("ready just before deadline then execution keeps its own budget", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID, fallback: func(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error) {
			select {
			case <-time.After(220 * time.Millisecond):
			case <-ctx.Done():
				return runner.StepOutput{}, ctx.Err()
			}
			return runner.StepOutput{Chat: &engine.ChatResponse{Output: "late-ok@" + string(a.Job.RunnerID), Model: job.Chat.Model}}, nil
		}}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 170 * time.Millisecond })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		done := make(chan runner.StepOutput, 1)
		errc := make(chan error, 1)
		go func() {
			out, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- out
			errc <- err
		}()
		waitForRegistrationWait(t, f.dispatchFixture, run)
		time.Sleep(110 * time.Millisecond)
		reg.markReady()
		select {
		case err := <-errc:
			require.NoError(t, err)
			out := <-done
			require.NotNil(t, out.Chat)
			assert.Equal(t, "late-ok@builtin", out.Chat.Output, "execution is not canceled by the registration wait deadline")
		case <-time.After(3 * time.Second):
			t.Fatal("dispatch did not complete after near-deadline readiness")
		}
		assert.Len(t, r.callList(), 1)
	})

	t.Run("ready initially with later failing status places immediately", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationReady)
		reg.set(runner.RegistrationFailing, "later refresh failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 50 * time.Millisecond })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		start := time.Now()
		out, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
		require.NoError(t, err)
		require.NotNil(t, out.Chat)
		assert.Less(t, time.Since(start), 40*time.Millisecond, "a reported refresh failure never enters the registration wait")
		assert.Equal(t, runner.JobCompleted, f.pool.jobFor(run).State)
	})

	t.Run("no placement before readiness even with eligible persisted sources", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = time.Second })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		done := make(chan error, 1)
		go func() {
			_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
			done <- err
		}()
		waitForRegistrationWait(t, f.dispatchFixture, run)
		time.Sleep(80 * time.Millisecond)
		assert.Empty(t, r.callList(), "persisted eligible rows are never placed before first success")
		assert.Empty(t, f.pool.attemptsOf(f.pool.jobFor(run).ID))
		reg.markReady()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("ready did not wake the dispatcher")
		}
		assert.Len(t, r.callList(), 1)
	})

	t.Run("agent timeout override and default budget", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			mission    *engine.AgentMission
			defaultDur time.Duration
		}{
			{"mission override", &engine.AgentMission{Model: "claude-sonnet-4-5", Timeout: 70 * time.Millisecond}, 5 * time.Second},
			{"llm default fallback", &engine.AgentMission{Model: "claude-sonnet-4-5"}, 70 * time.Millisecond},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reg := newRegReader(runner.RegistrationPending)
				reg.set(runner.RegistrationFailing, "runner registration failed")
				r := &scriptedRunner{id: runner.BuiltInRunnerID}
				f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
					runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = tc.defaultDur })
				run := uuid.New()
				ctx, _, _ := stamped(run, 1)
				start := time.Now()
				job := runner.StepJob{Op: runner.OpAgent, Binding: chatJob(runner.OpAgent).Binding, Agent: tc.mission}
				_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpAgent, runner.AffinityBuiltIn), job)
				assert.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Less(t, time.Since(start), time.Second)
				assert.Empty(t, r.callList())
			})
		}
	})

	t.Run("process explicit timeout and no-timeout cancellation", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r})
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		start := time.Now()
		job := runner.StepJob{Op: runner.OpProcess, Process: &engine.ProcessSpec{Kind: engine.ProcessScript, Command: "/bin/true", TimeoutSecs: 1}}
		_, err := f.d.Dispatch(ctx, processReq(run), job)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		elapsed := time.Since(start)
		assert.GreaterOrEqual(t, elapsed, 900*time.Millisecond)
		assert.Less(t, elapsed, 2*time.Second)
		assert.Empty(t, r.callList())

		// Explicit zero means no timeout: still cancellable by the caller.
		run2 := uuid.New()
		base, _, _ := stamped(run2, 1)
		ctx2, cancel := context.WithCancel(base)
		done := make(chan error, 1)
		go func() {
			job0 := runner.StepJob{Op: runner.OpProcess, Process: &engine.ProcessSpec{Kind: engine.ProcessScript, Command: "/bin/true", TimeoutSecs: 0}}
			_, err := f.d.Dispatch(ctx2, processReq(run2), job0)
			done <- err
		}()
		waitForRegistrationWait(t, f.dispatchFixture, run2)
		time.Sleep(40 * time.Millisecond)
		cancel()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("explicit zero timeout wait was not cancellable")
		}
	})

	t.Run("stream pump survives registration wait cancellation", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		gate := make(chan struct{})
		r := &scriptedRunner{id: runner.BuiltInRunnerID, fallback: func(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error) {
			ch := make(chan engine.ChatChunk)
			go func() {
				defer close(ch)
				<-gate
				if ctx.Err() != nil {
					return
				}
				ch <- engine.ChatChunk{Token: "hello"}
				ch <- engine.ChatChunk{Done: true}
			}()
			return runner.StepOutput{Stream: ch}, nil
		}}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = time.Second })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		type result struct {
			out runner.StepOutput
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := f.d.Dispatch(ctx, chatReq(run, runner.OpStream, runner.AffinityBuiltIn), chatJob(runner.OpStream))
			done <- result{out, err}
		}()
		waitForRegistrationWait(t, f.dispatchFixture, run)
		reg.markReady()
		var res result
		select {
		case res = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("stream dispatch did not become ready")
		}
		require.NoError(t, res.err)
		require.NotNil(t, res.out.Stream)
		close(gate)
		chunks := collect(t, res.out.Stream)
		require.Len(t, chunks, 2)
		assert.Equal(t, "hello", chunks[0].Token)
		assert.True(t, chunks[1].Done)
	})

	t.Run("session and resource descriptor stream reaches registration wait", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		reg.set(runner.RegistrationFailing, "runner registration failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 70 * time.Millisecond })
		run := uuid.New()
		ctx, _, _ := stamped(run, 1)
		job := chatJob(runner.OpStream)
		job.Resource = runner.ResolutionDescriptor(engine.ResolutionResource{ID: uuid.New(), WorkDir: t.TempDir()})
		_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpStream, runner.AffinitySession), job)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Empty(t, r.callList())
	})

	t.Run("confirmation post-registration operation timeout keeps its full budget", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationPending)
		r := &scriptedRunner{id: runner.BuiltInRunnerID, fallback: func(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error) {
			select {
			case <-time.After(220 * time.Millisecond):
			case <-ctx.Done():
				return runner.StepOutput{}, ctx.Err()
			}
			return runner.StepOutput{Confirmation: &runner.ConfirmationResult{RequestedModel: job.Binding.Model, ExecutedModel: job.Binding.Model, SessionID: "s"}}, nil
		}}
		src := anthropicSub(runner.BuiltInRunnerID)
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{src},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r})
		// Replace the dispatcher with a ProbeCommitter wired for the synthetic op.
		f.d.Close()
		commits := &regProbeCommits{}
		f.d = runner.NewStepDispatcher(runner.DispatcherDeps{
			Registry: f.pool, Ledger: f.pool, Runners: runner.StaticRunnerSet{runner.BuiltInRunnerID: r},
			Events: runner.NewEventRecorder(f.log, f.bus, 1000, f.clock.Now), Status: runner.NewExecutionStatusProjector(f.pool),
			Health: f.health, Telemetry: runner.EmptyTelemetry{}, Clock: f.clock.Now,
			TransientMaxAttempts: 1, BackoffMin: time.Millisecond, BackoffMax: time.Millisecond,
			Wake: wakeForTest(t, f.notifier), Sleep: f.clock.Sleep,
			Registration: reg, ProbeCommits: commits,
		})
		t.Cleanup(f.d.Close)
		run := uuid.New()
		id := engine.StepIdentity{RunID: run, NodeID: "probe:" + string(src.ID), InvocationID: uuid.New(),
			OperationID: "probe/confirm", Kind: engine.OperationProbe, Attempt: 1}
		ctx := engine.ContextWithStepIdentity(context.Background(), id)
		req := runner.ExecRequirements{Group: anthropicGroup, Model: "claude-sonnet-4-5", Op: runner.OpConfirm,
			Affinity: runner.AffinityNone, RunID: run, RequiredSource: src.ID, RequireExecutedModel: true}
		job := runner.StepJob{Op: runner.OpConfirm, Binding: chatJob(runner.OpConfirm).Binding,
			Confirmation: &runner.ConfirmationRequest{WorkDir: t.TempDir()}, RegistrationTimeout: 140 * time.Millisecond, OperationTimeout: 180 * time.Millisecond}
		done := make(chan error, 1)
		start := time.Now()
		go func() { _, err := f.d.Dispatch(ctx, req, job); done <- err }()
		waitForRegistrationWait(t, f.dispatchFixture, run)
		time.Sleep(100 * time.Millisecond)
		reg.markReady()
		select {
		case err := <-done:
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		case <-time.After(2 * time.Second):
			t.Fatal("confirmation operation timeout did not expire")
		}
		elapsed := time.Since(start)
		assert.GreaterOrEqual(t, elapsed, 250*time.Millisecond, "the operation gets its own full timeout after registration")
		assert.Less(t, elapsed, 800*time.Millisecond)
	})
}

func TestDispatcherReleasesRegistrationWaitOnShutdown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state runner.RegistrationState
	}{
		{"pending registration", runner.RegistrationPending},
		{"failing registration", runner.RegistrationFailing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegReader(tc.state)
			if tc.state == runner.RegistrationFailing {
				reg.set(runner.RegistrationFailing, "runner registration failed")
			}
			r := &scriptedRunner{id: runner.BuiltInRunnerID}
			f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
				runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 30 * time.Second })
			type waitingDispatch struct {
				run    uuid.UUID
				ctx    context.Context
				job    runner.Job
				done   chan error
				cancel context.CancelFunc
			}
			waits := make([]*waitingDispatch, 0, 2)

			runProcess := uuid.New()
			baseProcess, _, _ := stamped(runProcess, 1)
			ctxProcess, cancelProcess := context.WithCancel(baseProcess)
			t.Cleanup(cancelProcess)
			processDone := make(chan error, 1)
			go func() {
				_, err := f.d.Dispatch(ctxProcess, processReq(runProcess), runner.StepJob{
					Op: runner.OpProcess, Process: &engine.ProcessSpec{Kind: engine.ProcessScript, Command: "/bin/true", TimeoutSecs: 0},
				})
				processDone <- err
			}()
			waits = append(waits, &waitingDispatch{run: runProcess, ctx: ctxProcess, done: processDone, cancel: cancelProcess})

			runChat := uuid.New()
			baseChat, _, _ := stamped(runChat, 1)
			ctxChat, cancelChat := context.WithCancel(baseChat)
			t.Cleanup(cancelChat)
			chatDone := make(chan error, 1)
			go func() {
				_, err := f.d.Dispatch(ctxChat, chatReq(runChat, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
				chatDone <- err
			}()
			waits = append(waits, &waitingDispatch{run: runChat, ctx: ctxChat, done: chatDone, cancel: cancelChat})

			statusBefore := reg.Status()
			for _, w := range waits {
				wait := waitForRegistrationWait(t, f.dispatchFixture, w.run)
				assert.Equal(t, runner.WaitCapacity, wait.Kind)
				assert.Contains(t, wait.Detail, "registration")
				w.job = f.pool.jobFor(w.run)
				require.Equal(t, runner.JobQueued, w.job.State)
			}
			select {
			case <-reg.first:
				t.Fatal("registration reader must not be marked ready by release")
			default:
			}

			// Release is idempotent and observed by every waiter already in the gate.
			f.d.ReleaseRegistrationWaits()
			f.d.ReleaseRegistrationWaits()
			for _, w := range waits {
				select {
				case err := <-w.done:
					assert.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)
				case <-time.After(2 * time.Second):
					t.Fatal("released registration waiter did not return")
				}
				after := f.pool.jobFor(w.run)
				assert.Equal(t, runner.JobQueued, after.State, "release leaves the queued intent intact")
				assert.Equal(t, w.job.ID, after.ID)
				assert.Equal(t, w.job.Generation, after.Generation)
				require.NotNil(t, after.Wait, "release leaves the registration wait detail for re-entry")
				assert.Contains(t, after.Wait.Detail, "registration")
				assert.Empty(t, f.pool.attemptsOf(after.ID), "release reserves no slot and records no attempt")
				assert.NoError(t, w.ctx.Err(), "release cancels no caller context")
			}
			assert.Empty(t, r.callList(), "release performs no runner call")
			assert.Empty(t, f.pool.abandoned, "release never abandons the queued intent")
			assert.Equal(t, statusBefore, reg.Status(), "release changes no registration status")
			select {
			case <-reg.first:
				t.Fatal("registration reader must still not be ready")
			default:
			}

			// A dispatch arriving after release cannot miss the one-way signal.
			lateRun := uuid.New()
			lateBase, _, _ := stamped(lateRun, 1)
			lateCtx, lateCancel := context.WithCancel(lateBase)
			t.Cleanup(lateCancel)
			lateDone := make(chan error, 1)
			go func() {
				_, err := f.d.Dispatch(lateCtx, chatReq(lateRun, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
				lateDone <- err
			}()
			select {
			case err := <-lateDone:
				assert.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)
			case <-time.After(2 * time.Second):
				t.Fatal("late dispatch missed the one-way release signal")
			}
			lateJob := f.pool.jobFor(lateRun)
			assert.Equal(t, runner.JobQueued, lateJob.State)
			assert.Empty(t, f.pool.attemptsOf(lateJob.ID))
			assert.Empty(t, r.callList())
			assert.Empty(t, f.pool.abandoned)
		})
	}

	for _, tc := range []struct {
		name       string
		gateOnCall int
	}{
		{"release before the waiter enters the select", 1},
		{"release across the readiness recheck into the select", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegReader(runner.RegistrationPending)
			reg.set(runner.RegistrationFailing, "runner registration failed")
			r := &scriptedRunner{id: runner.BuiltInRunnerID}
			f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
				runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 30 * time.Second })
			entered := make(chan struct{})
			gateRelease := make(chan struct{})
			var once sync.Once
			releaseGate := func() { once.Do(func() { close(gateRelease) }) }
			t.Cleanup(releaseGate)
			reg.gateMu.Lock()
			reg.gateOnCall = tc.gateOnCall
			reg.gateEntered = entered
			reg.gateRelease = gateRelease
			reg.gateMu.Unlock()

			run := uuid.New()
			base, _, _ := stamped(run, 1)
			ctx, cancel := context.WithCancel(base)
			t.Cleanup(cancel)
			done := make(chan error, 1)
			go func() {
				_, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("dispatcher never reached the gated registration recheck")
			}
			if tc.gateOnCall == 4 {
				wait := waitForRegistrationWait(t, f.dispatchFixture, run)
				assert.Contains(t, wait.Detail, "registration")
			}
			f.d.ReleaseRegistrationWaits()
			f.d.ReleaseRegistrationWaits()
			releaseGate()
			select {
			case err := <-done:
				assert.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)
			case <-time.After(2 * time.Second):
				t.Fatal("release across gate entry was lost")
			}
			job := f.pool.jobFor(run)
			assert.Equal(t, runner.JobQueued, job.State)
			assert.Empty(t, f.pool.attemptsOf(job.ID))
			assert.Empty(t, r.callList())
			assert.Empty(t, f.pool.abandoned)
			assert.NoError(t, ctx.Err())
		})
	}

	t.Run("ready first executes normally despite release", func(t *testing.T) {
		reg := newRegReader(runner.RegistrationReady)
		reg.set(runner.RegistrationFailing, "later refresh failed")
		r := &scriptedRunner{id: runner.BuiltInRunnerID}
		f := newRegDispatchFixture(t, reg, []runner.Runner{online(runner.BuiltInRunnerID)}, []runner.Source{anthropicSub(runner.BuiltInRunnerID)},
			runner.StaticRunnerSet{runner.BuiltInRunnerID: r}, func(d *runner.DispatcherDeps) { d.DefaultTimeout = 50 * time.Millisecond })
		f.d.ReleaseRegistrationWaits()
		f.d.ReleaseRegistrationWaits()
		run := uuid.New()
		base, _, _ := stamped(run, 1)
		ctx, cancel := context.WithCancel(base)
		t.Cleanup(cancel)
		out, err := f.d.Dispatch(ctx, chatReq(run, runner.OpChat, runner.AffinityBuiltIn), chatJob(runner.OpChat))
		require.NoError(t, err)
		require.NotNil(t, out.Chat)
		assert.Len(t, r.callList(), 1, "a ready-first boot still executes after release")
		assert.Equal(t, runner.JobCompleted, f.pool.jobFor(run).State)
		assert.Empty(t, f.pool.abandoned)
	})
}

type regProbeCommits struct{ calls int }

func (c *regProbeCommits) CommitProbe(context.Context, engine.JobFenceRef, runner.ProbeCompletion) error {
	c.calls++
	return nil
}

func rwRegStatus(bus *recordingBus, run uuid.UUID) (instance.ExecutionState, bool) {
	var state instance.ExecutionState
	found := false
	for _, e := range bus.ofType("execution.status") {
		if e.InstanceID != run {
			continue
		}
		if st, ok := e.Event.Data.(instance.ExecutionStatus); ok {
			state, found = st.State, true
		}
	}
	return state, found
}

var _ = errors.Is

func wakeForTest(t *testing.T, n *runner.PoolNotifier) <-chan struct{} {
	t.Helper()
	ch, cancel := n.Subscribe()
	t.Cleanup(cancel)
	return ch
}

func processReq(run uuid.UUID) runner.ExecRequirements {
	return runner.ExecRequirements{Group: anthropicGroup, Op: runner.OpProcess, RunID: run}
}
