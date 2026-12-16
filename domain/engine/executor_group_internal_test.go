package engine

import (
	"context"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoverLostWakeLeavesAnOpenResolutionWaiting(t *testing.T) {
	endedAt := time.Now()
	for _, tc := range []struct {
		name          string
		state         instance.GroupRunState
		activeSession bool
		endedAt       *time.Time
		wantClaimed   bool
	}{
		{name: "open session", state: instance.GroupRunResolvingConflicts, activeSession: true},
		{name: "no active session", state: instance.GroupRunResolvingConflicts, wantClaimed: true},
		{name: "ended session", state: instance.GroupRunResolvingConflicts, activeSession: true, endedAt: &endedAt, wantClaimed: true},
		{name: "done run", state: instance.GroupRunDone, wantClaimed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := workflow.Node{
				ID: "group", Type: workflow.NodeTypeParallelGroup,
				Config: workflow.NodeConfig{Group: &workflow.GroupConfig{GatherMode: workflow.GroupGatherResultsAndFiles}},
			}
			parent := &instance.Instance{ID: uuid.New(), CurrentNodeID: &node.ID, State: instance.StateWaiting}
			instances := newSTBRepo()
			instances.rows[parent.ID] = parent
			run := &instance.GroupRun{
				ID: uuid.New(), ParentInstanceID: parent.ID, NodeID: node.ID,
				State: tc.state, GatherMode: node.Config.Group.GatherMode, ActionsApplied: true,
			}
			if tc.state == instance.GroupRunDone {
				run.ContinuationPort = workflow.GroupPortSuccess
				run.ContinuationReady = true
			} else {
				run.Gather = &instance.GatherReport{
					Mode: run.GatherMode, State: instance.GatherStateResolving, MergeIndex: 1,
					Attempts: []instance.ResolutionAttempt{
						{MergeIndex: 0, Attempt: 1, TaskKey: "a", Outcome: instance.ResolutionOutcomeResolved, EndedAt: &endedAt},
						{MergeIndex: 1, Attempt: 1, TaskKey: "b", Outcome: instance.ResolutionOutcomeStillConflicted, EndedAt: &endedAt},
						{MergeIndex: 1, Attempt: 2, TaskKey: "b", EndedAt: tc.endedAt},
					},
				}
				if tc.activeSession {
					run.Gather.ActiveSession = &instance.ResolutionSessionRef{
						GroupRunID: run.ID, MergeIndex: 1, Attempt: 2, InstanceID: parent.ID, NodeID: node.ID,
					}
				}
			}
			claims := &lostWakeClaims{parent: parent}
			executor := &ParallelGroupExecutor{
				instances: instances, groups: &lostWakeGroupRuns{run: run}, claims: claims, gatherer: lostWakeGatherer{},
			}

			result, claimed, err := executor.recoverLostWake(context.Background(), node, true, run.ID, parent.ID)

			require.NoError(t, err)
			assert.Equal(t, tc.wantClaimed, claimed, "whether lost-wake recovery claimed the parent")
			if tc.wantClaimed {
				assert.Equal(t, 1, claims.calls, "ClaimWaitingParent calls")
				assert.Equal(t, instance.StateRunning, parent.State)
			} else {
				assert.Zero(t, claims.calls, "an open resolution session must never call ClaimWaitingParent")
				assert.Equal(t, instance.StateWaiting, parent.State)
				assert.Nil(t, result)
			}
			if tc.state == instance.GroupRunDone {
				require.NotNil(t, result)
				assert.Equal(t, workflow.GroupPortSuccess, result.OutputPort)
			}
		})
	}
}

type lostWakeGroupRuns struct {
	instance.GroupRunRepository
	run *instance.GroupRun
}

func (r *lostWakeGroupRuns) Get(_ context.Context, id uuid.UUID) (*instance.GroupRun, error) {
	if id != r.run.ID {
		return nil, instance.ErrGroupRunNotFound
	}
	return r.run, nil
}

func (r *lostWakeGroupRuns) MarkContinuationDelivered(_ context.Context, id uuid.UUID) error {
	if id != r.run.ID {
		return instance.ErrGroupRunNotFound
	}
	r.run.ContinuationDelivered = true
	return nil
}

type lostWakeClaims struct {
	instance.SpawnWaitRepository
	parent *instance.Instance
	calls  int
}

func (c *lostWakeClaims) ClaimWaitingParent(_ context.Context, parentID uuid.UUID, nodeID string) (bool, error) {
	c.calls++
	if c.parent.ID != parentID || c.parent.State != instance.StateWaiting || *c.parent.CurrentNodeID != nodeID {
		return false, nil
	}
	c.parent.State = instance.StateRunning
	return true, nil
}

type lostWakeGatherer struct{}

func (lostWakeGatherer) Gather(context.Context, *instance.GroupRun, *instance.Instance) (*GatherStep, error) {
	return &GatherStep{Done: false}, nil
}
