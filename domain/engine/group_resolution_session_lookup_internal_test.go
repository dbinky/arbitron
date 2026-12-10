package engine

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionLookupRepo is a read-only NodeExecutionRepository for the identity
// lookup. Embedding the interface keeps the methods the lookup never calls
// out of this fixture.
type sessionLookupRepo struct {
	instance.NodeExecutionRepository
	executions []instance.NodeExecution
	err        error
}

func (r sessionLookupRepo) ListByInstance(context.Context, uuid.UUID) ([]instance.NodeExecution, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.executions, nil
}

func sessionLookupRow(id uuid.UUID, instanceID uuid.UUID, nodeID string, rowAttempt int, conv map[string]any) instance.NodeExecution {
	return instance.NodeExecution{
		ID: id, InstanceID: instanceID, NodeID: nodeID, Attempt: rowAttempt,
		Status: instance.NodeStatusSucceeded, LLMConversation: conv, StartedAt: time.Now(),
	}
}

func sessionLookupConversation(runID uuid.UUID, mergeIndex, attempt int) map[string]any {
	return map[string]any{
		ConversationKeyKind:       ConversationKindGroupResolution,
		ConversationKeyGroupRunID: runID.String(),
		ConversationKeyMergeIndex: mergeIndex,
		ConversationKeyAttempt:    attempt,
		ConversationKeyMessages:   []map[string]any{},
	}
}

func TestFindGroupSessionExec_MatchesOnlyTheFullSessionIdentity(t *testing.T) {
	instanceID, runID := uuid.New(), uuid.New()
	node := "g1"
	matchingID := uuid.New()
	matching := sessionLookupRow(matchingID, instanceID, node, 2, sessionLookupConversation(runID, 1, 1))

	otherRun := sessionLookupRow(uuid.New(), instanceID, node, 2, sessionLookupConversation(uuid.New(), 1, 1))
	otherMerge := sessionLookupRow(uuid.New(), instanceID, node, 2, sessionLookupConversation(runID, 2, 1))
	otherAttempt := sessionLookupRow(uuid.New(), instanceID, node, 1, sessionLookupConversation(runID, 1, 2))
	otherNode := sessionLookupRow(uuid.New(), instanceID, "g2", 2, sessionLookupConversation(runID, 1, 1))
	ordinary := sessionLookupRow(uuid.New(), instanceID, node, 2, map[string]any{"nonce": "n", "messages": []any{}})
	missingRun := sessionLookupRow(uuid.New(), instanceID, node, 2, map[string]any{
		ConversationKeyKind: ConversationKindGroupResolution, ConversationKeyMergeIndex: 1, ConversationKeyAttempt: 1,
	})
	badRun := sessionLookupRow(uuid.New(), instanceID, node, 2, map[string]any{
		ConversationKeyKind: ConversationKindGroupResolution, ConversationKeyGroupRunID: "not-a-uuid",
		ConversationKeyMergeIndex: 1, ConversationKeyAttempt: 1,
	})
	zeroAttempt := sessionLookupRow(uuid.New(), instanceID, node, 2, sessionLookupConversation(runID, 1, 0))
	negativeMerge := sessionLookupRow(uuid.New(), instanceID, node, 2, sessionLookupConversation(runID, -1, 1))
	fractionalAttempt := sessionLookupRow(uuid.New(), instanceID, node, 2, sessionLookupConversation(runID, 1, 1))
	fractionalAttempt.LLMConversation[ConversationKeyAttempt] = 0.5

	// The matching row is deliberately last: the lookup must select by
	// identity, never by repository order or recency.
	executions := []instance.NodeExecution{otherRun, otherMerge, otherAttempt, otherNode, ordinary, missingRun, badRun, zeroAttempt, negativeMerge, fractionalAttempt, matching}
	ref := instance.ResolutionSessionRef{
		GroupRunID: runID, MergeIndex: 1, Attempt: 1, InstanceID: instanceID, NodeID: node,
	}

	got, err := findGroupSessionExec(context.Background(), sessionLookupRepo{executions: executions}, ref)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, matchingID, got.ID)
}

func TestFindGroupSessionExec_UsesTheConversationAttemptNotTheRowAttempt(t *testing.T) {
	instanceID, runID := uuid.New(), uuid.New()
	// A resolution's execution row is numbered one past the node's newest
	// row, while its session identity carries the attempt number. The lookup
	// must use the identity on the conversation, not the row's node attempt.
	matchingID := uuid.New()
	executions := []instance.NodeExecution{
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, sessionLookupConversation(runID, 1, 2)),
		sessionLookupRow(matchingID, instanceID, "g1", 2, sessionLookupConversation(runID, 1, 1)),
	}
	ref := instance.ResolutionSessionRef{GroupRunID: runID, MergeIndex: 1, Attempt: 1, InstanceID: instanceID, NodeID: "g1"}

	got, err := findGroupSessionExec(context.Background(), sessionLookupRepo{executions: executions}, ref)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, matchingID, got.ID)
}

func TestFindGroupSessionExec_ReturnsNilWhenNoRowMatches(t *testing.T) {
	instanceID, runID := uuid.New(), uuid.New()
	executions := []instance.NodeExecution{
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, sessionLookupConversation(runID, 1, 2)),
		sessionLookupRow(uuid.New(), instanceID, "g2", 2, sessionLookupConversation(runID, 1, 1)),
	}
	ref := instance.ResolutionSessionRef{GroupRunID: runID, MergeIndex: 1, Attempt: 1, InstanceID: instanceID, NodeID: "g1"}

	got, err := findGroupSessionExec(context.Background(), sessionLookupRepo{executions: executions}, ref)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestFindGroupSessionExec_PropagatesListFailure(t *testing.T) {
	failure := errors.New("storage unavailable")
	_, err := findGroupSessionExec(context.Background(), sessionLookupRepo{err: failure}, instance.ResolutionSessionRef{
		GroupRunID: uuid.New(), MergeIndex: 1, Attempt: 1, InstanceID: uuid.New(), NodeID: "g1",
	})
	require.ErrorIs(t, err, failure)
}

func TestFindGroupSessionExec_RejectsNonFiniteAndOutOfRangeNumbers(t *testing.T) {
	instanceID, runID := uuid.New(), uuid.New()
	with := func(key string, value any) map[string]any {
		conv := sessionLookupConversation(runID, 1, 1)
		conv[key] = value
		return conv
	}
	executions := []instance.NodeExecution{
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyAttempt, math.NaN())),
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyAttempt, math.Inf(1))),
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyAttempt, math.MaxFloat64)),
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyMergeIndex, math.Inf(-1))),
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyAttempt, -1)),
		sessionLookupRow(uuid.New(), instanceID, "g1", 2, with(ConversationKeyMergeIndex, -1)),
	}
	ref := instance.ResolutionSessionRef{GroupRunID: runID, MergeIndex: 1, Attempt: 1, InstanceID: instanceID, NodeID: "g1"}

	got, err := findGroupSessionExec(context.Background(), sessionLookupRepo{executions: executions}, ref)
	require.NoError(t, err)
	assert.Nil(t, got, "non-finite and out-of-range identity numbers never match a real session")
}
