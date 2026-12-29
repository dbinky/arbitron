package apidto

// Notification is one notification; CreatedAt has millisecond precision.
type Notification struct {
	ID           string `json:"id"`
	InstanceID   string `json:"instanceId"`
	WorkflowName string `json:"workflowName"`
	Type         string `json:"type"`
	Message      string `json:"message,omitempty"`
	Read         bool   `json:"read"`
	Dismissed    bool   `json:"dismissed"`
	CreatedAt    string `json:"createdAt"`
}

// NotificationList is one page; Items is never nil.
type NotificationList struct {
	Items   []Notification `json:"items"`
	HasMore bool           `json:"hasMore"`
}

// UnreadCount is the unread notification count.
type UnreadCount struct {
	Count int `json:"count"`
}
