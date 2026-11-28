package http

import (
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/instance"
)

// TurnRestartedEventDTO identifies the accepted turn being replayed. Clients
// discard partial tokens and frames below Generation.
type TurnRestartedEventDTO struct {
	InstanceID   string `json:"instanceId"`
	NodeID       string `json:"nodeId"`
	InvocationID string `json:"invocationId"`
	RequestID    string `json:"requestId"`
	TurnIndex    int    `json:"turnIndex"`
	Generation   int64  `json:"generation"`
}

// ContextNoticeEventDTO describes a lossy session move, both as a live
// interactive.context_notice event and in reconnect history's notices.
type ContextNoticeEventDTO struct {
	InstanceID   string `json:"instanceId"`
	NodeID       string `json:"nodeId"`
	InvocationID string `json:"invocationId"`
	RequestID    string `json:"requestId"`
	TurnIndex    int    `json:"turnIndex"`
	Generation   int64  `json:"generation"`
	Notice       string `json:"notice"`
	Lossy        bool   `json:"lossy"`
}

// contextNotices lists the persisted loss notices of one node's session moves.
func contextNotices(instanceID uuid.UUID, nodeID string, moves []instance.SessionMoveRecord) []ContextNoticeEventDTO {
	var out []ContextNoticeEventDTO
	for _, m := range moves {
		if !m.Lossy || m.Notice == "" || (m.NodeID != "" && m.NodeID != nodeID) {
			continue
		}
		out = append(out, ContextNoticeEventDTO{
			InstanceID: instanceID.String(), NodeID: nodeID,
			InvocationID: m.InvocationID.String(), RequestID: m.RequestID.String(),
			TurnIndex: m.TurnIndex, Generation: m.Generation, Notice: m.Notice, Lossy: true,
		})
	}
	return out
}
