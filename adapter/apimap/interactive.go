package apimap

import (
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// InteractiveTurnReceipt maps an accepted turn to its 202 receipt.
func InteractiveTurnReceipt(t instance.InteractiveTurn) apidto.InteractiveTurnReceipt {
	return apidto.InteractiveTurnReceipt{Accepted: true, InstanceID: t.InstanceID.String(), TurnID: t.ID.String()}
}

// InteractiveTurnResult maps a stored turn. A failed turn carries its code,
// client-safe message and the HTTP status the code maps to.
func InteractiveTurnResult(t instance.InteractiveTurn) apidto.InteractiveTurnResult {
	out := apidto.InteractiveTurnResult{
		TurnID:           t.ID.String(),
		InstanceID:       t.InstanceID.String(),
		NodeID:           t.NodeID,
		Status:           string(t.Status),
		SessionCompleted: t.SessionCompleted,
		Output:           t.Output,
		CreatedAt:        t.CreatedAt.UTC().Format(time.RFC3339),
	}
	if t.Reply != nil {
		reply := *t.Reply
		out.Reply = &reply
	}
	if t.CompletedAt != nil {
		at := t.CompletedAt.UTC().Format(time.RFC3339)
		out.CompletedAt = &at
	}
	if t.Status == instance.TurnFailed {
		out.Error = &apidto.TurnError{Code: t.ErrorCode, Message: t.ErrorMessage, Status: StatusForCode(t.ErrorCode)}
	}
	return out
}

// InteractiveHistory maps the service history; a nil conversation is {}.
func InteractiveHistory(h engine.InteractiveHistory) apidto.InteractiveHistory {
	conv := h.Conversation
	if conv == nil {
		conv = map[string]any{}
	}
	return apidto.InteractiveHistory{InstanceID: h.InstanceID.String(), NodeID: h.NodeID, Conversation: conv}
}
