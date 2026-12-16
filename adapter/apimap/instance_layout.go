package apimap

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

// InstanceLayoutSource is the authorised per-instance layout query
// (implemented by *layout.QueryService; adapter/http.LayoutQueryService
// satisfies it).
type InstanceLayoutSource interface {
	InstanceLayout(ctx context.Context, id uuid.UUID) (layout.View, error)
}

// InstanceLayout returns the instance's layout view. When src is nil or the
// query fails it returns the fallback REST GET /instances/{id} has always
// embedded: an unavailable legacy view that names only a fixed availability
// reason (query causes can carry storage or policy details) plus whatever the
// already-authorised workflow snapshot supplies (groups, retained positions).
func InstanceLayout(ctx context.Context, src InstanceLayoutSource, inst *instance.Instance) layout.View {
	var view layout.View
	var err error
	if src == nil {
		err = errors.New("layout service not configured")
	} else {
		view, err = src.InstanceLayout(ctx, inst.ID)
	}
	if err == nil {
		return view
	}
	reason := "layout status unavailable; reload or retry"
	switch {
	case src == nil:
		reason = "layout service not configured"
	case errors.Is(err, workflow.ErrMutationPending):
		reason = "workflow destination is awaiting durable mutation recovery; retry shortly"
	case errors.Is(err, layout.ErrStoreUnavailable):
		reason = "layout status store unavailable; retry later"
	}
	out := layout.View{
		DisplayStatus:     layout.DisplayUnavailable,
		Findings:          []layout.Finding{},
		Provenance:        layout.ProvenanceLegacy,
		Available:         false,
		Unreviewed:        true,
		AvailabilityError: reason,
	}
	if wf, decodeErr := engine.DecodeWorkflowSnapshot(inst.WorkflowSnapshot); decodeErr == nil {
		graph, _ := layout.BuildGraph(wf)
		out.Groups = graph.Groups
		if wf.Presentation != nil {
			retained := wf.Presentation.Retained
			out.SavedRevision = wf.SavedRevision()
			out.RetryEligible = out.SavedRevision != ""
			out.Retained = &retained
			out.Provenance = layout.ProvenanceRetainedPositions
		}
	}
	return out
}
