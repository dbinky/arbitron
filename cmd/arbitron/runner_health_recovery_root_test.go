package main

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recoveryClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *recoveryClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *recoveryClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func (c *recoveryClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// seedPersistedExhaustedInventory boots one ready stack to persist the real
// built-in inventory and exhausted source health, then closes it.
func seedPersistedExhaustedInventory(t *testing.T, f *startupFixture, clock *recoveryClock, reset *time.Time) {
	t.Helper()
	var fetches, providerCalls atomic.Int32
	firstRunner := newRetryCountedRunner(f.claudeBin)
	deps := f.deps(firstRunner, &fetches, &providerCalls)
	deps.RunnerNow = clock.Now
	healthTicks := make(chan time.Time)
	deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
	declaredTicks := make(chan time.Time)
	deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return declaredTicks, func() {} }

	ds1, err := startMCPStack(context.Background(), f.configPath, deps)
	require.NoError(t, err)
	pipe1 := startStartupPipe(t, ds1)
	firstRunner.SetHold(true)
	pipe1.initialize(2 * time.Second)
	pipe1.initialized()
	_ = firstRunner.waitHeld(t, 5*time.Second)
	firstRunner.ReleaseOne()
	awaitStartupRegistration(t, ds1, 10*time.Second)
	admin1 := adminCtxForLocalUser(t, ds1)
	require.NoError(t, ds1.runners.monitor.ApplyOutcome(admin1, rwAnthropic, runner.SourceOutcome{
		Class: runner.OutcomeExhausted, Model: "claude-sonnet-4-5", ResetAt: reset,
	}))
	pipe1.close()
	ds1.Close(context.Background())
}

func recoveryDeps(f *startupFixture, r *retryCountedRunner, clock *recoveryClock, healthTicks, inventoryTicks chan time.Time, fetches, providerCalls *atomic.Int32) ModelDependencies {
	deps := f.deps(r, fetches, providerCalls)
	deps.RunnerNow = clock.Now
	deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
	deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return inventoryTicks, func() {} }
	return deps
}

func waitSourceProbeAfter(t *testing.T, r *retryCountedRunner, authBefore int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		vers, auth, models := r.counts()
		if auth > authBefore {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic read-only probe did not run (auth stays %d, counts vers=%d auth=%d models=%d)", authBefore, vers, auth, models)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func countPoolEvents(t *testing.T, ds *domainStack, source runner.SourceID, kind, detailLike string) int {
	t.Helper()
	var n int
	query := `SELECT COUNT(*) FROM pool_events WHERE source_id = ? AND kind = ?`
	args := []any{string(source), kind}
	if detailLike != "" {
		query += ` AND detail LIKE ?`
		args = append(args, detailLike)
	}
	require.NoError(t, ds.db.QueryRow(query, args...).Scan(&n))
	return n
}

type probeResultJSON struct {
	Auth        string  `json:"auth"`
	Capacity    string  `json:"capacity"`
	LastProbeAt *string `json:"lastProbeAt"`
}

// TestStdioReadinessRestoresSourceRecovery is the Task 4 regression: a
// persisted exhausted built-in source recovers through the real periodic health
// loop only after first registration succeeds, and keeps recovering while a
// later periodic inventory refresh is failing.
func TestStdioReadinessRestoresSourceRecovery(t *testing.T) {
	const probeInterval = 5
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	for _, tc := range []struct {
		name       string
		knownReset bool
	}{
		{"known_reset", true},
		{"unknown_reset", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartupFixture(t, probeInterval)
			writeStartupKeylessWorkflow(t, f)
			clock := &recoveryClock{t: base}
			var reset *time.Time
			if tc.knownReset {
				r := base.Add(time.Hour)
				reset = &r
			}
			seedPersistedExhaustedInventory(t, f, clock, reset)

			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			healthTicks := make(chan time.Time, 32)
			inventoryTicks := make(chan time.Time, 32)
			deps := recoveryDeps(f, runnerFake, clock, healthTicks, inventoryTicks, &fetches, &providerCalls)
			ds, err := startMCPStack(context.Background(), f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() { ds.Close(context.Background()) })
			admin := adminCtxForLocalUser(t, ds)
			healthBefore, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, runner.CapacityExhausted, healthBefore.Health.Capacity)
			require.NotNil(t, healthBefore.Health.ConfirmationModel)
			assert.Equal(t, "claude-sonnet-4-5", healthBefore.Health.ConfirmationModel)
			if tc.knownReset {
				require.NotNil(t, healthBefore.Health.ResetAt)
				assert.True(t, reset.Equal(*healthBefore.Health.ResetAt))
			} else {
				assert.Nil(t, healthBefore.Health.ResetAt)
			}

			// Pre-handshake reads and the real background Hub/Drain passes stay
			// passive; persisted exhausted health is preserved.
			admin = adminCtxForLocalUser(t, ds)
			_, err = ds.runners.registry.ListRunners(admin)
			require.NoError(t, err)
			_, err = ds.runners.registry.Snapshot(admin)
			require.NoError(t, err)
			_, _, _ = ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
			_, err = ds.runners.service.List(admin)
			require.NoError(t, err)
			hctx, hcancel := context.WithTimeout(admin, 2*time.Second)
			require.NoError(t, ds.remote.Hub.Tick(hctx))
			require.NoError(t, ds.mobility.Drain.Tick(hctx))
			hcancel()
			time.Sleep(100 * time.Millisecond)
			vers, auth, models := runnerFake.counts()
			assert.Zero(t, vers)
			assert.Zero(t, auth)
			assert.Zero(t, models)
			assert.Zero(t, fetches.Load())
			assert.Zero(t, providerCalls.Load())
			preserved, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, healthBefore.Health, preserved.Health)

			// Admission begins with a failing source-write registration attempt.
			dropInitialFault := installBuiltinSourceFault(t, ds.db, "arbitron-task4-initial-source")
			pipe := startStartupPipe(t, ds)
			pipe.initialize(2 * time.Second)
			pipe.initialized()
			failedReg, _ := waitRegistrationState(t, ds, admin, "failing", 10*time.Second)
			assert.NotEmpty(t, failedReg.LastError)

			// A real automatic monitor pass must defer the stale built-in row
			// while first registration is incomplete.
			healthTicks <- time.Now()
			time.Sleep(200 * time.Millisecond)
			vers, auth, models = runnerFake.counts()
			assert.GreaterOrEqual(t, vers, 1, "inventory detection ran")
			assert.Zero(t, auth, "automatic monitor deferred auth probing before first registration")
			assert.Zero(t, models, "automatic monitor spent no model call before first registration")
			deferred, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, healthBefore.Health.Capacity, deferred.Health.Capacity)
			assert.Equal(t, healthBefore.Health.ResetAt, deferred.Health.ResetAt)
			assert.Equal(t, healthBefore.Health.Revision, deferred.Health.Revision)

			// Explicit operator probe remains available, admin-only, read-only,
			// and records no runner job.
			clock.Advance(time.Second)
			_, authBeforeProbe, _ := runnerFake.counts()
			probe := pipe.call("probe-during-retry", "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)}, 10*time.Second)
			require.False(t, probe.IsError, probe.Text)
			var probeHealth probeResultJSON
			require.NoError(t, json.Unmarshal([]byte(probe.Text), &probeHealth), probe.Text)
			assert.Equal(t, "ok", probeHealth.Auth)
			assert.Equal(t, "exhausted", probeHealth.Capacity)
			assert.NotNil(t, probeHealth.LastProbeAt)
			_, authAfterProbe, models := runnerFake.counts()
			assert.Equal(t, authBeforeProbe+1, authAfterProbe)
			assert.Zero(t, models)
			assert.Zero(t, rwCountJobs(ds.db, "1 = 1"), "explicit read-only probe reserves no slot or job")

			viewerCtx := identity.WithIdentity(context.Background(), identity.Identity{
				UserID:   uuid.MustParse("00000000-0000-0000-0000-0000000000c3"),
				Username: "viewer", Role: identity.RoleUser, Departments: []string{"default"},
			})
			denied, deniedBody, deniedText := mcpRunnerTool(t, ds, viewerCtx, "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)})
			require.True(t, denied, deniedText)
			errObj, ok := deniedBody["error"].(map[string]any)
			require.True(t, ok, deniedText)
			assert.Equal(t, "FORBIDDEN", errObj["code"])
			_, authAfterDenied, _ := runnerFake.counts()
			assert.Equal(t, authAfterProbe, authAfterDenied, "denied probe launches nothing")
			assert.Zero(t, rwCountJobs(ds.db, "1 = 1"))

			// The normal inventory retry loop completes first registration.
			dropInitialFault()
			inventoryTicks <- time.Now()
			readyReg, _ := waitRegistrationState(t, ds, admin, "ready", 10*time.Second)
			assert.Empty(t, readyReg.LastError)
			awaitStartupRegistration(t, ds, 5*time.Second)
			_, authAfterRegistration, _ := runnerFake.counts()

			// After first success the real monitor probes read-only; auth may be
			// logged in while a future reset still keeps the source exhausted.
			probeAt := base.Add(time.Duration(probeInterval+1) * time.Second)
			clock.Set(probeAt)
			healthTicks <- time.Now()
			waitSourceProbeAfter(t, runnerFake, authAfterRegistration)
			require.Eventually(t, func() bool {
				h, herr := ds.runners.registry.GetSource(admin, rwAnthropic)
				return herr == nil && h.Health.Auth == runner.AuthOK && h.Health.LastProbeAt != nil &&
					h.Health.Capacity == runner.CapacityExhausted
			}, 5*time.Second, 20*time.Millisecond, "automatic probe reports logged-in auth without clearing exhaustion")
			afterProbe, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, runner.CapacityExhausted, afterProbe.Health.Capacity)
			if tc.knownReset {
				assert.True(t, reset.Equal(*afterProbe.Health.ResetAt), "reset is preserved before it is due")
			} else {
				assert.Nil(t, afterProbe.Health.ResetAt)
			}

			// Before the known reset (or before the unknown-reset interval), the
			// source remains exhausted even though auth reports logged in.
			if tc.knownReset {
				clock.Set(reset.Add(-time.Second))
				healthTicks <- time.Now()
				time.Sleep(200 * time.Millisecond)
				beforeReset, gerr := ds.runners.registry.GetSource(admin, rwAnthropic)
				require.NoError(t, gerr)
				assert.Equal(t, runner.CapacityExhausted, beforeReset.Health.Capacity)
				assert.True(t, reset.Equal(*beforeReset.Health.ResetAt))
			} else {
				clock.Set(probeAt.Add(2 * time.Second)) // less than ProbeIntervalSeconds
				healthTicks <- time.Now()
				time.Sleep(200 * time.Millisecond)
				beforeInterval, gerr := ds.runners.registry.GetSource(admin, rwAnthropic)
				require.NoError(t, gerr)
				assert.Equal(t, runner.CapacityExhausted, beforeInterval.Health.Capacity, "unknown reset waits the existing interval")
			}

			// The run requesting the exhausted exact model takes a durable
			// capacity wait with no offer or slot.
			runID, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			waitJob := waitStartupWait(t, ds, runID, false, 5*time.Second)
			assert.Equal(t, runner.WaitCapacity, waitJob.Wait.Kind)
			assert.Contains(t, waitJob.Wait.Detail, "exhausted")
			assert.Zero(t, startupAttemptCount(t, ds, waitJob.ID))
			assert.Zero(t, rwCountJobs(ds.db, "run_id = '"+runID.String()+"' AND state IN ('offered','running','completed')"))

			// A later periodic inventory refresh fails and stays failing through
			// the entire recovery.
			dropPeriodicFault := installBuiltinSourceFault(t, ds.db, "arbitron-task4-periodic-source")
			inventoryTicks <- time.Now()
			laterFailed, _ := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, laterFailed.LastError)

			// Drain older wakes, then advance the controlled clock past the reset
			// (or unknown-reset interval) and drive the real monitor loop.
			wake, stopWake := ds.runners.notifier.Subscribe()
			defer stopWake()
			for {
				select {
				case <-wake:
					continue
				default:
				}
				break
			}
			if tc.knownReset {
				clock.Set(reset.Add(time.Second))
			} else {
				clock.Set(probeAt.Add(time.Duration(probeInterval+1) * time.Second))
			}
			modelGate := make(chan struct{})
			runnerFake.SetModelGate(modelGate)
			healthTicks <- time.Now()
			select {
			case <-wake:
			case <-time.After(5 * time.Second):
				t.Fatal("probation transition did not notify the pool")
			}
			require.Eventually(t, func() bool {
				h, herr := ds.runners.registry.GetSource(admin, rwAnthropic)
				return herr == nil && h.Health.Capacity == runner.CapacityProbation
			}, 5*time.Second, 20*time.Millisecond, "durable exhausted -> probation transition")
			require.Eventually(t, func() bool {
				calls, active, _ := runnerFake.modelConcurrency()
				return calls >= 1 && active == 1
			}, 5*time.Second, 20*time.Millisecond, "the queued exact-model step entered its one in-flight slot")
			assert.Equal(t, 0, rwCountJobs(ds.db, "operation_id = 'probe/confirm'"), "the ordinary step holds the single probation slot")
			assert.LessOrEqual(t, rwCountJobs(ds.db, "run_id = '"+runID.String()+"' AND state IN ('offered','running')"), 1)
			assert.Equal(t, runner.CapacityProbation, rwSourceHealth(t, ds, rwAnthropic).Capacity, "capacity stays probation until the step succeeds")

			// Another monitor pass and a still-failing refresh tick keep at most
			// one exact-model step in flight and never manufacture availability.
			versBefore, _, _ := runnerFake.counts()
			healthTicks <- time.Now()
			inventoryTicks <- time.Now()
			require.Eventually(t, func() bool {
				versNow, _, _ := runnerFake.counts()
				return versNow > versBefore
			}, 5*time.Second, 20*time.Millisecond, "the periodic refresh retried while failing")
			time.Sleep(200 * time.Millisecond)
			calls, active, maxActive := runnerFake.modelConcurrency()
			assert.Equal(t, 1, calls, "no second model step or confirmation was launched")
			assert.Equal(t, 1, active)
			assert.Equal(t, 1, maxActive, "at most one in-flight exact-model confirmation or probation step")
			assert.Equal(t, 0, rwCountJobs(ds.db, "operation_id = 'probe/confirm'"))
			assert.Equal(t, runner.CapacityProbation, rwSourceHealth(t, ds, rwAnthropic).Capacity)
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin))

			// Only the successful exact-model ordinary step recovers capacity.
			close(modelGate)
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, runID).State)
			require.Eventually(t, func() bool {
				return rwSourceHealth(t, ds, rwAnthropic).Capacity == runner.CapacityAvailable
			}, 5*time.Second, 20*time.Millisecond)
			finalHealth, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, runner.AuthOK, finalHealth.Health.Auth)
			assert.Equal(t, runner.CapacityAvailable, finalHealth.Health.Capacity)
			assert.Nil(t, finalHealth.Health.ResetAt)

			byNode := requireStartupJobsCompleted(t, ds, runID)
			assert.Equal(t, rwAnthropic, byNode["ask"].SourceID)
			assert.Equal(t, string(runner.BuiltInRunnerID), string(byNode["ask"].RunnerID))
			var requirements runner.ExecRequirements
			var rawRequirements string
			require.NoError(t, ds.db.QueryRow(`SELECT requirements FROM runner_jobs WHERE id = ?`, byNode["ask"].ID.String()).Scan(&rawRequirements))
			require.NoError(t, json.Unmarshal([]byte(rawRequirements), &requirements))
			assert.Equal(t, "claude-sonnet-4-5", requirements.Model)
			execs, err := ds.nodeExecRepo.ListByInstance(admin, runID)
			require.NoError(t, err)
			byExec := map[string]instance.NodeExecution{}
			for _, e := range execs {
				byExec[e.NodeID] = e
			}
			assert.Equal(t, map[string]any{"response": "ok"}, byExec["ask"].Output)
			assert.Equal(t, map[string]any{"answer": float64(42)}, byExec["run"].Output)
			assert.GreaterOrEqual(t, countPoolEvents(t, ds, rwAnthropic, runner.EventSourceHealthChanged, "%probation%"), 1, "durable probation event was recorded")
			assert.GreaterOrEqual(t, countPoolEvents(t, ds, rwAnthropic, runner.EventSourceRecovered, ""), 1, "recovery event reached the sink")
			assert.Equal(t, 1, maxActive, "recovery never oversubscribed the probation slot")
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin), "recovery completed while refresh still failed")

			// Releasing the fault lets the normal inventory retry clear status.
			dropPeriodicFault()
			inventoryTicks <- time.Now()
			restored, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restored.LastError)
			_, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
			require.NoError(t, err)
			found := false
			for _, s := range sources {
				if s.ID == rwAnthropic {
					found = true
					assert.Equal(t, runner.CapacityAvailable, s.Health.Capacity)
				}
			}
			assert.True(t, found, "released inventory refresh restored the built-in source")
		})
	}

	t.Run("due_reset_waits_for_first_registration", func(t *testing.T) {
		f := newStartupFixture(t, probeInterval)
		clock := &recoveryClock{t: base}
		reset := base.Add(time.Hour)
		seedPersistedExhaustedInventory(t, f, clock, &reset)

		var fetches, providerCalls atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		healthTicks := make(chan time.Time, 16)
		inventoryTicks := make(chan time.Time, 16)
		deps := recoveryDeps(f, runnerFake, clock, healthTicks, inventoryTicks, &fetches, &providerCalls)
		ds, err := startMCPStack(context.Background(), f.configPath, deps)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		admin := adminCtxForLocalUser(t, ds)
		healthBefore, err := ds.runners.registry.GetSource(admin, rwAnthropic)
		require.NoError(t, err)

		dropFault := installBuiltinSourceFault(t, ds.db, "arbitron-task4-due-reset")
		pipe := startStartupPipe(t, ds)
		pipe.initialize(2 * time.Second)
		pipe.initialized()
		_, _ = waitRegistrationState(t, ds, admin, "failing", 10*time.Second)

		// Even with the reset due, the automatic monitor neither probes nor
		// advances the stale row while first registration is incomplete.
		clock.Set(reset.Add(time.Minute))
		healthTicks <- time.Now()
		time.Sleep(200 * time.Millisecond)
		_, auth, models := runnerFake.counts()
		assert.Zero(t, auth)
		assert.Zero(t, models)
		held, err := ds.runners.registry.GetSource(admin, rwAnthropic)
		require.NoError(t, err)
		assert.Equal(t, runner.CapacityExhausted, held.Health.Capacity)
		assert.Equal(t, healthBefore.Health.Revision, held.Health.Revision)
		assert.True(t, reset.Equal(*held.Health.ResetAt))
		assert.Equal(t, 0, rwCountJobs(ds.db, "operation_id = 'probe/confirm'"))
		dropFault()
	})
}
