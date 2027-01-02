package engine_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type groupResolutionReleaseFixture struct {
	*gatherFixture
	db         *sql.DB
	instances  *adaptsqlite.InstanceRepo
	nodes      *adaptsqlite.NodeExecutionRepo
	invRepo    *adaptsqlite.InvocationRepo
	leases     *adaptsqlite.TurnLeaseRepo
	eng        *engine.Engine
	x          *engine.ParallelGroupExecutor
	gatherer   *engine.FileGatherer
	bridge     *engine.GroupResolutionBridge
	qm         *mockQueueManager
	agent      *mockStreamingChatProvider
	notifier   *recordingNotifier
	sink       *mockExecutor
	waitTrace  uuid.UUID
	parentNode string
	owner      uuid.UUID
}

func newGroupResolutionReleaseFixture(t *testing.T) *groupResolutionReleaseFixture {
	t.Helper()
	ctx := context.Background()
	f := newGatherFixture(t, workflow.GroupRuleAllSucceed, workflow.GroupPortSuccess, "", "a", "b")
	f.conflictOnB()
	f.groups.update(f.runID, func(r *instance.GroupRun) {
		r.Config["resolverProfile"] = groupResolverProfile
	})

	db, err := adaptsqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, adaptsqlite.RunMigrations(db))

	instances := adaptsqlite.NewInstanceRepo(db)
	nodes := adaptsqlite.NewNodeExecutionRepo(db)
	users := adaptsqlite.NewUserRepo(db)
	queueRepo := adaptsqlite.NewQueueRepo(db)
	invRepo := adaptsqlite.NewInvocationRepo(db)
	commitRepo := adaptsqlite.NewStepCommitRepo(db)
	owner, err := users.GetDefaultUser(ctx)
	require.NoError(t, err)

	nodeID := "g1"
	parent := *f.parent
	parent.OwnerID = owner
	parent.State = instance.StateQueued
	parent.Priority = instance.PriorityNormal
	parent.CurrentNodeID = &nodeID
	parent.WorkflowSnapshot = groupWorkflowSnapshot(t)
	parent.WorkflowSnapshot["nodes"] = append(parent.WorkflowSnapshot["nodes"].([]any),
		map[string]any{"id": "after", "type": "script"}, map[string]any{"id": "fail", "type": "script"})
	parent.WorkflowSnapshot["edges"] = []any{
		map[string]any{"source": "g1", "target": "after", "output": "success"},
		map[string]any{"source": "g1", "target": "fail", "output": "failure"},
	}
	parent.Variables = map[string]any{"workspace": gatherParentDir, "before": "kept"}
	parent.ModelPins, parent.ModelPinsVersion = map[string]string{}, instance.ModelPinsVersionSnapshot
	require.NoError(t, instances.Create(ctx, &parent))

	waitTrace := uuid.New()
	require.NoError(t, nodes.Create(ctx, &instance.NodeExecution{
		ID: waitTrace, InstanceID: parent.ID, NodeID: nodeID, Attempt: 1,
		Status: instance.NodeStatusSucceeded,
		Output: map[string]any{"groupRunId": f.runID.String(), "state": "waiting"}, StartedAt: time.Now(),
	}))

	qm := newMockQueueManager()
	agent := newMockStreamingChatProvider()
	selector := &fakeStreamSelector{agentProv: agent, chatProv: newMockStreamingChatProvider()}
	notifier := &recordingNotifier{}
	leases := adaptsqlite.NewTurnLeaseRepo(db, "group-resolution-release-test")
	bridge := engine.NewGroupResolutionBridge(
		f.groups, instances, nodes, groupResolverResolver(), selector,
		newOwnerScopedFileReader(), notifier, f.bus, queueRepo, qm, groupResolverTimeout,
	)
	bridge.SetInvocationStore(invRepo)
	bridge.SetTurnLeases(leases, time.Minute)
	gatherer := engine.NewGroupGatherer(f.groups, f.area, bridge, f.bus)

	eng := wireModelPins(engine.NewEngine(
		nil, instances, nodes, adaptsqlite.NewVariableSnapshotRepo(db), users,
		map[workflow.NodeType]engine.NodeExecutor{}, f.bus, qm, queueRepo, "",
	))
	eng.SetInvocationStore(invRepo)
	eng.SetRetryProgressStore(commitRepo)
	eng.SetGroupSupport(engine.GroupSupportResultsAndFiles)
	eng.SetSpawnLinks(instances)

	ids := fixedIdentityResolver{}
	launcher := engine.NewGroupLauncher(f.groups, eng, eng, nil, nil, ids, eng, f.bus)
	coord := engine.NewGroupCoordinator(f.groups, instances, queueRepo, eng, ids, f.bus, qm)
	x := engine.NewParallelGroupExecutor(instances, nodes, f.groups, launcher, coord, instances, qm)
	x.SetGatherer(gatherer)
	eng.RegisterExecutor(workflow.NodeTypeParallelGroup, x)
	sink := newMockExecutor()
	eng.RegisterExecutor(workflow.NodeTypeScript, sink)
	eng.FreezeExecutors()

	return &groupResolutionReleaseFixture{
		gatherFixture: f, db: db, instances: instances, nodes: nodes,
		invRepo: invRepo, leases: leases, eng: eng, x: x, gatherer: gatherer, bridge: bridge, qm: qm,
		agent: agent, notifier: notifier, sink: sink, waitTrace: waitTrace,
		parentNode: nodeID, owner: owner,
	}
}

func snapshotFakeGatherStaging(area *fakeGatherArea, h engine.GatherHandle) (map[string]string, string, []string, error) {
	area.mu.Lock()
	defer area.mu.Unlock()
	g, err := area.gather(h)
	if err != nil {
		return nil, "", nil, err
	}
	return copyFiles(g.staged), g.pending, append([]string(nil), g.pendingPaths...), nil
}

type groupReleaseStreamCapture struct {
	calls       int
	identity    engine.StepIdentity
	identityOK  bool
	request     engine.ChatRequest
	run         *instance.GroupRun
	handle      engine.GatherHandle
	staged      map[string]string
	pending     string
	pendingPath []string
	stagedErr   error
}

func TestGroupResolutionRegistrationWaitReleasedLeavesParentRunning(t *testing.T) {
	for _, tc := range []struct {
		name          string
		direct        bool
		placementFact bool
	}{
		{"direct stream error", true, false},
		{"direct stream error with prior placement fact", true, true},
		{"terminal chunk error with prior placement fact", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newGroupResolutionReleaseFixture(t)
			ctx := context.Background()

			var capMu sync.Mutex
			var captured groupReleaseStreamCapture
			streamStarted := make(chan struct{})
			var startOnce sync.Once
			fx.agent.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
				id, ok := engine.StepIdentityFromContext(ctx)
				runSnap := fx.groups.snapshot(fx.runID)
				var handle engine.GatherHandle
				var staged map[string]string
				var pending string
				var pendingPaths []string
				var stagedErr error
				if runSnap != nil && runSnap.Gather != nil {
					if h, ok := engine.GatherHandleFromReport(runSnap.Gather); ok {
						handle = h
						staged, pending, pendingPaths, stagedErr = snapshotFakeGatherStaging(fx.area, h)
					}
				}
				capMu.Lock()
				captured.calls++
				captured.identity, captured.identityOK = id, ok
				captured.request = req
				captured.run = runSnap
				captured.handle = handle
				captured.staged, captured.pending, captured.pendingPath = staged, pending, pendingPaths
				captured.stagedErr = stagedErr
				capMu.Unlock()
				startOnce.Do(func() { close(streamStarted) })

				released := fmt.Errorf("shutdown released registration: %w", engine.ErrRegistrationWaitReleased)
				if tc.placementFact {
					if sink, ok := engine.PlacementSinkFromContext(ctx); ok {
						sink.Record(engine.PlacementFact{
							JobID: uuid.New(), RunnerID: "builtin", SourceID: "test-source",
							Reason: "rerouted", Generation: 1, Outcome: "runner_lost", At: time.Now(),
						})
					}
				}
				if tc.direct {
					return nil, released
				}
				ch := make(chan engine.ChatChunk, 1)
				ch <- engine.ChatChunk{Error: released, Done: true}
				close(ch)
				return ch, nil
			}

			notifiesBefore := fx.qm.notifyCount()
			var joinOnce sync.Once
			joined := make(chan struct{})
			startJoin := func() <-chan struct{} {
				joinOnce.Do(func() {
					go func() {
						fx.eng.Shutdown()
						close(joined)
					}()
				})
				return joined
			}
			var joinedOK bool
			t.Cleanup(func() {
				if joinedOK {
					return
				}
				_ = fx.eng.Cancel(ctxAs(fx.owner), fx.parent.ID)
				select {
				case <-startJoin():
				case <-time.After(5 * time.Second):
					t.Log("failure cleanup did not join the group walker")
				}
			})

			require.NoError(t, fx.eng.StartInstance(ctx, fx.parent.ID))
			select {
			case <-streamStarted:
			case <-time.After(5 * time.Second):
				t.Fatal("resolution stream was never requested")
			}
			select {
			case <-startJoin():
				joinedOK = true
			case <-time.After(5 * time.Second):
				t.Fatal("walker did not return after registration wait release")
			}

			capMu.Lock()
			capCopy := captured
			capMu.Unlock()
			require.Equal(t, 1, capCopy.calls, "the resolution stream is invoked exactly once")
			require.True(t, capCopy.identityOK, "the resolution stream carries a step identity")
			assert.Equal(t, fx.parent.ID, capCopy.identity.RunID)
			assert.Equal(t, fx.parentNode, capCopy.identity.NodeID)
			assert.Equal(t, fmt.Sprintf("resolution/%s:1:1", fx.runID), capCopy.identity.OperationID)
			assert.Equal(t, engine.OperationResolution, capCopy.identity.Kind)
			assert.Equal(t, 1, capCopy.identity.Attempt)
			assert.True(t, capCopy.identity.Valid())
			require.NoError(t, capCopy.stagedErr)
			assert.Equal(t, capCopy.handle.StagingDir, capCopy.request.WorkDir)
			assert.Equal(t, groupResolverModel, capCopy.request.Model)
			require.NotNil(t, capCopy.run)
			require.NotNil(t, capCopy.run.Gather)
			require.Len(t, capCopy.run.Gather.Attempts, 1)
			assert.Equal(t, "b", capCopy.run.Gather.Attempts[0].TaskKey)
			assert.Equal(t, 1, capCopy.run.Gather.Attempts[0].Attempt)
			assert.Equal(t, 1, capCopy.run.Gather.MergeIndex)
			assert.Equal(t, "from-a", capCopy.staged["a.txt"], "precondition: task a's clean merge is staged")
			assert.Equal(t, taskRef("b"), capCopy.pending)
			assert.Equal(t, []string{"shared.txt"}, capCopy.pendingPath)

			inst, err := fx.instances.Get(ctx, fx.parent.ID)
			require.NoError(t, err)
			assert.Equal(t, instance.StateRunning, inst.State)
			require.NotNil(t, inst.CurrentNodeID)
			assert.Equal(t, fx.parentNode, *inst.CurrentNodeID)
			assert.Nil(t, inst.FailedNodeID)

			inv, err := fx.invRepo.Get(ctx, capCopy.identity.InvocationID)
			require.NoError(t, err)
			assert.Nil(t, inv.CommittedAt, "the parent visit stays open")

			execs, err := fx.nodes.ListByInstance(ctx, fx.parent.ID)
			require.NoError(t, err)
			require.Len(t, execs, 1, "no resolution trace or failed execution is written")
			assert.Equal(t, fx.waitTrace, execs[0].ID)
			assert.Equal(t, instance.NodeStatusSucceeded, execs[0].Status)

			var progressRows, failureRows int
			require.NoError(t, fx.db.QueryRow(`SELECT COUNT(*) FROM node_retry_progress WHERE invocation_id = ?`, capCopy.identity.InvocationID.String()).Scan(&progressRows))
			require.NoError(t, fx.db.QueryRow(`SELECT COUNT(*) FROM node_retry_failures WHERE invocation_id = ?`, capCopy.identity.InvocationID.String()).Scan(&failureRows))
			assert.Zero(t, progressRows)
			assert.Zero(t, failureRows)

			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeNodeFailed))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeInstanceFailed))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeInstanceCompleted))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeInstanceCancelled))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeGroupConflict))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeGroupResolved))
			assert.Empty(t, fx.bus.eventsOfType(fx.parent.ID, engine.EventTypeGroupCompleted))
			assert.Empty(t, fx.sink.getCalls(), "neither downstream sink receives the run")
			assert.Empty(t, fx.notifier.all(), "no resolution session notification is emitted")

			run := fx.groups.snapshot(fx.runID)
			require.NotNil(t, run)
			require.NotNil(t, run.Gather)
			assert.Equal(t, instance.GroupRunResolvingConflicts, run.State)
			assert.Equal(t, capCopy.run.Gather, run.Gather, "the report matches the stream boundary exactly")
			assert.Equal(t, capCopy.run.Gather.MergeIndex, run.Gather.MergeIndex)
			assert.Equal(t, capCopy.run.Gather.Handle, run.Gather.Handle)
			assert.Equal(t, capCopy.run.Gather.Tasks, run.Gather.Tasks)
			assert.Equal(t, capCopy.run.Decision, run.Decision, "the frozen decision is unchanged")
			assert.Nil(t, run.Gather.ActiveSession)
			require.Len(t, run.Gather.Attempts, 1)
			assert.Nil(t, run.Gather.Attempts[0].EndedAt, "the resolution attempt remains open")
			assert.Empty(t, run.Gather.Attempts[0].Outcome)
			assert.Empty(t, run.Gather.Error)
			assert.Nil(t, run.FinalOutput)
			assert.False(t, run.ContinuationReady)
			assert.False(t, run.ContinuationDelivered)

			afterHandle, ok := engine.GatherHandleFromReport(run.Gather)
			require.True(t, ok)
			stagedAfter, pendingAfter, pendingPathsAfter, err := snapshotFakeGatherStaging(fx.area, afterHandle)
			require.NoError(t, err)
			assert.Equal(t, capCopy.staged, stagedAfter, "the staged merge and conflict survive unchanged")
			assert.Equal(t, capCopy.pending, pendingAfter)
			assert.Equal(t, capCopy.pendingPath, pendingPathsAfter)
			assert.Equal(t, map[string]string{"base.txt": "base", "shared.txt": "base"}, fx.area.parentFiles(gatherParentDir), "the parent working area is untouched")
			assert.Zero(t, fx.area.applyCount())
			assert.Zero(t, fx.area.rollbackCount())
			assert.Zero(t, fx.area.commits)

			unlock, ok := fx.x.TryLockGather(fx.runID)
			require.True(t, ok, "the executor released the gather gate")
			unlock()
			leaseKey := engine.ResolutionLeaseKey(engine.GroupResolutionIdentity{
				GroupRunID: fx.runID, MergeIndex: 1, Attempt: 1,
			})
			_, held, err := fx.leases.Current(ctx, leaseKey)
			require.NoError(t, err)
			assert.False(t, held, "the resolution lease is released after the stream boundary")
			assert.Equal(t, notifiesBefore, fx.qm.notifyCount(), "the persisted running admission is not freed")
		})
	}
}
