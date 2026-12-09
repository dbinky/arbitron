package apidto

// Schedule preserves WireMap's alphabetical key order and UTC RFC3339Nano times.
// LastFiredAt and Variables encode as null when unset.
type Schedule struct {
	CreatedAt    string         `json:"createdAt"`
	CreatorID    string         `json:"creatorId"`
	CronExpr     string         `json:"cronExpr"`
	Department   string         `json:"department"`
	Enabled      bool           `json:"enabled"`
	ID           string         `json:"id"`
	LastFiredAt  *string        `json:"lastFiredAt"`
	Timezone     string         `json:"timezone"`
	UpdatedAt    string         `json:"updatedAt"`
	Variables    map[string]any `json:"variables"`
	WorkflowID   string         `json:"workflowId"`
	WorkflowName string         `json:"workflowName"`
}

// ScheduleList is the schedules envelope; Schedules is never nil.
type ScheduleList struct {
	Schedules []Schedule `json:"schedules"`
}

// ScheduleRunResult carries an instance ID only when the schedule fired.
type ScheduleRunResult struct {
	Fired      bool   `json:"fired"`
	InstanceID string `json:"instanceId,omitempty"`
}
