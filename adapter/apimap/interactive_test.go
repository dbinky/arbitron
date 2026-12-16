package apimap_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassify_InteractiveSentinels(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{instance.ErrNotInteractiveWait, http.StatusConflict, "NOT_INTERACTIVE_WAIT"},
		{instance.ErrInteractiveTurnInProgress, http.StatusConflict, "CONFLICT"},
		{engine.ErrTurnServiceNotStarted, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{engine.ErrEmptyMessage, http.StatusBadRequest, "BAD_REQUEST"},
		{instance.ErrTurnNotFound, http.StatusNotFound, "NOT_FOUND"},
		{instance.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{instance.ErrForbidden, http.StatusForbidden, "FORBIDDEN"},
		{errors.New("database is locked"), http.StatusInternalServerError, "INTERNAL_ERROR"},
	}
	for _, tc := range cases {
		wrapped := fmt.Errorf("conversation: instance x: %w", tc.err)
		got := apimap.Classify(wrapped)
		assert.Equal(t, apimap.Classification{Status: tc.status, Code: tc.code}, got, "%v", tc.err)
	}
}

func TestStatusForCode_TurnFailureCodes(t *testing.T) {
	want := map[string]int{
		"NOT_FOUND":            404,
		"FORBIDDEN":            403,
		"NOT_INTERACTIVE_WAIT": 409,
		"CONFLICT":             409,
		"UPSTREAM_ERROR":       502,
		"TURN_INTERRUPTED":     503,
		"INTERNAL_ERROR":       500,
		"UNAVAILABLE":          503,
	}
	for code, status := range want {
		assert.Equal(t, status, apimap.StatusForCode(code), code)
	}
	assert.Equal(t, 500, apimap.StatusForCode("NO_SUCH_CODE"))
}

func TestInteractiveTurnReceipt_Shape(t *testing.T) {
	turn := instance.InteractiveTurn{ID: uuid.New(), InstanceID: uuid.New(), Status: instance.TurnPending}
	b, err := json.Marshal(apimap.InteractiveTurnReceipt(turn))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"accepted":true,"instanceId":%q,"turnId":%q}`, turn.InstanceID, turn.ID), string(b))
}

func TestInteractiveTurnResult_CompletedPendingAndFailed(t *testing.T) {
	created := time.Date(2026, 12, 4, 10, 0, 0, 0, time.FixedZone("x", 3600))
	done := created.Add(2 * time.Second)
	reply := "hi"
	base := instance.InteractiveTurn{ID: uuid.New(), InstanceID: uuid.New(), NodeID: "work", NodeExecutionID: uuid.New(), CreatedAt: created}

	completed := base
	completed.Status, completed.Reply, completed.SessionCompleted, completed.Output, completed.CompletedAt =
		instance.TurnCompleted, &reply, true, map[string]any{"summary": "ok"}, &done
	b, err := json.Marshal(apimap.InteractiveTurnResult(completed))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"turnId":%q,"instanceId":%q,"nodeId":"work","status":"completed","reply":"hi",
		"sessionCompleted":true,"output":{"summary":"ok"},"createdAt":"2026-12-04T09:00:00Z","completedAt":"2026-12-04T09:00:02Z"}`,
		base.ID, base.InstanceID), string(b))

	pending := base
	pending.Status = instance.TurnPending
	b, err = json.Marshal(apimap.InteractiveTurnResult(pending))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"turnId":%q,"instanceId":%q,"nodeId":"work","status":"pending","sessionCompleted":false,"createdAt":"2026-12-04T09:00:00Z"}`,
		base.ID, base.InstanceID), string(b))

	failed := base
	failed.Status, failed.ErrorCode, failed.ErrorMessage, failed.CompletedAt =
		instance.TurnFailed, "UPSTREAM_ERROR", "An error occurred processing your request", &done
	got := apimap.InteractiveTurnResult(failed)
	require.NotNil(t, got.Error)
	assert.Equal(t, apidto.TurnError{Code: "UPSTREAM_ERROR", Message: "An error occurred processing your request", Status: 502}, *got.Error)
	assert.Nil(t, got.Reply)

	interrupted := failed
	interrupted.ErrorCode = "TURN_INTERRUPTED"
	assert.Equal(t, 503, apimap.InteractiveTurnResult(interrupted).Error.Status)
}

func TestInteractiveTurnResult_ReplyIsCopied(t *testing.T) {
	reply := "original"
	turn := instance.InteractiveTurn{ID: uuid.New(), InstanceID: uuid.New(), Status: instance.TurnCompleted, Reply: &reply}
	got := apimap.InteractiveTurnResult(turn)
	reply = "mutated"
	assert.Equal(t, "original", *got.Reply)
}

func TestInteractiveTurnResult_EmptyReply(t *testing.T) {
	for _, output := range []map[string]any{nil, {}} {
		reply := ""
		got := apimap.InteractiveTurnResult(instance.InteractiveTurn{Status: instance.TurnCompleted, Reply: &reply, SessionCompleted: true, Output: output})
		require.NotNil(t, got.Reply)
		assert.Equal(t, "", *got.Reply)
		b, err := json.Marshal(got)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, json.Unmarshal(b, &wire))
		assert.Equal(t, "", wire["reply"])
		assert.Equal(t, "completed", wire["status"])
		assert.Equal(t, true, wire["sessionCompleted"])
		assert.NotContains(t, wire, "output", "nil and empty completion output is omitted")
	}
}

func TestInteractiveHistory_Shape(t *testing.T) {
	id := uuid.New()
	conv := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "x"}}}
	b, err := json.Marshal(apimap.InteractiveHistory(engine.InteractiveHistory{InstanceID: id, NodeID: "work", Conversation: conv}))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"instanceId":%q,"nodeId":"work","conversation":{"messages":[{"role":"user","content":"x"}]}}`, id), string(b))

	b, err = json.Marshal(apimap.InteractiveHistory(engine.InteractiveHistory{InstanceID: id, NodeID: "work"}))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"instanceId":%q,"nodeId":"work","conversation":{}}`, id), string(b), "a nil conversation is an empty object, never null")
}
