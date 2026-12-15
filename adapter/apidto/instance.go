package apidto

// Instance is the full single-run response (GET /instances/{id}).
type Instance struct {
	ID                string         `json:"id"`
	OwnerID           string         `json:"ownerId"`
	WorkflowName      string         `json:"workflowName"`
	State             string         `json:"state"`
	Priority          string         `json:"priority"`
	Department        string         `json:"department,omitempty"`
	Visibility        string         `json:"visibility,omitempty"`
	Variables         map[string]any `json:"variables"`
	OriginalVariables map[string]any `json:"originalVariables"`
	CurrentNodeID     *string        `json:"currentNodeId,omitempty"`
	FailedNodeID      *string        `json:"failedNodeId,omitempty"`
	CreatedAt         string         `json:"createdAt"`
	UpdatedAt         string         `json:"updatedAt"`
	CompletedAt       *string        `json:"completedAt,omitempty"`
	QueuedAt          *string        `json:"queuedAt,omitempty"`
	WaitingUntil      *string        `json:"waitingUntil,omitempty"`
	WebhookURL        *string        `json:"webhookUrl,omitempty"`
	WebhookReceived   bool           `json:"webhookReceived,omitempty"`
	WorkflowSnapshot  map[string]any `json:"workflowSnapshot,omitempty"`
	InteractiveNodeID *string        `json:"interactiveNodeId"`
	InteractiveActive bool           `json:"interactiveActive"`
	Layout            *LayoutView    `json:"layout,omitempty"`
	// Remote runners: the run's workspace moves and recovery notices, and
	// (on GET /instances/{id} and instance_get) its operations' placement.
	WorkspaceMoves []WorkspaceMove   `json:"workspaceMoves,omitempty"`
	Recovery       []RecoveryNotice  `json:"recovery,omitempty"`
	Execution      []ExecutionStatus `json:"execution,omitempty"`
}

// InstanceSummary is the lean list-row shape.
type InstanceSummary struct {
	ID            string  `json:"id"`
	OwnerID       string  `json:"ownerId"`
	WorkflowName  string  `json:"workflowName"`
	State         string  `json:"state"`
	Priority      string  `json:"priority"`
	Department    string  `json:"department,omitempty"`
	Visibility    string  `json:"visibility,omitempty"`
	CurrentNodeID *string `json:"currentNodeId,omitempty"`
	CreatedAt     string  `json:"createdAt"`
	UpdatedAt     string  `json:"updatedAt"`
	CompletedAt   *string `json:"completedAt,omitempty"`
	QueuedAt      *string `json:"queuedAt,omitempty"`
	TriggerSource string  `json:"triggerSource"`
	ScheduleID    *string `json:"scheduleId,omitempty"`
	// ParentInstanceID is omitted for a root run.
	ParentInstanceID *string `json:"parentInstanceId,omitempty"`
}

// InstanceListItem is a lean row plus the caller's per-user dismissed flag.
type InstanceListItem struct {
	InstanceSummary
	Dismissed bool `json:"dismissed"`
}

// EnrichedInstanceSummary is the lean row plus the list enrichment.
// SubmitterIdentity is present only for the run owner or an admin.
type EnrichedInstanceSummary struct {
	InstanceSummary
	RunName           string            `json:"runName"`
	FriendlyStep      string            `json:"friendlyStep,omitempty"`
	Model             string            `json:"model,omitempty"`
	Effort            string            `json:"effort,omitempty"`
	Backend           string            `json:"backend,omitempty"`
	Provider          string            `json:"provider,omitempty"`
	NodeType          string            `json:"nodeType,omitempty"`
	GitRef            string            `json:"gitRef,omitempty"`
	RetryCount        int               `json:"retryCount"`
	QueuePosition     int               `json:"queuePosition,omitempty"`
	SubmitterName     string            `json:"submitterName,omitempty"`
	SubmitterIdentity string            `json:"submitterIdentity,omitempty"`
	FailedNodeID      *string           `json:"failedNodeId,omitempty"`
	ChildCount        int               `json:"childCount,omitempty"`
	Execution         []ExecutionStatus `json:"execution,omitempty"`
}

// EnrichedInstanceListItem is one GET /instances row.
type EnrichedInstanceListItem struct {
	EnrichedInstanceSummary
	Dismissed bool `json:"dismissed"`
}

// InstanceList is the GET /instances response: a JSON array, [] when empty.
type InstanceList []EnrichedInstanceListItem

// NodeExecution is one trace record.
type NodeExecution struct {
	ID              string         `json:"id"`
	InstanceID      string         `json:"instanceId"`
	NodeID          string         `json:"nodeId"`
	Attempt         int            `json:"attempt"`
	Status          string         `json:"status"`
	ResolvedInputs  map[string]any `json:"resolvedInputs,omitempty"`
	Output          map[string]any `json:"output,omitempty"`
	Error           map[string]any `json:"error,omitempty"`
	LLMConversation map[string]any `json:"llmConversation,omitempty"`
	LLMModel        *string        `json:"llmModel,omitempty"`
	LLMTokensIn     *int           `json:"llmTokensIn,omitempty"`
	LLMTokensOut    *int           `json:"llmTokensOut,omitempty"`
	ScriptStdout    *string        `json:"scriptStdout,omitempty"`
	ScriptStderr    *string        `json:"scriptStderr,omitempty"`
	ScriptExitCode  *int           `json:"scriptExitCode,omitempty"`
	StartedAt       string         `json:"startedAt"`
	CompletedAt     *string        `json:"completedAt,omitempty"`
	// Remote runners: where the execution ran and its interactive session.
	WorkspaceMoves       []WorkspaceMove     `json:"workspaceMoves,omitempty"`
	Recovery             []RecoveryNotice    `json:"recovery,omitempty"`
	RunnerID             *string             `json:"runnerId,omitempty"`
	SourceID             *string             `json:"sourceId,omitempty"`
	PlacementReason      *string             `json:"placementReason,omitempty"`
	PlacementHistory     []PlacementRecord   `json:"placementHistory,omitempty"`
	SessionInvocationID  *string             `json:"sessionInvocationId,omitempty"`
	SessionCheckpointRef *string             `json:"sessionCheckpointRef,omitempty"`
	SessionPinRunnerID   *string             `json:"sessionPinRunnerId,omitempty"`
	SessionGeneration    int64               `json:"sessionGeneration,omitempty"`
	SessionMoves         []SessionMoveRecord `json:"sessionMoves,omitempty"`
}

// VariableSnapshot is one variable-history entry.
type VariableSnapshot struct {
	ID         string         `json:"id"`
	InstanceID string         `json:"instanceId"`
	NodeID     string         `json:"nodeId"`
	Variables  map[string]any `json:"variables"`
	CapturedAt string         `json:"capturedAt"`
}

// Intervention is one non-owner action on a run.
type Intervention struct {
	ID          string  `json:"id"`
	InstanceID  string  `json:"instanceId"`
	ActorUserID string  `json:"actorUserId"`
	Action      string  `json:"action"`
	Detail      *string `json:"detail,omitempty"`
	CreatedAt   string  `json:"createdAt"`
}

// StatusResult is the small acknowledgement written by control actions, e.g.
// {"status":"paused"}, {"status":"cancelled","state":"cancelled"} or
// {"status":"published","name":"x"}. Optional members are omitted when empty.
type StatusResult struct {
	Status string `json:"status"`
	State  string `json:"state,omitempty"`
	Name   string `json:"name,omitempty"`
}

// TriggerResult is the POST /workflows/{name}/trigger response.
type TriggerResult struct {
	InstanceID string `json:"instanceId"`
	State      string `json:"state"`
}

// RerunResult is the POST /instances/{id}/rerun response: the new run's id and
// its state ("running").
type RerunResult struct {
	InstanceID string `json:"instanceId"`
	State      string `json:"state"`
}

// InteractiveAbandonResult is the POST /instances/{id}/interactive/abandon
// response, e.g. {"status":"abandoned","instanceId":"…"}.
type InteractiveAbandonResult struct {
	Status     string `json:"status"`
	InstanceID string `json:"instanceId"`
}

// InteractiveEndResult is the POST /instances/{id}/interact/end response; an
// absent session output is {} rather than null.
type InteractiveEndResult struct {
	Output map[string]any `json:"output"`
}
