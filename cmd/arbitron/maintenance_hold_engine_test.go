package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	maintenanceHoldFailWorkflow = `{
  "name": "hold-fail",
  "description": "a script node that fails",
  "inputs": [],
  "nodes": [
    {"id": "fail", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "fail.sh"}}
  ],
  "edges": []
}`

	maintenanceHoldWaitWorkflow = `{
  "name": "hold-wait",
  "description": "a script node held open by a release file",
  "inputs": [],
  "nodes": [
    {"id": "wait", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "wait.sh"}}
  ],
  "edges": []
}`

	maintenanceHoldTurnWorkflow = `{
  "name": "hold-turn",
  "description": "one interactive session",
  "inputs": [],
  "nodes": [
    {"id": "talk", "type": "interactive_llm", "entrypoint": true,
     "config": {"model_profile": "hold-chat", "templateFile": "templates/p.md", "orchestrationFile": "templates/o.md"}}
  ],
  "edges": []
}`

	maintenanceHoldFirstStream = "data: {\"model\":\"deepseek/deepseek-v4-flash\",\"choices\":[{\"delta\":{\"content\":\"ready\"}}]}\n\ndata: [DONE]\n\n"
	maintenanceHoldNextStream  = "data: {\"model\":\"deepseek/deepseek-v4-flash\",\"choices\":[{\"delta\":{\"content\":\"follow-up reply\"}}]}\n\ndata: [DONE]\n\n"
)

func writeMaintenanceHoldFile(t *testing.T, workspaceDir, workflowName, name, body string) {
	t.Helper()
	path := filepath.Join(workspaceDir, "users", localDefaultUser.String(), workflowName, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func removeMaintenanceHoldFlag(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		require.NoError(t, err)
	}
}

func maintenanceHoldDo(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded), "body: %s", w.Body.String())
	return w.Code, decoded
}

func maintenanceHoldReport(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	status, body := maintenanceHoldDo(t, h, http.MethodGet, "/api/v1/system/hold", "")
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	return body
}

func maintenanceHoldWalker(body map[string]any, id uuid.UUID) map[string]any {
	walkers, _ := body["walkers"].([]any)
	for _, raw := range walkers {
		walker, _ := raw.(map[string]any)
		if walker["instance_id"] == id.String() {
			return walker
		}
	}
	return nil
}

func maintenanceHoldTurns(body map[string]any) []string {
	turns, _ := body["turns"].([]any)
	out := make([]string, 0, len(turns))
	for _, raw := range turns {
		turn, _ := raw.(string)
		out = append(out, turn)
	}
	return out
}

func maintenanceHoldLastUpdate(t *testing.T, body map[string]any) time.Time {
	t.Helper()
	raw, ok := body["last_instance_update"].(string)
	require.True(t, ok, "last_instance_update: %v", body["last_instance_update"])
	at, err := time.Parse(time.RFC3339, raw)
	require.NoError(t, err)
	return at
}

// gateProviderTransport is the provider HTTP leaf for the turn case: its first
// stream serves the interactive launch, every later stream blocks until release
// so the follow-up turn can be observed in ActiveTurns while the flag is raised.
type gateProviderTransport struct {
	mu      sync.Mutex
	calls   int
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGateProviderTransport() *gateProviderTransport {
	return &gateProviderTransport{arrived: make(chan struct{}), release: make(chan struct{})}
}

func (g *gateProviderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	g.calls++
	call := g.calls
	g.mu.Unlock()

	stream := maintenanceHoldFirstStream
	if call > 1 {
		g.once.Do(func() { close(g.arrived) })
		select {
		case <-g.release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		stream = maintenanceHoldNextStream
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
		Request:    r,
	}, nil
}

func (g *gateProviderTransport) unlock() {
	g.once.Do(func() { close(g.arrived) })
	select {
	case <-g.release:
	default:
		close(g.release)
	}
}

// TestMaintenanceHold_EngineRefusesAndReports_Root drives the real initDomain,
// Start, engine, queue, conversation handler and HTTP router. The flag file is
// the only hold input: the report is the engine's live view, a retry and an
// interactive send refuse through it, and the walker/turn/activity samples
// come from the running stack rather than a fake.
func TestMaintenanceHold_EngineRefusesAndReports_Root(t *testing.T) {
	pinSinkRootEnv(t)
	ctx := context.Background()

	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	flagPath := filepath.Join(root, "maintenance-hold")

	writeWorkflow(t, workspaceDir, "hold-fail", maintenanceHoldFailWorkflow)
	writeMaintenanceHoldFile(t, workspaceDir, "hold-fail", "fail.sh", "exit 1\n")
	writeWorkflow(t, workspaceDir, "hold-wait", maintenanceHoldWaitWorkflow)
	writeMaintenanceHoldFile(t, workspaceDir, "hold-wait", "wait.sh", "while [ ! -f release ]; do sleep 0.05; done\nprintf '{}\\n'\n")

	configPath := maintenanceHoldConfig(t, root, workspaceDir, flagPath)
	ds, err := initDomain(ctx, configPath)
	require.NoError(t, err)
	settleRunnerInventoryForTest(t, ds)
	t.Cleanup(func() { ds.Close(context.Background()) })
	ds.disableAutomaticDiscovery()
	require.NoError(t, ds.Start(ctx))

	router := adapthttp.NewRouterFromDeps(ds.routerDeps(nil, nil, nil, nil))
	admin := adminCtxForLocalUser(t, ds)

	var releaseOnce sync.Once
	releaseWaitScript := func() {
		releaseOnce.Do(func() {
			_ = os.WriteFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "hold-wait", "release"), []byte("released"), 0o600)
		})
	}
	t.Cleanup(releaseWaitScript)

	t.Run("retry refuses while held and is accepted on release", func(t *testing.T) {
		removeMaintenanceHoldFlag(t, flagPath)
		report := maintenanceHoldReport(t, router)
		require.Equal(t, true, report["configured"])
		require.Equal(t, false, report["held"])

		id, _, err := ds.eng.Trigger(admin, "hold-fail", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			inst, err := ds.instanceRepo.Get(ctx, id)
			return err == nil && inst.State == instance.StateFailed
		}, 10*time.Second, 25*time.Millisecond)

		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))
		report = maintenanceHoldReport(t, router)
		require.Equal(t, true, report["held"])

		status, body := maintenanceHoldDo(t, router, http.MethodPost, "/api/v1/instances/"+id.String()+"/retry", "")
		require.Equal(t, http.StatusServiceUnavailable, status, "body: %v", body)
		require.Equal(t, "MAINTENANCE_HOLD", body["code"])
		inst, err := ds.instanceRepo.Get(ctx, id)
		require.NoError(t, err)
		require.Equal(t, instance.StateFailed, inst.State, "a refused retry writes nothing")

		removeMaintenanceHoldFlag(t, flagPath)
		report = maintenanceHoldReport(t, router)
		require.Equal(t, false, report["held"])

		status, body = maintenanceHoldDo(t, router, http.MethodPost, "/api/v1/instances/"+id.String()+"/retry", "")
		require.Equal(t, http.StatusOK, status, "body: %v", body)
		require.Eventually(t, func() bool {
			inst, err := ds.instanceRepo.Get(ctx, id)
			return err == nil && inst.State == instance.StateFailed
		}, 10*time.Second, 25*time.Millisecond, "the accepted retry must run to its failing script again")
	})

	t.Run("walker report lists the script node until it returns", func(t *testing.T) {
		removeMaintenanceHoldFlag(t, flagPath)
		id, _, err := ds.eng.Trigger(admin, "hold-wait", map[string]any{}, "normal")
		require.NoError(t, err)

		var walker map[string]any
		require.Eventually(t, func() bool {
			report := maintenanceHoldReport(t, router)
			walker = maintenanceHoldWalker(report, id)
			return walker != nil && walker["node_id"] == "wait"
		}, 10*time.Second, 25*time.Millisecond, "the running script must be listed as a walker")
		assert.Equal(t, "script", walker["node_type"])
		report := maintenanceHoldReport(t, router)
		assert.Equal(t, false, report["quiet"], "a live walker is activity")

		releaseWaitScript()
		require.Eventually(t, func() bool {
			inst, err := ds.instanceRepo.Get(ctx, id)
			if err != nil || inst.State != instance.StateCompleted {
				return false
			}
			return maintenanceHoldWalker(maintenanceHoldReport(t, router), id) == nil
		}, 10*time.Second, 25*time.Millisecond, "the completed row must leave the walker report")
	})

	t.Run("activity clock follows instance writes", func(t *testing.T) {
		at := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
		_, err := ds.db.Exec(`UPDATE instances SET updated_at = ?`, at.Format(time.RFC3339))
		require.NoError(t, err)

		report := maintenanceHoldReport(t, router)
		assert.True(t, maintenanceHoldLastUpdate(t, report).Equal(at), "last_instance_update: %v want %v", report["last_instance_update"], at)
		assert.Empty(t, report["walkers"])
		assert.Empty(t, report["turns"])
		assert.Equal(t, true, report["quiet"], "20s of no walker, turn or write is quiet")
	})

	t.Run("no configured path reports unconfigured", func(t *testing.T) {
		otherRoot := t.TempDir()
		otherWorkspace := filepath.Join(otherRoot, "workspaces")
		require.NoError(t, os.MkdirAll(otherWorkspace, 0o700))
		otherConfig := maintenanceHoldConfig(t, otherRoot, otherWorkspace, "")

		other, err := initDomain(ctx, otherConfig)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, other)
		t.Cleanup(func() { other.Close(context.Background()) })
		other.disableAutomaticDiscovery()
		require.NoError(t, other.Start(ctx))
		otherRouter := adapthttp.NewRouterFromDeps(other.routerDeps(nil, nil, nil, nil))

		report := maintenanceHoldReport(t, otherRouter)
		assert.Equal(t, false, report["held"])
		assert.Equal(t, false, report["configured"])
	})

	t.Run("settled report is held, quiet and empty", func(t *testing.T) {
		at := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
		_, err := ds.db.Exec(`UPDATE instances SET updated_at = ?`, at.Format(time.RFC3339))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(flagPath, []byte("held\n"), 0o600))

		report := maintenanceHoldReport(t, router)
		assert.Equal(t, true, report["held"])
		assert.Empty(t, report["walkers"])
		assert.Empty(t, report["turns"])
		assert.True(t, maintenanceHoldLastUpdate(t, report).Equal(at))
		assert.Equal(t, true, report["quiet"])
		removeMaintenanceHoldFlag(t, flagPath)
	})

	t.Run("interactive turn is reported and a second send refuses", func(t *testing.T) {
		otherRoot := t.TempDir()
		otherWorkspace := filepath.Join(otherRoot, "workspaces")
		require.NoError(t, os.MkdirAll(otherWorkspace, 0o700))
		otherFlag := filepath.Join(otherRoot, "maintenance-hold")
		writeWorkflow(t, otherWorkspace, "hold-turn", maintenanceHoldTurnWorkflow)
		writeMaintenanceHoldFile(t, otherWorkspace, "hold-turn", "templates/p.md", "hello")
		writeMaintenanceHoldFile(t, otherWorkspace, "hold-turn", "templates/o.md", "orchestrate")
		otherConfig := maintenanceHoldConfig(t, otherRoot, otherWorkspace, otherFlag)

		transport := newGateProviderTransport()
		deps := offlineModelDependencies()
		deps.ProviderTransport = transport
		other, err := initDomainWithModelDependencies(ctx, otherConfig, deps)
		require.NoError(t, err)
		settleRunnerInventoryForTest(t, other)
		t.Cleanup(func() {
			transport.unlock()
			other.Close(context.Background())
		})
		other.disableAutomaticDiscovery()
		require.NoError(t, other.Start(ctx))
		otherRouter := adapthttp.NewRouterFromDeps(other.routerDeps(nil, nil, nil, nil))
		otherAdmin := adminCtxForLocalUser(t, other)

		err = other.connSvc.Create(otherAdmin, provider.Connection{Name: "hold-conn", Provider: "openrouter", BaseURL: "https://openrouter.example/v1"}, "test-key")
		require.NoError(t, err)
		_, _, err = other.profileSvc.Create(otherAdmin, provider.Profile{
			Alias: "hold-chat", Kind: provider.ProfileKindChat, ConnectionRef: "hold-conn", Model: "deepseek/deepseek-v4-flash",
		})
		require.NoError(t, err)

		id, _, err := other.eng.Trigger(otherAdmin, "hold-turn", map[string]any{}, "normal")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			inst, err := other.instanceRepo.Get(ctx, id)
			if err != nil || inst.State != instance.StateWaiting {
				return false
			}
			for _, walker := range other.eng.Walkers() {
				if walker.InstanceID == id {
					return false
				}
			}
			return true
		}, 20*time.Second, 25*time.Millisecond, "the first interactive turn must park with no walker")

		at := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
		_, err = other.db.Exec(`UPDATE instances SET updated_at = ? WHERE id = ?`, at.Format(time.RFC3339), id.String())
		require.NoError(t, err)

		sendDone := make(chan error, 1)
		go func() { sendDone <- other.conversationHandler.HandleMessage(otherAdmin, id, "follow-up") }()
		select {
		case <-transport.arrived:
		case <-time.After(10 * time.Second):
			t.Fatal("the follow-up turn never reached the provider")
		}

		require.NoError(t, os.WriteFile(otherFlag, []byte("held\n"), 0o600))
		report := maintenanceHoldReport(t, otherRouter)
		assert.Equal(t, true, report["held"])
		assert.Empty(t, report["walkers"], "a parked interactive node has no walker")
		assert.Equal(t, []string{id.String()}, maintenanceHoldTurns(report), "the in-flight turn is reported")
		assert.Equal(t, false, report["quiet"])

		err = other.conversationHandler.HandleMessage(otherAdmin, id, "second")
		assert.ErrorIs(t, err, engine.ErrMaintenanceHold, "a second send while held is refused")

		transport.unlock()
		select {
		case err := <-sendDone:
			require.NoError(t, err, "the admitted turn completes when the provider returns")
		case <-time.After(10 * time.Second):
			t.Fatal("the admitted turn never returned")
		}
		require.Eventually(t, func() bool {
			return len(maintenanceHoldTurns(maintenanceHoldReport(t, otherRouter))) == 0
		}, 10*time.Second, 25*time.Millisecond, "the finished turn leaves the report")
		removeMaintenanceHoldFlag(t, otherFlag)
	})
}
