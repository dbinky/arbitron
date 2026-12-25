package apimap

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

var (
	fxInstance = uuid.MustParse("00000000-0000-0000-0000-00000000a001")
	fxOwner    = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	fxCreated  = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// fxWaitingInstance is a fully populated run parked on an interactive node.
func fxWaitingInstance() *instance.Instance {
	cur, failed, tok, hash := "chat", "t0", "WAIT-TOKEN", "SYNTHETIC-HASH-0001"
	completed := fxCreated.Add(time.Minute)
	return &instance.Instance{
		ID: fxInstance, OwnerID: fxOwner, WorkflowName: "wf", State: instance.StateWaiting, Priority: instance.PriorityHigh,
		Department: "eng", Visibility: instance.VisibilityDepartment,
		Variables: map[string]any{"a": "b"}, OriginalVariables: map[string]any{"a": "orig"},
		CurrentNodeID: &cur, FailedNodeID: &failed, CreatedAt: fxCreated, UpdatedAt: fxCreated,
		CompletedAt: &completed, QueuedAt: &fxCreated, WaitingUntil: &completed,
		WebhookToken: &tok, WebhookSecretHash: &hash, WebhookReceivedAt: &completed,
		WorkflowSnapshot: map[string]any{"name": "wf", "nodes": []any{map[string]any{"id": "chat", "type": "interactive_llm"}}},
	}
}

// Happy path: the projection equals the JSON the REST handler emitted before
// the move (captured from adapter/http.toInstanceResponse).
func TestInstance_MatchesLegacyHandlerJSON(t *testing.T) {
	want := `{"id":"00000000-0000-0000-0000-00000000a001","ownerId":"00000000-0000-0000-0000-000000000001","workflowName":"wf","state":"waiting","priority":"high","department":"eng","visibility":"department","variables":{"a":"b"},"originalVariables":{"a":"orig"},"currentNodeId":"chat","failedNodeId":"t0","createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z","completedAt":"2026-01-02T03:05:05Z","queuedAt":"2026-01-02T03:04:05Z","waitingUntil":"2026-01-02T03:05:05Z","webhookUrl":"/api/v1/webhooks/wait/WAIT-TOKEN","webhookReceived":true,"workflowSnapshot":{"name":"wf","nodes":[{"id":"chat","type":"interactive_llm"}]},"interactiveNodeId":"chat","interactiveActive":true}`
	assert.Equal(t, want, mustJSON(t, Instance(fxWaitingInstance())))
}

// Failure: the webhook secret hash is never projected.
func TestInstance_NeverExposesWebhookSecretHash(t *testing.T) {
	assert.NotContains(t, mustJSON(t, Instance(fxWaitingInstance())), "SYNTHETIC-HASH-0001")
}

// Edge: the interactive fields are set only for a waiting run whose current
// node is interactive; otherwise interactiveNodeId is null.
func TestInstance_InteractiveFieldsOnlyForInteractiveWait(t *testing.T) {
	running := fxWaitingInstance()
	running.State = instance.StateRunning
	got := Instance(running)
	assert.Nil(t, got.InteractiveNodeID)
	assert.False(t, got.InteractiveActive)
	assert.Contains(t, mustJSON(t, got), `"interactiveNodeId":null`)

	transform := fxWaitingInstance()
	transform.WorkflowSnapshot = map[string]any{"nodes": []any{map[string]any{"id": "chat", "type": "transform"}}}
	assert.Nil(t, Instance(transform).InteractiveNodeID)

	broken := fxWaitingInstance()
	broken.WorkflowSnapshot = nil
	assert.False(t, Instance(broken).InteractiveActive, "an undecodable snapshot is not interactive")
}

// Edge: nil optionals are omitted and nil variable maps stay null.
func TestInstance_NilOptionalsOmitted(t *testing.T) {
	got := mustJSON(t, Instance(&instance.Instance{ID: fxInstance, OwnerID: fxOwner, WorkflowName: "wf", State: instance.StateCancelled, Priority: instance.PriorityNormal, CreatedAt: fxCreated, UpdatedAt: fxCreated}))
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-00000000a001","ownerId":"00000000-0000-0000-0000-000000000001","workflowName":"wf","state":"cancelled","priority":"normal","variables":null,"originalVariables":null,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z","interactiveNodeId":null,"interactiveActive":false}`, got)
}

// Success/edge: an expired workspace shows when it expired; otherwise the field
// is omitted.
func TestInstance_WorkspaceExpiredAt(t *testing.T) {
	inst := fxWaitingInstance()
	assert.NotContains(t, mustJSON(t, Instance(inst)), "workspaceExpiredAt")

	expired := fxCreated.Add(time.Hour)
	inst.WorkspaceExpiredAt = &expired
	assert.Contains(t, mustJSON(t, Instance(inst)), `"workspaceExpiredAt":"2026-01-02T04:04:05Z"`)
}

// Success: schedule origin and parent link surface; a manual root omits both.
func TestInstanceSummary_OriginAndParent(t *testing.T) {
	sid, parent := uuid.New(), uuid.New()
	s := instance.InstanceSummary{ID: fxInstance, OwnerID: fxOwner, WorkflowName: "wf", State: instance.StateRunning, Priority: instance.PriorityNormal,
		Department: "eng", Visibility: instance.VisibilityDepartment, TriggerSource: instance.OriginSchedule, ScheduleID: &sid, ParentInstanceID: &parent,
		CreatedAt: fxCreated, UpdatedAt: fxCreated}
	js := mustJSON(t, InstanceSummary(s))
	assert.Contains(t, js, `"triggerSource":"schedule"`)
	assert.Contains(t, js, `"scheduleId":"`+sid.String()+`"`)
	assert.Contains(t, js, `"parentInstanceId":"`+parent.String()+`"`)
	assert.Contains(t, js, `"visibility":"department"`)
	assert.Contains(t, js, `"department":"eng"`)

	s.TriggerSource, s.ScheduleID, s.ParentInstanceID = instance.OriginManual, nil, nil
	js = mustJSON(t, InstanceSummary(s))
	assert.Contains(t, js, `"triggerSource":"manual"`)
	assert.NotContains(t, js, "scheduleId")
	assert.NotContains(t, js, "parentInstanceId")
}

func ctxAs(id uuid.UUID, role identity.Role) context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{UserID: id, Role: role})
}

// Failure/success: the submitter-identity rule — owner or admin only.
func TestRevealIdentity_OwnerOrAdminOnly(t *testing.T) {
	assert.True(t, RevealIdentity(ctxAs(fxOwner, identity.RoleUser), fxOwner), "owner")
	assert.True(t, RevealIdentity(ctxAs(uuid.New(), identity.RoleAdmin), fxOwner), "admin")
	assert.False(t, RevealIdentity(ctxAs(uuid.New(), identity.RoleUser), fxOwner), "other non-admin")
	assert.False(t, RevealIdentity(context.Background(), fxOwner), "no identity")
}

func fxEnriched() instance.EnrichedInstanceSummary {
	return instance.EnrichedInstanceSummary{
		InstanceSummary: instance.InstanceSummary{ID: fxInstance, OwnerID: fxOwner, WorkflowName: "wf", State: instance.StateRunning, Priority: instance.PriorityNormal, TriggerSource: instance.OriginManual, CreatedAt: fxCreated, UpdatedAt: fxCreated},
		RunName:         "run", Submitter: instance.Submitter{Name: "owner", AccountIdentity: "owner@example.invalid"},
		RetryCount: 2, ChildCount: 1,
	}
}

// Failure: a non-owner non-admin list row never carries the submitter email.
func TestEnrichedListItem_RedactsSubmitterForOthers(t *testing.T) {
	js := mustJSON(t, EnrichedListItem(ctxAs(uuid.New(), identity.RoleUser), fxEnriched(), false))
	assert.Contains(t, js, `"submitterName":"owner"`)
	assert.NotContains(t, js, "owner@example.invalid")
	assert.NotContains(t, js, "submitterIdentity")
	assert.Contains(t, js, `"dismissed":false`)
}

// Success: the owner and an admin see the submitter email.
func TestEnrichedListItem_RevealsSubmitterToOwnerAndAdmin(t *testing.T) {
	for _, ctx := range []context.Context{ctxAs(fxOwner, identity.RoleUser), ctxAs(uuid.New(), identity.RoleAdmin)} {
		item := EnrichedListItem(ctx, fxEnriched(), true)
		assert.Equal(t, "owner@example.invalid", item.SubmitterIdentity)
		assert.True(t, item.Dismissed)
	}
}

// Happy path: a trace record matches the legacy handler JSON.
func TestNodeExecution_MatchesLegacyHandlerJSON(t *testing.T) {
	in := 3
	e := &instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-00000000e001"), InstanceID: fxInstance, NodeID: "t1", Attempt: 1, Status: "succeeded", Output: map[string]any{"x": 1.0}, LLMTokensIn: &in, StartedAt: fxCreated}
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-00000000e001","instanceId":"00000000-0000-0000-0000-00000000a001","nodeId":"t1","attempt":1,"status":"succeeded","output":{"x":1},"llmTokensIn":3,"startedAt":"2026-01-02T03:04:05Z"}`, mustJSON(t, NodeExecution(e)))
}

// Success: variable snapshots and interventions keep their legacy shapes.
func TestVariableSnapshotAndIntervention_Shapes(t *testing.T) {
	detail := "high"
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-00000000d001","instanceId":"00000000-0000-0000-0000-00000000a001","nodeId":"t1","variables":null,"capturedAt":"2026-01-02T03:04:05Z"}`,
		mustJSON(t, VariableSnapshot(&instance.VariableSnapshot{ID: uuid.MustParse("00000000-0000-0000-0000-00000000d001"), InstanceID: fxInstance, NodeID: "t1", CapturedAt: fxCreated})))
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-00000000f001","instanceId":"00000000-0000-0000-0000-00000000a001","actorUserId":"00000000-0000-0000-0000-000000000001","action":"set_priority","detail":"high","createdAt":"2026-01-02T03:04:05Z"}`,
		mustJSON(t, Intervention(&instance.Intervention{ID: uuid.MustParse("00000000-0000-0000-0000-00000000f001"), InstanceID: fxInstance, ActorUserID: fxOwner, Action: instance.ActionSetPriority, Detail: &detail, CreatedAt: fxCreated})))
}

// Edge: empty collections encode as [] (never null).
func TestCollections_EmptyEncodeAsArrays(t *testing.T) {
	assert.Equal(t, "[]", mustJSON(t, NodeExecutions(nil)))
	assert.Equal(t, "[]", mustJSON(t, VariableSnapshots(nil)))
	assert.Equal(t, "[]", mustJSON(t, Interventions(nil)))
}
