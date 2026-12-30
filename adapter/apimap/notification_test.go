package apimap

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/notification"
)

func TestNotification_LegacyBytes(t *testing.T) {
	n := notification.Notification{
		ID: uuid.MustParse("00000000-0000-0000-0000-00000000b001"), InstanceID: uuid.MustParse("00000000-0000-0000-0000-00000000a001"),
		WorkflowName: "wf", Type: notification.Type("completed"), Read: true, Dismissed: false,
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 13, 0, time.UTC), UpdatedAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-00000000b001","instanceId":"00000000-0000-0000-0000-00000000a001","workflowName":"wf","type":"completed","read":true,"dismissed":false,"createdAt":"2026-01-01T00:00:13.000Z"}`, mustJSON(t, Notification(n)))
}

func TestNotificationList_EmptyIsArray(t *testing.T) {
	assert.Equal(t, `{"items":[],"hasMore":false}`, mustJSON(t, NotificationList(nil, false)))
}

func TestNotification_Message(t *testing.T) {
	got := Notification(notification.Notification{Type: notification.TypeWorkspacesExpiring, Message: "12 workspaces"})
	assert.Equal(t, "12 workspaces", got.Message)
	assert.Contains(t, mustJSON(t, got), `"message":"12 workspaces"`)
}

func TestNotification_EmptyMessageOmitted(t *testing.T) {
	assert.NotContains(t, mustJSON(t, Notification(notification.Notification{})), `"message"`)
}
