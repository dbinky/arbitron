package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/arbitron/arbitron/adapter/claudecli"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/queue"
)

// ModelDependencies replaces external I/O only, never model orchestration or persistence.
// Zero fields retain the production transport, launcher and clock defaults.
type ModelDependencies struct {
	FetchTransport        http.RoundTripper
	ProviderTransport     http.RoundTripper
	AnnouncementTransport http.RoundTripper
	// TeamsTransport nil uses the production SSRF-guarded Teams client.
	TeamsTransport http.RoundTripper
	Runner         claudecli.CommandRunner
	Now            func() time.Time
	NewTicker      func(time.Duration) (<-chan time.Time, func())
	RunnerTicker   func(time.Duration) (<-chan time.Time, func())
	// RunnerNow overrides the runner pool's shared clock (inventory sync,
	// registration status, health monitor and dispatcher). Nil retains time.Now.
	RunnerNow func() time.Time
	// RunnerHealthTicker overrides only the health monitor's tick channel,
	// preserving the production cadence. Nil retains time.NewTicker.
	RunnerHealthTicker func(time.Duration) (<-chan time.Time, func())
	// HubTickDone and DrainTickDone observe completed automatic Hub/Drain
	// worker passes for startup regressions. Nil retains no observer.
	HubTickDone      func()
	DrainTickDone    func()
	ModelStateSecret []byte

	// unownedTestPeer marks a test-only peer stack that shares a database
	// another process already owns (the real binary or the primary test
	// stack). It suppresses the owner lock; no non-test code sets it, which
	// TestOwnerLock_UnownedPeerOnlyInTests enforces.
	unownedTestPeer bool
}

// Start is the single serving lifecycle for HTTP and standalone MCP. Build has
// installed every required collaborator, including the final durable announcer,
// before any seed collection, recovery or background work is admitted here.
func (ds *domainStack) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ds.lifecycleMu.Lock()
	if ds.closed {
		ds.lifecycleMu.Unlock()
		return errors.New("domain stack closed")
	}
	if done := ds.startDone; done != nil {
		ds.lifecycleMu.Unlock()
		select {
		case <-done:
			return ds.startErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	ds.lifecycleCancel = cancel
	ds.lifecycleCtx = ctx
	ds.startDone = make(chan struct{})
	ds.lifecycleMu.Unlock()
	// Bootstrap and manual work use the same coordinator-owned context. Closing
	// it on lifecycle cancellation also joins work whose caller has gone away.
	stop := context.AfterFunc(ctx, ds.modelRefresh.coordinator.Close)
	err := ds.startInteractiveTurns(ctx)
	if err == nil {
		err = ds.startWork(ctx)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		ds.modelRefresh.coordinator.Close()
		stop()
	}
	ds.lifecycleMu.Lock()
	ds.startErr = err
	close(ds.startDone)
	ds.lifecycleMu.Unlock()
	return err
}

func (ds *domainStack) startRuntime(ctx context.Context, mode identity.Mode, spawn *engine.SpawnWaitReconciler, orphan *engine.OrphanedChildReconciler) error {
	// Repair direct and cycle publications before any recovered execution can
	// resolve a profile. This is local recovery only; discovery never gates
	// readiness (see startScheduled below).
	if err := ds.modelRefresh.startupPass(ctx); err != nil {
		return err
	}
	schedulerCtx, schedulerCancel := context.WithCancel(ctx)
	ds.schedulerCancel = schedulerCancel
	ds.scheduler.Start(schedulerCtx)
	// Establish restart grace before liveness can declare a held remote job lost.
	if ds.mobility != nil {
		if err := ds.mobility.Recovery.Recover(ctx); err != nil {
			return fmt.Errorf("preparing pool recovery: %w", err)
		}
	}
	if ds.remote != nil {
		ds.remote.Hub.Start(ctx)
		ds.remote.Telemetry.Start(ctx)
	}
	// Re-enter running steps before reconciling waiting parents and groups.
	if ds.mobility != nil {
		if err := ds.eng.RecoverRunningInstances(ctx, ds.mobility.Recovery); err != nil {
			return fmt.Errorf("recovering running instances: %w", err)
		}
	} else if err := ds.eng.RecoverCrashedInstancesContext(ctx); err != nil {
		return fmt.Errorf("recovering crashed instances: %w", err)
	}
	if ds.mobility != nil {
		// Own the ticker for the entire serving lifecycle, not just startup.
		ds.background.Go(func() {
			ticks := time.NewTicker(checkpointPruneInterval)
			defer ticks.Stop()
			<-startCheckpointPruner(ctx, ds.mobility.CheckpointStore, ticks.C, time.Now, ds.logger)
		})
	}
	// Source inventory and health probing are admitted together at transport
	// readiness (startReadyWorkers), after crash recovery.
	if ds.mobility != nil {
		if err := ds.mobility.Removal.RetryDeferred(ctx); err != nil {
			ds.logger.Warn("retrying workspace removals at startup", "error", err)
		}
		ds.mobility.Drain.Start(ctx)
	}
	if err := spawn.Reconcile(ctx); err != nil {
		ds.logger.Error("spawn-wait reconciliation incomplete", "error", err)
	}
	// Group recovery runs after running steps have been re-entered. Every decision and wake is idempotent (the run's own state and the
	// continuation/actions flags guard it), so a task the queue admits meanwhile
	// is safe; a failed pass is retried by the sweep below.
	if ds.groupCoord != nil {
		if err := ds.groupCoord.Reconcile(ctx); err != nil {
			ds.logger.Error("parallel-group reconciliation incomplete", "error", err)
		}
	}
	// File gathers recover after interrupted tasks are coordinated, under the
	// executor's shared gather gate.
	if ds.gatherReconciler != nil {
		if err := ds.gatherReconciler.Reconcile(ctx); err != nil {
			ds.logger.Error("parallel-group file-gather reconciliation incomplete", "error", err)
		}
	}
	if err := ds.queueMgr.RecoverTimers(ctx); err != nil {
		return fmt.Errorf("recovering timers: %w", err)
	}
	if err := ds.queueMgr.RecoverWebhooks(ctx); err != nil {
		return fmt.Errorf("recovering webhooks: %w", err)
	}
	// The hold watcher starts only after queue recovery, so a held restart has
	// already installed the admission gate without starting anything. Its first
	// clear sample drains work that was held before this process started.
	if ds.queueHold != nil {
		ds.holdWatcher = queue.NewHoldWatcher(ds.queueHold, ds.queueMgr, 2*time.Second)
		ds.holdWatcher.Start(ctx)
	}
	if err := ds.scheduleEval.Recover(ctx); err != nil {
		ds.logger.Error("recovering schedules", "error", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ds.scheduleEval.Start(ctx)
	// The layout worker starts after recovery, like the evaluator; Close stops
	// it after execution drains and before the database closes.
	ds.layout.start(ds.logger)
	// Recovery sweeps run on recoveryWG so Close can join them with a bounded
	// wait before the database closes. The lifecycle context ends them.
	ds.recoveryWG.Go(func() { sweepSpawnReconcilers(ctx, spawn, orphan, spawnSweepInterval, ds.logger) })
	if ds.groupCoord != nil {
		ds.recoveryWG.Go(func() { sweepGroupReconciler(ctx, ds.groupCoord, groupSweepInterval, ds.logger) })
	}
	if ds.gatherReconciler != nil {
		ds.recoveryWG.Go(func() { sweepGroupReconciler(ctx, ds.gatherReconciler, groupSweepInterval, ds.logger) })
		// Subscribe so terminal events promptly abort/prune instead of waiting
		// for the periodic sweep.
		ds.groupWatchDone = ds.gatherReconciler.Watch(ctx)
	}
	if mode == identity.ModeOrg {
		ds.background.Add(2)
		go func() {
			defer ds.background.Done()
			adaptsqlite.SweepExpiredSessions(ctx, ds.sessionRepo, time.Duration(ds.cfg.Auth.Session.TTLSeconds)*time.Second, ds.logger)
		}()
		go func() {
			defer ds.background.Done()
			sweepExpiredDeviceCodes(ctx, ds.deviceSvc, deviceCodeSweepInterval, ds.logger)
		}()
	}
	return nil
}

// transportReady reports whether this stack's transport admission boundary
// has been reached. It is passive and safe from any goroutine.
func (ds *domainStack) transportReady() bool {
	if ds == nil || ds.readiness == nil {
		return true
	}
	return ds.readiness.Ready()
}

// lifecycleContext returns the root serving context installed by Start.
func (ds *domainStack) lifecycleContext() context.Context {
	ds.lifecycleMu.Lock()
	defer ds.lifecycleMu.Unlock()
	return ds.lifecycleCtx
}

// startReadyWorkers publishes transport admission and starts the admitted
// runner inventory and health workers once. The workers use the root serving
// lifecycle context, never a caller or request context. The lifecycle lock
// serializes worker start against Close so no WaitGroup Add races Wait and no
// worker starts after the stack is closed.
func (ds *domainStack) startReadyWorkers(ctx context.Context) {
	if ds == nil {
		return
	}
	ds.lifecycleMu.Lock()
	defer ds.lifecycleMu.Unlock()
	if ds.closed || ds.readyStarted {
		return
	}
	if ctx == nil {
		ctx = ds.lifecycleCtx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || (ds.lifecycleCtx != nil && ds.lifecycleCtx.Err() != nil) {
		return
	}
	if ds.readiness == nil {
		ds.readiness = newReadinessState()
	}
	ds.readyStarted = true
	// Publish admission before starting any worker, independently of
	// registration status.
	ds.readiness.Signal()
	if ds.runners != nil {
		ds.runners.startInventory(ctx, &ds.background)
		ds.runners.monitor.Start(ctx)
	}
	// Discovery is an entrypoint policy: serve owns the automatic refresh loop
	// at the same transport readiness boundary (immediate first pass in the
	// background); stdio MCP starts none, so an MCP client's handshake never
	// waits on, or multiplies, catalog probes.
	ds.startScheduledModelRefresh(ctx)
}

// startScheduledModelRefresh starts the automatic catalog loop once when this
// entrypoint owns one. Callers must have a root serving lifecycle context.
func (ds *domainStack) startScheduledModelRefresh(ctx context.Context) {
	if ds == nil || ds.noAutomaticDiscovery || ds.modelRefresh == nil {
		return
	}
	if ctx == nil {
		ctx = ds.lifecycleContext()
	}
	ds.modelRefresh.startScheduled(ctx)
}

// defaultAwaitInitialDiscovery seeds domainStack.awaitInitialDiscovery. It is
// false in production: Start and readiness never wait on discovery. The test
// package enables it so test setup helpers can await a settled first cycle
// after explicit readiness admission; startup-latency tests turn it off.
var defaultAwaitInitialDiscovery = false

// disableAutomaticDiscovery is the stdio MCP entrypoint policy. Call it before
// Start: startup then performs local publication recovery only, prepares no
// seed that needs discovery, and registers no refresh loop. Explicit
// model_catalog_* tool calls keep their discovery behavior.
func (ds *domainStack) disableAutomaticDiscovery() {
	ds.noAutomaticDiscovery = true
}
