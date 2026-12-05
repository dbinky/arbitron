package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	paritySyntheticKey = "sk-test-SYNTHETIC-0001"
	parityCredURL      = "https://user:SYNTHETIC-PW@example.invalid/x"
	parityCloudURL     = "https://api.example.invalid/v1"
	parityChatModel    = "deepseek/deepseek-v4-flash"
)

// parityManifests are written to the local user's workspace before boot.
var parityManifests = map[string]string{
	"fx-basic": `{"name":"fx-basic","description":"parity fixture","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`,
	"fx-wait":  `{"name":"fx-wait","description":"waits for a webhook","inputs":[],"nodes":[{"id":"hold","type":"webhook_wait","entrypoint":true,"config":{}}],"edges":[]}`,
	"fx-fail":  `{"name":"fx-fail","description":"fails","inputs":[],"nodes":[{"id":"boom","type":"tool_call","entrypoint":true,"errorBehavior":{"type":"halt"},"config":{"command":"sh","args":["-c","exit 1"]}}],"edges":[]}`,
	"fx-chat":  `{"name":"fx-chat","description":"interactive","inputs":[],"nodes":[{"id":"work","type":"interactive_llm","entrypoint":true,"config":{"model_profile":"chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}],"edges":[]}`,
	"fx-group": `{"name":"fx-group","description":"group","inputs":[],"nodes":[` +
		`{"id":"fan","type":"parallel_group","entrypoint":true,"config":{"group":{"form":"workflows","tasks":[{"key":"a","workflow":"fx-basic"}],"completionRule":"all_succeed","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"}}},` +
		`{"id":"done","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":true}]}},` +
		`{"id":"failed","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":false}]}}],` +
		`"edges":[{"source":"fan","target":"done","output":"success"},{"source":"fan","target":"failed","output":"failure"}]}`,
}

// parityWorld is one independently seeded real stack. Seeds are created on
// first use and memoized, so two worlds built by the same case Build are
// equivalent. A world is used by one goroutine at a time.
type parityWorld struct {
	t        *testing.T
	ds       *domainStack
	mcp      *adaptmcp.Server
	admin    context.Context
	userCtx  context.Context
	userID   uuid.UUID
	adminURL string
	userURL  string
	memo     map[string]string
	up       *turnUpstream
}

// bootParityWorld starts the real stack. The caller must have pinned
// ARBITRON_MASTER_KEY (pinSinkRootEnv) on the top-level test.
func bootParityWorld(t *testing.T) *parityWorld {
	t.Helper()
	root := t.TempDir()
	workspace := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspace, 0o700))
	for name, manifest := range parityManifests {
		writeWorkflow(t, workspace, name, manifest)
		tpl := filepath.Join(workspace, "users", localDefaultUser.String(), name, "templates")
		require.NoError(t, os.MkdirAll(tpl, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(tpl, "p.md"), []byte("hello"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tpl, "o.md"), []byte("orchestrate"), 0o600))
	}
	bin := filepath.Join(root, "unconfigured-claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	cfg := "server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspace) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		"layout:\n  maxattempts: 1\n  artifactdir: " + yamlQuote(filepath.Join(root, "layout-artifacts")) + "\n" +
		"profiles: []\n" +
		"llm:\n  binarypath: " + yamlQuote(bin) + "\n"
	configPath := filepath.Join(root, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })

	return parityWorldFromStack(t, ds)
}

func bootParityResolutionWorld(t *testing.T) *parityWorld {
	ds, _ := bootFilesStack(t, map[string]string{"grp-files-conflict": filesConflictManifest})
	return parityWorldFromStack(t, ds)
}

func parityWorldFromStack(t *testing.T, ds *domainStack) *parityWorld {
	t.Helper()
	w := &parityWorld{t: t, ds: ds, mcp: newMCPServer(ds), admin: adminCtxForLocalUser(t, ds), memo: map[string]string{}}
	adminID, ok := identity.FromContext(w.admin)
	require.True(t, ok)
	w.userID = uuid.New()
	require.NoError(t, ds.userRepo.Create(w.admin, &instance.User{ID: w.userID, Username: "fx-user", Role: identity.RoleUser}))
	userID := identity.Identity{UserID: w.userID, Username: "fx-user", Role: identity.RoleUser}
	w.userCtx = identity.WithIdentity(context.Background(), userID)

	deps := ds.httpDeps()
	deps.Auth = nil // identity is injected below, identically to the MCP call
	router := adapthttp.NewRouterFromDeps(deps)
	w.adminURL = serveParityAs(t, router, adminID)
	w.userURL = serveParityAs(t, router, userID)
	return w
}

func serveParityAs(t *testing.T, h http.Handler, id identity.Identity) string {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(rw, r.WithContext(identity.WithIdentity(r.Context(), id)))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (w *parityWorld) memoize(key string, seed func() string) string {
	if v, ok := w.memo[key]; ok {
		return v
	}
	v := seed()
	w.memo[key] = v
	return v
}

// mcpOK seeds through a production MCP tool and returns its text.
func (w *parityWorld) mcpOK(tool string, args map[string]any) string {
	w.t.Helper()
	res := callMCPTool(w.t, w.mcp, w.admin, tool, args)
	text := mcpText(w.t, res)
	require.False(w.t, res.IsError, "seeding %s failed: %s", tool, text)
	return text
}

func (w *parityWorld) waitState(id uuid.UUID, want instance.State) {
	w.t.Helper()
	require.Eventually(w.t, func() bool {
		inst, err := w.ds.instanceRepo.Get(context.Background(), id)
		return err == nil && inst.State == want
	}, 30*time.Second, 50*time.Millisecond, "instance %s never reached %s", id, want)
}

func (w *parityWorld) trigger(workflowName string) uuid.UUID {
	w.t.Helper()
	id, _, err := w.ds.eng.Trigger(w.admin, workflowName, nil, "normal")
	require.NoError(w.t, err)
	return id
}

// instance returns the id of a run in the named state: done, waiting,
// paused, failed or chat (an interactive session waiting for a message).
func (w *parityWorld) instance(kind string) string {
	return w.memoize("instance:"+kind, func() string {
		var id uuid.UUID
		switch kind {
		case "done":
			id = w.trigger("fx-basic")
			w.waitState(id, instance.StateCompleted)
		case "waiting":
			id = w.trigger("fx-wait")
			w.waitState(id, instance.StateWaiting)
		case "paused":
			id = w.trigger("fx-wait")
			w.waitState(id, instance.StateWaiting)
			w.mcpOK("instance_pause", map[string]any{"id": id.String()})
			w.waitState(id, instance.StatePaused)
		case "failed":
			id = w.trigger("fx-fail")
			w.waitState(id, instance.StateFailed)
		case "chat":
			w.chatProfile()
			id = w.trigger("fx-chat")
			w.waitState(id, instance.StateWaiting)
		default:
			w.t.Fatalf("unknown instance kind %q", kind)
		}
		return id.String()
	})
}

func (w *parityWorld) upstream() *turnUpstream {
	if w.up == nil {
		w.up = newTurnUpstream(w.t)
		w.up.set("ok", "fixture reply")
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = rw.Write([]byte(`{"data":[{"id":"deepseek/deepseek-v4-flash","name":"fixture model"}]}`))
				return
			}
			w.up.serve(rw, r)
		}))
		w.t.Cleanup(srv.Close)
		w.up.srv = srv
	}
	return w.up
}

// localConnection stores a connection whose URL the strict policy would
// refuse (loopback upstream, embedded credentials), exactly as an operator's
// stored row would look.
func (w *parityWorld) localConnection(name, baseURL string) string {
	return w.memoize("connection:"+name, func() string {
		crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
		require.NoError(w.t, err)
		conns := adaptsqlite.NewConnectionRepoWithPolicy(w.ds.db, crypto, provider.AllowAnyURLPolicy)
		require.NoError(w.t, conns.Create(w.admin, provider.Connection{Name: name, Provider: "openrouter", BaseURL: baseURL}, paritySyntheticKey))
		return name
	})
}

// upstreamConnection is fx-conn on this world's fake streaming upstream.
func (w *parityWorld) upstreamConnection() string {
	return w.localConnection("fx-conn", w.upstream().srv.URL)
}

// cloudConnection is fx-cloud, created through MCP with a policy-valid URL.
func (w *parityWorld) cloudConnection() string {
	return w.memoize("connection:fx-cloud", func() string {
		w.mcpOK("connection_create", map[string]any{"name": "fx-cloud", "provider": "openrouter", "base_url": parityCloudURL, "api_key": paritySyntheticKey})
		return "fx-cloud"
	})
}

func (w *parityWorld) chatProfile() string {
	return w.memoize("profile:chat", func() string {
		conn := w.upstreamConnection()
		_, _, err := w.ds.profileSvc.Create(w.admin, provider.Profile{Alias: "chat", Kind: provider.ProfileKindChat, ConnectionRef: conn, Model: parityChatModel})
		require.NoError(w.t, err)
		return "chat"
	})
}

func (w *parityWorld) schedule() string {
	return w.memoize("schedule", func() string {
		text := w.mcpOK("schedule_create", map[string]any{"workflowName": "fx-basic", "cronExpr": "0 3 * * *", "timezone": "UTC", "enabled": false})
		id, ok := findObjectField(decodeJSON(w.t, text), "workflowName", "fx-basic", "id")
		require.True(w.t, ok, "schedule_create returned no id: %s", text)
		return id
	})
}

func (w *parityWorld) token() string {
	return w.memoize("token", func() string {
		w.mcpOK("token_create", map[string]any{"label": "fx-token"})
		text := w.mcpOK("token_list", map[string]any{})
		id, ok := findObjectField(decodeJSON(w.t, text), "label", "fx-token", "id")
		require.True(w.t, ok, "token_list has no fx-token: %s", text)
		return id
	})
}

func (w *parityWorld) notification() string {
	return w.memoize("notification", func() string {
		inst := uuid.MustParse(w.instance("done"))
		now := time.Now().UTC()
		n := &notification.Notification{ID: uuid.New(), InstanceID: inst, WorkflowName: "fx-basic", Type: notification.TypeCompleted, CreatedAt: now, UpdatedAt: now}
		require.NoError(w.t, w.ds.notifRepo.Create(w.admin, n))
		return n.ID.String()
	})
}

func (w *parityWorld) libFile() string {
	return w.memoize("lib", func() string {
		w.mcpOK("workflow_write_file", map[string]any{"name": "@lib", "path": "fx-lib.md", "content": "library text", "scope": "private"})
		return "fx-lib.md"
	})
}

func (w *parityWorld) published() string {
	return w.memoize("published", func() string {
		w.mcpOK("workflow_publish", map[string]any{"name": "fx-basic", "publishedName": "fx-shared", "visibility": "public"})
		return "fx-shared"
	})
}

func (w *parityWorld) archived() string {
	return w.memoize("archived", func() string {
		w.mcpOK("workflow_archive", map[string]any{"name": "fx-basic"})
		return "fx-basic"
	})
}

// retryRevision uses the real save/stamp/request producer and waits for the
// missing-browser worker's terminal failure. See layout_query_e2e_test.go.
func (w *parityWorld) retryRevision() string {
	return w.memoize("retry-revision", func() string {
		wf, err := w.ds.workflowSvc.Load(w.admin, "fx-basic")
		require.NoError(w.t, err)
		require.NoError(w.t, w.ds.workflowSvc.Update(w.admin, "fx-basic", wf))
		revision := manifestRevisionOnDisk(w.t, w.ds, "fx-basic")
		view := waitTerminalWorkflowView(w.t, w.ds, w.admin, "fx-basic", revision)
		require.Equal(w.t, layout.StateFailed, view.State)
		return revision
	})
}

func (w *parityWorld) policyRevision() int64 {
	v := w.memoize("policy-revision", func() string {
		p, err := w.ds.IdentityPolicy.Get(w.admin)
		require.NoError(w.t, err)
		return strconv.FormatInt(p.Revision, 10)
	})
	n, err := strconv.ParseInt(v, 10, 64)
	require.NoError(w.t, err)
	return n
}

func decodeJSON(t *testing.T, text string) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&v), text)
	require.ErrorIs(t, dec.Decode(new(any)), io.EOF, "one JSON value only")
	return v
}

// findObjectField finds, anywhere in v, an object whose matchKey equals
// matchValue and returns its field (or the field with an upper-case first
// letter, for PascalCase domain JSON).
func findObjectField(v any, matchKey, matchValue, field string) (string, bool) {
	switch x := v.(type) {
	case map[string]any:
		if s, _ := x[matchKey].(string); s == matchValue {
			for _, f := range []string{field, "ID", string(field[0]-32) + field[1:]} {
				if s, ok := x[f].(string); ok && s != "" {
					return s, true
				}
			}
		}
		for _, child := range x {
			if s, ok := findObjectField(child, matchKey, matchValue, field); ok {
				return s, true
			}
		}
	case []any:
		for _, child := range x {
			if s, ok := findObjectField(child, matchKey, matchValue, field); ok {
				return s, true
			}
		}
	}
	return "", false
}
