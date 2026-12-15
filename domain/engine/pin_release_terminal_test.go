package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type pinReleaseTerminalRepo struct {
	*mockInstanceRepo
	// The walker records both maps. The test reads them after Shutdown joins it.
	released            map[uuid.UUID]bool
	releasedBeforeWrite map[uuid.UUID]bool
}

func (r *pinReleaseTerminalRepo) SetCompleted(ctx context.Context, id uuid.UUID) error {
	r.releasedBeforeWrite[id] = r.released[id]
	return r.mockInstanceRepo.SetCompleted(ctx, id)
}

func (r *pinReleaseTerminalRepo) SetFailed(ctx context.Context, id uuid.UUID, nodeID string) error {
	r.releasedBeforeWrite[id] = r.released[id]
	return r.mockInstanceRepo.SetFailed(ctx, id, nodeID)
}

func TestEngine_TerminalRunHasNoCachedPinsOnceObservable(t *testing.T) {
	for _, tc := range []struct {
		state   instance.State
		nodeErr error
	}{
		{state: instance.StateCompleted},
		{state: instance.StateFailed, nodeErr: errors.New("node execution failed")},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			ctx := context.Background()
			const alias = "fast"
			wf := aliasWf("terminal-pin-release", alias)
			workflows := newMockWorkflowRepo()
			workflows.add(wf)
			repo := &pinReleaseTerminalRepo{
				mockInstanceRepo:    newMockInstanceRepo(),
				released:            make(map[uuid.UUID]bool),
				releasedBeforeWrite: make(map[uuid.UUID]bool),
			}
			executor := newMockExecutor()
			executor.defaultErr = tc.nodeErr
			executors := map[workflow.NodeType]engine.NodeExecutor{workflow.NodeTypeLLMCall: executor}
			queue := newMockQueueManager()
			eng := wireModelPins(engine.NewEngine(workflows, repo, newMockNodeExecutionRepo(), newMockSnapshotRepo(),
				newMockUserRepo(), executors, newMockEventBus(), queue, &mockQueueRepo{instRepo: repo.mockInstanceRepo}, ""))
			eng.SetProfileResolver(newFakeResolver(provider.Profile{Alias: alias, Model: "pinned-" + alias}))
			queue.enqueueFn = func(ctx context.Context, id uuid.UUID, _ uuid.UUID) (bool, error) {
				err := eng.StartInstance(ctx, id)
				return err == nil, err
			}
			eng.SetPinCacheRelease(func(id uuid.UUID) { repo.released[id] = true })

			id, started, err := eng.Trigger(ctx, wf.Name, nil, "normal")
			require.NoError(t, err)
			require.True(t, started)
			eng.Shutdown()

			inst, err := repo.Get(ctx, id)
			require.NoError(t, err)
			require.Equal(t, tc.state, inst.State)
			require.Contains(t, inst.ModelPins, alias)
			require.Len(t, executor.getCalls(), 1)
			if tc.nodeErr != nil {
				require.NotNil(t, inst.FailedNodeID)
				require.Equal(t, wf.Nodes[0].ID, *inst.FailedNodeID)
			}
			require.Contains(t, repo.releasedBeforeWrite, id, "terminal write was not observed")
			require.True(t, repo.released[id], "terminal path did not release the run's cached model pins")
			require.True(t, repo.releasedBeforeWrite[id], "cached model pins were released after the %s state was written", tc.state)
		})
	}
}
