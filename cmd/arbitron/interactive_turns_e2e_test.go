package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	turnE2EWorkflow = "turn-e2e"
	turnE2EModel    = "deepseek/deepseek-v4-flash"
	turnClientMsg   = "An error occurred processing your request"
)

// turnUpstream is a scriptable OpenAI-compatible streaming endpoint.
// Modes: "ok" streams reply; "block" signals entered and waits for unblock
// (or the request's cancellation) before streaming reply; "switch" names a
// second model mid-stream, which the evidence check rejects.
type turnUpstream struct {
	srv     *httptest.Server
	mu      sync.Mutex
	mode    string
	reply   string
	release chan struct{}
	entered chan struct{}
	calls   atomic.Int64
}

func newTurnUpstream(t *testing.T) *turnUpstream {
	u := &turnUpstream{mode: "ok", reply: "ready", release: make(chan struct{}), entered: make(chan struct{}, 8)}
	u.srv = httptest.NewServer(http.HandlerFunc(u.serve))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *turnUpstream) set(mode, reply string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mode, u.reply = mode, reply
	if mode == "block" {
		u.release = make(chan struct{})
	}
}

func (u *turnUpstream) unblock() {
	u.mu.Lock()
	defer u.mu.Unlock()
	close(u.release)
}

func (u *turnUpstream) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-u.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the turn never reached the upstream")
	}
}

func (u *turnUpstream) serve(w http.ResponseWriter, r *http.Request) {
	u.calls.Add(1)
	var body struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream {
		http.Error(w, "invalid execution inputs", http.StatusBadRequest)
		return
	}
	u.mu.Lock()
	mode, reply, release := u.mode, u.reply, u.release
	u.mu.Unlock()
	frame := func(model, s string) string {
		return fmt.Sprintf("data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", model, s)
	}
	switch mode {
	case "block":
		u.entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
	case "switch":
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, frame(body.Model, "partial ")+frame("deepseek/deepseek-v4.1-flash", "served-by-y")+"data: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, frame(body.Model, reply)+"data: [DONE]\n\n")
}

// writeTurnE2EConfig writes a local-mode config, the interactive workflow and
// its templates; it returns the config path.
func writeTurnE2EConfig(t *testing.T) string {
	t.Helper()
	pinSinkRootEnv(t)
	root := t.TempDir()
	workspace := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspace, 0o700))
	writeWorkflow(t, workspace, turnE2EWorkflow, `{"name":"turn-e2e","nodes":[{"id":"work","type":"interactive_llm","entrypoint":true,"config":{"model_profile":"chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}],"edges":[]}`)
	writePinTemplate(t, workspace, turnE2EWorkflow)
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "users", localDefaultUser.String(), turnE2EWorkflow, "templates", "o.md"), []byte("orchestrate"), 0o600))
	bin := filepath.Join(root, "unconfigured-claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	cfg := "server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: \"" + filepath.Join(root, "arbitron.db") + "\"\n" +
		"workspace:\n  path: \"" + workspace + "\"\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: \"" + filepath.Join(root, "arbitron.log") + "\"\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		"profiles: []\n" +
		"llm:\n  binarypath: " + bin + "\n"
	configPath := filepath.Join(root, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	return configPath
}

type turnE2EStack struct {
	ds         *domainStack
	configPath string
	close      func()
	up         *turnUpstream
	id         uuid.UUID
	base       string
}

func closeOnce(t *testing.T, ds *domainStack) func() {
	var once sync.Once
	c := func() { once.Do(func() { ds.Close(context.Background()) }) }
	t.Cleanup(c)
	return c
}

// bootTurnE2EStack starts the REAL stack, seeds a chat profile on the fake
// upstream, triggers the interactive workflow, waits for it to wait, and
// serves the REAL router built from ds.httpDeps().
func bootTurnE2EStack(t *testing.T) *turnE2EStack {
	t.Helper()
	up := newTurnUpstream(t)
	configPath := writeTurnE2EConfig(t)
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	s := &turnE2EStack{ds: ds, configPath: configPath, close: closeOnce(t, ds), up: up}

	ctx := adminCtxForLocalUser(t, ds)
	crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
	require.NoError(t, err)
	conns := adaptsqlite.NewConnectionRepoWithPolicy(ds.db, crypto, provider.AllowAnyURLPolicy)
	require.NoError(t, conns.Create(ctx, provider.Connection{Name: "turn-api", Provider: "openrouter", BaseURL: up.srv.URL}, "sk-test-SYNTHETIC-0001"))
	_, _, err = ds.profileSvc.Create(ctx, provider.Profile{Alias: "chat", Kind: provider.ProfileKindChat, ConnectionRef: "turn-api", Model: turnE2EModel})
	require.NoError(t, err)

	s.id, _, err = ds.eng.Trigger(ctx, turnE2EWorkflow, nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, e := ds.instanceRepo.Get(ctx, s.id)
		return e == nil && inst.State == instance.StateWaiting
	}, 20*time.Second, 50*time.Millisecond, "the interactive run never reached waiting")

	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)
	s.base = srv.URL
	return s
}

func (s *turnE2EStack) post(t *testing.T, content string) (*http.Response, []byte) {
	t.Helper()
	return turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/interact/messages", fmt.Sprintf(`{"content":%q}`, content))
}

func (s *turnE2EStack) accept(t *testing.T, content string) uuid.UUID {
	t.Helper()
	var turnID uuid.UUID
	require.Eventually(t, func() bool {
		resp, body := s.post(t, content)
		if resp.StatusCode != http.StatusAccepted {
			return false
		}
		var receipt apidto.InteractiveTurnReceipt
		require.NoError(t, json.Unmarshal(body, &receipt))
		turnID = uuid.MustParse(receipt.TurnID)
		return true
	}, 20*time.Second, 50*time.Millisecond, "send was never accepted")
	return turnID
}

func (s *turnE2EStack) turn(t *testing.T, turnID uuid.UUID) (int, []byte) {
	t.Helper()
	resp, body := turnHTTP(t, http.MethodGet, s.base+"/api/v1/instances/"+s.id.String()+"/interact/turns/"+turnID.String(), "")
	return resp.StatusCode, body
}

func (s *turnE2EStack) waitTurn(t *testing.T, turnID uuid.UUID, status string) apidto.InteractiveTurnResult {
	t.Helper()
	var res apidto.InteractiveTurnResult
	require.Eventually(t, func() bool {
		code, body := s.turn(t, turnID)
		if code != http.StatusOK {
			return false
		}
		require.NoError(t, json.Unmarshal(body, &res))
		return res.Status == status
	}, 20*time.Second, 50*time.Millisecond, "turn %s never reached %s", turnID, status)
	return res
}

func turnHTTP(t *testing.T, method, url, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, b
}

func waitBusEvent(t *testing.T, events <-chan engine.Event, match func(engine.Event) bool) engine.Event {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			require.True(t, ok, "event stream closed")
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("expected bus event never arrived")
		}
	}
}

func TestInteractiveTurnsE2E_StrictBody(t *testing.T) {
	s := bootTurnE2EStack(t)
	before := s.up.calls.Load()
	for _, body := range []string{"", `{"content":`, `{"content":"x"} {"content":"y"}`, `{"content":"x"} junk`, `{"content":"x","unknown":true}`, `{"content":12}`} {
		resp, raw := turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/interact/messages", body)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(raw))
	}
	var rows int
	require.NoError(t, s.ds.db.QueryRow("SELECT COUNT(*) FROM interactive_turns WHERE instance_id = ?", s.id.String()).Scan(&rows))
	assert.Zero(t, rows, "rejected HTTP bodies must not persist accepted turns")
	assert.Equal(t, before, s.up.calls.Load(), "rejected HTTP bodies must not execute the provider")
}

func errorBody(t *testing.T, b []byte) adapthttp.ErrorResponse {
	t.Helper()
	var e adapthttp.ErrorResponse
	require.NoError(t, json.Unmarshal(b, &e), string(b))
	return e
}

// --- happy path -------------------------------------------------------------

func TestInteractiveTurnsE2E_AcceptThenCompletedResult(t *testing.T) {
	s := bootTurnE2EStack(t)
	events, unsubscribe := s.ds.bus.Subscribe(s.id)
	defer unsubscribe()
	s.up.set("ok", "assistant says hi")

	resp, body := s.post(t, "hello there")
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var receipt apidto.InteractiveTurnReceipt
	require.NoError(t, json.Unmarshal(body, &receipt))
	assert.True(t, receipt.Accepted)
	assert.Equal(t, s.id.String(), receipt.InstanceID)
	turnID := uuid.MustParse(receipt.TurnID)
	assert.Equal(t, "/api/v1/instances/"+s.id.String()+"/interact/turns/"+turnID.String(), resp.Header.Get("Location"))

	ev := waitBusEvent(t, events, func(e engine.Event) bool {
		d, ok := e.Data.(map[string]any)
		return e.Type == engine.EventTypeInteractiveMessage && ok && d["role"] == "assistant"
	})
	assert.Equal(t, "assistant says hi", ev.Data.(map[string]any)["content"])

	res := s.waitTurn(t, turnID, "completed")
	require.NotNil(t, res.Reply)
	assert.Equal(t, "assistant says hi", *res.Reply)
	assert.Equal(t, "work", res.NodeID)
	assert.False(t, res.SessionCompleted)
	assert.Nil(t, res.Error)
	require.NotNil(t, res.CompletedAt)
	_, err := time.Parse(time.RFC3339, res.CreatedAt)
	require.NoError(t, err)

	code, raw := s.turn(t, turnID)
	require.Equal(t, http.StatusOK, code)
	var keys map[string]any
	require.NoError(t, json.Unmarshal(raw, &keys))
	assert.ElementsMatch(t, []string{"turnId", "instanceId", "nodeId", "status", "reply", "sessionCompleted", "createdAt", "completedAt"}, mapKeys(keys))

	hresp, hbody := turnHTTP(t, http.MethodGet, s.base+"/api/v1/instances/"+s.id.String()+"/interact/history", "")
	require.Equal(t, http.StatusOK, hresp.StatusCode, string(hbody))
	var hist apidto.InteractiveHistory
	require.NoError(t, json.Unmarshal(hbody, &hist))
	assert.Equal(t, "work", hist.NodeID)
	assert.Contains(t, fmt.Sprint(hist.Conversation), "hello there")
	assert.Contains(t, fmt.Sprint(hist.Conversation), "assistant says hi")
}

func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// --- edge: client disconnect ------------------------------------------------

func TestInteractiveTurnsE2E_ClientDisconnectAfter202DoesNotCancel(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("block", "survived the disconnect")

	ctx, cancel := context.WithCancel(context.Background())
	client := &http.Client{Transport: &http.Transport{}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/interact/messages", strings.NewReader(`{"content":"slow one"}`))
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	var receipt apidto.InteractiveTurnReceipt
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&receipt))
	resp.Body.Close()

	s.up.waitEntered(t)
	cancel()
	client.CloseIdleConnections()
	s.up.unblock()

	res := s.waitTurn(t, uuid.MustParse(receipt.TurnID), "completed")
	assert.Equal(t, "survived the disconnect", *res.Reply)
}

// --- error: provider failure ------------------------------------------------

func TestInteractiveTurnsE2E_ProviderFailureStoredPublishedAndReleased(t *testing.T) {
	s := bootTurnE2EStack(t)
	events, unsubscribe := s.ds.bus.Subscribe(s.id)
	defer unsubscribe()
	s.up.set("switch", "")

	resp, body := s.post(t, "this will fail")
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(body))
	var receipt apidto.InteractiveTurnReceipt
	require.NoError(t, json.Unmarshal(body, &receipt))
	turnID := uuid.MustParse(receipt.TurnID)

	res := s.waitTurn(t, turnID, "failed")
	require.NotNil(t, res.Error)
	assert.Equal(t, apidto.TurnError{Code: "UPSTREAM_ERROR", Message: turnClientMsg, Status: http.StatusBadGateway}, *res.Error)
	assert.Nil(t, res.Reply)

	ev := waitBusEvent(t, events, func(e engine.Event) bool { return e.Type == engine.EventTypeInteractiveError })
	assert.Equal(t, map[string]any{"message": turnClientMsg, "code": "UPSTREAM_ERROR", "turnId": turnID.String()}, ev.Data)

	s.up.set("ok", "recovered")
	next := s.accept(t, "try again")
	assert.Equal(t, "recovered", *s.waitTurn(t, next, "completed").Reply)
}

// --- failure: overlap ------------------------------------------------------

func TestInteractiveTurnsE2E_OverlappingSendConflict(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("block", "first reply")
	first := s.accept(t, "first")
	s.up.waitEntered(t)

	resp, body := s.post(t, "second")
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "a turn is already in progress; wait for the current response", Code: "CONFLICT"}, errorBody(t, body))

	s.up.unblock()
	assert.Equal(t, "first reply", *s.waitTurn(t, first, "completed").Reply)
}

// --- failure: refused before Start -----------------------------------------

func TestInteractiveTurnsE2E_RefusedBeforeStartAcceptedAfter(t *testing.T) {
	configPath := writeTurnE2EConfig(t)
	ds, err := initDomainWithModelDependencies(context.Background(), configPath, offlineModelDependencies())
	require.NoError(t, err)
	closeOnce(t, ds)
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)
	id := uuid.NewString()

	resp, body := turnHTTP(t, http.MethodPost, srv.URL+"/api/v1/instances/"+id+"/interact/messages", `{"content":"too early"}`)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, adapthttp.ErrorResponse{Error: "interactive turns are not available until the server has started", Code: "UNAVAILABLE"}, errorBody(t, body))

	require.NoError(t, ds.Start(context.Background()))
	resp, body = turnHTTP(t, http.MethodPost, srv.URL+"/api/v1/instances/"+id+"/interact/messages", `{"content":"after start"}`)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "after Start the service is live and reports the unknown run: %s", body)
}

// --- edge: survives advance, back-to-back turns, missed events --------------

func TestInteractiveTurnsE2E_ResultSurvivesAdvanceBackToBackAndMissedEvents(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("ok", "reply one")
	t1 := s.accept(t, "one")
	s.waitTurn(t, t1, "completed")
	s.up.set("ok", "reply two")
	t2 := s.accept(t, "two")
	s.waitTurn(t, t2, "completed")

	trace, err := s.ds.nodeExecRepo.ListByInstance(adminCtxForLocalUser(t, s.ds), s.id)
	require.NoError(t, err)
	nonce, ok := trace[0].LLMConversation[engine.ConversationKeyNonce].(string)
	require.True(t, ok)
	s.up.set("ok", fmt.Sprintf(`<arbitron:result:%s>{"summary":"done"}</arbitron:result:%s>`, nonce, nonce))
	t3 := s.accept(t, "finish")
	r3 := s.waitTurn(t, t3, "completed")
	assert.True(t, r3.SessionCompleted)
	assert.Equal(t, map[string]any{"summary": "done"}, r3.Output)
	assert.Equal(t, instance.StateCompleted, waitTerminal(t, s.ds, s.id).State, "the node advanced and the run finished")

	for turnID, want := range map[uuid.UUID]string{t1: "reply one", t2: "reply two"} {
		code, body := s.turn(t, turnID)
		require.Equal(t, http.StatusOK, code, string(body))
		var res apidto.InteractiveTurnResult
		require.NoError(t, json.Unmarshal(body, &res))
		assert.Equal(t, "completed", res.Status)
		assert.Equal(t, want, *res.Reply, "no live event was observed; the stored result is authoritative")
		assert.Equal(t, "work", res.NodeID)
	}
}

// --- edge: restart and shutdown --------------------------------------------

func TestInteractiveTurnsE2E_RestartInterruptsPendingAndPrunesOld(t *testing.T) {
	s := bootTurnE2EStack(t)
	ctx := adminCtxForLocalUser(t, s.ds)
	trace, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	newTurn := func(created time.Time) instance.InteractiveTurn {
		turn := instance.InteractiveTurn{ID: uuid.New(), InstanceID: s.id, NodeID: "work", NodeExecutionID: trace[0].ID, Status: instance.TurnPending, CreatedAt: created}
		require.NoError(t, s.ds.turnRepo.Create(ctx, &turn))
		return turn
	}
	pending := newTurn(now)
	old := newTurn(now.Add(-9 * 24 * time.Hour))
	require.NoError(t, s.ds.turnRepo.Fail(ctx, old.ID, "UPSTREAM_ERROR", turnClientMsg, now.Add(-8*24*time.Hour)))
	recent := newTurn(now.Add(-2 * time.Hour))
	kept, at := "kept", now.Add(-time.Hour)
	recent.Status, recent.Reply, recent.CompletedAt = instance.TurnCompleted, &kept, &at
	require.NoError(t, s.ds.turnRepo.Complete(ctx, &recent))
	s.close() // a crash leaves `pending` pending: nothing in this process ran it

	ds2, err := initStartedDomain(context.Background(), s.configPath)
	require.NoError(t, err)
	closeOnce(t, ds2)
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds2.httpDeps()))
	t.Cleanup(srv.Close)
	get := func(turnID uuid.UUID) (int, []byte) {
		resp, body := turnHTTP(t, http.MethodGet, srv.URL+"/api/v1/instances/"+s.id.String()+"/interact/turns/"+turnID.String(), "")
		return resp.StatusCode, body
	}

	code, body := get(pending.ID)
	require.Equal(t, http.StatusOK, code, string(body))
	var res apidto.InteractiveTurnResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, apidto.TurnError{Code: "TURN_INTERRUPTED", Message: turnClientMsg, Status: http.StatusServiceUnavailable}, *res.Error)

	code, body = get(old.ID)
	assert.Equal(t, http.StatusNotFound, code, "finished turns older than 7 days are pruned at Start")
	assert.Equal(t, "NOT_FOUND", errorBody(t, body).Code)

	code, body = get(recent.ID)
	require.Equal(t, http.StatusOK, code)
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, "kept", *res.Reply)
}

func TestInteractiveTurnsE2E_ShutdownRecordsInterruptedTurn(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("block", "never delivered")
	turnID := s.accept(t, "in flight at shutdown")
	s.up.waitEntered(t)

	closed := make(chan struct{})
	go func() { s.close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(60 * time.Second):
		t.Fatal("shutdown hung on a detached turn")
	}

	// Reopen WITHOUT Start: no restart sweep runs, so the stored outcome is the
	// one the shutdown itself recorded.
	ds2, err := initDomainWithModelDependencies(context.Background(), s.configPath, offlineModelDependencies())
	require.NoError(t, err)
	closeOnce(t, ds2)
	got, err := ds2.turnRepo.Get(context.Background(), s.id, turnID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, got.Status)
	assert.Equal(t, "TURN_INTERRUPTED", got.ErrorCode)
}

// --- failure: visibility ----------------------------------------------------

func TestInteractiveTurnsE2E_NonViewerGets404(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("ok", "owner reply")
	turnID := s.accept(t, "owner message")
	s.waitTurn(t, turnID, "completed")

	deps := s.ds.httpDeps()
	deps.Auth = nil
	router := adapthttp.NewRouterFromDeps(deps)
	stranger := identity.Identity{UserID: uuid.New(), Username: "stranger", Role: identity.RoleUser}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), stranger)))
	}))
	t.Cleanup(srv.Close)
	prefix := srv.URL + "/api/v1/instances/" + s.id.String() + "/interact"

	for _, c := range []struct{ method, url, body string }{
		{http.MethodGet, prefix + "/history", ""},
		{http.MethodGet, prefix + "/turns/" + turnID.String(), ""},
		{http.MethodPost, prefix + "/messages", `{"content":"intrude"}`},
	} {
		resp, body := turnHTTP(t, c.method, c.url, c.body)
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, c.url)
		assert.Equal(t, "NOT_FOUND", errorBody(t, body).Code, c.url)
	}
}
