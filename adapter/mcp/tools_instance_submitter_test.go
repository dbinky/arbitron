package mcp_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
)

// Submitter-identity redaction on instance_list is proved against the real REST
// router by the instance_list shape cases in cmd/arbitron.

// instance_get never returns the webhook secret's hash; the token is exposed only as webhookUrl, exactly as REST does.
func TestInstanceGet_OmitsWebhookSecretHash(t *testing.T) {
	id := uuid.New()
	token := "tok-123"
	hash := "hash-SHOULD-NOT-APPEAR"
	repo := &stubInstanceRepo{
		getFn: func(_ context.Context, _ uuid.UUID) (*instance.Instance, error) {
			return &instance.Instance{
				ID: id, WorkflowName: "wf", State: instance.StateWaiting,
				WebhookToken: &token, WebhookSecretHash: &hash,
			}, nil
		},
	}
	srv := newInstanceServer(repo, &stubEngine{})

	res := callTool(t, srv, "instance_get", map[string]any{"id": id.String()})

	require.False(t, res.IsError, extractText(t, res))
	body := extractText(t, res)
	assert.NotContains(t, body, hash)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.NotContains(t, got, "WebhookSecretHash", "the hash is never returned")
	assert.NotContains(t, got, "webhookSecretHash", "the hash is never returned")
	assert.NotContains(t, got, "WebhookToken", "the raw domain field is not part of the canonical shape")
	assert.Equal(t, "/api/v1/webhooks/wait/"+token, got["webhookUrl"], "the token is shown through webhookUrl, as REST does")
}
