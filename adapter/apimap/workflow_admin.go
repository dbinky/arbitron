package apimap

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/workflow"
)

// AuditEvents projects audit events; the result is never nil.
func AuditEvents(events []audit.Event) []apidto.AuditEvent {
	out := make([]apidto.AuditEvent, 0, len(events))
	for _, ev := range events {
		out = append(out, apidto.AuditEvent{
			ID:         ev.ID.String(),
			OccurredAt: formatRFC3339UTC(ev.OccurredAt),
			ActorID:    ev.ActorID,
			Action:     ev.Action,
			Target:     ev.Target,
			Detail:     auditDetailJSON(ev.Detail),
		})
	}
	return out
}

// auditDetailJSON keeps a valid JSON detail as-is, maps "" to {} (the store's
// own normalization) and wraps anything else as a JSON string.
func auditDetailJSON(detail string) json.RawMessage {
	if detail == "" {
		return json.RawMessage(`{}`)
	}
	if json.Valid([]byte(detail)) {
		return json.RawMessage(detail)
	}
	quoted, _ := json.Marshal(detail)
	return json.RawMessage(quoted)
}

// GroupView projects a domain group view. Nil-ness of Bodies, Nested and
// Advisories is preserved so the JSON equals the MCP marshal of the domain view.
func GroupView(v *workflow.GroupView) (apidto.GroupView, error) {
	if v == nil {
		return apidto.GroupView{}, errors.New("apimap: nil group view")
	}
	cfg, err := json.Marshal(v.Config)
	if err != nil {
		return apidto.GroupView{}, fmt.Errorf("apimap: marshalling group config: %w", err)
	}
	out := apidto.GroupView{
		NodeID:        v.NodeID,
		Label:         v.Label,
		Entrypoint:    v.Entrypoint,
		Config:        cfg,
		SuccessTarget: v.SuccessTarget,
		FailureTarget: v.FailureTarget,
		Bodies:        v.Bodies,
		Nested:        v.Nested,
	}
	if v.Parent != nil {
		out.Parent = &apidto.GroupParent{GroupNodeID: v.Parent.GroupNodeID, TaskKey: v.Parent.TaskKey}
	}
	if v.Advisories != nil {
		out.Advisories = make([]apidto.GroupAdvisory, 0, len(v.Advisories))
		for _, a := range v.Advisories {
			out.Advisories = append(out.Advisories, apidto.GroupAdvisory{
				Code:     a.Code,
				Message:  a.Message,
				NodeID:   a.NodeID,
				EdgeIdx:  a.EdgeIdx,
				Severity: a.Severity,
				TaskKey:  a.TaskKey,
			})
		}
	}
	return out, nil
}

// GroupViews projects a list in order; the result is never nil.
func GroupViews(vs []workflow.GroupView) ([]apidto.GroupView, error) {
	out := make([]apidto.GroupView, 0, len(vs))
	for i := range vs {
		v, err := GroupView(&vs[i])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// GroupDeleteResult projects a delete result, preserving RetainedNodes nil-ness.
func GroupDeleteResult(r *workflow.GroupDeleteResult) apidto.GroupDeleteResult {
	if r == nil {
		return apidto.GroupDeleteResult{}
	}
	return apidto.GroupDeleteResult{NodeID: r.NodeID, RetainedNodes: r.RetainedNodes}
}
