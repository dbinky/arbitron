package apimap_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/settings"
)

func TestQueueConfigMapsTodaysBytes(t *testing.T) {
	b, err := json.Marshal(apimap.QueueConfig(settings.QueueConfigResult{GlobalCap: 3, PerUserCap: 1}))
	require.NoError(t, err)
	assert.Equal(t, `{"globalCap":3,"perUserCap":1}`, string(b), "same bytes as the old map[string]any body")
}

func TestTeamsConfigRedactsWebhook(t *testing.T) {
	b, err := json.Marshal(apimap.TeamsConfig(config.TeamsSettings{WebhookURL: "https://example.invalid/webhook/SYNTHETIC-0001", Enabled: true}))
	require.NoError(t, err)
	assert.Equal(t, `{"enabled":true,"webhookUrl":"`+config.RedactWebhookURL("https://example.invalid/webhook/SYNTHETIC-0001")+`"}`, string(b))
	assert.NotContains(t, string(b), "SYNTHETIC-0001")

	b, err = json.Marshal(apimap.TeamsConfig(config.TeamsSettings{}))
	require.NoError(t, err)
	assert.Equal(t, `{"enabled":false,"webhookUrl":"`+config.RedactWebhookURL("")+`"}`, string(b))
}
