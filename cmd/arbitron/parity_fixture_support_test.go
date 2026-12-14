package main

// Retained unchanged phase-2 declarations used by the independent alias,
// expectation, window and durable-sink regression tests. The live per-row
// guard and its compatibility-file writer are retired.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/arbitron/arbitron/adapter/apiparity"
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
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
		// Through the inventory sync, as production writes are (main.go's
		// newSyncingConnStore): a row the runner inventory never sees leaves
		// every step on it waiting for a placement.
		conns := newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(w.ds.db, crypto, provider.AllowAnyURLPolicy), w.ds.runners.refreshInventory)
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

// parityCase is one MCP-versus-REST fixture. Build is called once on a shared
// world (read-only cases) or once on each of two fresh worlds (Mutates).
type parityCase struct {
	Expected *parityExpectation
	Name     string
	Tool     string
	Mutates  bool
	AsUser   bool
	Build    func(t *testing.T, w *parityWorld) caseInput
	NewWorld func(t *testing.T) *parityWorld // nil means bootParityWorld; specialized real-root fixtures only
}

// caseInput is the same logical request for both surfaces. Args are the MCP
// arguments. Path/Query/Body/RawBody are the REST request for the binding with
// Role whose path parameters are all in Path. Consumed lists MCP arguments
// carried by the REST path, query or raw body; JSONArgs / NumArgs are MCP
// arguments whose transport encoding is a JSON string / numeric string;
// WholeBody names an MCP argument that IS the REST body. Legacy calls the
// legacy route (the canonical binding without its ?result=json).
type caseInput struct {
	Args      map[string]any
	Role      string
	Path      map[string]string
	Query     url.Values
	Body      any
	RawBody   *string
	Legacy    bool
	Consumed  []string
	JSONArgs  []string
	NumArgs   []string
	WholeBody string
	Check     func(t *testing.T, cp parityCapture)
	Observe   func(t *testing.T, w *parityWorld) // required for every mutating fixture, including refusal
	Sink      func(*parityWorld) []string
}

type caseBuilder = func(t *testing.T, w *parityWorld) caseInput

func parityRead(tool, label string, b caseBuilder) parityCase {
	return parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), Build: b}
}

func parityMut(tool, label string, b caseBuilder) parityCase {
	return parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), Mutates: true, Build: func(t *testing.T, w *parityWorld) caseInput {
		in := b(t, w)
		if in.Sink == nil {
			in.Sink = paritySinkFor(t, tool, label, in, w)
		}
		if in.Sink != nil {
			in.Observe = func(t *testing.T, world *parityWorld) {
				t.Helper()
				require.Empty(t, in.Sink(world), "%s/%s durable sink", tool, label)
			}
		}
		return in
	}}
}

func parityAsUser(tool, label string, b caseBuilder) parityCase {
	c := parityCase{Name: tool + "/" + label, Tool: tool, Expected: parityExpected(tool, label), AsUser: true, Build: b}
	if tool == "system_settings_update" {
		c = parityMut(tool, label, b)
		c.AsUser = true
	}
	return c
}

func strp(s string) *string { return &s }

func window(limit, offset string) url.Values { return url.Values{"limit": {limit}, "offset": {offset}} }

func restHasNoSecrets(t *testing.T, cp parityCapture) {
	for _, secret := range []string{paritySyntheticKey, "SYNTHETIC-PW"} {
		assert.NotContains(t, string(cp.RESTBody), secret, "canonical REST output must be secret-safe")
	}
}

const (
	fxNewManifest     = `{"name":"fx-new","description":"created","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`
	fxUpdatedManifest = `{"name":"fx-basic","description":"updated","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`
	fxGroupDocument   = `{"nodeId":"fan","config":{"form":"workflows","tasks":[{"key":"a","workflow":"fx-basic"},{"key":"b","workflow":"fx-basic"}],"completionRule":"all_succeed","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},"successTarget":"done","failureTarget":"failed"}`
)

// parityCases lists every fixture. Labels name the design §3.7 categories:
// defaults, window, as-user, redacted, empty, legacy-raw, legacy-no-content,
// stale-revision (both layout retries), accept-completion.
func parityCases() []parityCase {
	return append(append(paritySuccessCases(), parityWindowCases()...), []parityCase{
		// --- connections ---------------------------------------------------
		parityMut("connection_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args:  map[string]any{"name": "fx-new", "provider": "openrouter", "base_url": parityCloudURL, "api_key": paritySyntheticKey},
				Body:  map[string]any{"name": "fx-new", "provider": "openrouter", "baseUrl": parityCloudURL, "apiKey": paritySyntheticKey},
				Check: restHasNoSecrets,
			}
		}),
		parityMut("connection_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{
				Args:     map[string]any{"name": name, "provider": "openrouter", "base_url": "https://api2.example.invalid/v1", "api_key": paritySyntheticKey},
				Path:     map[string]string{"name": name},
				Body:     map[string]any{"provider": "openrouter", "baseUrl": "https://api2.example.invalid/v1", "apiKey": paritySyntheticKey},
				Consumed: []string{"name"},
				Check:    restHasNoSecrets,
			}
		}),
		parityMut("connection_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityRead("connection_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.cloudConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}, Check: restHasNoSecrets}
		}),
		parityRead("connection_get", "redacted-credentials", func(t *testing.T, w *parityWorld) caseInput {
			name := w.localConnection("fx-cred", parityCredURL)
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}, Check: restHasNoSecrets}
		}),
		parityRead("connection_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-missing"}, Path: map[string]string{"name": "fx-missing"}, Consumed: []string{"name"}}
		}),
		parityRead("connection_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.cloudConnection()
			w.localConnection("fx-cred", parityCredURL)
			return caseInput{Args: map[string]any{}, Check: restHasNoSecrets}
		}),
		parityRead("connection_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.cloudConnection()
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("connection_models", "listing", func(t *testing.T, w *parityWorld) caseInput {
			name := w.upstreamConnection()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),

		// --- instances -----------------------------------------------------
		parityRead("instance_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("instance_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000dead"
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("instance_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			w.instance("waiting")
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("instance_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			w.instance("waiting")
			return caseInput{Args: map[string]any{"limit": 1, "offset": 1}, Query: window("1", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("instance_list", "state-filter", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{"state": "completed"}, Query: url.Values{"state": {"completed"}}, Consumed: []string{"state"}}
		}),
		parityAsUser("instance_list", "as-user-empty", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("instance_trigger", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args:     map[string]any{"workflowName": "fx-basic", "variables": "{}", "priority": "normal"},
				Path:     map[string]string{"name": "fx-basic"},
				Body:     map[string]any{"variables": map[string]any{}, "priority": "normal"},
				Consumed: []string{"workflowName"}, JSONArgs: []string{"variables"},
			}
		}),
		parityMut("instance_pause", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_resume", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("paused")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_cancel", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_retry", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("failed")
			return caseInput{
				Args: map[string]any{"id": id, "variables": "{}"}, Path: map[string]string{"id": id},
				Body: map[string]any{"variables": map[string]any{}}, Consumed: []string{"id"}, JSONArgs: []string{"variables"},
			}
		}),
		parityMut("instance_rerun", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("instance_set_priority", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("waiting")
			return caseInput{Args: map[string]any{"id": id, "priority": "high"}, Path: map[string]string{"id": id}, Body: map[string]any{"priority": "high"}, Consumed: []string{"id"}}
		}),
		parityMut("instance_layout_retry", "stale-revision", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id, "expectedRevision": "stale-revision"}, Path: map[string]string{"id": id},
				Body: map[string]any{"expectedRevision": "stale-revision"}, Consumed: []string{"id"}}
		}),

		// --- traces and variables ------------------------------------------
		parityRead("trace_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("trace_get_node", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"instanceId": id, "nodeId": "start"}, Path: map[string]string{"id": id, "nodeId": "start"}, Consumed: []string{"instanceId", "nodeId"}}
		}),
		parityRead("trace_interventions", "empty", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("variables_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("variables_history", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("done")
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),

		// --- interactive ---------------------------------------------------
		parityMut("interactive_send_message", "accept-completion", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id, "content": "hello"}, Role: "accept",
				Path: map[string]string{"id": id}, Body: map[string]any{"content": "hello"}, Consumed: []string{"instanceId"}}
		}),
		parityMut("interactive_end_session", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityMut("interactive_abandon_session", "not-resolution-session", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityRead("interactive_get_history", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.instance("chat")
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),
		parityRead("interactive_get_history", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000beef"
			return caseInput{Args: map[string]any{"instanceId": id}, Path: map[string]string{"id": id}, Consumed: []string{"instanceId"}}
		}),

		// --- model catalog, identity policy, profiles, capabilities -------
		parityRead("model_catalog_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("model_catalog_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityMut("model_catalog_refresh", "offline", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("model_identity_policy_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("model_identity_policy_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			rev := w.policyRevision()
			return caseInput{Args: map[string]any{"expected_revision": rev, "rules": []any{map[string]any{"providers": []string{"openrouter"}, "tier": "deepseek-flash", "pattern": `deepseek-v([0-9]+)-flash`, "version_groups": []int{1}}}},
				Body: map[string]any{"expectedRevision": rev, "rules": []any{map[string]any{"providers": []string{"openrouter"}, "tier": "deepseek-flash", "pattern": `deepseek-v([0-9]+)-flash`, "versionGroups": []int{1}}}}}
		}),
		parityMut("profile_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			conn := w.upstreamConnection()
			return caseInput{
				Args: map[string]any{"alias": "fx-new", "kind": "chat", "connection_ref": conn, "model": parityChatModel},
				Body: map[string]any{"alias": "fx-new", "kind": "chat", "connectionRef": conn, "model": parityChatModel},
			}
		}),
		parityMut("profile_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{
				Args: map[string]any{"alias": alias, "kind": "chat", "connection_ref": "fx-conn", "model": parityChatModel},
				Path: map[string]string{"alias": alias},
				Body: map[string]any{"kind": "chat", "connectionRef": "fx-conn", "model": parityChatModel}, Consumed: []string{"alias"},
			}
		}),
		parityMut("profile_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{Args: map[string]any{"alias": alias}, Path: map[string]string{"alias": alias}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			alias := w.chatProfile()
			return caseInput{Args: map[string]any{"alias": alias}, Path: map[string]string{"alias": alias}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"alias": "fx-missing"}, Path: map[string]string{"alias": "fx-missing"}, Consumed: []string{"alias"}}
		}),
		parityRead("profile_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.chatProfile()
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("profile_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			w.chatProfile()
			return caseInput{Args: map[string]any{"limit": 1, "offset": 0}, Query: window("1", "0"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("provider_capabilities", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),

		// --- notifications -------------------------------------------------
		parityRead("notification_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("notification_list", "dismissed-empty", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{"dismissed": true}, Query: url.Values{"dismissed": {"true"}}, Consumed: []string{"dismissed"}}
		}),
		parityRead("notification_unread_count", "success", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("notification_mark_read", "success", func(t *testing.T, w *parityWorld) caseInput {
			w.notification()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("notification_dismiss", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.notification()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),

		// --- schedules -----------------------------------------------------
		parityMut("schedule_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			args := map[string]any{"workflowName": "fx-basic", "cronExpr": "0 3 * * *", "timezone": "UTC", "enabled": false}
			return caseInput{Args: args, Body: map[string]any{"workflowName": "fx-basic", "cronExpr": "0 3 * * *", "timezone": "UTC", "enabled": false}}
		}),
		parityRead("schedule_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("schedule_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			id := "00000000-0000-0000-0000-00000000f00d"
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityRead("schedule_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.schedule()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("schedule_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			fields := map[string]any{"workflowName": "fx-basic", "cronExpr": "0 4 * * *", "timezone": "UTC", "enabled": false}
			args := map[string]any{"id": id}
			for k, v := range fields {
				args[k] = v
			}
			return caseInput{Args: args, Path: map[string]string{"id": id}, Body: fields, Consumed: []string{"id"}}
		}),
		parityMut("schedule_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("schedule_delete", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}, Legacy: true}
		}),
		parityMut("schedule_run_now", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.schedule()
			return caseInput{Args: map[string]any{"id": id, "force": true}, Path: map[string]string{"id": id}, Body: map[string]any{"force": true}, Consumed: []string{"id"}}
		}),

		// --- system --------------------------------------------------------
		parityRead("system_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("system_settings_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("system_settings_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json", "teamsWebhookUrl": "https://example.invalid/webhook/SYNTHETIC"},
				Body: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json", "teamsWebhookUrl": "https://example.invalid/webhook/SYNTHETIC"},
			}
		}),
		parityAsUser("system_settings_update", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{
				Args: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json"},
				Body: map[string]any{"catalogUrl": "https://catalog.example.invalid/models.json"},
			}
		}),
		parityMut("system_update_queue_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"globalCap": "4", "perUserCap": "2"}, Body: map[string]any{"globalCap": 4, "perUserCap": 2}, NumArgs: []string{"globalCap", "perUserCap"}}
		}),
		parityMut("system_update_teams_config", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"webhookUrl": "https://example.invalid/webhook/SYNTHETIC", "enabled": true},
				Body: map[string]any{"webhookUrl": "https://example.invalid/webhook/SYNTHETIC", "enabled": true}}
		}),

		// --- tokens (CLI-excluded by DEP-TOKEN-POLICY; MCP/REST still compared) ---
		parityMut("token_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"label": "fx-new"}, Body: map[string]any{"label": "fx-new"}}
		}),
		parityRead("token_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.token()
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("token_revoke", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.token()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}}
		}),
		parityMut("token_revoke", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			id := w.token()
			return caseInput{Args: map[string]any{"id": id}, Path: map[string]string{"id": id}, Consumed: []string{"id"}, Legacy: true}
		}),

		// --- users ---------------------------------------------------------
		parityRead("user_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("user_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 1, "offset": 1}, Query: window("1", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityAsUser("user_list", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityMut("user_set_role", "success", func(t *testing.T, w *parityWorld) caseInput {
			id := w.userID.String()
			return caseInput{Args: map[string]any{"id": id, "role": "admin"}, Path: map[string]string{"id": id}, Body: map[string]any{"role": "admin"}, Consumed: []string{"id"}}
		}),

		// --- workflows -----------------------------------------------------
		parityRead("workflow_list", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{}}
		}),
		parityRead("workflow_list", "window", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"limit": 2, "offset": 1}, Query: window("2", "1"), Consumed: []string{"limit", "offset"}}
		}),
		parityRead("workflow_get", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_get", "not-found", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-missing"}, Path: map[string]string{"name": "fx-missing"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_create", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"manifest": fxNewManifest}, Body: json.RawMessage(fxNewManifest), WholeBody: "manifest"}
		}),
		parityMut("workflow_update", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "manifest": fxUpdatedManifest}, Path: map[string]string{"name": "fx-basic"},
				Body: json.RawMessage(fxUpdatedManifest), Consumed: []string{"name"}, WholeBody: "manifest"}
		}),
		parityMut("workflow_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_delete", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}, Legacy: true}
		}),
		parityRead("workflow_validate", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_list_files", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_list_files", "lib", func(t *testing.T, w *parityWorld) caseInput {
			w.libFile()
			return caseInput{Args: map[string]any{"name": "@lib"}, Path: map[string]string{"name": "@lib"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_read_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/p.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/p.md"}, Consumed: []string{"name", "path"}}
		}),
		parityRead("workflow_read_file", "legacy-raw", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/p.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/p.md"}, Consumed: []string{"name", "path"}, Legacy: true}
		}),
		parityRead("workflow_read_file", "lib-private", func(t *testing.T, w *parityWorld) caseInput {
			file := w.libFile()
			return caseInput{Args: map[string]any{"name": "@lib", "path": file, "scope": "private"},
				Path: map[string]string{"name": "@lib", "*": file}, Query: url.Values{"scope": {"private"}}, Consumed: []string{"name", "path", "scope"}}
		}),
		parityMut("workflow_write_file", "legacy-json", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "notes.md", "content": "hello notes"},
				Path: map[string]string{"name": "fx-basic", "*": "notes.md"}, RawBody: strp("hello notes"),
				Consumed: []string{"name", "path", "content"}, Legacy: true,
				Check: func(t *testing.T, cp parityCapture) { assert.JSONEq(t, `{"status":"written"}`, string(cp.RESTBody)) }}
		}),
		parityRead("workflow_get", "legacy-json", func(t *testing.T, w *parityWorld) caseInput {
			wf, err := w.ds.workflowSvc.Load(w.admin, "fx-basic")
			if err != nil {
				t.Fatal(err)
			}
			expected, err := json.Marshal(wf)
			if err != nil {
				t.Fatal(err)
			}
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"},
				Consumed: []string{"name"}, Legacy: true,
				Check: func(t *testing.T, cp parityCapture) { assert.JSONEq(t, string(expected), string(cp.RESTBody)) }}
		}),
		parityMut("workflow_write_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "notes.md", "content": "hello notes"},
				Path: map[string]string{"name": "fx-basic", "*": "notes.md"}, RawBody: strp("hello notes"), Consumed: []string{"name", "path", "content"}}
		}),
		parityMut("workflow_write_file", "lib-private", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "@lib", "path": "fx-new-lib.md", "content": "lib text", "scope": "private"},
				Path: map[string]string{"name": "@lib", "*": "fx-new-lib.md"}, Query: url.Values{"scope": {"private"}},
				RawBody: strp("lib text"), Consumed: []string{"name", "path", "content", "scope"}}
		}),
		parityMut("workflow_delete_file", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/o.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/o.md"}, Consumed: []string{"name", "path"}}
		}),
		parityMut("workflow_delete_file", "legacy-no-content", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "path": "templates/o.md"},
				Path: map[string]string{"name": "fx-basic", "*": "templates/o.md"}, Consumed: []string{"name", "path"}, Legacy: true}
		}),
		parityMut("workflow_publish", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "publishedName": "fx-shared", "visibility": "public"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"publishedName": "fx-shared", "visibility": "public"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_set_visibility", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name, "visibility": "department", "department": "default"}, Path: map[string]string{"name": name},
				Body: map[string]any{"visibility": "department", "department": "default"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_unpublish", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_copy", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.published()
			return caseInput{Args: map[string]any{"name": name, "newName": "fx-copy"}, Path: map[string]string{"name": name},
				Body: map[string]any{"newName": "fx-copy"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_rename", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "newName": "fx-renamed"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newName": "fx-renamed"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_duplicate", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "newName": "fx-dup"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newName": "fx-dup"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_archive", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_unarchive", "success", func(t *testing.T, w *parityWorld) caseInput {
			name := w.archived()
			return caseInput{Args: map[string]any{"name": name}, Path: map[string]string{"name": name}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_transfer_ownership", "success", func(t *testing.T, w *parityWorld) caseInput {
			owner := w.userID.String()
			return caseInput{Args: map[string]any{"name": "fx-basic", "newOwner": owner}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"newOwner": owner}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_audit", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityAsUser("workflow_audit", "as-user-forbidden", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_stats", "defaults", func(t *testing.T, w *parityWorld) caseInput {
			w.instance("done")
			return caseInput{Args: map[string]any{"name": "fx-basic"}, Path: map[string]string{"name": "fx-basic"}, Consumed: []string{"name"}}
		}),
		parityRead("workflow_group_get", "one-group", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "nodeId": "fan"}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"}, Consumed: []string{"name", "nodeId"}}
		}),
		parityRead("workflow_group_get", "all-groups", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group"}, Path: map[string]string{"name": "fx-group"}, Consumed: []string{"name"}}
		}),
		parityMut("workflow_group_upsert", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "group": fxGroupDocument}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"},
				Body: json.RawMessage(fxGroupDocument), Consumed: []string{"name"}, WholeBody: "group"}
		}),
		parityMut("workflow_group_delete", "success", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-group", "nodeId": "fan"}, Path: map[string]string{"name": "fx-group", "nodeId": "fan"}, Consumed: []string{"name", "nodeId"}}
		}),
		parityMut("workflow_layout_retry", "stale-revision", func(t *testing.T, w *parityWorld) caseInput {
			return caseInput{Args: map[string]any{"name": "fx-basic", "expectedRevision": "stale-revision"}, Path: map[string]string{"name": "fx-basic"},
				Body: map[string]any{"expectedRevision": "stale-revision"}, Consumed: []string{"name"}}
		}),
	}...)
}

const (
	parityErrorEnvelopeNote = `tool errors: the plain-text MCP error becomes {"error":{"code":…,"message":…}} using the REST classifier's code`
	parityAcceptNote        = `MCP replied {"status":"sent","instanceId":…}; the canonical result is the accepted turn's InteractiveTurnResult`
	parityRawTextNote       = "MCP returned raw text; the canonical result is a JSON document"
)

// requiredCompatRules must be derived on every run.
var requiredCompatRules = []apiparity.CompatRule{
	{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityErrorEnvelopeNote},
	{Tool: "instance_get", Kind: apiparity.KindRenamedKey, Path: "$.WorkflowName", Replacement: "$.workflowName"},
	{Tool: "interactive_send_message", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityAcceptNote},
	{Tool: "system_settings_update", Kind: apiparity.KindRenamedKey, Path: "args.catalog_url", Replacement: "args.catalogUrl"},
	{Tool: "system_settings_update", Kind: apiparity.KindRenamedKey, Path: "args.teams_webhook_url", Replacement: "args.teamsWebhookUrl"},
	{Tool: "workflow_read_file", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityRawTextNote},
}

// parityCapture is both full responses of one fixture.
type parityCapture struct {
	MCPError                bool
	MCPText                 string
	RESTStatus              int
	RESTType                string
	RESTBody                []byte
	SameWorld               bool
	Accepted                bool
	LegacyKind              apiparity.ResultKind
	MCPAliases, RESTAliases parityAliases
}

// decodeParityValue preserves integer/decimal/exponent lexemes so the guard
// cannot hide a server projection that rounded a workflow input or variable.
func decodeParityValue(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected exactly one JSON value")
	}
	return nil
}

func deriveRules(tool string, in caseInput, cp parityCapture) ([]apiparity.CompatRule, []string) {
	return deriveRulesObserved(tool, in, cp, map[string][]any{})
}

func deriveRulesObserved(tool string, in caseInput, cp parityCapture, omissions map[string][]any) ([]apiparity.CompatRule, []string) {
	var problems []string
	restFailed := cp.RESTStatus >= 400
	if cp.MCPError != restFailed {
		return nil, []string{fmt.Sprintf("outcome differs: MCP error=%v, REST status %d", cp.MCPError, cp.RESTStatus)}
	}
	if cp.MCPError {
		var env struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(cp.RESTBody, &env) != nil || env.Code == "" || env.Error == "" {
			problems = append(problems, "REST error body is not the {error, code} envelope")
		}
		return []apiparity.CompatRule{{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityErrorEnvelopeNote}}, problems
	}
	if in.Legacy {
		switch cp.LegacyKind {
		case apiparity.ResultLegacyRaw:
			if cp.RESTStatus != http.StatusOK || strings.HasPrefix(cp.RESTType, "application/json") || string(cp.RESTBody) != cp.MCPText {
				problems = append(problems, fmt.Sprintf("legacy raw route changed: status %d, type %q, bytes equal MCP text: %v", cp.RESTStatus, cp.RESTType, string(cp.RESTBody) == cp.MCPText))
			}
		case apiparity.ResultLegacyJSON:
			if cp.RESTStatus != http.StatusOK || !json.Valid(cp.RESTBody) {
				problems = append(problems, "legacy JSON route changed status or returned invalid JSON")
			}
			// The fixture Check must compare the full body against its independently
			// saved legacy manifest; MCP also includes arrangement and is not that oracle.
		case apiparity.ResultLegacyNoContent:
			if cp.RESTStatus != http.StatusNoContent || len(cp.RESTBody) != 0 {
				problems = append(problems, fmt.Sprintf("legacy no-content route changed: status %d, %d body bytes", cp.RESTStatus, len(cp.RESTBody)))
			}
		default:
			problems = append(problems, "legacy case without a legacy result kind")
		}
		return nil, problems
	}

	var rules []apiparity.CompatRule
	switch {
	case cp.Accepted:
		rules = append(rules, apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityAcceptNote})
	default:
		var mv, rv any
		mcpErr := decodeParityValue([]byte(cp.MCPText), &mv)
		restErr := decodeParityValue(cp.RESTBody, &rv)
		if restErr != nil {
			problems = append(problems, "canonical REST body is not JSON")
			break
		}
		if mcpErr != nil {
			rules = append(rules, apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityRawTextNote})
			break
		}
		var mProblems, rProblems []string
		mv, mProblems = normalizeParityValue(mv, "$", cp.MCPAliases)
		rv, rProblems = normalizeParityValue(rv, "$", cp.RESTAliases)
		problems = append(problems, mProblems...)
		problems = append(problems, rProblems...)
		d := &parityDiffer{tool: tool, values: true, omissions: omissions}
		d.diff(mv, rv, "$", false)
		rules = append(rules, d.rules...)
		problems = append(problems, d.problems...)
	}
	if in.WholeBody == "" {
		d := &parityDiffer{tool: tool, values: true}
		d.diff(mcpInputDoc(in), restInputDoc(in), "args", false)
		rules = append(rules, d.rules...)
		problems = append(problems, d.problems...)
	}
	return resolveConditionalRenames(rules, omissions), problems
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// mcpInputDoc is the MCP arguments not carried by the REST path/query/raw
// body, with JSON-string and numeric-string transport encodings decoded.
func mcpInputDoc(in caseInput) map[string]any {
	doc := map[string]any{}
	for k, v := range in.Args {
		if contains(in.Consumed, k) {
			continue
		}
		if s, ok := v.(string); ok && contains(in.JSONArgs, k) {
			var decoded any
			if decodeParityValue([]byte(s), &decoded) == nil {
				v = decoded
			}
		}
		if s, ok := v.(string); ok && contains(in.NumArgs, k) {
			var number any
			if decodeParityValue([]byte(s), &number) == nil {
				if n, ok := number.(json.Number); ok {
					v = n
				}
			}
		}
		doc[k] = v
	}
	return roundTripJSON(doc)
}

// restInputDoc is the REST JSON body as a generic document ({} when none).
func restInputDoc(in caseInput) map[string]any {
	if in.Body == nil {
		return map[string]any{}
	}
	return roundTripJSON(in.Body)
}

func roundTripJSON(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("invalid parity fixture JSON input: %v", err))
	}
	var out map[string]any
	if err := decodeParityValue(raw, &out); err != nil || out == nil {
		panic(fmt.Sprintf("parity fixture body must be a JSON object: %v", err))
	}
	return out
}

type parityDiffer struct {
	tool      string
	values    bool
	problems  []string
	seen      map[string]bool
	rules     []apiparity.CompatRule
	omissions map[string][]any
}

func (d *parityDiffer) add(kind, path, replacement string) {
	key := kind + "\x00" + path + "\x00" + replacement
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.rules = append(d.rules, apiparity.CompatRule{Tool: d.tool, Kind: kind, Path: path, Replacement: replacement})
}

func jsonKindOf(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number, float64:
		return "number"
	case bool:
		return "bool"
	default:
		return "null"
	}
}

func (d *parityDiffer) diff(a, b any, path string, inArray bool) {
	ka, kb := jsonKindOf(a), jsonKindOf(b)
	if ka != kb {
		if path == "$" {
			d.add(apiparity.KindChangedEnvelope, path, "")
		} else {
			d.add(apiparity.KindChangedValue, path, "")
		}
		return
	}
	switch ka {
	case "object":
		ma, mb := a.(map[string]any), b.(map[string]any)
		if isIDKeyed(ma) && isIDKeyed(mb) && strings.Join(sortedKeys(ma), "\x00") != strings.Join(sortedKeys(mb), "\x00") {
			// Fixture normalization MUST first replace generated UUID keys with
			// stable entity aliases. UUID sort order cannot pair different worlds.
			// Unaliased ID-keyed maps are a fixture error, never union-merged.
			d.problems = append(d.problems, "unaliased generated-ID object at "+path)
			return
		}
		for _, k := range sortedKeys(ma) {
			child := path + "." + k
			if vb, ok := mb[k]; ok {
				d.diff(ma[k], vb, child, inArray)
				continue
			}
			if k2, ok := renameTarget(k, ma, mb); ok {
				d.add(apiparity.KindRenamedKey, child, path+"."+k2)
				d.diff(ma[k], mb[k2], child, inArray)
				continue
			}
			d.add(apiparity.KindRemovedKey, child, "")
			if d.omissions != nil {
				key := d.tool + " " + child
				d.omissions[key] = append(d.omissions[key], ma[k])
			}
		}
	case "array":
		ea, eb := a.([]any), b.([]any)
		if len(ea) != len(eb) {
			d.add(apiparity.KindChangedValue, path, "")
		}
		for i := 0; i < len(ea) && i < len(eb); i++ {
			d.diff(ea[i], eb[i], path+"[]", true)
		}
	default:
		if d.values && normalizeScalar(a, path) != normalizeScalar(b, path) {
			d.add(apiparity.KindChangedValue, path, "")
		}
	}
}

func canonKey(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }

func renameTarget(k string, ma, mb map[string]any) (string, bool) {
	for _, k2 := range sortedKeys(mb) {
		if _, inA := ma[k2]; !inA && canonKey(k2) == canonKey(k) {
			return k2, true
		}
	}
	return "", false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var parityUUID = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func isIDKeyed(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for k := range m {
		if !parityUUID.MatchString(k) || len(k) != 36 {
			return false
		}
	}
	return true
}

// normalizeScalar preserves remaining scalar values exactly, including UUIDs,
// token-looking strings, and timestamp-looking user data.
func normalizeScalar(v any, path string) string {
	s, ok := v.(string)
	if !ok {
		return fmt.Sprintf("%T:%v", v, v)
	}
	return "string:" + s
}

// mergeRules dedupes rules across fixtures and reports contradictions.
func mergeRules(rules []apiparity.CompatRule) ([]apiparity.CompatRule, []string) {
	byKey := map[string]apiparity.CompatRule{}
	kindsAt := map[string]map[string]bool{}
	var problems []string
	for _, r := range rules {
		key := r.Tool + " " + r.Path + " " + r.Kind
		if prev, ok := byKey[key]; ok {
			if prev.Replacement != r.Replacement {
				problems = append(problems, fmt.Sprintf("%s %s renamed to both %s and %s", r.Tool, r.Path, prev.Replacement, r.Replacement))
			}
			continue
		}
		byKey[key] = r
		at := r.Tool + " " + r.Path
		if kindsAt[at] == nil {
			kindsAt[at] = map[string]bool{}
		}
		kindsAt[at][r.Kind] = true
	}
	for at, kinds := range kindsAt {
		if kinds[apiparity.KindRemovedKey] && kinds[apiparity.KindRenamedKey] {
			problems = append(problems, at+" is both removed and renamed")
		}
	}
	out := make([]apiparity.CompatRule, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Kind < b.Kind
	})
	sort.Strings(problems)
	return out, problems
}
