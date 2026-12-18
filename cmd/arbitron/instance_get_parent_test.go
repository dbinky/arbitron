package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
)

// TestInstanceGetParent_Root drives the shipped CLI entry point and the
// production MCP constructor against the real REST router. The detail response
// carries the parent link only when the caller may view that parent; an
// inconclusive parent lookup fails the read rather than pretending the run is a
// root.
func TestInstanceGetParent_Root(t *testing.T) {
	run := func(t *testing.T, baseURL, id string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var stdout, stderr bytes.Buffer
		code := arbcli.Run(ctx, arbcli.Env{
			Args: []string{"instance", "get", id},
			Getenv: func(k string) string {
				switch k {
				case "ARB_SERVER":
					return baseURL
				case "HOME", "XDG_CONFIG_HOME":
					return t.TempDir()
				}
				return ""
			},
			Stdin:   strings.NewReader(""),
			Stdout:  &stdout,
			Stderr:  &stderr,
			Version: "test-cli",
			Commit:  "test-commit",
			Date:    "2026-12-04T00:00:00Z",
			Now:     time.Now,
			Sleep: func(ctx context.Context, d time.Duration) error {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
					return nil
				}
			},
			Interrupt: make(chan struct{}),
		})
		return stdout.String(), stderr.String(), code
	}
	seedRun := func(t *testing.T, ds *domainStack, owner uuid.UUID, parent *uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		inst := &instance.Instance{
			ID: id, OwnerID: owner, WorkflowName: "parent-wf",
			WorkflowSnapshot: map[string]any{}, Variables: map[string]any{},
			State: instance.StateCompleted, Priority: instance.PriorityNormal,
			Visibility: instance.VisibilityPrivate, TriggerSource: instance.OriginManual,
			ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		}
		if parent != nil {
			node := "spawn-1"
			inst.ParentInstanceID = parent
			inst.ParentNodeID = &node
			inst.SpawnMode = instance.SpawnModeFireAndForget
			inst.SpawnDepth = 1
		}
		require.NoError(t, ds.instanceRepo.Create(context.Background(), inst))
		return id
	}
	mcpGet := func(t *testing.T, ds *domainStack, ctx context.Context, id uuid.UUID) map[string]any {
		t.Helper()
		res := callMCPTool(t, newMCPServer(ds), ctx, "instance_get", map[string]any{"id": id.String()})
		text := mcpText(t, res)
		require.False(t, res.IsError, text)
		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(text), &body))
		return body
	}

	t.Run("visible parent as the local admin", func(t *testing.T) {
		srv := startArbServer(t)
		parent := seedRun(t, srv.DS, localDefaultUser, nil)
		child := seedRun(t, srv.DS, localDefaultUser, &parent)

		stdout, stderr, code := run(t, srv.URL, child.String())
		require.Zero(t, code, stderr)
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		require.Equal(t, parent.String(), got["parentInstanceId"])

		stdout, stderr, code = run(t, srv.URL, parent.String())
		require.Zero(t, code, stderr)
		got = nil
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		require.NotContains(t, got, "parentInstanceId")

		adminCtx := adminCtxForLocalUser(t, srv.DS)
		require.Equal(t, parent.String(), mcpGet(t, srv.DS, adminCtx, child)["parentInstanceId"])
		require.NotContains(t, mcpGet(t, srv.DS, adminCtx, parent), "parentInstanceId")
	})

	t.Run("unviewable parent as a non-admin", func(t *testing.T) {
		u1, u2 := uuid.New(), uuid.New()
		u1Identity := identity.Identity{UserID: u1, Username: "parent-u1", Role: identity.RoleUser}
		srv := startArbServerAs(t, &u1Identity)
		require.NoError(t, srv.DS.userRepo.Create(context.Background(), &instance.User{ID: u1, Username: "parent-u1", Role: identity.RoleUser}))
		require.NoError(t, srv.DS.userRepo.Create(context.Background(), &instance.User{ID: u2, Username: "parent-u2", Role: identity.RoleUser}))

		q := seedRun(t, srv.DS, u2, nil)
		d := seedRun(t, srv.DS, u1, &q)
		stored, err := srv.DS.instanceRepo.Get(context.Background(), d)
		require.NoError(t, err)
		require.NotNil(t, stored.ParentInstanceID)
		require.Equal(t, q, *stored.ParentInstanceID)

		stdout, stderr, code := run(t, srv.URL, d.String())
		require.Zero(t, code, stderr)
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		require.NotContains(t, got, "parentInstanceId")

		u1Ctx := identity.WithIdentity(context.Background(), u1Identity)
		require.NotContains(t, mcpGet(t, srv.DS, u1Ctx, d), "parentInstanceId")
	})

	t.Run("inconclusive lookup fails the read", func(t *testing.T) {
		id := uuid.New()
		var mu sync.Mutex
		var paths []string
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.EscapedPath())
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/api/v1/health" {
				_, _ = w.Write([]byte(`{"status":"ok","version":"9.9.9-test","apiVersion":1}` + "\n"))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"internal server error","code":"INTERNAL_ERROR"}`))
		}))
		t.Cleanup(fake.Close)

		stdout, stderr, code := run(t, fake.URL, id.String())
		require.NotZero(t, code)
		require.Empty(t, stdout)
		env := decodeArbError(t, stderr)
		require.Equal(t, "INTERNAL_ERROR", env.Code)
		require.Equal(t, http.StatusInternalServerError, env.Status)
		mu.Lock()
		defer mu.Unlock()
		require.Contains(t, paths, "/api/v1/instances/"+id.String())
	})
}

func TestInstanceGetParent_MissingAndFailingParent(t *testing.T) {
	run := func(t *testing.T, baseURL, id string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var stdout, stderr bytes.Buffer
		code := arbcli.Run(ctx, arbcli.Env{
			Args: []string{"instance", "get", id},
			Getenv: func(k string) string {
				switch k {
				case "ARB_SERVER":
					return baseURL
				case "HOME", "XDG_CONFIG_HOME":
					return t.TempDir()
				}
				return ""
			},
			Stdin:   strings.NewReader(""),
			Stdout:  &stdout,
			Stderr:  &stderr,
			Version: "test-cli",
			Commit:  "test-commit",
			Date:    "2026-12-04T00:00:00Z",
			Now:     time.Now,
			Sleep: func(ctx context.Context, d time.Duration) error {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
					return nil
				}
			},
			Interrupt: make(chan struct{}),
		})
		return stdout.String(), stderr.String(), code
	}
	seedRun := func(t *testing.T, ds *domainStack, owner uuid.UUID, parent *uuid.UUID) uuid.UUID {
		t.Helper()
		id := uuid.New()
		inst := &instance.Instance{
			ID: id, OwnerID: owner, WorkflowName: "parent-wf",
			WorkflowSnapshot: map[string]any{}, Variables: map[string]any{},
			State: instance.StateCompleted, Priority: instance.PriorityNormal,
			Visibility: instance.VisibilityPrivate, TriggerSource: instance.OriginManual,
			ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		}
		if parent != nil {
			node := "spawn-1"
			inst.ParentInstanceID = parent
			inst.ParentNodeID = &node
			inst.SpawnMode = instance.SpawnModeFireAndForget
			inst.SpawnDepth = 1
		}
		require.NoError(t, ds.instanceRepo.Create(context.Background(), inst))
		return id
	}
	mcpGet := func(t *testing.T, ds *domainStack, ctx context.Context, id uuid.UUID) *gomcp.CallToolResult {
		t.Helper()
		return callMCPTool(t, newMCPServer(ds), ctx, "instance_get", map[string]any{"id": id.String()})
	}

	t.Run("deleted parent is omitted as a root", func(t *testing.T) {
		srv := startArbServer(t)
		missingParent := uuid.New()
		child := seedRun(t, srv.DS, localDefaultUser, &missingParent)

		stdout, stderr, code := run(t, srv.URL, child.String())
		require.Zero(t, code, stderr)
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		require.NotContains(t, got, "parentInstanceId")

		result := mcpGet(t, srv.DS, adminCtxForLocalUser(t, srv.DS), child)
		require.False(t, result.IsError, mcpText(t, result))
		got = nil
		require.NoError(t, json.Unmarshal([]byte(mcpText(t, result)), &got))
		require.NotContains(t, got, "parentInstanceId")
	})

	t.Run("storage failure on the parent read fails the detail read", func(t *testing.T) {
		srv := startArbServer(t)
		parent := seedRun(t, srv.DS, localDefaultUser, nil)
		child := seedRun(t, srv.DS, localDefaultUser, &parent)
		_, err := srv.DS.db.ExecContext(context.Background(),
			`UPDATE instances SET model_pins = '{corrupt' WHERE id = ?`, parent.String())
		require.NoError(t, err)

		stdout, stderr, code := run(t, srv.URL, child.String())
		require.NotZero(t, code)
		require.Empty(t, stdout)
		env := decodeArbError(t, stderr)
		require.Equal(t, "INTERNAL_ERROR", env.Code)
		require.Equal(t, http.StatusInternalServerError, env.Status)

		result := mcpGet(t, srv.DS, adminCtxForLocalUser(t, srv.DS), child)
		require.True(t, result.IsError)
		text := mcpText(t, result)
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(text), &body), text)
		require.Equal(t, "INTERNAL_ERROR", body.Error.Code)
		require.Equal(t, "internal server error", body.Error.Message)
	})
}
