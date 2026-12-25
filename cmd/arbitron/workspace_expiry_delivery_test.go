package main

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

// streamEvent is one message of the system stream.
type streamEvent struct {
	InstanceID uuid.UUID      `json:"instanceId"`
	Type       string         `json:"type"`
	Data       map[string]any `json:"data"`
}

// systemStream connects to the production event bus as who.
func systemStream(t *testing.T, ds *domainStack, who identity.Identity) <-chan streamEvent {
	t.Helper()
	handler := adapthttp.NewSystemStreamHandler(ds.bus, ds.instanceRepo)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.HandleWebSocket(w, r.WithContext(identity.WithIdentity(r.Context(), who)))
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	events := make(chan streamEvent, 256)
	go func() {
		defer close(events)
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var ev streamEvent
			if json.Unmarshal(data, &ev) == nil {
				events <- ev
			}
		}
	}()
	return events
}

// eventsUpTo publishes a probe about a run both identities can see until it
// arrives, and returns what came before it.
func eventsUpTo(t *testing.T, ds *domainStack, run uuid.UUID, probe string, events <-chan streamEvent) []streamEvent {
	t.Helper()
	var before []streamEvent
	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case ev := <-events:
			if ev.Type == probe {
				return before
			}
			before = append(before, ev)
		case <-tick.C:
			ds.bus.Publish(run, engine.Event{Type: probe, Timestamp: time.Now()})
		case <-deadline:
			t.Fatal("the stream never delivered the probe")
		}
	}
}

// With Teams off, the warning reaches an open dashboard: an admin's stream gets
// its text and a non-admin's gets nothing, although they own the oldest run.
// The external log entry carries what an operator can act on.
func TestWorkspaceExpiry_WarningReachesTheStreamAndTheLog(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	ds := h.startWithoutSweep(t, offlineModelDependencies())
	id := h.oldFailedRunOn(t, ds)
	admin := systemStream(t, ds, identity.Identity{UserID: uuid.New(), Role: identity.RoleAdmin})
	owner := systemStream(t, ds, identity.Identity{UserID: localDefaultUser, Role: identity.RoleUser})
	eventsUpTo(t, ds, id, "ready", admin)
	eventsUpTo(t, ds, id, "ready", owner)

	require.NoError(t, ds.workspaceSweeper.Sweep(context.Background()))

	warnings := func(events []streamEvent) (out []streamEvent) {
		for _, ev := range events {
			if ev.Type == "notification.created" && ev.Data["type"] == string(notification.TypeWorkspacesExpiring) {
				out = append(out, ev)
			}
		}
		return out
	}
	stored := expiryNotifications(t, ds)
	require.Len(t, stored, 1)
	got := warnings(eventsUpTo(t, ds, id, "done", admin))
	require.Len(t, got, 1)
	assert.Equal(t, uuid.Nil, got[0].InstanceID)
	assert.Equal(t, stored[0].ID.String(), got[0].Data["id"])
	assert.Equal(t, stored[0].Message, got[0].Data["message"])
	assert.Empty(t, warnings(eventsUpTo(t, ds, id, "done", owner)))

	log, err := os.ReadFile(h.logPath)
	require.NoError(t, err)
	var entries []map[string]any
	for _, line := range strings.Split(string(log), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["msg"] == "external notification" &&
			entry["type"] == string(notification.TypeWorkspacesExpiring) {
			entries = append(entries, entry)
		}
	}
	require.Len(t, entries, 1)
	message, _ := entries[0]["message"].(string)
	deletion := storedExpiryNotice(t, ds).NoticedAt.Add(engine.WorkspaceExpiryNoticeWait).UTC().Format("2006-01-02 15:04")
	for _, want := range []string{id.String()[:8], deletion, "workspace.retentiondays"} {
		assert.Contains(t, message, want)
	}
}

// heldRemovals holds the first removal in flight until released.
type heldRemovals struct {
	sweeperWorkspaces
	once             sync.Once
	started, release chan struct{}
}

func (h *heldRemovals) RemoveInstanceDir(id uuid.UUID) error {
	h.once.Do(func() {
		close(h.started)
		<-h.release
	})
	return h.sweeperWorkspaces.RemoveInstanceDir(id)
}

func wrapSweptWorkspaces(t *testing.T, wrap func(sweeperWorkspaces) sweeperWorkspaces) {
	t.Helper()
	prev := sweptWorkspaces
	sweptWorkspaces = wrap
	t.Cleanup(func() { sweptWorkspaces = prev })
}

// A removal in flight keeps the real hold report from being quiet; raising the
// hold then stops the next one, and the whole tree already refuses a retry.
func TestWorkspaceExpiry_HoldReportSeesARemovalInFlight(t *testing.T) {
	held := &heldRemovals{started: make(chan struct{}), release: make(chan struct{})}
	wrapSweptWorkspaces(t, func(w sweeperWorkspaces) sweeperWorkspaces {
		held.sweeperWorkspaces = w
		return held
	})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(held.release) }) }

	h := newWorkspaceExpiryHost(t, "")
	ds := h.startWithoutSweep(t, offlineModelDependencies())
	t.Cleanup(release)
	parent := h.oldFailedRunOn(t, ds)
	child := h.oldFailedRunOn(t, ds)
	_, err := ds.db.Exec(`UPDATE instances SET parent_instance_id = ? WHERE id = ?`, parent.String(), child.String())
	require.NoError(t, err)
	giveOldNotice(t, ds)
	router := adapthttp.NewRouterFromDeps(ds.routerDeps(nil, nil, nil, nil))
	report := func() map[string]any {
		status, body := maintenanceHoldDo(t, router, http.MethodGet, "/api/v1/system/hold", "")
		require.Equal(t, http.StatusOK, status)
		return body
	}
	require.Equal(t, true, report()["quiet"], "quiet before the sweep")

	swept := make(chan error, 1)
	go func() { swept <- ds.workspaceSweeper.Sweep(context.Background()) }()
	select {
	case <-held.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no removal started")
	}
	require.NoError(t, os.WriteFile(h.flagPath, []byte("held\n"), 0o600))

	during := report()
	assert.Equal(t, true, during["held"])
	assert.Equal(t, false, during["quiet"])
	assert.Empty(t, during["walkers"])
	assert.FileExists(t, h.keptFile(child))
	release()
	select {
	case err := <-swept:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep did not end")
	}
	assert.Equal(t, true, report()["quiet"], "drained")
	assert.NoFileExists(t, h.keptFile(parent))
	assert.FileExists(t, h.keptFile(child), "no further removal while held")
	removeMaintenanceHoldFlag(t, h.flagPath)
	require.ErrorIs(t, ds.eng.Retry(adminCtxForLocalUser(t, ds), child, nil), instance.ErrWorkspaceExpired)
	assert.FileExists(t, h.keptFile(child), "refused while its directory still exists")
}

// failingRemovals fails every removal as the filesystem would, with a path.
type failingRemovals struct{ sweeperWorkspaces }

func (failingRemovals) RemoveInstanceDir(id uuid.UUID) error {
	return &fs.PathError{Op: "unlinkat", Path: "/x/" + id.String() + "/sentinel-removal.pem", Err: syscall.EACCES}
}

// Neither stderr nor the log file gets a file name from the workspace folder.
func TestWorkspaceExpiry_DiagnosticsCarryNoFileNames(t *testing.T) {
	wrapSweptWorkspaces(t, func(w sweeperWorkspaces) sweeperWorkspaces { return failingRemovals{w} })
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	prev := os.Stderr
	os.Stderr = stderr // the logger takes it when the stack is built
	t.Cleanup(func() { os.Stderr = prev; _ = stderr.Close() })

	h := newWorkspaceExpiryHost(t, "")
	id := h.oldFailedRun(t)
	require.NoError(t, os.WriteFile(filepath.Join(h.workspaceDir, "instances", "sentinel-entry.pem"), nil, 0o600))
	ds := h.build(t, offlineModelDependencies())
	giveOldNotice(t, ds)
	require.NoError(t, ds.Start(context.Background()))
	require.Eventually(t, func() bool {
		log, err := os.ReadFile(h.logPath)
		return err == nil && strings.Contains(string(log), "workspace sweep incomplete")
	}, 10*time.Second, 25*time.Millisecond)
	ds.Close(context.Background())

	_, err = stderr.Seek(0, io.SeekStart)
	require.NoError(t, err)
	errOut, err := io.ReadAll(stderr)
	require.NoError(t, err)
	log, err := os.ReadFile(h.logPath)
	require.NoError(t, err)
	for name, out := range map[string]string{"stderr": string(errOut), "log file": string(log)} {
		assert.Contains(t, out, "ignoring entries", name)
		assert.Contains(t, out, id.String(), name)
		assert.Contains(t, out, "permission denied", name)
		assert.NotContains(t, out, "sentinel-", name)
	}
}
