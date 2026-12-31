package engine_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const registrationBudgetT = 10 * time.Second

// budgetRegistrationReader models the boot-local passive registration reader.
// Its FirstSuccess channel starts open regardless of persisted runner rows.
type budgetRegistrationReader struct {
	mu    sync.RWMutex
	state runner.RegistrationStatus
	first chan struct{}
	once  sync.Once
}

func newBudgetRegistrationReader() *budgetRegistrationReader {
	return &budgetRegistrationReader{
		state: runner.RegistrationStatus{State: runner.RegistrationPending, Since: time.Now().UTC()},
		first: make(chan struct{}),
	}
}

func (r *budgetRegistrationReader) Status() runner.RegistrationStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state
}

func (r *budgetRegistrationReader) FirstSuccess() <-chan struct{} { return r.first }

func (r *budgetRegistrationReader) set(state runner.RegistrationState, lastErr string) {
	r.mu.Lock()
	r.state = runner.RegistrationStatus{State: state, LastError: lastErr, Since: time.Now().UTC()}
	r.mu.Unlock()
}

func (r *budgetRegistrationReader) fail(message string) {
	r.set(runner.RegistrationFailing, message)
}

func (r *budgetRegistrationReader) markReady() {
	r.set(runner.RegistrationReady, "")
	r.once.Do(func() { close(r.first) })
}

// budgetEventBus records events and signals the durable registration wait when
// the real status projector publishes it.
type budgetEventBus struct {
	*mockEventBus
	waitCh   chan struct{}
	waitOnce sync.Once
}

func newBudgetEventBus() *budgetEventBus {
	return &budgetEventBus{mockEventBus: newMockEventBus(), waitCh: make(chan struct{})}
}

func (b *budgetEventBus) Publish(instanceID uuid.UUID, event engine.Event) {
	b.mockEventBus.Publish(instanceID, event)
	if event.Type != runner.EventExecutionStatus {
		return
	}
	st, ok := event.Data.(instance.ExecutionStatus)
	if !ok || st.State != instance.ExecWaitingCapacity || !strings.Contains(st.Reason, "registration") {
		return
	}
	b.waitOnce.Do(func() { close(b.waitCh) })
}

type budgetHealthTransitioner struct {
	mu       sync.Mutex
	outcomes []runner.SourceOutcome
}

func (h *budgetHealthTransitioner) ApplyOutcome(_ context.Context, _ runner.SourceID, o runner.SourceOutcome) error {
	h.mu.Lock()
	h.outcomes = append(h.outcomes, o)
	h.mu.Unlock()
	return nil
}

type budgetRunRecord struct {
	assignment runner.Assignment
	job        runner.StepJob
	identity   engine.StepIdentity
	workDir    string
	resource   *runner.ResourceDescriptor
	deadline   time.Time
	deadlineOK bool
	startedAt  time.Time
	ctx        context.Context
}

type budgetStepRunner struct {
	mu      sync.Mutex
	calls   []budgetRunRecord
	runFn   func(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error)
	started chan struct{}
}

func (r *budgetStepRunner) Run(ctx context.Context, a runner.Assignment, job runner.StepJob) (runner.StepOutput, error) {
	deadline, deadlineOK := ctx.Deadline()
	identity, _ := engine.StepIdentityFromContext(ctx)
	var workDir string
	if job.Chat != nil {
		workDir = job.Chat.WorkDir
	}
	var resource *runner.ResourceDescriptor
	if job.Resource != nil {
		cp := *job.Resource
		resource = &cp
	}
	rec := budgetRunRecord{
		assignment: a, job: job, identity: identity, workDir: workDir, resource: resource,
		deadline: deadline, deadlineOK: deadlineOK, startedAt: time.Now(), ctx: ctx,
	}
	r.mu.Lock()
	r.calls = append(r.calls, rec)
	fn := r.runFn
	r.mu.Unlock()
	if r.started != nil {
		select {
		case r.started <- struct{}{}:
		default:
		}
	}
	if fn == nil {
		return runner.StepOutput{}, errors.New("registration budget test runner has no run function")
	}
	return fn(ctx, a, job)
}

func (r *budgetStepRunner) records() []budgetRunRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]budgetRunRecord(nil), r.calls...)
}

type delayingProfileResolver struct {
	inner provider.ProfileResolver
	delay time.Duration
}

func (r delayingProfileResolver) Resolve(ctx context.Context, alias string) (provider.ResolvedBinding, error) {
	if r.delay > 0 {
		timer := time.NewTimer(r.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return provider.ResolvedBinding{}, ctx.Err()
		}
	}
	return r.inner.Resolve(ctx, alias)
}

type budgetPins struct {
	mu       sync.Mutex
	runCalls []string
	resCalls []string
	resPins  map[string]runner.RunnerID
	pinError error
}

func (p *budgetPins) PinFor(_ context.Context, runID uuid.UUID, nodeID string) (runner.RunnerID, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runCalls = append(p.runCalls, runID.String()+"/"+nodeID)
	return "", false, p.pinError
}

func (p *budgetPins) PinForResolution(_ context.Context, inv uuid.UUID, id engine.GroupResolutionIdentity) (runner.RunnerID, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := inv.String() + "/" + engine.ResolutionResourceID(id).String()
	p.resCalls = append(p.resCalls, key)
	pin, ok := p.resPins[key]
	return pin, ok, p.pinError
}

type budgetFixtureOpts struct {
	timeout            time.Duration
	resolverDelay      time.Duration
	sessionPins        runner.SessionPins
	stepLimit          int
	leaseStore         engine.TurnLeaseStore
	leaseTTL           time.Duration
	baseCtx            context.Context
	stagingDir         string
	resolutionResource bool
}

type registrationBudgetFixture struct {
	t             *testing.T
	timeout       time.Duration
	groups        *memGroupRuns
	db            *sql.DB
	instances     *adaptsqlite.InstanceRepo
	nodeExecs     *adaptsqlite.NodeExecutionRepo
	invocations   *adaptsqlite.InvocationRepo
	registry      *adaptsqlite.RunnerRegistryRepo
	ledger        *adaptsqlite.RunnerLedgerRepo
	poolEvents    *adaptsqlite.PoolEventRepo
	bus           *budgetEventBus
	poolNotifier  *runner.PoolNotifier
	dispatcher    *runner.StepDispatcher
	stepRunner    *budgetStepRunner
	innerSelector *fakeStreamSelector
	streams       engine.InteractiveStreamSelector
	bridge        *engine.GroupResolutionBridge
	files         *ownerScopedFileReader
	bridgeNotify  *recordingNotifier
	registration  *budgetRegistrationReader
	pins          *budgetPins
	parent        *instance.Instance
	parentID      uuid.UUID
	ownerID       uuid.UUID
	runID         uuid.UUID
	invocation    engine.Invocation
	waitTrace     uuid.UUID
	handle        engine.GatherHandle
	run           *instance.GroupRun
	resource      engine.ResolutionResource
}

func newRegistrationBudgetFixture(t *testing.T, opts budgetFixtureOpts) *registrationBudgetFixture {
	t.Helper()
	if opts.timeout <= 0 {
		opts.timeout = registrationBudgetT
	}
	if opts.stepLimit < 1 {
		opts.stepLimit = 8
	}
	if opts.stagingDir == "" {
		opts.stagingDir = groupStagingDir
	}
	runID := uuid.New()
	var resolutionResource engine.ResolutionResource
	if opts.resolutionResource {
		identity := engine.GroupResolutionIdentity{GroupRunID: runID, MergeIndex: 1, Attempt: 1, TaskKey: "b", Open: true}
		rid := engine.ResolutionResourceID(identity)
		resolutionResource = engine.ResolutionResource{
			ID: rid, Identity: identity, SourceDir: "/ws/.group-backing/source-gather-1",
			WorkDir: "/ws/.runner-resources/resolutions/" + rid.String(),
		}
		opts.stagingDir = resolutionResource.WorkDir
	}
	ctx := opts.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := adaptsqlite.Open(":memory:")
	require.NoError(t, err)
	require.NoError(t, adaptsqlite.RunMigrations(db))

	instances := adaptsqlite.NewInstanceRepo(db)
	nodeExecs := adaptsqlite.NewNodeExecutionRepo(db)
	invocations := adaptsqlite.NewInvocationRepo(db)
	registry := adaptsqlite.NewRunnerRegistryRepo(db)
	ledger := adaptsqlite.NewRunnerLedgerRepo(db)
	poolEvents := adaptsqlite.NewPoolEventRepo(db)
	users := adaptsqlite.NewUserRepo(db)
	owner, err := users.GetDefaultUser(ctx)
	require.NoError(t, err)

	node := "g1"
	parent := &instance.Instance{
		ID: uuid.New(), OwnerID: owner, WorkflowName: "wf", State: instance.StateRunning,
		CurrentNodeID: &node, Variables: map[string]any{"workspace": "/ws/parent"},
		WorkflowSnapshot: map[string]any{"name": "wf"},
		Priority:         instance.PriorityNormal,
		ModelPins:        map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}
	require.NoError(t, instances.Create(ctx, parent))
	parent, err = instances.Get(ctx, parent.ID)
	require.NoError(t, err)
	inv, err := invocations.Begin(ctx, parent.ID, node)
	require.NoError(t, err)

	gatherID := uuid.New()
	run := &instance.GroupRun{
		ID: runID, ParentInstanceID: parent.ID, NodeID: node, Attempt: 1,
		CompletionRule: workflow.GroupRuleAllSucceed, GatherMode: workflow.GroupGatherResultsAndFiles,
		Config:            map[string]any{"resolverProfile": groupResolverProfile},
		WorkspaceSnapshot: "snap-1", State: instance.GroupRunResolvingConflicts,
		Gather: &instance.GatherReport{
			Mode: workflow.GroupGatherResultsAndFiles, State: "resolving", MergeIndex: 1,
			Handle: map[string]any{
				"snapshotHandle": "snap-1", "gatherId": gatherID.String(), "stagingDir": opts.stagingDir,
				"rollbackRef": "refs/arbitron/rollback/x", "parentDir": "/ws/parent",
			},
			Tasks: []instance.GatherTaskReport{
				{Key: "a", Merged: true, Reason: "merged cleanly"},
				{Key: "b", ConflictPaths: []string{"shared.txt"}},
			},
			Attempts: []instance.ResolutionAttempt{
				{MergeIndex: 1, Attempt: 1, TaskKey: "b", ConflictPaths: []string{"shared.txt"}, StartedAt: time.Now().UTC()},
			},
		},
	}
	groups := newMemGroupRuns()
	groups.put(run)

	waitTrace := uuid.New()
	require.NoError(t, nodeExecs.Create(ctx, &instance.NodeExecution{
		ID: waitTrace, InstanceID: parent.ID, NodeID: node, Attempt: 1, Status: instance.NodeStatusSucceeded,
		Output: map[string]any{"groupRunId": run.ID.String(), "state": "waiting"}, StartedAt: time.Now(),
	}))

	now := time.Now()
	require.NoError(t, registry.UpsertRunner(ctx, runner.Runner{
		ID: runner.BuiltInRunnerID, Name: "server", BuiltIn: true, StepLimit: opts.stepLimit,
		Compat: runner.Compatibility{State: runner.CompatCompatible}, Liveness: runner.LivenessOnline,
		LastContact: &now, OS: "linux", WorkspaceRoot: "/ws",
	}))
	source := runner.Source{
		ID:       runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredAnthropicSubscription, ""),
		RunnerID: runner.BuiltInRunnerID, Kind: runner.CredAnthropicSubscription,
		Families: []modelidentity.Family{"anthropic"}, Backends: []string{"claude-code"},
		Models: []string{"claude-sonnet-4-5"},
		Health: runner.SourceHealth{Auth: runner.AuthOK, Capacity: runner.CapacityAvailable},
	}
	require.NoError(t, registry.ReplaceSources(ctx, runner.BuiltInRunnerID, []runner.Source{source}))

	reg := newBudgetRegistrationReader()
	bus := newBudgetEventBus()
	poolNotifier := runner.NewPoolNotifier()
	wake, unsub := poolNotifier.Subscribe()
	recorder := runner.NewEventRecorder(poolEvents, bus, 1000, time.Now)
	projector := runner.NewExecutionStatusProjector(ledger)
	health := &budgetHealthTransitioner{}
	stepRunner := &budgetStepRunner{started: make(chan struct{}, 8)}
	deps := runner.DispatcherDeps{
		Registry: registry, Ledger: ledger, Runners: runner.StaticRunnerSet{runner.BuiltInRunnerID: stepRunner},
		Events: recorder, Status: projector, Health: health, Telemetry: runner.EmptyTelemetry{},
		Clock: time.Now, TransientMaxAttempts: 3, BackoffMin: time.Second, BackoffMax: 30 * time.Second,
		Wake: wake, Registration: reg, DefaultTimeout: opts.timeout,
	}
	var pins *budgetPins
	if opts.sessionPins != nil {
		deps.SessionPins = opts.sessionPins
		pins, _ = opts.sessionPins.(*budgetPins)
	}
	dispatcher := runner.NewStepDispatcher(deps)
	inner := &fakeStreamSelector{chatProv: newMockStreamingChatProvider(), agentProv: newMockStreamingChatProvider()}
	streams := runner.WithDefaultAgentBackend(runner.NewRoutingStreamSelector(inner, dispatcher, opts.timeout), "claude-code")

	files := newOwnerScopedFileReader()
	bridgeNotify := &recordingNotifier{}
	resolver := provider.ProfileResolver(newFakeResolver(provider.Profile{
		Alias: groupResolverProfile, Kind: provider.ProfileKindAgent,
		Model: "claude-sonnet-4-5", AllowedTools: []string{"Read", "Edit"},
	}))
	if opts.resolverDelay > 0 {
		resolver = delayingProfileResolver{inner: resolver, delay: opts.resolverDelay}
	}
	waker := &fakeNodeWaker{instances: newMockInstanceRepo()}
	queue := newMockQueueManager()
	bridge := engine.NewGroupResolutionBridge(groups, instances, nodeExecs, resolver, streams, files, bridgeNotify, bus, waker, queue, opts.timeout)
	bridge.SetInvocationStore(invocations)
	if opts.leaseStore != nil {
		bridge.SetTurnLeases(opts.leaseStore, opts.leaseTTL)
	}

	f := &registrationBudgetFixture{
		t: t, timeout: opts.timeout, groups: groups, db: db, instances: instances, nodeExecs: nodeExecs,
		invocations: invocations, registry: registry, ledger: ledger, poolEvents: poolEvents, bus: bus,
		poolNotifier: poolNotifier, dispatcher: dispatcher, stepRunner: stepRunner, innerSelector: inner,
		streams: streams, bridge: bridge, files: files, bridgeNotify: bridgeNotify, registration: reg,
		pins: pins, parent: parent, parentID: parent.ID, ownerID: parent.OwnerID, runID: run.ID,
		invocation: inv, waitTrace: waitTrace,
		handle: engine.GatherHandle{
			SnapshotHandle: "snap-1", GatherID: gatherID, StagingDir: opts.stagingDir,
			RollbackRef: "refs/arbitron/rollback/x", ParentDir: "/ws/parent",
		},
		run: run, resource: resolutionResource,
	}
	t.Cleanup(func() {
		dispatcher.Close()
		unsub()
		_ = db.Close()
	})
	return f
}

func (f *registrationBudgetFixture) request() engine.ResolutionRequest {
	return engine.ResolutionRequest{
		Handle: f.handle, MergeIndex: 1, Attempt: 1, TaskKey: "b", TaskRef: "refs/arbitron/tasks/b",
		ConflictPaths: []string{"shared.txt"},
	}
}

func (f *registrationBudgetFixture) sessionRows() []instance.NodeExecution {
	rows, err := f.nodeExecs.ListByInstance(context.Background(), f.parentID)
	require.NoError(f.t, err)
	var out []instance.NodeExecution
	for _, e := range rows {
		if e.NodeID == "g1" && e.LLMConversation != nil && e.LLMConversation["kind"] == engine.ConversationKindGroupResolution {
			out = append(out, e)
		}
	}
	return out
}

func (f *registrationBudgetFixture) jobs() []runner.Job {
	jobs, err := f.ledger.ListByRun(context.Background(), f.parentID)
	require.NoError(f.t, err)
	return jobs
}

func (f *registrationBudgetFixture) resolutionJobs() []runner.Job {
	var out []runner.Job
	for _, j := range f.jobs() {
		if strings.HasPrefix(j.Key.OperationID, "resolution/") {
			out = append(out, j)
		}
	}
	return out
}

func (f *registrationBudgetFixture) activeSlots() int {
	snap, err := f.registry.Snapshot(context.Background())
	require.NoError(f.t, err)
	return snap.SlotsInUse[runner.BuiltInRunnerID]
}

func closedOnce(fn func()) func() {
	var once sync.Once
	return func() { once.Do(fn) }
}

type budgetHarness struct {
	f           *registrationBudgetFixture
	stream      chan engine.ChatChunk
	closeStream func()
	stop        chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
}

func newBudgetHarness(f *registrationBudgetFixture) *budgetHarness {
	stream := make(chan engine.ChatChunk)
	return &budgetHarness{
		f: f, stream: stream, closeStream: closedOnce(func() { close(stream) }),
		stop: make(chan struct{}),
	}
}

func (h *budgetHarness) returnStream() {
	h.f.stepRunner.runFn = func(context.Context, runner.Assignment, runner.StepJob) (runner.StepOutput, error) {
		return runner.StepOutput{Stream: h.stream}, nil
	}
}

func (h *budgetHarness) finish() {
	h.stopOnce.Do(func() { close(h.stop) })
	h.wg.Wait()
	h.closeStream()
	synctest.Wait()
}

func (h *budgetHarness) send(chunk engine.ChatChunk) bool {
	select {
	case h.stream <- chunk:
		return true
	case <-h.stop:
		return false
	}
}

type budgetWaitObs struct {
	at       time.Time
	job      runner.Job
	runCalls int
	sessions int
}

type budgetRunObs struct {
	at     time.Time
	record budgetRunRecord
}

func assertNoSessionArtifacts(t *testing.T, f *registrationBudgetFixture) {
	t.Helper()
	assert.Empty(t, f.sessionRows())
	assert.Empty(t, f.bridgeNotify.all())
	assert.Empty(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict))
}

func assertAbandonedRegistrationJob(t *testing.T, f *registrationBudgetFixture) runner.Job {
	t.Helper()
	jobs := f.resolutionJobs()
	require.Len(t, jobs, 1)
	job := jobs[0]
	assert.Equal(t, runner.JobFailed, job.State)
	assert.Nil(t, job.Wait)
	attempts, err := f.ledger.Attempts(context.Background(), job.ID)
	require.NoError(t, err)
	assert.Empty(t, attempts)
	return job
}

func assertFailedAssignedJob(t *testing.T, f *registrationBudgetFixture) runner.Job {
	t.Helper()
	jobs := f.resolutionJobs()
	require.Len(t, jobs, 1)
	job := jobs[0]
	assert.Equal(t, runner.JobFailed, job.State)
	assert.Nil(t, job.Wait)
	attempts, err := f.ledger.Attempts(context.Background(), job.ID)
	require.NoError(t, err)
	assert.Len(t, attempts, 1)
	return job
}

func budgetRecv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	timer := time.NewTimer(4 * registrationBudgetT)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestGroupResolutionRegistrationBudgetRoot(t *testing.T) {
	for _, tc := range []struct {
		name          string
		resolverDelay time.Duration
		successAfter  time.Duration
		wantDoneAfter time.Duration
	}{
		{name: "immediate preparation", resolverDelay: 0, successAfter: 8 * registrationBudgetT / 10, wantDoneAfter: 9 * registrationBudgetT / 10},
		{name: "preparation counts against first budget", resolverDelay: 8 * registrationBudgetT / 10, successAfter: 15 * registrationBudgetT / 100, wantDoneAfter: 9 * registrationBudgetT / 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
					timeout: registrationBudgetT, resolverDelay: tc.resolverDelay,
				})
				streamCh := make(chan engine.ChatChunk)
				closeStream := closedOnce(func() { close(streamCh) })
				stop := make(chan struct{})
				var stopOnce sync.Once
				stopOrchestrator := func() { stopOnce.Do(func() { close(stop) }) }
				var wg sync.WaitGroup
				f.stepRunner.runFn = func(context.Context, runner.Assignment, runner.StepJob) (runner.StepOutput, error) {
					return runner.StepOutput{Stream: streamCh}, nil
				}
				type waitObservation struct {
					at       time.Time
					jobs     []runner.Job
					runCalls int
					sessions int
				}
				t0 := time.Now()
				waitObs := make(chan waitObservation, 1)
				runnerAt := make(chan time.Time, 1)
				runnerRecords := make(chan []budgetRunRecord, 1)
				wg.Add(1)
				go func() {
					defer wg.Done()
					select {
					case <-f.bus.waitCh:
					case <-stop:
						return
					}
					waitObs <- waitObservation{at: time.Now(), jobs: f.jobs(), runCalls: len(f.stepRunner.records()), sessions: len(f.sessionRows())}
					successTimer := time.NewTimer(tc.successAfter)
					defer successTimer.Stop()
					select {
					case <-successTimer.C:
						f.registration.markReady()
					case <-stop:
						return
					}
					select {
					case <-f.stepRunner.started:
					case <-stop:
						return
					}
					runnerAt <- time.Now()
					runnerRecords <- f.stepRunner.records()
					doneTimer := time.NewTimer(tc.wantDoneAfter)
					defer doneTimer.Stop()
					select {
					case <-doneTimer.C:
					case <-stop:
						return
					}
					select {
					case streamCh <- engine.ChatChunk{Token: "Resolved shared.txt.", SessionID: "budget-session-1"}:
					case <-stop:
						return
					}
					select {
					case streamCh <- engine.ChatChunk{Done: true, SessionID: "budget-session-1", TokensIn: 3, TokensOut: 4}:
					case <-stop:
						return
					}
					closeStream()
				}()
				defer func() {
					stopOrchestrator()
					wg.Wait()
					closeStream()
				}()

				ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
				returnedAt := time.Now()

				require.NoError(t, err)
				require.NotNil(t, ref)
				assert.Equal(t, instance.ResolutionSessionRef{
					GroupRunID: f.runID, MergeIndex: 1, Attempt: 1, InstanceID: f.parentID, NodeID: "g1",
				}, *ref)
				obs := budgetRecv(t, waitObs, "registration wait observation")
				assert.True(t, obs.at.Equal(t0.Add(tc.resolverDelay)), "wait entered at %v, want %v", obs.at, t0.Add(tc.resolverDelay))
				require.Len(t, obs.jobs, 1)
				assert.Equal(t, runner.JobQueued, obs.jobs[0].State)
				require.NotNil(t, obs.jobs[0].Wait)
				assert.Contains(t, obs.jobs[0].Wait.Detail, "registration")
				assert.Empty(t, obs.jobs[0].RunnerID)
				assert.Empty(t, obs.jobs[0].SourceID)
				assert.Zero(t, obs.runCalls, "no assignment or native launch before registration succeeds")
				assert.Zero(t, obs.sessions, "no session before registration succeeds")
				entryAt := budgetRecv(t, runnerAt, "runner entry time")
				assert.True(t, entryAt.Equal(t0.Add(tc.resolverDelay+tc.successAfter)), "runner entry at %v, want %v", entryAt, t0.Add(tc.resolverDelay+tc.successAfter))
				recs := budgetRecv(t, runnerRecords, "runner records at entry")
				require.Len(t, recs, 1)
				require.True(t, recs[0].deadlineOK)
				assert.True(t, recs[0].deadline.Equal(entryAt.Add(registrationBudgetT)),
					"runner deadline %v, want full T after registration %v", recs[0].deadline, entryAt.Add(registrationBudgetT))
				assert.Equal(t, f.invocation.ID, recs[0].identity.InvocationID)
				assert.Equal(t, "resolution/"+f.runID.String()+":1:1", recs[0].identity.OperationID)
				assert.Equal(t, groupStagingDir, recs[0].workDir)
				assert.Equal(t, runner.OpStream, recs[0].job.Op)
				assert.Equal(t, "claude-code", recs[0].job.Binding.Backend)
				assert.True(t, returnedAt.Equal(t0.Add(tc.resolverDelay+tc.successAfter+tc.wantDoneAfter)),
					"completed at %v, want %v", returnedAt, t0.Add(tc.resolverDelay+tc.successAfter+tc.wantDoneAfter))
				assert.False(t, returnedAt.After(t0.Add(2*registrationBudgetT)), "end-to-end completes within 2T")

				rows := f.sessionRows()
				require.Len(t, rows, 1)
				row := rows[0]
				assert.Equal(t, 2, row.Attempt)
				assert.Equal(t, instance.NodeStatusSucceeded, row.Status)
				assert.Equal(t, f.runID.String(), row.LLMConversation[engine.ConversationKeyGroupRunID])
				assert.EqualValues(t, 1, row.LLMConversation[engine.ConversationKeyMergeIndex])
				assert.EqualValues(t, 1, row.LLMConversation[engine.ConversationKeyAttempt])
				assert.Equal(t, "budget-session-1", row.LLMConversation[engine.ConversationKeySessionID])
				msgs := extractMessages(t, row.LLMConversation)
				require.Len(t, msgs, 2)
				assert.Equal(t, "Resolved shared.txt.", msgs[1]["content"])
				require.NotNil(t, row.RunnerID)
				assert.Equal(t, string(runner.BuiltInRunnerID), *row.RunnerID)
				require.NotNil(t, row.SourceID)
				assert.Equal(t, string(runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredAnthropicSubscription, "")), *row.SourceID)
				require.Len(t, row.PlacementHistory, 1)
				assert.Equal(t, "completed", row.PlacementHistory[0].Outcome)
				assert.Equal(t, string(runner.BuiltInRunnerID), row.PlacementHistory[0].RunnerID)

				jobs := f.jobs()
				require.Len(t, jobs, 1)
				job := jobs[0]
				assert.Equal(t, runner.JobCompleted, job.State)
				assert.Equal(t, f.invocation.ID, job.Key.InvocationID)
				assert.Equal(t, "resolution/"+f.runID.String()+":1:1", job.Key.OperationID)
				attempts, aerr := f.ledger.Attempts(context.Background(), job.ID)
				require.NoError(t, aerr)
				require.Len(t, attempts, 1)
				assert.Equal(t, 0, f.activeSlots(), "no leaked slot")
				assert.Len(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict), 1)
				assert.Empty(t, f.bridgeNotify.all())
				require.Len(t, f.stepRunner.records(), 1)
				assert.Error(t, f.stepRunner.records()[0].ctx.Err(), "runner context is cancelled on bridge return")
			})
		})
	}

	t.Run("stalled stream after registration gets its full turn budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			waitObs := make(chan budgetWaitObs, 1)
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				waitObs <- budgetWaitObs{at: time.Now(), runCalls: len(f.stepRunner.records()), sessions: len(f.sessionRows())}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
			}()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Contains(t, err.Error(), "autonomous turn")
			assert.Nil(t, ref)
			obs := budgetRecv(t, waitObs, "registration wait observation")
			assert.True(t, obs.at.Equal(t0))
			assert.Zero(t, obs.runCalls)
			assert.Zero(t, obs.sessions)
			run := budgetRecv(t, runObs, "runner run observation")
			require.True(t, run.record.deadlineOK)
			assert.True(t, run.record.deadline.Equal(run.at.Add(registrationBudgetT)))
			assert.True(t, returnedAt.Equal(run.at.Add(registrationBudgetT)),
				"stalled stream ended at %v, want full T after registration %v", returnedAt, run.at.Add(registrationBudgetT))
			assert.True(t, returnedAt.After(t0.Add(registrationBudgetT)), "stream stayed live past the first deadline")
			synctest.Wait()
			assertFailedAssignedJob(t, f)
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 0, f.activeSlots())
			require.Len(t, f.stepRunner.records(), 1)
			assert.Error(t, f.stepRunner.records()[0].ctx.Err())
		})
	})

	t.Run("parent cancellation during registration abandons the intent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop := make(chan struct{})
			var stopOnce sync.Once
			var wg sync.WaitGroup
			defer func() {
				stopOnce.Do(func() { close(stop) })
				wg.Wait()
				synctest.Wait()
			}()
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-stop:
					return
				}
				timer := time.NewTimer(2 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					cancel()
				case <-stop:
				}
			}()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
			assert.Contains(t, err.Error(), "stream call")
			assert.Nil(t, ref)
			assert.True(t, returnedAt.Equal(t0.Add(2*registrationBudgetT/10)), "cancelled at %v", returnedAt)
			assertAbandonedRegistrationJob(t, f)
			assert.Empty(t, f.stepRunner.records())
			assertNoSessionArtifacts(t, f)
		})
	})

	t.Run("parent deadline during registration expires before T", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			t0 := time.Now()
			deadline := t0.Add(4 * registrationBudgetT / 10)
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Contains(t, err.Error(), "stream call")
			assert.Nil(t, ref)
			assert.True(t, returnedAt.Equal(deadline), "timed out at %v, want %v", returnedAt, deadline)
			assertAbandonedRegistrationJob(t, f)
			assert.Empty(t, f.stepRunner.records())
			assertNoSessionArtifacts(t, f)
		})
	})

	t.Run("parent cancellation during the new turn keeps the fresh phase cancellable", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
				cancelTimer := time.NewTimer(5 * registrationBudgetT / 10)
				defer cancelTimer.Stop()
				select {
				case <-cancelTimer.C:
					cancel()
				case <-h.stop:
				}
			}()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
			assert.Contains(t, err.Error(), "autonomous turn")
			assert.Nil(t, ref)
			run := budgetRecv(t, runObs, "runner run observation")
			assert.True(t, returnedAt.Equal(run.at.Add(5*registrationBudgetT/10)))
			assert.True(t, returnedAt.After(t0.Add(registrationBudgetT)), "new turn survived the first deadline before caller cancellation")
			synctest.Wait()
			assertFailedAssignedJob(t, f)
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 0, f.activeSlots())
			require.Len(t, f.stepRunner.records(), 1)
			assert.Error(t, f.stepRunner.records()[0].ctx.Err())
		})
	})

	t.Run("parent deadline during the new turn caps the fresh deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			t0 := time.Now()
			parentDeadline := t0.Add(13 * registrationBudgetT / 10)
			ctx, cancel := context.WithDeadline(context.Background(), parentDeadline)
			defer cancel()
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
			}()
			ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Nil(t, ref)
			run := budgetRecv(t, runObs, "runner run observation")
			require.True(t, run.record.deadlineOK)
			assert.True(t, run.record.deadline.Equal(parentDeadline), "runner deadline %v, want caller deadline %v", run.record.deadline, parentDeadline)
			assert.True(t, returnedAt.Equal(parentDeadline), "timed out at %v, want %v", returnedAt, parentDeadline)
			synctest.Wait()
			assertFailedAssignedJob(t, f)
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 0, f.activeSlots())
		})
	})

	t.Run("lost lease during registration terminates the wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
				timeout:    registrationBudgetT,
				leaseStore: losingStore{engine.NewMemoryTurnLeaseStore()},
				leaseTTL:   3 * registrationBudgetT / 10,
			})
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, engine.ErrTurnLeaseLost)
			assert.Nil(t, ref)
			assert.True(t, returnedAt.Equal(t0.Add(registrationBudgetT/10)), "lease lost at %v", returnedAt)
			assertAbandonedRegistrationJob(t, f)
			assert.Empty(t, f.stepRunner.records())
			assertNoSessionArtifacts(t, f)
		})
	})

	t.Run("lost lease during the new turn terminates execution", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			lose := &atomic.Bool{}
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
				timeout:    registrationBudgetT,
				leaseStore: laterLosingStore{TurnLeaseStore: engine.NewMemoryTurnLeaseStore(), lose: lose},
				leaseTTL:   3 * registrationBudgetT / 10,
			})
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
				loseTimer := time.NewTimer(registrationBudgetT / 20)
				defer loseTimer.Stop()
				select {
				case <-loseTimer.C:
					lose.Store(true)
				case <-h.stop:
				}
			}()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, engine.ErrTurnLeaseLost)
			assert.Nil(t, ref)
			run := budgetRecv(t, runObs, "runner run observation")
			assert.False(t, returnedAt.Before(run.at.Add(registrationBudgetT/20)))
			assert.True(t, returnedAt.Before(run.at.Add(registrationBudgetT)), "lease loss ended the turn before its full T")
			assert.True(t, returnedAt.Equal(t0.Add(9*registrationBudgetT/10)), "lease lost at %v, want %v", returnedAt, t0.Add(9*registrationBudgetT/10))
			synctest.Wait()
			assertFailedAssignedJob(t, f)
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 0, f.activeSlots())
			require.Len(t, f.stepRunner.records(), 1)
			assert.Error(t, f.stepRunner.records()[0].ctx.Err())
		})
	})

	t.Run("already registered runner keeps the original autonomous deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			f.registration.markReady()
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Nil(t, ref)
			require.Len(t, f.stepRunner.records(), 1)
			rec := f.stepRunner.records()[0]
			require.True(t, rec.deadlineOK)
			assert.True(t, rec.deadline.Equal(t0.Add(registrationBudgetT)), "deadline %v, want original t0+T %v", rec.deadline, t0.Add(registrationBudgetT))
			assert.True(t, returnedAt.Equal(t0.Add(registrationBudgetT)), "timed out at %v, want %v", returnedAt, t0.Add(registrationBudgetT))
			synctest.Wait()
			assertFailedAssignedJob(t, f)
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 0, f.activeSlots())
		})
	})

	t.Run("already registered capacity wait consumes the original bound", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			f.registration.markReady()
			require.NoError(t, f.registry.SetCordoned(context.Background(), runner.BuiltInRunnerID, true))
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Contains(t, err.Error(), "stream call")
			assert.Nil(t, ref)
			assert.True(t, returnedAt.Equal(t0.Add(registrationBudgetT)), "capacity wait ended at %v, want %v", returnedAt, t0.Add(registrationBudgetT))
			assertAbandonedRegistrationJob(t, f)
			assert.Empty(t, f.stepRunner.records())
			assertNoSessionArtifacts(t, f)
			var statuses []instance.ExecutionStatus
			for _, ev := range f.bus.eventsOfType(f.parentID, runner.EventExecutionStatus) {
				if st, ok := ev.Data.(instance.ExecutionStatus); ok {
					statuses = append(statuses, st)
				}
			}
			require.NotEmpty(t, statuses)
			sawCapacityWait := false
			for _, st := range statuses {
				if st.State == instance.ExecWaitingCapacity {
					sawCapacityWait = true
					assert.NotContains(t, st.Reason, "registration")
				}
			}
			assert.True(t, sawCapacityWait, "normal capacity wait still consumes the autonomous bound")
		})
	})

	t.Run("delayed registration slot wait stops at the new bound without another timeout phase", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT, stepLimit: 1})
			heldRun := uuid.New()
			heldKey := runner.JobKey{RunID: heldRun, InvocationID: uuid.New(), OperationID: "held-slot", Attempt: 1}
			heldReq := runner.ExecRequirements{
				Group: runner.ModelGroup{Kind: runner.CredAnthropicSubscription, Family: "anthropic"},
				Model: "claude-sonnet-4-5", Backend: "claude-code", Op: runner.OpStream,
				Affinity: runner.AffinitySession, RunID: heldRun, Tools: []string{"Read", "Edit"},
			}
			heldJob, err := f.ledger.EnsureIntent(context.Background(), heldKey, "held", heldReq)
			require.NoError(t, err)
			_, err = f.ledger.Reserve(context.Background(), heldJob.ID, runner.Decision{
				Placed: true, Runner: runner.BuiltInRunnerID,
				Source: runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredAnthropicSubscription, ""),
				Reason: "held slot",
			}, 1, time.Now().Add(time.Minute))
			require.NoError(t, err)
			require.Equal(t, 1, f.activeSlots())

			stop := make(chan struct{})
			var stopOnce sync.Once
			var wg sync.WaitGroup
			defer func() {
				stopOnce.Do(func() { close(stop) })
				wg.Wait()
				synctest.Wait()
			}()
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-stop:
				}
			}()

			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.Error(t, err)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Nil(t, ref)
			assert.True(t, returnedAt.Equal(t0.Add(18*registrationBudgetT/10)),
				"slot wait ended at %v, want registration 0.8T plus one full T %v", returnedAt, t0.Add(18*registrationBudgetT/10))
			assertAbandonedRegistrationJob(t, f)
			assert.Empty(t, f.stepRunner.records())
			assertNoSessionArtifacts(t, f)
			assert.Equal(t, 1, f.activeSlots(), "only the held slot remains in use")
			registrationWaits := 0
			for _, ev := range f.bus.eventsOfType(f.parentID, runner.EventExecutionStatus) {
				st, ok := ev.Data.(instance.ExecutionStatus)
				if ok && st.State == instance.ExecWaitingCapacity && strings.Contains(st.Reason, "registration") {
					registrationWaits++
				}
			}
			assert.Equal(t, 1, registrationWaits, "no second registration wait or timeout phase")
		})
	})

	t.Run("first success stays one-way during a later refresh failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{timeout: registrationBudgetT})
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
				refreshTimer := time.NewTimer(registrationBudgetT / 10)
				defer refreshTimer.Stop()
				select {
				case <-refreshTimer.C:
					f.registration.fail("runner registration failed")
					f.poolNotifier.Notify()
				case <-h.stop:
					return
				}
				doneTimer := time.NewTimer(4 * registrationBudgetT / 10)
				defer doneTimer.Stop()
				select {
				case <-doneTimer.C:
				case <-h.stop:
					return
				}
				if !h.send(engine.ChatChunk{Token: "done", SessionID: "refresh-session"}) {
					return
				}
				if !h.send(engine.ChatChunk{Done: true, SessionID: "refresh-session"}) {
					return
				}
				h.closeStream()
			}()
			t0 := time.Now()
			ref, err := f.bridge.StartResolution(context.Background(), f.run, f.parent, f.request())
			returnedAt := time.Now()
			require.NoError(t, err)
			require.NotNil(t, ref)
			run := budgetRecv(t, runObs, "runner run observation")
			require.True(t, run.record.deadlineOK)
			assert.True(t, run.record.deadline.Equal(run.at.Add(registrationBudgetT)), "refresh failure must not reset the deadline")
			assert.True(t, returnedAt.Equal(t0.Add(13*registrationBudgetT/10)), "completed at %v", returnedAt)
			jobs := f.resolutionJobs()
			require.Len(t, jobs, 1)
			assert.Equal(t, runner.JobCompleted, jobs[0].State)
			attempts, aerr := f.ledger.Attempts(context.Background(), jobs[0].ID)
			require.NoError(t, aerr)
			assert.Len(t, attempts, 1)
			rows := f.sessionRows()
			require.Len(t, rows, 1)
			assert.Equal(t, "refresh-session", rows[0].LLMConversation[engine.ConversationKeySessionID])
			assert.Len(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict), 1)
			registrationWaits := 0
			for _, ev := range f.bus.eventsOfType(f.parentID, runner.EventExecutionStatus) {
				st, ok := ev.Data.(instance.ExecutionStatus)
				if ok && st.State == instance.ExecWaitingCapacity && strings.Contains(st.Reason, "registration") {
					registrationWaits++
				}
			}
			assert.Equal(t, 1, registrationWaits)
			assert.Equal(t, 0, f.activeSlots())
			require.Len(t, f.stepRunner.records(), 1)
			assert.Error(t, f.stepRunner.records()[0].ctx.Err())
		})
	})

	t.Run("session-aware selector reaches the shared gate with its resource descriptor", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			pins := &budgetPins{}
			f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
				timeout: registrationBudgetT, sessionPins: pins, resolutionResource: true,
			})
			require.NoError(t, f.resource.Validate())
			h := newBudgetHarness(f)
			defer h.finish()
			h.returnStream()
			runObs := make(chan budgetRunObs, 1)
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				select {
				case <-f.bus.waitCh:
				case <-h.stop:
					return
				}
				timer := time.NewTimer(8 * registrationBudgetT / 10)
				defer timer.Stop()
				select {
				case <-timer.C:
					f.registration.markReady()
				case <-h.stop:
					return
				}
				select {
				case <-f.stepRunner.started:
				case <-h.stop:
					return
				}
				recs := f.stepRunner.records()
				if len(recs) == 1 {
					runObs <- budgetRunObs{at: time.Now(), record: recs[0]}
				}
				doneTimer := time.NewTimer(5 * registrationBudgetT / 10)
				defer doneTimer.Stop()
				select {
				case <-doneTimer.C:
				case <-h.stop:
					return
				}
				if !h.send(engine.ChatChunk{Token: "resource resolved", SessionID: "resource-session"}) {
					return
				}
				if !h.send(engine.ChatChunk{Done: true, SessionID: "resource-session"}) {
					return
				}
				h.closeStream()
			}()
			rootCtx := engine.ContextWithResolutionResource(context.Background(), f.resource)
			ref, err := f.bridge.StartResolution(rootCtx, f.run, f.parent, f.request())
			require.NoError(t, err)
			require.NotNil(t, ref)
			run := budgetRecv(t, runObs, "runner run observation")
			require.NotNil(t, run.record.resource)
			assert.Equal(t, f.resource.ID, run.record.resource.ID)
			assert.Equal(t, runner.ResourceKindResolution, run.record.resource.Kind)
			assert.Equal(t, f.resource.WorkDir, run.record.resource.WorkDir)
			assert.Equal(t, f.resource.WorkDir, run.record.workDir)
			assert.Equal(t, f.resource.WorkDir, f.request().Handle.StagingDir)
			assert.Empty(t, pins.runCalls, "resolution turns never read the run/node pin")
			assert.Equal(t, []string{f.invocation.ID.String() + "/" + f.resource.ID.String()}, pins.resCalls)
			rows := f.sessionRows()
			require.Len(t, rows, 1)
			assert.Equal(t, "resource-session", rows[0].LLMConversation[engine.ConversationKeySessionID])
			assert.Len(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict), 1)
			jobs := f.resolutionJobs()
			require.Len(t, jobs, 1)
			assert.Equal(t, runner.JobCompleted, jobs[0].State)
			assert.Equal(t, 0, f.activeSlots())
		})
	})
}

func TestGroupResolutionRegistrationTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prepDelay := registrationBudgetT / 10
		f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
			timeout: registrationBudgetT, resolverDelay: prepDelay,
		})
		f.registration.fail("runner registration failed")
		stop := make(chan struct{})
		var stopOnce sync.Once
		stopOrchestrator := func() { stopOnce.Do(func() { close(stop) }) }
		var wg sync.WaitGroup
		waitAt := make(chan time.Time, 1)
		justBefore := make(chan runner.Job, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-f.bus.waitCh:
			case <-stop:
				return
			}
			waitAt <- time.Now()
			// Repeated real notifier wakes while registration is still failing.
			wakeEvery := registrationBudgetT / 20
			ticker := time.NewTicker(wakeEvery)
			defer ticker.Stop()
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-ticker.C:
						f.registration.fail("runner registration failed")
						f.poolNotifier.Notify()
					case <-stop:
						return
					}
				}
			}()
			remaining := registrationBudgetT - prepDelay - time.Nanosecond
			checkTimer := time.NewTimer(remaining)
			defer checkTimer.Stop()
			select {
			case <-checkTimer.C:
				jobs := f.jobs()
				if len(jobs) == 1 {
					justBefore <- jobs[0]
				}
			case <-stop:
			}
		}()
		defer func() {
			stopOrchestrator()
			wg.Wait()
		}()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		t0 := time.Now()
		ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
		returnedAt := time.Now()

		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Contains(t, err.Error(), "stream call")
		assert.Nil(t, ref)
		assert.True(t, returnedAt.Equal(t0.Add(registrationBudgetT)), "timed out at %v, want %v", returnedAt, t0.Add(registrationBudgetT))
		w := budgetRecv(t, waitAt, "registration wait time")
		assert.True(t, w.Equal(t0.Add(prepDelay)), "wait entered at %v, want %v", w, t0.Add(prepDelay))
		jobBefore := budgetRecv(t, justBefore, "pre-deadline job snapshot")
		assert.Equal(t, runner.JobQueued, jobBefore.State)
		require.NotNil(t, jobBefore.Wait)
		assert.Contains(t, jobBefore.Wait.Detail, "registration")
		assert.NoError(t, ctx.Err(), "caller remains live")

		f.registration.markReady()
		synctest.Wait()
		assert.Empty(t, f.stepRunner.records(), "no late execution after registration expiry")

		jobs := f.jobs()
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Nil(t, jobs[0].Wait, "abandoned intent clears the wait")
		attempts, aerr := f.ledger.Attempts(context.Background(), jobs[0].ID)
		require.NoError(t, aerr)
		assert.Empty(t, attempts)
		assert.Empty(t, f.sessionRows())
		assert.Empty(t, f.bridgeNotify.all())
		assert.Empty(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict))
	})
}

func TestGroupResolutionRegistrationPreparationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prepDelay := 8 * registrationBudgetT / 10
		f := newRegistrationBudgetFixture(t, budgetFixtureOpts{
			timeout: registrationBudgetT, resolverDelay: prepDelay,
		})
		stop := make(chan struct{})
		var stopOnce sync.Once
		stopOrchestrator := func() { stopOnce.Do(func() { close(stop) }) }
		var wg sync.WaitGroup
		waitAt := make(chan time.Time, 1)
		beforeDeadline := make(chan runner.Job, 1)
		lateSuccess := make(chan struct{}, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-f.bus.waitCh:
			case <-stop:
				return
			}
			wait := time.Now()
			waitAt <- wait
			checkTimer := time.NewTimer(time.Until(wait.Add(19 * registrationBudgetT / 100)))
			defer checkTimer.Stop()
			select {
			case <-checkTimer.C:
				jobs := f.jobs()
				if len(jobs) == 1 {
					beforeDeadline <- jobs[0]
				}
			case <-stop:
				return
			}
			successTimer := time.NewTimer(time.Until(wait.Add(3 * registrationBudgetT / 10)))
			defer successTimer.Stop()
			select {
			case <-successTimer.C:
				f.registration.markReady()
				lateSuccess <- struct{}{}
			case <-stop:
			}
		}()
		defer func() {
			stopOrchestrator()
			wg.Wait()
		}()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		t0 := time.Now()
		ref, err := f.bridge.StartResolution(ctx, f.run, f.parent, f.request())
		returnedAt := time.Now()

		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Contains(t, err.Error(), "stream call")
		assert.Nil(t, ref)
		assert.True(t, returnedAt.Equal(t0.Add(registrationBudgetT)), "timed out at %v, want %v", returnedAt, t0.Add(registrationBudgetT))
		w := budgetRecv(t, waitAt, "registration wait time")
		assert.True(t, w.Equal(t0.Add(prepDelay)), "wait entered at %v, want %v", w, t0.Add(prepDelay))
		jobBefore := budgetRecv(t, beforeDeadline, "pre-deadline preparation job snapshot")
		assert.Equal(t, runner.JobQueued, jobBefore.State)
		require.NotNil(t, jobBefore.Wait)
		assert.Contains(t, jobBefore.Wait.Detail, "registration")
		select {
		case <-lateSuccess:
		case <-time.After(2 * registrationBudgetT):
			t.Fatal("scheduled first success was not delivered")
		}
		synctest.Wait()
		assert.NoError(t, ctx.Err(), "caller remains live")
		assert.Empty(t, f.stepRunner.records(), "no late placement or execution after the scheduled success")
		jobs := f.jobs()
		require.Len(t, jobs, 1)
		assert.Equal(t, runner.JobFailed, jobs[0].State)
		assert.Nil(t, jobs[0].Wait)
		attempts, aerr := f.ledger.Attempts(context.Background(), jobs[0].ID)
		require.NoError(t, aerr)
		assert.Empty(t, attempts)
		assert.Empty(t, f.sessionRows())
		assert.Empty(t, f.bridgeNotify.all())
		assert.Empty(t, f.bus.eventsOfType(f.parentID, engine.EventTypeGroupConflict))
	})
}
