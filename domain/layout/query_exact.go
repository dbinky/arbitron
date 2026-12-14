package layout

import (
	"context"
	"fmt"

	"github.com/arbitron/arbitron/domain/workflow"
)

// ExactWorkflowAccess is optional: existing effective-read consumers need not
// support exact reads. Absence must never cause private/shared fallback.
type ExactWorkflowAccess interface {
	LoadExact(context.Context, workflow.Scope, string) (*workflow.Workflow, error)
}

// exactLayoutAccess keeps the locked reload in rearrangeWorkflow on the same
// scope as the initial authorized read.
type exactLayoutAccess struct {
	WorkflowAccess
	exact ExactWorkflowAccess
	scope workflow.Scope
}

func (a exactLayoutAccess) LoadForLayout(ctx context.Context, name string) (*workflow.Workflow, workflow.Scope, error) {
	wf, err := a.exact.LoadExact(ctx, a.scope, name)
	return wf, a.scope, err
}

// WorkflowLayoutExact queries the manifest from exactly scope, including when
// an old renderer contract needs a refresh under the destination lock.
func (q *QueryService) WorkflowLayoutExact(ctx context.Context, scope workflow.Scope, name string) (View, error) {
	var access WorkflowAccess
	if q != nil {
		access = q.workflows
	}
	if err := q.ready(access, false); err != nil {
		return View{}, err
	}
	exact, ok := access.(ExactWorkflowAccess)
	if !ok {
		return View{}, fmt.Errorf("%w: exact workflow access is not configured", ErrStoreUnavailable)
	}
	wf, err := exact.LoadExact(ctx, scope, name)
	if err != nil {
		return View{}, err
	}
	if wf == nil {
		return View{}, fmt.Errorf("%w: %s", workflow.ErrNotFound, name)
	}
	if err := queryDefinition(wf); err != nil {
		return View{}, err
	}
	v, stale := q.reader.view(ctx, wf)
	return q.refreshStale(ctx, wf, v, stale, func() error {
		return q.rearrangeWorkflow(ctx, exactLayoutAccess{WorkflowAccess: access, exact: exact, scope: scope}, wf, scope, name)
	}), nil
}
