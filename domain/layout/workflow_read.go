package layout

import (
	"context"
	"errors"

	"github.com/arbitron/arbitron/domain/workflow"
)

// WorkflowReadAccess authorizes effective and exact-scope manifest reads.
type WorkflowReadAccess interface {
	Load(context.Context, string) (*workflow.Workflow, error)
	LoadExact(context.Context, workflow.Scope, string) (*workflow.Workflow, error)
}

// WorkflowLayoutReader queries arrangement for the same authorized scope.
type WorkflowLayoutReader interface {
	WorkflowLayout(context.Context, string) (View, error)
	WorkflowLayoutExact(context.Context, workflow.Scope, string) (View, error)
}

// WorkflowReadService couples a manifest with its retained arrangement summary.
type WorkflowReadService struct {
	workflows WorkflowReadAccess
	layouts   WorkflowLayoutReader
}

func NewWorkflowReadService(w WorkflowReadAccess, l WorkflowLayoutReader) *WorkflowReadService {
	return &WorkflowReadService{workflows: w, layouts: l}
}

// Read authorizes before querying layout. One authorized reload closes a save
// race; if the revision keeps changing, return a safe revision-keyed fallback.
func (s *WorkflowReadService) Read(ctx context.Context, name string, scope *workflow.Scope) (*workflow.Workflow, View, error) {
	load := func() (*workflow.Workflow, error) {
		if scope != nil {
			return s.workflows.LoadExact(ctx, *scope, name)
		}
		return s.workflows.Load(ctx, name)
	}
	wf, err := load()
	if err != nil {
		return nil, View{}, err
	}
	if wf == nil {
		return nil, View{}, workflow.ErrNotFound
	}
	v := s.arrangement(ctx, name, scope, wf)
	if v.SavedRevision != wf.SavedRevision() {
		wf, err = load()
		if err != nil {
			return nil, View{}, err
		}
		if wf == nil {
			return nil, View{}, workflow.ErrNotFound
		}
		v = s.arrangement(ctx, name, scope, wf)
		if v.SavedRevision != wf.SavedRevision() {
			v = unavailableArrangement(wf, "workflow changed while reading arrangement; reload or retry")
		}
	}
	return wf, v, nil
}

func (s *WorkflowReadService) arrangement(ctx context.Context, name string, scope *workflow.Scope, wf *workflow.Workflow) View {
	if s.layouts == nil {
		return unavailableArrangement(wf, "layout service not configured")
	}
	var v View
	var err error
	if scope != nil {
		v, err = s.layouts.WorkflowLayoutExact(ctx, *scope, name)
	} else {
		v, err = s.layouts.WorkflowLayout(ctx, name)
	}
	if err == nil {
		return v
	}
	reason := "layout status unavailable; reload or retry"
	switch {
	case errors.Is(err, workflow.ErrMutationPending):
		reason = "workflow destination is awaiting durable mutation recovery; retry shortly"
	case errors.Is(err, ErrStoreUnavailable):
		reason = "layout status store unavailable; retry later"
	}
	return unavailableArrangement(wf, reason)
}

// unavailableArrangement matches the retained MCP fallback without exposing a
// query error chain, which may contain storage paths or credentials.
func unavailableArrangement(wf *workflow.Workflow, reason string) View {
	v := View{SavedRevision: wf.SavedRevision(), DisplayStatus: DisplayUnavailable, Findings: []Finding{}, Provenance: ProvenanceLegacy, Available: false, AvailabilityError: reason}
	if wf.Presentation != nil {
		v.Provenance = ProvenanceRetainedPositions
		v.Unreviewed = true
		v.RetryEligible = true
	}
	return v
}
