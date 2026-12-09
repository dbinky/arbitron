package apimap

import (
	"time"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/engine"
)

// Dashboard event types broadcast on the system scope (uuid.Nil) so other open
// tabs and clients refresh their notification badge.
const (
	EventNotificationRead      = "notification.read"
	EventNotificationDismissed = "notification.dismissed"
)

// NotificationReadEvent is the event both transports publish after a
// successful mark-all-read. It carries no data.
func NotificationReadEvent(at time.Time) engine.Event {
	return engine.Event{Type: EventNotificationRead, Timestamp: at}
}

// NotificationDismissedEvent is the event both transports publish after a
// successful dismiss. The id is the PARSED UUID in its canonical (lowercase,
// hyphenated) form, never the caller's spelling, so uppercase, braced, urn: or
// unhyphenated input cannot leak through as a different "id" string.
func NotificationDismissedEvent(id uuid.UUID, at time.Time) engine.Event {
	return engine.Event{Type: EventNotificationDismissed, Timestamp: at, Data: map[string]any{"id": id.String()}}
}
