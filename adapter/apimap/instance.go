package apimap

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Instance projects a run. The webhook secret hash is never copied; the
// inbound webhook URL keeps its existing authorized projection (the wait
// path), and the interactive fields are derived from the snapshot. Layout is
// left nil: the caller attaches LayoutView(...) when it has one.
func Instance(inst *instance.Instance) apidto.Instance {
	resp := apidto.Instance{
		ID:                inst.ID.String(),
		OwnerID:           inst.OwnerID.String(),
		WorkflowName:      inst.WorkflowName,
		State:             string(inst.State),
		Priority:          string(inst.Priority),
		Variables:         inst.Variables,
		OriginalVariables: inst.OriginalVariables,
		CurrentNodeID:     inst.CurrentNodeID,
		FailedNodeID:      inst.FailedNodeID,
		CreatedAt:         inst.CreatedAt.Format(apiTime),
		UpdatedAt:         inst.UpdatedAt.Format(apiTime),
		CompletedAt:       timePtr(inst.CompletedAt, apiTime),
		QueuedAt:          timePtr(inst.QueuedAt, apiTime),
		WaitingUntil:      timePtr(inst.WaitingUntil, apiTime),
		Department:        inst.Department,
		Visibility:        string(inst.Visibility),
		WorkflowSnapshot:  inst.WorkflowSnapshot,
		Recovery:          RecoveryNotices(inst.Recovery),
		WorkspaceMoves:    WorkspaceMoves(inst.WorkspaceMoves),
	}
	if inst.WebhookToken != nil {
		url := fmt.Sprintf("/api/v1/webhooks/wait/%s", *inst.WebhookToken)
		resp.WebhookURL = &url
	}
	if inst.WebhookReceivedAt != nil {
		resp.WebhookReceived = true
	}
	if inst.State == instance.StateWaiting && inst.CurrentNodeID != nil && *inst.CurrentNodeID != "" {
		if IsInteractiveNode(inst.WorkflowSnapshot, *inst.CurrentNodeID) {
			nodeID := *inst.CurrentNodeID
			resp.InteractiveNodeID = &nodeID
			resp.InteractiveActive = true
		}
	}
	return resp
}

// IsInteractiveNode reports whether nodeID in the run snapshot is an
// interactive node type. An undecodable snapshot or unknown node is false.
func IsInteractiveNode(snapshot map[string]any, nodeID string) bool {
	node, err := engine.FindNodeByID(snapshot, nodeID)
	if err != nil {
		return false
	}
	return workflow.IsInteractive(node.Type)
}

// InstanceSummary projects the lean list row.
func InstanceSummary(s instance.InstanceSummary) apidto.InstanceSummary {
	dto := apidto.InstanceSummary{
		ID:            s.ID.String(),
		OwnerID:       s.OwnerID.String(),
		WorkflowName:  s.WorkflowName,
		State:         string(s.State),
		Priority:      string(s.Priority),
		CurrentNodeID: s.CurrentNodeID,
		CreatedAt:     s.CreatedAt.Format(apiTime),
		UpdatedAt:     s.UpdatedAt.Format(apiTime),
		CompletedAt:   timePtr(s.CompletedAt, apiTime),
		QueuedAt:      timePtr(s.QueuedAt, apiTime),
		Department:    s.Department,
		Visibility:    string(s.Visibility),
		TriggerSource: string(s.TriggerSource),
	}
	if s.ScheduleID != nil {
		v := s.ScheduleID.String()
		dto.ScheduleID = &v
	}
	if s.ParentInstanceID != nil {
		v := s.ParentInstanceID.String()
		dto.ParentInstanceID = &v
	}
	return dto
}

// RevealIdentity is the submitter-identity rule: the account identity (an
// email, PII) is shown only to the run owner or an admin. No identity in ctx
// reveals nothing.
func RevealIdentity(ctx context.Context, ownerID uuid.UUID) bool {
	viewer, ok := identity.FromContext(ctx)
	return ok && (viewer.IsAdmin() || viewer.UserID == ownerID)
}

// EnrichedSummary projects an enriched list row; SubmitterIdentity is set
// only when revealIdentity is true (see RevealIdentity).
func EnrichedSummary(e instance.EnrichedInstanceSummary, revealIdentity bool) apidto.EnrichedInstanceSummary {
	dto := apidto.EnrichedInstanceSummary{
		InstanceSummary: InstanceSummary(e.InstanceSummary),
		RunName:         e.RunName,
		FriendlyStep:    e.FriendlyStep,
		Model:           e.Model,
		Effort:          e.Effort,
		Backend:         e.Backend,
		Provider:        e.Provider,
		NodeType:        e.NodeType,
		GitRef:          e.GitRef,
		RetryCount:      e.RetryCount,
		QueuePosition:   e.QueuePosition,
		SubmitterName:   e.Submitter.Name,
		FailedNodeID:    e.FailedNodeID,
		ChildCount:      e.ChildCount,
		Execution:       ExecutionStatuses(e.Execution),
	}
	if revealIdentity {
		dto.SubmitterIdentity = e.Submitter.AccountIdentity
	}
	return dto
}

// EnrichedListItem is one GET /instances row for the caller in ctx.
func EnrichedListItem(ctx context.Context, e instance.EnrichedInstanceSummary, dismissed bool) apidto.EnrichedInstanceListItem {
	return apidto.EnrichedInstanceListItem{
		EnrichedInstanceSummary: EnrichedSummary(e, RevealIdentity(ctx, e.OwnerID)),
		Dismissed:               dismissed,
	}
}

// NodeExecution projects one trace record.
func NodeExecution(exec *instance.NodeExecution) apidto.NodeExecution {
	dto := apidto.NodeExecution{
		ID:              exec.ID.String(),
		InstanceID:      exec.InstanceID.String(),
		NodeID:          exec.NodeID,
		Attempt:         exec.Attempt,
		Status:          string(exec.Status),
		ResolvedInputs:  exec.ResolvedInputs,
		Output:          exec.Output,
		Error:           exec.Error,
		LLMConversation: exec.LLMConversation,
		LLMModel:        exec.LLMModel,
		LLMTokensIn:     exec.LLMTokensIn,
		LLMTokensOut:    exec.LLMTokensOut,
		ScriptStdout:    exec.ScriptStdout,
		ScriptStderr:    exec.ScriptStderr,
		ScriptExitCode:  exec.ScriptExitCode,
		StartedAt:       exec.StartedAt.Format(apiTime),
		CompletedAt:     timePtr(exec.CompletedAt, apiTime),

		WorkspaceMoves:       WorkspaceMoves(exec.WorkspaceMoves),
		Recovery:             RecoveryNotices(exec.Recovery),
		RunnerID:             exec.RunnerID,
		SourceID:             exec.SourceID,
		PlacementReason:      exec.PlacementReason,
		PlacementHistory:     PlacementRecords(exec.PlacementHistory),
		SessionCheckpointRef: exec.SessionCheckpointRef,
		SessionPinRunnerID:   exec.SessionPinRunner,
		SessionGeneration:    exec.SessionGeneration,
		SessionMoves:         SessionMoves(exec.SessionMoves),
	}
	if exec.SessionInvocationID != uuid.Nil {
		s := exec.SessionInvocationID.String()
		dto.SessionInvocationID = &s
	}
	return dto
}

// NodeExecutions projects a trace; the result is never nil.
func NodeExecutions(execs []instance.NodeExecution) []apidto.NodeExecution {
	out := make([]apidto.NodeExecution, len(execs))
	for i := range execs {
		out[i] = NodeExecution(&execs[i])
	}
	return out
}

// VariableSnapshot projects one variable-history entry.
func VariableSnapshot(snap *instance.VariableSnapshot) apidto.VariableSnapshot {
	return apidto.VariableSnapshot{
		ID:         snap.ID.String(),
		InstanceID: snap.InstanceID.String(),
		NodeID:     snap.NodeID,
		Variables:  snap.Variables,
		CapturedAt: snap.CapturedAt.Format(apiTime),
	}
}

// VariableSnapshots projects a variable history; the result is never nil.
func VariableSnapshots(snaps []instance.VariableSnapshot) []apidto.VariableSnapshot {
	out := make([]apidto.VariableSnapshot, len(snaps))
	for i := range snaps {
		out[i] = VariableSnapshot(&snaps[i])
	}
	return out
}

// Intervention projects one audit entry.
func Intervention(iv *instance.Intervention) apidto.Intervention {
	return apidto.Intervention{
		ID:          iv.ID.String(),
		InstanceID:  iv.InstanceID.String(),
		ActorUserID: iv.ActorUserID.String(),
		Action:      iv.Action,
		Detail:      iv.Detail,
		CreatedAt:   iv.CreatedAt.Format(apiTime),
	}
}

// Interventions projects an audit trail; the result is never nil.
func Interventions(ivs []instance.Intervention) []apidto.Intervention {
	out := make([]apidto.Intervention, len(ivs))
	for i := range ivs {
		out[i] = Intervention(&ivs[i])
	}
	return out
}
