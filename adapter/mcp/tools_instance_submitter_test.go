package mcp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
)

// submitterListEngine lists one run owned by owner, submitted by "alice" with
// an account identity (an email: PII).
func submitterListEngine(owner uuid.UUID) *stubEngine {
	return &stubEngine{
		listEnrichedFn: func(_ context.Context, _ instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
			return []instance.EnrichedInstanceSummary{{
				InstanceSummary: instance.InstanceSummary{
					ID: uuid.New(), OwnerID: owner, WorkflowName: "wf",
					State: instance.StateRunning, Priority: instance.PriorityNormal,
					CreatedAt: time.Now(), UpdatedAt: time.Now(),
				},
				Submitter: instance.Submitter{Name: "alice", AccountIdentity: "alice@example.com"},
			}}, nil
		},
	}
}

// A viewer who neither owns the run nor is an admin (a department peer, or a
// public run's reader) sees the submitter's name but never their account
// identity, matching the REST list.
func TestInstanceList_SubmitterIdentity_HiddenFromNonOwner(t *testing.T) {
	owner := uuid.New()
	srv := newInstanceServer(&stubInstanceRepo{}, submitterListEngine(owner))

	res := callToolWithIdentity(t, srv, "instance_list", nil, identity.Identity{
		UserID: uuid.New(), Username: "peer", Role: identity.RoleUser,
	})

	require.False(t, res.IsError, extractText(t, res))
	body := extractText(t, res)
	assert.Contains(t, body, "alice", "the submitter's display name stays")
	assert.NotContains(t, body, "alice@example.com", "the account identity is PII")
}

// The run's owner sees the account identity.
func TestInstanceList_SubmitterIdentity_ShownToOwner(t *testing.T) {
	owner := uuid.New()
	srv := newInstanceServer(&stubInstanceRepo{}, submitterListEngine(owner))

	res := callToolWithIdentity(t, srv, "instance_list", nil, identity.Identity{
		UserID: owner, Username: "owner", Role: identity.RoleUser,
	})

	require.False(t, res.IsError, extractText(t, res))
	assert.Contains(t, extractText(t, res), "alice@example.com")
}

// An admin sees the account identity on any run.
func TestInstanceList_SubmitterIdentity_ShownToAdmin(t *testing.T) {
	srv := newInstanceServer(&stubInstanceRepo{}, submitterListEngine(uuid.New()))

	res := callToolWithIdentity(t, srv, "instance_list", nil, identity.Identity{
		UserID: uuid.New(), Username: "admin", Role: identity.RoleAdmin,
	})

	require.False(t, res.IsError, extractText(t, res))
	assert.Contains(t, extractText(t, res), "alice@example.com")
}

// instance_get never returns the webhook secret's hash. The webhook URL token
// is the bearer for the wait endpoint and is shown to anyone who may view the
// run, as REST does through webhookUrl; the hash has no reader.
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
	assert.Nil(t, got["WebhookSecretHash"], "the hash is never returned")
	assert.Equal(t, token, got["WebhookToken"], "the token stays, as REST's webhookUrl shows it")
}
