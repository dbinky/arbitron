package mcp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/notification"
)

// recordingBus records every publish with its scope.
type recordingBus struct {
	mu     sync.Mutex
	scopes []uuid.UUID
	events []engine.Event
}

func (b *recordingBus) Publish(scope uuid.UUID, e engine.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scopes = append(b.scopes, scope)
	b.events = append(b.events, e)
}

func (b *recordingBus) Subscribe(uuid.UUID) (<-chan engine.Event, func()) {
	ch := make(chan engine.Event)
	return ch, func() { close(ch) }
}

func (b *recordingBus) SubscribeAll() (<-chan engine.ScopedEvent, func()) {
	ch := make(chan engine.ScopedEvent)
	return ch, func() { close(ch) }
}

func (b *recordingBus) published() []engine.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]engine.Event(nil), b.events...)
}

func notificationServerWithBus(repo *stubNotificationRepo, bus engine.EventBus) *adaptmcp.Server {
	cfg := &config.Config{}
	deps := &adaptmcp.Deps{
		Config:        cfg,
		Settings:      config.NewSettingsStore(&cfg.Notifications.Teams),
		QueueRepo:     &stubQueueRepo{},
		QueueManager:  &stubQueueManager{},
		Notifications: repo,
		Instances:     &stubInstanceRepo{},
		EventBus:      bus,
	}
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", deps)
	adaptmcp.RegisterSystemTools(srv)
	return srv
}

func uuidSpellingsOf(id uuid.UUID) map[string]string {
	canonical := id.String()
	return map[string]string{
		"canonical": canonical,
		"upper":     strings.ToUpper(canonical),
		"braced":    "{" + canonical + "}",
		"urn":       "urn:uuid:" + canonical,
		"bare hex":  strings.ReplaceAll(canonical, "-", ""),
	}
}

// restDismiss drives the REST handler the way the router does, with the id URL
// parameter spelled exactly as given.
func restDismiss(h *adapthttp.NotificationHandler, spelling string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/x/dismiss", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", spelling)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	h.Dismiss(w, req)
	return w
}

// REST and MCP publish the same event for the same dismissal whatever UUID
// spelling the caller used: the shared constructor owns the shape.
func TestNotificationEvents_RESTAndMCPPublishIdenticalEvents(t *testing.T) {
	id := uuid.New()
	for name, spelling := range uuidSpellingsOf(id) {
		t.Run("dismiss/"+name, func(t *testing.T) {
			restBus, mcpBus := &recordingBus{}, &recordingBus{}
			restRepo := &stubNotificationRepo{dismissFn: func(_ context.Context, got uuid.UUID, _ *uuid.UUID) error {
				require.Equal(t, id, got)
				return nil
			}}
			h := adapthttp.NewNotificationHandler(restRepo)
			h.SetEventBus(restBus)
			require.Equal(t, http.StatusOK, restDismiss(h, spelling).Code)

			mcpRepo := &stubNotificationRepo{dismissFn: func(_ context.Context, got uuid.UUID, _ *uuid.UUID) error {
				require.Equal(t, id, got)
				return nil
			}}
			res := callTool(t, notificationServerWithBus(mcpRepo, mcpBus), "notification_dismiss", map[string]any{"id": spelling})
			require.False(t, res.IsError, extractText(t, res))

			rest, mcp := restBus.published(), mcpBus.published()
			require.Len(t, rest, 1)
			require.Len(t, mcp, 1)
			assert.Equal(t, rest[0].Type, mcp[0].Type)
			assert.Equal(t, rest[0].Data, mcp[0].Data)
			assert.Equal(t, map[string]any{"id": id.String()}, mcp[0].Data, "canonical id")
			assert.Equal(t, []uuid.UUID{uuid.Nil}, mcpBus.scopes, "published on the system scope")
			assert.Equal(t, restBus.scopes, mcpBus.scopes)
		})
	}

	t.Run("mark read", func(t *testing.T) {
		restBus, mcpBus := &recordingBus{}, &recordingBus{}
		h := adapthttp.NewNotificationHandler(&stubNotificationRepo{})
		h.SetEventBus(restBus)
		w := httptest.NewRecorder()
		h.MarkRead(w, httptest.NewRequest(http.MethodPost, "/api/v1/notifications/mark-read", nil))
		require.Equal(t, http.StatusOK, w.Code)
		res := callTool(t, notificationServerWithBus(&stubNotificationRepo{}, mcpBus), "notification_mark_read", nil)
		require.False(t, res.IsError, extractText(t, res))

		rest, mcp := restBus.published(), mcpBus.published()
		require.Len(t, rest, 1)
		require.Len(t, mcp, 1)
		assert.Equal(t, "notification.read", mcp[0].Type)
		assert.Equal(t, rest[0].Type, mcp[0].Type)
		assert.Nil(t, mcp[0].Data)
		assert.Equal(t, rest[0].Data, mcp[0].Data)
	})
}

// A write that did not happen publishes nothing, on either transport.
func TestNotificationEvents_NoPublishWithoutASuccessfulWrite(t *testing.T) {
	id := uuid.NewString()
	for name, tc := range map[string]struct {
		dismissErr error
		arg        string
		mcpCode    string
	}{
		"not found":        {notification.ErrNotFound, id, "NOT_FOUND"},
		"storage failure":  {errors.New("disk full"), id, "INTERNAL_ERROR"},
		"malformed id":     {nil, "not-a-uuid", "BAD_REQUEST"},
		"truncated braced": {nil, "{" + id, "BAD_REQUEST"},
	} {
		t.Run("dismiss/"+name, func(t *testing.T) {
			repo := func() *stubNotificationRepo {
				return &stubNotificationRepo{dismissFn: func(context.Context, uuid.UUID, *uuid.UUID) error { return tc.dismissErr }}
			}
			restBus, mcpBus := &recordingBus{}, &recordingBus{}
			h := adapthttp.NewNotificationHandler(repo())
			h.SetEventBus(restBus)
			assert.GreaterOrEqual(t, restDismiss(h, tc.arg).Code, 400)
			res := callTool(t, notificationServerWithBus(repo(), mcpBus), "notification_dismiss", map[string]any{"id": tc.arg})
			requireToolErrorCode(t, res, tc.mcpCode)

			assert.Empty(t, restBus.published(), "REST published without a dismiss")
			assert.Empty(t, mcpBus.published(), "MCP published without a dismiss")
		})
	}

	t.Run("mark read storage failure", func(t *testing.T) {
		fail := func() *stubNotificationRepo {
			return &stubNotificationRepo{markAllReadFn: func(context.Context, *uuid.UUID) error { return errors.New("db error") }}
		}
		restBus, mcpBus := &recordingBus{}, &recordingBus{}
		h := adapthttp.NewNotificationHandler(fail())
		h.SetEventBus(restBus)
		w := httptest.NewRecorder()
		h.MarkRead(w, httptest.NewRequest(http.MethodPost, "/api/v1/notifications/mark-read", nil))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		requireToolErrorCode(t, callTool(t, notificationServerWithBus(fail(), mcpBus), "notification_mark_read", nil), "INTERNAL_ERROR")
		assert.Empty(t, restBus.published())
		assert.Empty(t, mcpBus.published())
	})
}
