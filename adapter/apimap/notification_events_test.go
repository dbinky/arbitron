package apimap_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
)

// uuidSpellings are the textual forms uuid.Parse accepts for one UUID.
func uuidSpellings(id uuid.UUID) map[string]string {
	canonical := id.String()
	return map[string]string{
		"canonical": canonical,
		"upper":     strings.ToUpper(canonical),
		"braced":    "{" + canonical + "}",
		"urn":       "urn:uuid:" + canonical,
		"bare hex":  strings.ReplaceAll(canonical, "-", ""),
	}
}

func TestNotificationEvents_AreCanonical(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	read := apimap.NotificationReadEvent(at)
	assert.Equal(t, "notification.read", read.Type)
	assert.Equal(t, at, read.Timestamp)
	assert.Nil(t, read.Data, "mark-read carries no data")

	id := uuid.New()
	for name, spelling := range uuidSpellings(id) {
		t.Run(name, func(t *testing.T) {
			parsed, err := uuid.Parse(spelling)
			require.NoError(t, err)
			ev := apimap.NotificationDismissedEvent(parsed, at)
			assert.Equal(t, "notification.dismissed", ev.Type)
			assert.Equal(t, at, ev.Timestamp)
			assert.Equal(t, map[string]any{"id": id.String()}, ev.Data, "the id is the canonical lowercase hyphenated form whatever the input spelling")
		})
	}
}
