package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"

	adaptnotif "github.com/arbitron/arbitron/adapter/notification"
	providersadapter "github.com/arbitron/arbitron/adapter/provider"
	builtinrunner "github.com/arbitron/arbitron/adapter/runner/builtin"
	runnerinventory "github.com/arbitron/arbitron/adapter/runner/inventory"
	runnerprobe "github.com/arbitron/arbitron/adapter/runner/probe"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
)

// readinessState is the stack-owned, one-way transport admission signal.
// Closing ready means the transport boundary was reached; it never reopens.
type readinessState struct {
	once  sync.Once
	ready chan struct{}
}

func newReadinessState() *readinessState {
	return &readinessState{ready: make(chan struct{})}
}

// Ready reports whether admission has been published. It is passive and safe
// for concurrent readers, including requests racing the boundary.
func (r *readinessState) Ready() bool {
	if r == nil {
		return true
	}
	select {
	case <-r.ready:
		return true
	default:
		return false
	}
}

// Signal publishes admission. It is idempotent.
func (r *readinessState) Signal() {
	if r == nil {
		return
	}
	r.once.Do(func() { close(r.ready) })
}

// registrationSyncError carries a safe stage-specific message while preserving
// the underlying chain for callers that need the saved-write/resync error. The
// coordinator never forwards that chain into lastError or logs.
type registrationSyncError struct {
	safe string
	err  error
}

func (e *registrationSyncError) Error() string { return e.err.Error() }
func (e *registrationSyncError) Unwrap() error { return e.err }

func newRegistrationSyncError(safe string, err error) error {
	return &registrationSyncError{safe: safe, err: err}
}

func registrationFailureMessage(err error) string {
	var safe *registrationSyncError
	if errors.As(err, &safe) && safe.safe != "" {
		return safe.safe
	}
	return "runner registration failed"
}

// runnerRegistration is the single boot-local coordinator for the built-in
// runner's Sync attempts. Every initial, periodic and connection-triggered
// attempt is serialized here; the boot-local first-success signal closes only
// after a complete Sync succeeds. Status is a short-held snapshot never held
// across detection, SQL or retry intervals.
type runnerRegistration struct {
	syncFn       func(context.Context) error
	admission    *readinessState
	clock        func() time.Time
	firstSuccess chan struct{}
	firstOnce    sync.Once
	mu           sync.Mutex

	statusMu sync.RWMutex
	status   runner.RegistrationStatus
	notifier *runner.PoolNotifier
}

func newRunnerRegistration(syncFn func(context.Context) error, admission *readinessState) *runnerRegistration {
	return newRunnerRegistrationWithClock(syncFn, admission, time.Now)
}

func newRunnerRegistrationWithClock(syncFn func(context.Context) error, admission *readinessState, clock func() time.Time) *runnerRegistration {
	if syncFn == nil {
		panic("arbitron: the runner registration coordinator requires a sync function")
	}
	if clock == nil {
		clock = time.Now
	}
	return &runnerRegistration{
		syncFn: syncFn, admission: admission, clock: clock, firstSuccess: make(chan struct{}),
		status: runner.RegistrationStatus{State: runner.RegistrationPending, Since: clock().UTC()},
	}
}

func (r *runnerRegistration) setNotifier(n *runner.PoolNotifier) {
	r.statusMu.Lock()
	r.notifier = n
	r.statusMu.Unlock()
}

func (r *runnerRegistration) notify() {
	r.statusMu.RLock()
	n := r.notifier
	r.statusMu.RUnlock()
	if n != nil {
		n.Notify()
	}
}

// Status returns the current registration snapshot under a short-held lock.
func (r *runnerRegistration) Status() runner.RegistrationStatus {
	r.statusMu.RLock()
	defer r.statusMu.RUnlock()
	return r.status
}

func (r *runnerRegistration) publishReady() {
	now := r.clock().UTC()
	r.statusMu.Lock()
	if r.status.State != runner.RegistrationReady || r.status.LastError != "" {
		r.status = runner.RegistrationStatus{State: runner.RegistrationReady, Since: now}
	}
	r.statusMu.Unlock()
}

func (r *runnerRegistration) publishFailing(message string) {
	now := r.clock().UTC()
	r.statusMu.Lock()
	if r.status.State == runner.RegistrationFailing {
		r.status.LastError = message
	} else {
		r.status = runner.RegistrationStatus{State: runner.RegistrationFailing, LastError: message, Since: now}
	}
	r.statusMu.Unlock()
}

// resync is the connection-store callback. Before transport admission it is a
// no-op after persistence: the first admitted Sync lists all committed writes.
func (r *runnerRegistration) resync(ctx context.Context) error {
	if r.admission != nil && !r.admission.Ready() {
		return nil
	}
	return r.syncOnce(ctx)
}

// syncOnce performs one serialized Sync attempt. A failure publishes a
// sanitized status and leaves the first-success signal untouched; a success
// publishes ready before closing the one-way first-success signal, and wakes
// placement waiters including after a retry.
func (r *runnerRegistration) syncOnce(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.syncFn(ctx); err != nil {
		r.publishFailing(registrationFailureMessage(err))
		return err
	}
	r.publishReady()
	r.firstOnce.Do(func() { close(r.firstSuccess) })
	r.notify()
	return nil
}

// FirstSuccess returns the boot-local one-way signal closed after the first
// successful complete Sync.
func (r *runnerRegistration) FirstSuccess() <-chan struct{} { return r.firstSuccess }

func (r *runnerRegistration) registered() bool {
	select {
	case <-r.firstSuccess:
		return true
	default:
		return false
	}
}

// builtinSourceSyncDeps configures the built-in runner's registration.
type builtinSourceSyncDeps struct {
	Registry  runner.Registry
	Inventory runnerinventory.Config
	// StepLimit is cfg.Runners.DefaultStepLimit. It applies when the runner row
	// is first created; UpsertRunner keeps an operator's later edits.
	StepLimit     int
	RunnerVersion string
	WorkspaceRoot string
	Logger        *slog.Logger
	Clock         func() time.Time
	// Detect reads the local inventory. Production leaves it nil, which selects
	// runnerinventory.DetectLocal; unit tests inject a fixed inventory.
	Detect func(context.Context, runnerinventory.Config) (runner.InventoryInput, error)
}

// builtinSourceSync registers the built-in runner and replaces its sources from
// harness presence plus the server's connections. It runs at boot and after
// every connection write, so a new connection is placeable immediately.
type builtinSourceSync struct {
	mu sync.Mutex
	d  builtinSourceSyncDeps
}

func newBuiltinSourceSync(d builtinSourceSyncDeps) *builtinSourceSync {
	if d.Registry == nil || d.Inventory.Connections == nil || d.Logger == nil {
		panic("arbitron: the built-in source sync requires a registry, a connection lister and a logger")
	}
	if d.Detect == nil {
		d.Detect = runnerinventory.DetectLocal
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	return &builtinSourceSync{d: d}
}

// Sync (re)registers the runner row and its sources. A harness detection
// failure degrades to connections only (subscription sources are always
// registered, annotated harness_not_found); registry or connection-list
// failures are returned.
func (s *builtinSourceSync) Sync(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, err := s.d.Detect(ctx, s.d.Inventory)
	if err != nil {
		var listErr *runnerinventory.ConnectionListError
		if errors.As(err, &listErr) {
			return newRegistrationSyncError("could not list saved connections", fmt.Errorf("listing connections for the built-in runner: %w", listErr.Err))
		}
		s.d.Logger.Error("runner inventory detection failed; registering built-in sources from connections only")
		conns, lerr := s.d.Inventory.Connections.List(ctx)
		if lerr != nil {
			return newRegistrationSyncError("could not list saved connections", fmt.Errorf("listing connections for the built-in runner: %w", lerr))
		}
		in.Connections = conns // retain successfully detected harness facts from the partial inventory
	}
	harness := map[string]string{}
	if in.ClaudeCLI != nil && in.ClaudeCLI.Version != "" {
		harness["claude-code"] = in.ClaudeCLI.Version
	}
	if in.Codex != nil && in.Codex.Version != "" {
		harness["codex"] = in.Codex.Version
	}
	now := s.d.Clock().UTC()
	if err := s.d.Registry.UpsertRunner(ctx, runner.Runner{
		ID: runner.BuiltInRunnerID, Name: "server", BuiltIn: true, StepLimit: s.d.StepLimit,
		Compat:   runner.Compatibility{State: runner.CompatCompatible},
		Liveness: runner.LivenessOnline, LastContact: &now,
		OS: runtime.GOOS, RunnerVersion: s.d.RunnerVersion, HarnessVersions: harness,
		WorkspaceRoot: s.d.WorkspaceRoot,
	}); err != nil {
		return newRegistrationSyncError("could not register the built-in runner", fmt.Errorf("registering the built-in runner: %w", err))
	}
	if err := s.d.Registry.ReplaceSources(ctx, runner.BuiltInRunnerID, runner.BuiltInSources(in)); err != nil {
		return newRegistrationSyncError("could not register the built-in runner's sources", fmt.Errorf("registering the built-in runner's sources: %w", err))
	}
	return nil
}

// syncingConnStore is the store behind the connection admin service: after a
// successful create/update/delete it refreshes the built-in runner's sources.
// Reads pass straight through.
type syncingConnStore struct {
	provider.ConnectionStore
	sync func(context.Context) error
}

func newSyncingConnStore(store provider.ConnectionStore, sync func(context.Context) error) syncingConnStore {
	if store == nil || sync == nil {
		panic("arbitron: the syncing connection store requires a store and a sync function")
	}
	return syncingConnStore{ConnectionStore: store, sync: sync}
}

func (s syncingConnStore) Create(ctx context.Context, c provider.Connection, apiKey string) error {
	if err := s.ConnectionStore.Create(ctx, c, apiKey); err != nil {
		return err
	}
	return s.resync(ctx)
}

func (s syncingConnStore) Update(ctx context.Context, c provider.Connection, apiKey *string) error {
	if err := s.ConnectionStore.Update(ctx, c, apiKey); err != nil {
		return err
	}
	return s.resync(ctx)
}

func (s syncingConnStore) Delete(ctx context.Context, name string) error {
	if err := s.ConnectionStore.Delete(ctx, name); err != nil {
		return err
	}
	return s.resync(ctx)
}

func (s syncingConnStore) resync(ctx context.Context) error {
	if err := s.sync(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("connection change saved, but the built-in runner's sources were not refreshed (repeat the change to retry): %w", err)
	}
	return nil
}

func (s *runnerStack) startInventory(ctx context.Context, wg *sync.WaitGroup) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		run := func() {
			if err := s.refreshInventory(ctx); err != nil {
				if ctx.Err() == nil {
					slog.Warn("runner inventory refresh failed", "reason", registrationFailureMessage(err))
				}
			} else if s.notifier != nil {
				s.notifier.Notify()
			}
		}
		// Immediate first admitted Sync, then the existing probe interval.
		run()
		newTicker := s.newTicker
		if newTicker == nil {
			newTicker = func(d time.Duration) (<-chan time.Time, func()) {
				t := time.NewTicker(d)
				return t.C, t.Stop
			}
		}
		ticks, stop := newTicker(s.inventoryInterval)
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				run()
			}
		}
	}()
}

// runnerStackDeps are the root values the runner pool is assembled from.
type runnerStackDeps struct {
	Config           config.RunnersConfig
	RefreshInventory func(context.Context) error
	DB               *sql.DB
	Bus              engine.EventBus
	Registry         runner.Registry
	Factory          *providersadapter.Factory        // undecorated chat + agent selectors
	Streams          engine.InteractiveStreamSelector // undecorated interactive selector
	// Built-in selectors launch through Supervisor; probes keep Factory/Streams.
	BuiltinFactory      *providersadapter.Factory
	BuiltinStreams      engine.InteractiveStreamSelector
	Supervisor          *builtinrunner.ProcessSupervisor
	DefaultAgentBackend string
	Process             engine.ProcessRunner // the local process runner
	Probers             map[runner.CredentialKind]runner.SourceProber
	Confirmer           *runnerprobe.DispatchConfirmer
	ProbeCommits        *adaptsqlite.ProbeCommitRepo
	Alerts              *adaptnotif.SourceAlerts
	Audit               runner.AuditRecorder
	Instances           instance.InstanceRepository
	Clock               func() time.Time
	ServerRoot          string
	Logger              *slog.Logger
	RequiredModels      runner.RequiredModelSource
	Homes               *adaptsqlite.WorkspaceHomeRepo
	Leases              runner.ResourceLeaseStore
	TransportReady      func() bool
	InventoryTicker     func(time.Duration) (<-chan time.Time, func())
	Registration        *runnerRegistration
	MonitorTicker       func(time.Duration) (<-chan time.Time, func())
	HubTickDone         func()
	LLMTimeout          time.Duration
}

func registrationReaderFor(r *runnerRegistration) runner.RegistrationReader {
	if r == nil {
		return nil
	}
	return r
}

// runnerStack is the assembled Phase 1 pool: one built-in runner behind the
// dispatcher, plus the routed ports the executors use.
type runnerStack struct {
	refreshInventory  func(context.Context) error
	registration      *runnerRegistration
	inventoryInterval time.Duration
	newTicker         func(time.Duration) (<-chan time.Time, func())
	stopWake          func()
	registry          runner.Registry
	ledger            *adaptsqlite.RunnerLedgerRepo
	recorder          *runner.EventRecorder
	notifier          *runner.PoolNotifier
	projector         *runner.ExecutionStatusProjector
	monitor           *runner.HealthMonitor
	dispatcher        *runner.StepDispatcher
	service           *runner.Service
	alerts            *adaptnotif.SourceAlerts
	remote            *remoteRunnerStack
	// Routed: every model/process step the executors run goes through the dispatcher.
	chats   engine.ChatProviderSelector
	agents  engine.AgentProviderSelector
	streams engine.InteractiveStreamSelector
	process engine.ProcessRunner
	// Undecorated selectors for read-only probe/inventory/refresh paths (no slot).
	innerChats   engine.ChatProviderSelector
	innerAgents  engine.AgentProviderSelector
	innerStreams engine.InteractiveStreamSelector
}

func newRunnerStack(d runnerStackDeps) (*runnerStack, error) {
	if err := d.Config.Validate(); err != nil {
		panic(err)
	}
	if d.RefreshInventory == nil || d.Registry == nil || d.Factory == nil || d.Streams == nil || d.BuiltinFactory == nil || d.BuiltinStreams == nil || d.Supervisor == nil || d.Process == nil || d.Confirmer == nil || d.ProbeCommits == nil || d.Alerts == nil || d.Audit == nil || d.Instances == nil {
		panic("arbitron: incomplete runner stack")
	}
	for _, kind := range []runner.CredentialKind{runner.CredAnthropicSubscription, runner.CredOpenAISubscription, runner.CredLunaRoute} {
		if d.Probers[kind] == nil {
			panic("arbitron: incomplete runner stack")
		}
	}
	clock := d.Clock
	if clock == nil {
		clock = time.Now
	}
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	millis := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }

	ledger := adaptsqlite.NewRunnerLedgerRepo(d.DB)
	poolEvents := adaptsqlite.NewPoolEventRepo(d.DB)
	recorder := runner.NewEventRecorder(poolEvents, d.Bus, d.Config.EventRetention, clock)
	notifier := runner.NewPoolNotifier()
	if d.Registration != nil {
		d.Registration.setNotifier(notifier)
	}
	projector := runner.NewExecutionStatusProjector(ledger)
	monitor := runner.NewHealthMonitor(runner.MonitorDeps{
		Registry: d.Registry, Probers: d.Probers, Confirm: d.Confirmer, Alerts: d.Alerts,
		Events: recorder, Notifier: notifier, Clock: clock,
		Interval: seconds(d.Config.ProbeIntervalSeconds), Jitter: seconds(d.Config.ProbeJitterSeconds),
		Registration: registrationReaderFor(d.Registration),
		Ticker:       d.MonitorTicker,
	})
	builtin := builtinrunner.New(builtinrunner.Deps{Chats: d.BuiltinFactory, Agents: d.BuiltinFactory, Streams: d.BuiltinStreams, Process: d.Process,
		Confirmations: runnerprobe.NewConfirmationExecutor(d.Factory)})
	remoteStack, err := wireRemoteRunners(remoteRunnerInputs{
		DB: d.DB, Runners: d.Config, ServerRoot: d.ServerRoot, Registry: d.Registry, Ledger: ledger,
		Events: recorder, Health: monitor, Notifier: notifier, Audit: d.Audit, Builtin: builtin,
		Logger: d.Logger, Clock: clock, RequiredModels: d.RequiredModels, Homes: d.Homes, Leases: d.Leases,
		HubTickDone: d.HubTickDone,
	})
	if err != nil {
		return nil, fmt.Errorf("wiring remote runners: %w", err)
	}
	// Root shutdown unsubscribes after execution drains.
	wake, stopWake := notifier.Subscribe()
	dispatcher := runner.NewStepDispatcher(runner.DispatcherDeps{
		Registry: d.Registry, Ledger: ledger,
		Runners: runner.NewHealthReportingRunnerSet(remoteStack.Runners, monitor),
		Events:  recorder, Status: projector, Health: monitor,
		ProbeCommits: d.ProbeCommits,
		Telemetry:    remoteStack.Hub, Clock: clock,
		// contracts §21: a sample is fresh for three heartbeats; zero would discard every sample.
		Policy: placementPolicy(d.Config),
		// Explicit rollout mode; SetWorkspace ends it when mobility is installed.
		LegacyBuiltInWorkspace: true,
		TransientMaxAttempts:   d.Config.TransientMaxAttempts,
		BackoffMin:             millis(d.Config.TransientBackoffMinMs),
		BackoffMax:             millis(d.Config.TransientBackoffMaxMs),
		Wake:                   wake,
		Registration:           registrationReaderFor(d.Registration),
		DefaultTimeout:         d.LLMTimeout,
	})
	d.Confirmer.Attach(dispatcher)
	// Keep an absent repo a nil interface, not a typed-nil HomeStore.
	var homes runner.HomeStore
	if d.Homes != nil {
		homes = d.Homes
	}
	var registrationReader runner.RegistrationReader
	if d.Registration != nil {
		registrationReader = d.Registration
	}
	service := runner.NewService(runner.ServiceDeps{
		Registry: d.Registry, Ledger: ledger, Events: poolEvents, Recorder: recorder, Audit: d.Audit,
		Visibility: runner.NewInstanceVisibility(d.Instances), Monitor: monitor,
		Telemetry: remoteStack.Hub, Window: remoteStack.Hub,
		Homes:    homes,
		Notifier: notifier, Clock: clock,
		TransportReady: d.TransportReady,
		Registration:   registrationReader,
	})
	return &runnerStack{
		refreshInventory: d.RefreshInventory, inventoryInterval: seconds(d.Config.ProbeIntervalSeconds), newTicker: d.InventoryTicker, stopWake: stopWake,
		registration: d.Registration,
		registry:     d.Registry, ledger: ledger, recorder: recorder, notifier: notifier, projector: projector,
		monitor: monitor, dispatcher: dispatcher, service: service, alerts: d.Alerts, remote: remoteStack,
		chats:        runner.NewRoutingChatSelector(d.Factory, dispatcher, runner.HermeticChatAffinity, d.LLMTimeout),
		agents:       runner.NewRoutingAgentSelector(d.Factory, dispatcher, d.LLMTimeout),
		streams:      runner.WithDefaultAgentBackend(runner.NewRoutingStreamSelector(d.Streams, dispatcher, d.LLMTimeout), d.DefaultAgentBackend),
		process:      runner.NewRoutedProcessRunner(dispatcher),
		innerChats:   d.Factory,
		innerAgents:  d.Factory,
		innerStreams: d.Streams,
	}, nil
}
