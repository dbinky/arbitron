package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/notification"
)

// Notification keeps millisecond precision in the stored zone.
func Notification(n notification.Notification) apidto.Notification {
	return apidto.Notification{
		ID:           n.ID.String(),
		InstanceID:   n.InstanceID.String(),
		WorkflowName: n.WorkflowName,
		Type:         string(n.Type),
		Message:      n.Message,
		Read:         n.Read,
		Dismissed:    n.Dismissed,
		CreatedAt:    n.CreatedAt.Format(apiTimeMillis),
	}
}

// NotificationList builds one page; Items is never nil.
func NotificationList(in []notification.Notification, hasMore bool) apidto.NotificationList {
	items := make([]apidto.Notification, 0, len(in))
	for _, n := range in {
		items = append(items, Notification(n))
	}
	return apidto.NotificationList{Items: items, HasMore: hasMore}
}
