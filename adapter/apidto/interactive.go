package apidto

// InteractiveTurnReceipt is the 202 body of POST /instances/{id}/interact/messages.
type InteractiveTurnReceipt struct {
	Accepted   bool   `json:"accepted"`
	InstanceID string `json:"instanceId"`
	TurnID     string `json:"turnId"`
}

// InteractiveTurnResult is GET /instances/{id}/interact/turns/{turnId}.
// Status is "pending", "completed" or "failed".
type InteractiveTurnResult struct {
	TurnID           string         `json:"turnId"`
	InstanceID       string         `json:"instanceId"`
	NodeID           string         `json:"nodeId"`
	Status           string         `json:"status"`
	Reply            *string        `json:"reply,omitempty"`
	SessionCompleted bool           `json:"sessionCompleted"`
	Output           map[string]any `json:"output,omitempty"`
	Error            *TurnError     `json:"error,omitempty"`
	CreatedAt        string         `json:"createdAt"`
	CompletedAt      *string        `json:"completedAt,omitempty"`
}

// TurnError is a failed turn's client-safe coded outcome; Status is the HTTP
// status the code maps to.
type TurnError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// InteractiveHistory is GET /instances/{id}/interact/history.
type InteractiveHistory struct {
	InstanceID   string         `json:"instanceId"`
	NodeID       string         `json:"nodeId"`
	Conversation map[string]any `json:"conversation"`
}
