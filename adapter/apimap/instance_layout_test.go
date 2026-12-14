package apimap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

type stubLayoutSource struct {
	view layout.View
	err  error
	got  uuid.UUID
}

func (s *stubLayoutSource) InstanceLayout(_ context.Context, id uuid.UUID) (layout.View, error) {
	s.got = id
	return s.view, s.err
}

func layoutInstance(t *testing.T, wf *workflow.Workflow) *instance.Instance {
	t.Helper()
	inst := &instance.Instance{ID: uuid.MustParse("00000000-0000-0000-0000-00000000a001")}
	if wf != nil {
		b, err := json.Marshal(wf)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &inst.WorkflowSnapshot))
	}
	return inst
}

// Happy path: a successful query is returned unchanged, for this instance.
func TestInstanceLayout_ReturnsQueriedView(t *testing.T) {
	src := &stubLayoutSource{view: layout.View{DisplayStatus: layout.DisplayUnavailable, SavedRevision: "rev-9", Findings: []layout.Finding{}}}
	inst := layoutInstance(t, nil)
	got := InstanceLayout(context.Background(), src, inst)
	assert.Equal(t, src.view, got)
	assert.Equal(t, inst.ID, src.got)
}

// Edge: no layout service wired gives the legacy unavailable view, findings
// [] (not null), and never a typed-nil panic.
func TestInstanceLayout_NilSourceIsNotConfigured(t *testing.T) {
	got := InstanceLayout(context.Background(), nil, layoutInstance(t, nil))
	assert.Equal(t, layout.DisplayUnavailable, got.DisplayStatus)
	assert.Equal(t, layout.ProvenanceLegacy, got.Provenance)
	assert.Equal(t, "layout service not configured", got.AvailabilityError)
	assert.True(t, got.Unreviewed)
	b, _ := json.Marshal(LayoutView(got))
	assert.Contains(t, string(b), `"findings":[]`)
}

// Failure: query errors only ever surface a fixed reason, never the cause.
func TestInstanceLayout_ErrorReasonsHideCauses(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{fmt.Errorf("db at /var/secret: %w", workflow.ErrMutationPending), "workflow destination is awaiting durable mutation recovery; retry shortly"},
		{fmt.Errorf("db at /var/secret: %w", layout.ErrStoreUnavailable), "layout status store unavailable; retry later"},
		{errors.New("policy row 42 at /var/secret"), "layout status unavailable; reload or retry"},
	} {
		got := InstanceLayout(context.Background(), &stubLayoutSource{err: tc.err}, layoutInstance(t, nil))
		assert.Equal(t, tc.reason, got.AvailabilityError)
		b, _ := json.Marshal(got)
		assert.NotContains(t, string(b), "/var/secret")
	}
}

// Edge: the authorised snapshot's retained presentation still drives the
// fallback (saved revision, retry eligibility, retained positions).
func TestInstanceLayout_FallbackUsesSnapshotPresentation(t *testing.T) {
	wf := &workflow.Workflow{
		Name:         "wf",
		Nodes:        []workflow.Node{{ID: "t1", Type: "transform"}},
		Presentation: &workflow.Presentation{Revision: "rev-1", Name: "wf"},
	}
	got := InstanceLayout(context.Background(), &stubLayoutSource{err: errors.New("x")}, layoutInstance(t, wf))
	assert.Equal(t, "rev-1", got.SavedRevision)
	assert.True(t, got.RetryEligible)
	require.NotNil(t, got.Retained)
	assert.Equal(t, layout.ProvenanceRetainedPositions, got.Provenance)
}
