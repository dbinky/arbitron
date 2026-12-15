package apidto

import "time"

// The remote-runner shapes below reproduce, field for field, the JSON the
// domain types emitted when REST and MCP wrote them directly (identifiers as
// strings, times as RFC 3339). adapter/apimap converts the domain values.

// WorkspaceMove is one recorded move of a run's workspace between runners.
type WorkspaceMove struct {
	From           string    `json:"from"`
	To             string    `json:"to"`
	Reason         string    `json:"reason"`
	Bytes          int64     `json:"bytes"`
	Generation     int64     `json:"generation"`
	At             time.Time `json:"at"`
	TargetJobID    *string   `json:"targetJobId,omitempty"`
	InvocationID   *string   `json:"invocationId,omitempty"`
	NodeID         string    `json:"nodeId"`
	OperationID    string    `json:"operationId"`
	FromGeneration int64     `json:"fromGeneration"`
	ToGeneration   int64     `json:"toGeneration"`
}

// RecoveryNotice tells the run's owner that a step was recovered from a lost
// runner.
type RecoveryNotice struct {
	NodeID   string    `json:"nodeId"`
	JobID    string    `json:"jobId"`
	RunnerID string    `json:"runnerId"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
	Text     string    `json:"text"`
}

// MoveProgress is the transfer progress of a workspace move.
type MoveProgress struct {
	BytesDone  int64 `json:"bytesDone"`
	BytesTotal int64 `json:"bytesTotal"`
}

// ExecutionStatus is the placement status of one dispatched operation.
type ExecutionStatus struct {
	RunID              string        `json:"runId"`
	NodeID             string        `json:"nodeId"`
	OperationID        string        `json:"operationId"`
	JobID              string        `json:"jobId"`
	State              string        `json:"state"`
	RunnerID           string        `json:"runnerId,omitempty"`
	SourceID           string        `json:"sourceId,omitempty"`
	Group              string        `json:"group,omitempty"`
	Model              string        `json:"model,omitempty"`
	Reason             string        `json:"reason,omitempty"`
	NextReset          *time.Time    `json:"nextReset,omitempty"`
	Progress           *MoveProgress `json:"progress,omitempty"`
	HomeRunnerID       string        `json:"homeRunnerId,omitempty"`
	SessionPinRunnerID string        `json:"sessionPinRunnerId,omitempty"`
}

// PlacementRecord is one placement decision for a node execution.
type PlacementRecord struct {
	JobID      string `json:"jobId"`
	RunnerID   string `json:"runnerId"`
	SourceID   string `json:"sourceId,omitempty"`
	Reason     string `json:"reason"`
	Outcome    string `json:"outcome"`
	Generation int64  `json:"generation"`
	At         string `json:"at"`
}

// SessionMoveRecord is one move of an interactive session between runners.
type SessionMoveRecord struct {
	ID           string    `json:"id"`
	RunID        string    `json:"runId"`
	InvocationID string    `json:"invocationId"`
	NodeID       string    `json:"nodeId"`
	FromRunner   string    `json:"fromRunner"`
	ToRunner     string    `json:"toRunner"`
	Reason       string    `json:"reason"`
	Lossy        bool      `json:"lossy"`
	Notice       string    `json:"notice,omitempty"`
	Generation   int64     `json:"generation"`
	At           time.Time `json:"at"`
	RequestID    string    `json:"requestId"`
	TurnIndex    int       `json:"turnIndex"`
}
