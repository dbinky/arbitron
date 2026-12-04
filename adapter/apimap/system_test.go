package apimap

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/settings"
)

func TestSystemConfig_FullyPopulatedMatchesDomainJSON(t *testing.T) {
	var c config.RedactedConfig
	fillAll(t, reflect.ValueOf(&c).Elem(), "Config")
	assert.Equal(t, mustJSON(t, c), mustJSON(t, SystemConfig(c)))
}

func TestSystemConfig_NoBackendsOmitted(t *testing.T) {
	for _, b := range [][]config.RedactedBackend{nil, {}} {
		c := config.RedactedConfig{Backends: b}
		got := mustJSON(t, SystemConfig(c))
		assert.Equal(t, mustJSON(t, c), got)
		assert.NotContains(t, got, "backends")
	}
}

func TestSystemSettings_MatchesDomainJSON(t *testing.T) {
	var v settings.PublicValues
	fillAll(t, reflect.ValueOf(&v).Elem(), "Values")
	assert.Equal(t, mustJSON(t, v), mustJSON(t, SystemSettings(v)))
}

func TestTeamsWebhookURL_AlwaysRedacted(t *testing.T) {
	raw := "https://user:SYNTHETIC-PW@example.invalid/x"
	assert.Equal(t, config.RedactWebhookURL(raw), TeamsWebhookURL(raw))
	assert.NotContains(t, TeamsWebhookURL(raw), "SYNTHETIC-PW")
	assert.Equal(t, "", TeamsWebhookURL(""))
	assert.Equal(t, `{"enabled":true,"webhookUrl":"`+config.RedactedSecret+`"}`, mustJSON(t, TeamsConfig(true, raw)))
}

func TestQueueConfig_LegacyBytes(t *testing.T) {
	assert.Equal(t, mustJSON(t, map[string]any{"globalCap": 4, "perUserCap": 2}), mustJSON(t, QueueConfig(4, 2)))
}
