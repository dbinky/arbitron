package apidto

import "encoding/json"

// WorkflowLifecycleResult is the result of rename/duplicate/unpublish/archive/
// unarchive/transfer.
type WorkflowLifecycleResult struct {
	Status   string `json:"status"`
	Name     string `json:"name"`
	NewOwner string `json:"newOwner,omitempty"`
}

// AuditEvent is one workflow audit-trail entry. Detail is a JSON value.
type AuditEvent struct {
	ID         string          `json:"id"`
	OccurredAt string          `json:"occurredAt"`
	ActorID    string          `json:"actorId"`
	Action     string          `json:"action"`
	Target     string          `json:"target"`
	Detail     json.RawMessage `json:"detail"`
}

// GroupParent names the enclosing group and task of a nested group.
type GroupParent struct {
	GroupNodeID string `json:"groupNodeId"`
	TaskKey     string `json:"taskKey"`
}

// GroupAdvisory is one validation finding attached to a group view.
type GroupAdvisory struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	NodeID   string `json:"nodeId,omitempty"`
	EdgeIdx  int    `json:"edgeIdx,omitempty"`
	Severity string `json:"severity,omitempty"`
	TaskKey  string `json:"taskKey,omitempty"`
}

// GroupView is the read view of one parallel_group node.
type GroupView struct {
	NodeID        string              `json:"nodeId"`
	Label         string              `json:"label,omitempty"`
	Entrypoint    bool                `json:"entrypoint"`
	Config        json.RawMessage     `json:"config"`
	SuccessTarget string              `json:"successTarget"`
	FailureTarget string              `json:"failureTarget"`
	Bodies        map[string][]string `json:"bodies"`
	Nested        []string            `json:"nested"`
	Parent        *GroupParent        `json:"parent,omitempty"`
	Advisories    []GroupAdvisory     `json:"advisories,omitempty"`
}

// GroupDeleteResult reports the nodes left behind by a group delete.
type GroupDeleteResult struct {
	NodeID        string   `json:"nodeId"`
	RetainedNodes []string `json:"retainedNodes"`
}
