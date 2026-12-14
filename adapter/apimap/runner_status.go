package apimap

import (
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/instance"
)

// WorkspaceMoves projects a run's workspace moves; nil stays nil (omitted).
func WorkspaceMoves(in []instance.WorkspaceMove) []apidto.WorkspaceMove {
	if in == nil {
		return nil
	}
	out := make([]apidto.WorkspaceMove, len(in))
	for i, m := range in {
		out[i] = apidto.WorkspaceMove{
			From: m.From, To: m.To, Reason: m.Reason, Bytes: m.Bytes,
			Generation: m.Generation, At: m.At,
			TargetJobID: uuidPtr(m.TargetJobID), InvocationID: uuidPtr(m.InvocationID),
			NodeID: m.NodeID, OperationID: m.OperationID,
			FromGeneration: m.FromGeneration, ToGeneration: m.ToGeneration,
		}
	}
	return out
}

// RecoveryNotices projects recovery notices; nil stays nil (omitted).
func RecoveryNotices(in []instance.RecoveryNotice) []apidto.RecoveryNotice {
	if in == nil {
		return nil
	}
	out := make([]apidto.RecoveryNotice, len(in))
	for i, n := range in {
		out[i] = apidto.RecoveryNotice{NodeID: n.NodeID, JobID: n.JobID.String(), RunnerID: n.RunnerID, Reason: n.Reason, At: n.At, Text: n.Text}
	}
	return out
}

// ExecutionStatuses projects a run's operation placement; nil stays nil.
func ExecutionStatuses(in []instance.ExecutionStatus) []apidto.ExecutionStatus {
	if in == nil {
		return nil
	}
	out := make([]apidto.ExecutionStatus, len(in))
	for i, s := range in {
		var progress *apidto.MoveProgress
		if s.Progress != nil {
			progress = &apidto.MoveProgress{BytesDone: s.Progress.BytesDone, BytesTotal: s.Progress.BytesTotal}
		}
		out[i] = apidto.ExecutionStatus{
			RunID: s.RunID.String(), NodeID: s.NodeID, OperationID: s.OperationID,
			JobID: s.JobID.String(), State: string(s.State), RunnerID: s.RunnerID,
			SourceID: s.SourceID, Group: s.Group, Model: s.Model, Reason: s.Reason,
			NextReset: s.NextReset, Progress: progress, HomeRunnerID: s.HomeRunnerID,
			SessionPinRunnerID: s.SessionPinRunnerID,
		}
	}
	return out
}

// PlacementRecords projects placement history; nil stays nil (omitted).
func PlacementRecords(in []instance.PlacementRecord) []apidto.PlacementRecord {
	if in == nil {
		return nil
	}
	out := make([]apidto.PlacementRecord, len(in))
	for i, p := range in {
		out[i] = apidto.PlacementRecord{JobID: p.JobID, RunnerID: p.RunnerID, SourceID: p.SourceID, Reason: p.Reason, Outcome: p.Outcome, Generation: p.Generation, At: p.At.UTC().Format(apiTime)}
	}
	return out
}

// SessionMoves projects interactive session moves; nil stays nil (omitted).
func SessionMoves(in []instance.SessionMoveRecord) []apidto.SessionMoveRecord {
	if in == nil {
		return nil
	}
	out := make([]apidto.SessionMoveRecord, len(in))
	for i, m := range in {
		out[i] = apidto.SessionMoveRecord{
			ID: m.ID.String(), RunID: m.RunID.String(), InvocationID: m.InvocationID.String(),
			NodeID: m.NodeID, FromRunner: m.FromRunner, ToRunner: m.ToRunner, Reason: m.Reason,
			Lossy: m.Lossy, Notice: m.Notice, Generation: m.Generation, At: m.At,
			RequestID: m.RequestID.String(), TurnIndex: m.TurnIndex,
		}
	}
	return out
}

func uuidPtr(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}
