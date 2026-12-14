package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/settings"
)

// The MCP server must hold the SAME SystemAdmin the REST router uses, so the
// admin gate, the cap persistence and the queue evaluation live in one place.
func TestMCPDeps_SystemAdminWired(t *testing.T) {
	ds, _ := bootShapeStack(t)
	got := ds.mcpDeps().SystemAdmin
	require.NotNil(t, got, "mcpDeps must pass the shared SystemAdmin")
	require.Same(t, ds.httpDeps().SystemAdmin, got, "MCP and REST must share one SystemAdmin")
}

// G-2: adapter/mcp/server.go builds a private QueueCapsStore when Deps.QueueCaps
// is nil, which would silently give system_config reads a different lock than
// the one queue admission and SystemAdmin swap under. Pin that production feeds
// one store to MCP, SystemAdmin and the queue manager.
func TestQueueCapsStore_OneInstanceFeedsMCPAndAdmission(t *testing.T) {
	ds, _ := bootShapeStack(t)
	require.NotNil(t, ds.queueCaps)
	require.Same(t, ds.queueCaps, ds.mcpDeps().QueueCaps, "mcpDeps must pass the shared caps store, not let NewServerWithDeps build a private one")

	// The queue manager swaps through its own store: if it did not hold the shared
	// one, UpdateConfig would not wait for a reader holding the shared lock.
	held := make(chan struct{})
	release := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		ds.queueCaps.ReadLocked(func() {
			close(held)
			<-release
		})
	}()
	<-held
	updated := make(chan struct{})
	go func() {
		ds.queueMgr.UpdateConfig(5, 5)
		close(updated)
	}()
	select {
	case <-updated:
		t.Fatal("queueMgr.UpdateConfig completed while the shared caps lock was held: the manager holds a different QueueCapsStore")
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	<-readerDone
	select {
	case <-updated:
	case <-time.After(5 * time.Second):
		t.Fatal("queueMgr.UpdateConfig never completed after the lock was released")
	}
}

// SINK: writes made through newMCPServer(ds) are what REST reads back.
func TestMCPSystemAdminWritesReachREST(t *testing.T) {
	ds, _ := bootShapeStack(t)
	admin := adminCtxForLocalUser(t, ds)
	srv := newMCPServer(ds)
	router := shapeRouter(ds)

	gotQueue := mcpValue(t, srv, admin, "system_update_queue_config", map[string]any{"globalCap": "11", "perUserCap": "6"})
	requireSameJSON(t, map[string]any{"globalCap": 11, "perUserCap": 6}, gotQueue, "queue result is REST's PUT /system/config/queue body")

	gotTeams := mcpValue(t, srv, admin, "system_update_teams_config", map[string]any{"webhookUrl": admTeamsHook, "enabled": true})
	requireSameJSON(t, map[string]any{"enabled": true, "webhookUrl": config.RedactedSecret}, gotTeams, "teams result is REST's PUT /system/config/teams body")

	cfg := admBody(t, restValue(t, router, admin, shapeREST{Method: http.MethodGet, Target: "/system/config"}))
	queue := admBody(t, cfg["queue"])
	requireSameJSON(t, 11, queue["globalCap"])
	requireSameJSON(t, 6, queue["perUserCap"])
	teams := admBody(t, cfg["teams"])
	require.Equal(t, true, teams["enabled"])
	require.Equal(t, config.RedactedSecret, teams["webhookUrl"])

	stored := ds.settings.GetTeams()
	require.Equal(t, admTeamsHook, stored.WebhookURL, "the Teams webhook must reach the synchronized store")
	require.True(t, stored.Enabled)
}

type admEvent struct {
	Type string
	Data any
}

// admNotificationEvents subscribes to the system scope and returns a reader
// that waits for n notification.* events published on uuid.Nil.
func admNotificationEvents(t *testing.T, ds *domainStack) func(n int) []admEvent {
	t.Helper()
	events, unsubscribe := ds.bus.SubscribeAll()
	t.Cleanup(unsubscribe)
	return func(n int) []admEvent {
		t.Helper()
		var got []admEvent
		deadline := time.After(5 * time.Second)
		for len(got) < n {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatalf("event stream closed after %v", got)
				}
				if ev.InstanceID == uuid.Nil && strings.HasPrefix(ev.Event.Type, "notification.") {
					got = append(got, admEvent{Type: ev.Event.Type, Data: ev.Event.Data})
				}
			case <-deadline:
				t.Fatalf("want %d notification events, got %v", n, got)
			}
		}
		return got
	}
}

// Open dashboards refresh their badge from these events; MCP mutations must
// publish exactly what REST publishes.
func TestMCPNotificationMutationsPublishLikeREST(t *testing.T) {
	want := []admEvent{
		{Type: "notification.read"},
		{Type: "notification.dismissed", Data: map[string]any{"id": admNotifA.String()}},
	}
	for _, surface := range []string{"rest", "mcp"} {
		t.Run(surface, func(t *testing.T) {
			ds, _ := bootShapeStack(t)
			admSeedNotifications(t, ds)
			next := admNotificationEvents(t, ds)
			admin := adminCtxForLocalUser(t, ds)
			if surface == "rest" {
				router := shapeRouter(ds)
				restValue(t, router, admin, shapeREST{Method: http.MethodPost, Target: "/notifications/mark-read"})
				restValue(t, router, admin, shapeREST{Method: http.MethodPost, Target: "/notifications/" + admNotifA.String() + "/dismiss"})
			} else {
				srv := newMCPServer(ds)
				mcpValue(t, srv, admin, "notification_mark_read", nil)
				mcpValue(t, srv, admin, "notification_dismiss", map[string]any{"id": admNotifA.String()})
			}
			require.Equal(t, want, next(2))
			unread, err := ds.notifRepo.CountUnread(admin, nil)
			require.NoError(t, err)
			require.Zero(t, unread, "mark-read must persist, not only publish")
			rows, err := ds.notifRepo.List(admin, notification.ListFilters{})
			require.NoError(t, err)
			var dismissed []uuid.UUID
			for _, row := range rows {
				if row.Dismissed {
					dismissed = append(dismissed, row.ID)
				}
			}
			require.ElementsMatch(t, []uuid.UUID{admNotifA, admNotifC}, dismissed, "dismiss must persist, not only publish")
		})
	}
}

// DEP-SECRET-OUTPUT (owner decision 2026-12-04): REST and MCP both return the
// redacted catalogUrl from apimap.SystemSettings; the bytes must be equal.
func TestSystemSettingsCatalogCredentialRedaction_DEPSecretOutput(t *testing.T) {
	ds, _ := bootShapeStack(t)
	admin := adminCtxForLocalUser(t, ds)
	raw := "https://catalog.example.invalid/models.json?token=SYNTHETIC-PW"
	_, err := ds.SystemSettings.Update(admin, settings.Patch{CatalogURL: &raw})
	require.NoError(t, err)

	restV := admBody(t, restValue(t, shapeRouter(ds), admin, shapeREST{Method: http.MethodGet, Target: "/system/settings"}))
	mcpV := admBody(t, mcpValue(t, newMCPServer(ds), admin, "system_settings_get", nil))
	requireSameJSON(t, restV, mcpV, "all settings fields, including catalogUrl, must match")
	for _, value := range []map[string]any{restV, mcpV} {
		require.Equal(t, apimap.RedactURLCredentials(raw), value["catalogUrl"])
		require.NotContains(t, value["catalogUrl"], "SYNTHETIC-PW")
	}
}
