package engine_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGroupResolutionRegistrationWaitReleasedReentersSameAttempt checks the
// crash-window edge left by release: re-entering the resolving group node
// reopens the same open resolution attempt and invocation, without opening a
// second attempt or rolling the gather back.
func TestGroupResolutionRegistrationWaitReleasedReentersSameAttempt(t *testing.T) {
	fx := newGroupResolutionReleaseFixture(t)
	ctx := context.Background()

	var mu sync.Mutex
	var calls []engine.StepIdentity
	fx.agent.streamCallFn = func(ctx context.Context, req engine.ChatRequest) (<-chan engine.ChatChunk, error) {
		id, ok := engine.StepIdentityFromContext(ctx)
		require.True(t, ok, "resolution stream has a step identity")
		mu.Lock()
		calls = append(calls, id)
		call := len(calls)
		mu.Unlock()
		if call == 1 {
			return nil, fmt.Errorf("shutdown released registration: %w", engine.ErrRegistrationWaitReleased)
		}
		ch := make(chan engine.ChatChunk, 2)
		ch <- engine.ChatChunk{Token: "still-working"}
		ch <- engine.ChatChunk{Done: true, TokensIn: 1, TokensOut: 1}
		close(ch)
		return ch, nil
	}

	parent, err := fx.instances.Get(ctx, fx.parent.ID)
	require.NoError(t, err)
	step, err := fx.gatherer.Gather(ctx, fx.groups.snapshot(fx.runID), parent)
	require.Nil(t, step)
	require.ErrorIs(t, err, engine.ErrRegistrationWaitReleased)

	run := fx.groups.snapshot(fx.runID)
	require.NotNil(t, run)
	require.NotNil(t, run.Gather)
	require.Equal(t, instance.GroupRunResolvingConflicts, run.State)
	require.Len(t, run.Gather.Attempts, 1)
	assert.Nil(t, run.Gather.Attempts[0].EndedAt)
	assert.Empty(t, run.Gather.Attempts[0].Outcome)
	assert.Nil(t, run.Gather.ActiveSession)
	firstAttempt := run.Gather.Attempts[0]
	firstMergeIndex := run.Gather.MergeIndex

	mu.Lock()
	require.Len(t, calls, 1)
	invID := calls[0].InvocationID
	mu.Unlock()
	invBefore, err := fx.invRepo.Get(ctx, invID)
	require.NoError(t, err)
	assert.Nil(t, invBefore.CommittedAt, "the released attempt leaves the invocation open")

	step, err = fx.gatherer.Gather(ctx, fx.groups.snapshot(fx.runID), parent)
	require.NoError(t, err)
	require.NotNil(t, step)
	assert.False(t, step.Done, "an unresolved conflict still blocks continuation")

	mu.Lock()
	gotCalls := append([]engine.StepIdentity(nil), calls...)
	mu.Unlock()
	require.Len(t, gotCalls, 2)
	assert.Equal(t, gotCalls[0], gotCalls[1], "re-entry reuses the same step identity and attempt")
	assert.Equal(t, 1, gotCalls[1].Attempt)

	runAfter := fx.groups.snapshot(fx.runID)
	require.NotNil(t, runAfter)
	require.NotNil(t, runAfter.Gather)
	assert.Equal(t, instance.GroupRunResolvingConflicts, runAfter.State)
	assert.Equal(t, firstMergeIndex, runAfter.Gather.MergeIndex)
	require.Len(t, runAfter.Gather.Attempts, 1, "re-entry never opens a second resolution attempt")
	assert.Equal(t, firstAttempt, runAfter.Gather.Attempts[0])
	assert.Nil(t, runAfter.Gather.Attempts[0].EndedAt)
	assert.Empty(t, runAfter.Gather.Attempts[0].Outcome)
	require.NotNil(t, runAfter.Gather.ActiveSession)
	assert.Equal(t, 1, runAfter.Gather.ActiveSession.Attempt)
	assert.Equal(t, fx.parent.ID, runAfter.Gather.ActiveSession.InstanceID)
	assert.Equal(t, fx.parentNode, runAfter.Gather.ActiveSession.NodeID)
	assert.Nil(t, runAfter.FinalOutput)
	assert.False(t, runAfter.ContinuationReady)
	assert.False(t, runAfter.ContinuationDelivered)

	invAfter, err := fx.invRepo.Get(ctx, invID)
	require.NoError(t, err)
	invReopened, err := fx.invRepo.Begin(ctx, fx.parent.ID, fx.parentNode)
	require.NoError(t, err)
	assert.Equal(t, invID, invAfter.ID)
	assert.Equal(t, invID, invReopened.ID, "re-entry reuses the original parent invocation")
	assert.Nil(t, invAfter.CommittedAt)

	execs, err := fx.nodes.ListByInstance(ctx, fx.parent.ID)
	require.NoError(t, err)
	require.Len(t, execs, 2, "only the original wait trace and the reopened session record exist")
	var waitFound, sessionFound bool
	for _, e := range execs {
		if e.ID == fx.waitTrace {
			waitFound = true
			continue
		}
		if e.LLMConversation != nil {
			sessionFound = true
			assert.Equal(t, instance.NodeStatusSucceeded, e.Status)
			continue
		}
		t.Fatalf("unexpected node execution row: %+v", e)
	}
	assert.True(t, waitFound)
	assert.True(t, sessionFound)

	var progressRows, failureRows int
	require.NoError(t, fx.db.QueryRow(`SELECT COUNT(*) FROM node_retry_progress WHERE invocation_id = ?`, invID.String()).Scan(&progressRows))
	require.NoError(t, fx.db.QueryRow(`SELECT COUNT(*) FROM node_retry_failures WHERE invocation_id = ?`, invID.String()).Scan(&failureRows))
	assert.Zero(t, progressRows)
	assert.Zero(t, failureRows)

	assert.Zero(t, fx.area.rollbackCount())
	assert.Zero(t, fx.area.applyCount())
	assert.Equal(t, map[string]string{"base.txt": "base", "shared.txt": "base"}, fx.area.parentFiles(gatherParentDir))
	assert.Empty(t, fx.sink.getCalls())

	leaseKey := engine.ResolutionLeaseKey(engine.GroupResolutionIdentity{
		GroupRunID: fx.runID, MergeIndex: 1, Attempt: 1,
	})
	_, held, err := fx.leases.Current(ctx, leaseKey)
	require.NoError(t, err)
	assert.False(t, held, "the reopened attempt's lease is released after the stream boundary")
}
