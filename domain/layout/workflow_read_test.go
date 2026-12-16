package layout_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type readAccess struct {
	load func(context.Context, *workflow.Scope, string) (*workflow.Workflow, error)
}

func (a readAccess) Load(ctx context.Context, name string) (*workflow.Workflow, error) {
	return a.load(ctx, nil, name)
}
func (a readAccess) LoadExact(ctx context.Context, scope workflow.Scope, name string) (*workflow.Workflow, error) {
	return a.load(ctx, &scope, name)
}

type readLayouts struct {
	read func(context.Context, *workflow.Scope, string) (layout.View, error)
}

func (a readLayouts) WorkflowLayout(ctx context.Context, name string) (layout.View, error) {
	return a.read(ctx, nil, name)
}
func (a readLayouts) WorkflowLayoutExact(ctx context.Context, scope workflow.Scope, name string) (layout.View, error) {
	return a.read(ctx, &scope, name)
}

func TestWorkflowRead_NonViewerNeverQueriesLayout(t *testing.T) {
	calls := 0
	svc := layout.NewWorkflowReadService(readAccess{func(ctx context.Context, scope *workflow.Scope, name string) (*workflow.Workflow, error) {
		require.Equal(t, "secret", name)
		return nil, workflow.ErrNotFound
	}}, readLayouts{func(context.Context, *workflow.Scope, string) (layout.View, error) {
		calls++
		return layout.View{}, nil
	}})
	for _, scope := range []*workflow.Scope{nil, ptrReadScope(workflow.Shared())} {
		wf, _, err := svc.Read(context.Background(), "secret", scope)
		require.ErrorIs(t, err, workflow.ErrNotFound)
		assert.Nil(t, wf)
	}
	assert.Zero(t, calls)
}
func ptrReadScope(s workflow.Scope) *workflow.Scope { return &s }

func TestWorkflowRead_QueryFailureConcealsCause(t *testing.T) {
	wf := queryStamped("wf", queryRev1, workflow.ScopeLabelPrivate, "a")
	for _, c := range []struct {
		err    error
		reason string
	}{
		{errors.New("SYNTHETIC-KEY https://user:password@private/?token=secret"), "layout status unavailable; reload or retry"},
		{fmt.Errorf("private SQL: %w", layout.ErrStoreUnavailable), "layout status store unavailable; retry later"},
		{fmt.Errorf("private path: %w", workflow.ErrMutationPending), "workflow destination is awaiting durable mutation recovery; retry shortly"},
	} {
		t.Run(c.reason, func(t *testing.T) {
			authorized := false
			svc := layout.NewWorkflowReadService(readAccess{func(_ context.Context, scope *workflow.Scope, name string) (*workflow.Workflow, error) {
				require.Nil(t, scope)
				require.Equal(t, wf.Name, name)
				authorized = true
				return wf, nil
			}}, readLayouts{func(_ context.Context, scope *workflow.Scope, name string) (layout.View, error) {
				require.True(t, authorized, "authorize before querying layout")
				require.Nil(t, scope)
				require.Equal(t, wf.Name, name)
				return layout.View{}, c.err
			}})
			got, v, err := svc.Read(context.Background(), "wf", nil)
			require.NoError(t, err)
			assert.Same(t, wf, got)
			assert.Equal(t, queryRev1, v.SavedRevision)
			assert.Equal(t, layout.DisplayUnavailable, v.DisplayStatus)
			assert.Equal(t, c.reason, v.AvailabilityError)
			assert.Empty(t, v.Findings)
			assert.NotNil(t, v.Findings)
			assert.True(t, v.RetryEligible)
			assert.True(t, v.Unreviewed)
			assert.False(t, v.Available)
			assert.Equal(t, layout.ProvenanceRetainedPositions, v.Provenance)
		})
	}
	t.Run("unwired", func(t *testing.T) {
		for _, manifest := range []*workflow.Workflow{wf, {Name: "wf"}} {
			svc := layout.NewWorkflowReadService(readAccess{func(_ context.Context, scope *workflow.Scope, name string) (*workflow.Workflow, error) {
				require.Nil(t, scope)
				require.Equal(t, manifest.Name, name)
				return manifest, nil
			}}, nil)
			_, v, err := svc.Read(context.Background(), "wf", nil)
			require.NoError(t, err)
			assert.Equal(t, "layout service not configured", v.AvailabilityError)
			assert.Equal(t, manifest.Presentation != nil, v.RetryEligible)
		}
	})
}

func TestWorkflowRead_RevisionRaceReloadsOnce(t *testing.T) {
	for _, scope := range []*workflow.Scope{nil, ptrReadScope(workflow.Shared())} {
		for _, keepsChanging := range []bool{false, true} {
			loads, queries := 0, 0
			first := queryStamped("wf", queryRev1, workflow.ScopeLabelShared, "a")
			second := queryStamped("wf", queryRev2, workflow.ScopeLabelShared, "a")
			svc := layout.NewWorkflowReadService(readAccess{func(_ context.Context, s *workflow.Scope, name string) (*workflow.Workflow, error) {
				require.Equal(t, scope, s)
				require.Equal(t, "wf", name)
				loads++
				if loads == 1 {
					return first, nil
				}
				return second, nil
			}}, readLayouts{func(_ context.Context, s *workflow.Scope, name string) (layout.View, error) {
				require.Equal(t, scope, s)
				require.Equal(t, "wf", name)
				queries++
				rev := queryRev2
				if keepsChanging && queries == 2 {
					rev = "changed-again"
				}
				return layout.View{SavedRevision: rev, DisplayStatus: layout.DisplayFailed, FailureReason: "renderer unavailable", RetryEligible: true}, nil
			}})
			wf, v, err := svc.Read(context.Background(), "wf", scope)
			require.NoError(t, err)
			assert.Same(t, second, wf)
			assert.Equal(t, 2, loads)
			assert.Equal(t, 2, queries)
			assert.Equal(t, queryRev2, v.SavedRevision)
			if keepsChanging {
				assert.Equal(t, "workflow changed while reading arrangement; reload or retry", v.AvailabilityError)
			} else {
				assert.Equal(t, "renderer unavailable", v.FailureReason)
			}
		}
	}
}

func TestWorkflowRead_ExactSharedNeverFallsBackToPrivate(t *testing.T) {
	scope := workflow.Shared()
	wf := queryStamped("dup", queryRev2, workflow.ScopeLabelShared, "a")
	calls := 0
	svc := layout.NewWorkflowReadService(readAccess{func(_ context.Context, s *workflow.Scope, name string) (*workflow.Workflow, error) {
		require.Equal(t, &scope, s)
		require.Equal(t, "dup", name)
		return wf, nil
	}}, readLayouts{func(_ context.Context, s *workflow.Scope, name string) (layout.View, error) {
		require.Equal(t, &scope, s)
		require.Equal(t, "dup", name)
		calls++
		return layout.View{SavedRevision: queryRev2, Findings: []layout.Finding{{Evidence: "shared-only", Source: layout.SourceReview}}, RetryEligible: true}, nil
	}})
	got, v, err := svc.Read(context.Background(), "dup", &scope)
	require.NoError(t, err)
	assert.Same(t, wf, got)
	require.Len(t, v.Findings, 1)
	assert.Equal(t, "shared-only", v.Findings[0].Evidence)
	assert.Equal(t, 1, calls)
}

func TestWorkflowRead_ReloadReauthorizes(t *testing.T) {
	for _, denied := range []error{workflow.ErrNotFound, workflow.ErrMutationPending} {
		loads, queries := 0, 0
		svc := layout.NewWorkflowReadService(readAccess{func(_ context.Context, scope *workflow.Scope, name string) (*workflow.Workflow, error) {
			require.Nil(t, scope)
			require.Equal(t, "wf", name)
			loads++
			if loads > 1 {
				return nil, denied
			}
			return queryStamped("wf", queryRev1, workflow.ScopeLabelPrivate, "a"), nil
		}}, readLayouts{func(_ context.Context, scope *workflow.Scope, name string) (layout.View, error) {
			require.Nil(t, scope)
			require.Equal(t, "wf", name)
			queries++
			return layout.View{SavedRevision: queryRev2}, nil
		}})
		wf, _, err := svc.Read(context.Background(), "wf", nil)
		require.ErrorIs(t, err, denied)
		assert.Nil(t, wf)
		assert.Equal(t, 2, loads)
		assert.Equal(t, 1, queries)
	}
}
