package layout_test

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type exactLayoutKey struct {
	scope workflow.Scope
	name  string
}
type exactLayoutAccess struct {
	*fakeWorkflowAccess
	t           *testing.T
	files       map[exactLayoutKey]*workflow.Workflow
	calls       []exactLayoutKey
	lockedReads int
}

func (a *exactLayoutAccess) LoadExact(ctx context.Context, s workflow.Scope, name string) (*workflow.Workflow, error) {
	key := exactLayoutKey{s, name}
	a.calls = append(a.calls, key)
	if ctx.Value(queryLockContext{}) != nil {
		require.Equal(a.t, workflow.MutationTarget{Scope: s, Name: name}, ctx.Value(queryLockContext{}))
		a.lockedReads++
	}
	wf, ok := a.files[key]
	if !ok {
		return nil, workflow.ErrNotFound
	}
	return wf, nil
}

type exactLayoutGate struct {
	t      *testing.T
	target workflow.MutationTarget
	calls  int
}

func (g *exactLayoutGate) WithMutations(ctx context.Context, targets []workflow.MutationTarget, fn func(context.Context) error) error {
	require.Equal(g.t, []workflow.MutationTarget{g.target}, targets)
	g.calls++
	return fn(context.WithValue(ctx, queryLockContext{}, g.target))
}
func exactQuery(t *testing.T) (*queryHarness, *exactLayoutAccess, *exactLayoutGate, *layout.QueryService) {
	t.Helper()
	h := newQueryHarness(t)
	a := &exactLayoutAccess{fakeWorkflowAccess: h.workflows, t: t, files: map[exactLayoutKey]*workflow.Workflow{}}
	gate := &exactLayoutGate{t: t, target: workflow.MutationTarget{Scope: workflow.Shared(), Name: "wf"}}
	q := layout.NewQueryService(layout.NewReader(h.store, nil, nil), layout.NewRequester(h.store, 3, nil), a, nil, gate)
	return h, a, gate, q
}
func TestWorkflowRead_ExactSharedArrangementUsesSharedRevision(t *testing.T) {
	h, a, _, q := exactQuery(t)
	private := queryStamped("wf", queryRev1, workflow.ScopeLabelPrivate, "a", "b")
	shared := queryStamped("wf", queryRev2, workflow.ScopeLabelShared, "a", "b")
	a.readable["wf"] = queryAccessEntry{private, workflow.Private(queryOwner)}
	a.files[exactLayoutKey{workflow.Shared(), "wf"}] = shared
	h.completePassed(t, private, workflow.Private(queryOwner))
	h.completeFailed(t, shared, workflow.Shared())
	v, err := q.WorkflowLayoutExact(context.Background(), workflow.Shared(), "wf")
	require.NoError(t, err)
	assert.Equal(t, queryRev2, v.SavedRevision)
	assert.Equal(t, layout.StateFailed, v.State)
	assert.Equal(t, "renderer unavailable", v.FailureReason)
	assert.True(t, v.RetryEligible)
	assert.Empty(t, a.loadCalls)
	assert.Equal(t, []exactLayoutKey{{workflow.Shared(), "wf"}}, a.calls)
}
func TestWorkflowRead_ExactPrivateMissingNeverQueriesShared(t *testing.T) {
	h, a, _, q := exactQuery(t)
	shared := queryStamped("wf", queryRev2, workflow.ScopeLabelShared, "a")
	a.readable["wf"] = queryAccessEntry{shared, workflow.Shared()}
	a.files[exactLayoutKey{workflow.Shared(), "wf"}] = shared
	h.completeFailed(t, shared, workflow.Shared())
	before := h.get(t, queryRev2)
	_, err := q.WorkflowLayoutExact(context.Background(), workflow.Private(queryOwner), "wf")
	require.ErrorIs(t, err, workflow.ErrNotFound)
	assert.Empty(t, a.loadCalls)
	assert.Equal(t, []exactLayoutKey{{workflow.Private(queryOwner), "wf"}}, a.calls)
	assert.Equal(t, before, h.get(t, queryRev2))
	t.Run("unsupported exact access", func(t *testing.T) {
		_, err := h.q.WorkflowLayoutExact(context.Background(), workflow.Shared(), "wf")
		require.ErrorIs(t, err, layout.ErrStoreUnavailable)
		assert.Empty(t, h.workflows.loadCalls)
	})
}
func TestWorkflowRead_ExactSharedStaleRefreshReloadsSharedUnderLock(t *testing.T) {
	h, a, gate, q := exactQuery(t)
	private := queryStamped("wf", queryRev1, workflow.ScopeLabelPrivate, "a", "b")
	shared := queryStamped("wf", queryRev2, workflow.ScopeLabelShared, "a", "b")
	a.readable["wf"] = queryAccessEntry{private, workflow.Private(queryOwner)}
	a.files[exactLayoutKey{workflow.Shared(), "wf"}] = shared
	h.completePassed(t, private, workflow.Private(queryOwner))
	h.completePassedStale(t, shared, workflow.Shared())
	before := h.get(t, queryRev1)
	sharedBefore := h.get(t, queryRev2)
	v, err := q.WorkflowLayoutExact(context.Background(), workflow.Shared(), "wf")
	require.NoError(t, err)
	assert.Equal(t, queryRev2, v.SavedRevision)
	assert.Equal(t, layout.StatePending, v.State)
	assert.Equal(t, sharedBefore.JobGeneration+1, h.get(t, queryRev2).JobGeneration)
	assert.Equal(t, layout.Destination{Scope: workflow.Shared(), Name: "wf", WorkflowID: shared.ID}, h.get(t, queryRev2).Destination)
	assert.Equal(t, before, h.get(t, queryRev1))
	assert.Equal(t, 1, gate.calls)
	assert.Equal(t, 1, a.lockedReads)
	assert.Equal(t, []exactLayoutKey{{workflow.Shared(), "wf"}, {workflow.Shared(), "wf"}}, a.calls)
	assert.Empty(t, a.loadCalls)
}
