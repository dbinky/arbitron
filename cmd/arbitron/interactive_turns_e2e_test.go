package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	return bootTurnE2EWorkflow(t, "")
}

func bootTurnE2EWorkflow(t *testing.T, manifest string) *turnE2EStack {
	t.Helper()
	up := newTurnUpstream(t)
	configPath := writeTurnE2EConfig(t)
	if manifest != "" {
		writeWorkflow(t, filepath.Join(filepath.Dir(configPath), "workspaces"), turnE2EWorkflow, manifest)
	}
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	s := &turnE2EStack{ds: ds, configPath: configPath, close: closeOnce(t, ds), up: up}

	ctx := adminCtxForLocalUser(t, ds)
	crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
	require.NoError(t, err)
	conns := newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(ds.db, crypto, provider.AllowAnyURLPolicy), ds.runners.refreshInventory)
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

// receiptOutage preserves real SQLite Create/Get/recovery and fails only the
// selected outcome writes. Counters are read after joining the detached turn.
type receiptOutage struct {
	instance.InteractiveTurnRepository
	failToo   bool
	completes atomic.Int64
	fails     atomic.Int64
	completed atomic.Pointer[instance.InteractiveTurn]
}

func (r *receiptOutage) Complete(ctx context.Context, turn *instance.InteractiveTurn) error {
	// Validate the attempted write against the real accepted row, rather than
	// allowing a fault injector to conceal a missing correlation argument.
	if _, err := r.InteractiveTurnRepository.Get(ctx, turn.InstanceID, turn.ID); err != nil {
		return err
	}
	copy := *turn
	r.completed.Store(&copy)
	r.completes.Add(1)
	return errors.New("synthetic receipt outage")
}
func (r *receiptOutage) Fail(ctx context.Context, id uuid.UUID, code, message string, at time.Time) error {
	r.fails.Add(1)
	if r.failToo {
		return errors.New("synthetic failure receipt outage")
	}
	return r.InteractiveTurnRepository.Fail(ctx, id, code, message, at)
}

func installReceiptOutage(t *testing.T, ds *domainStack, failToo bool) *receiptOutage {
	t.Helper()
	r := &receiptOutage{InteractiveTurnRepository: ds.turnRepo, failToo: failToo}
	ds.conversationHandler.(interface {
		SetTurnStore(instance.InteractiveTurnRepository)
	}).SetTurnStore(r)
	return r
}

func assertReceiptAttempt(t *testing.T, r *receiptOutage, instanceID, turnID uuid.UUID, summary string) {
	t.Helper()
	got := r.completed.Load()
	require.NotNil(t, got, "the outage must occur at a real correlated completion write")
	assert.Equal(t, instanceID, got.InstanceID)
	assert.Equal(t, turnID, got.ID)
	assert.Equal(t, instance.TurnCompleted, got.Status)
	assert.True(t, got.SessionCompleted)
	assert.Equal(t, map[string]any{"summary": summary}, got.Output)
	require.NotNil(t, got.Reply)
	assert.Contains(t, *got.Reply, "<arbitron:result:")
	assert.NotNil(t, got.CompletedAt)
}

func joinReceiptTurn(t *testing.T, ds *domainStack) {
	t.Helper()
	require.True(t, ds.conversationHandler.(interface{ WaitDetachedTurns(time.Duration) bool }).WaitDetachedTurns(10*time.Second))
}

func assertNoReceiptSuccess(t *testing.T, events <-chan engine.Event, failureStored bool) {
	t.Helper()
	var failures int
	for {
		select {
		case ev, ok := <-events:
			require.True(t, ok, "receipt assertions require a live bus subscription")
			assert.NotEqual(t, engine.EventTypeInteractiveEnded, ev.Type, "unstored completion must not be announced")
			if ev.Type == engine.EventTypeInteractiveError {
				failures++
			}
		default:
			if failureStored {
				assert.Equal(t, 1, failures)
			} else {
				assert.Zero(t, failures, "unstored failure must not be announced")
			}
			return
		}
	}
}

const turnDownstreamManifest = `{"name":"turn-e2e","nodes":[
 {"id":"work","type":"interactive_llm","entrypoint":true,"config":{"model_profile":"chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}},
 {"id":"sink","type":"transform","config":{"operations":[{"operation":"set","variable":"observed","value":"{{work.summary}}"}]}}
 ],"edges":[{"source":"work","target":"sink"}]}`

func completeReceiptSession(t *testing.T, s *turnE2EStack) uuid.UUID {
	t.Helper()
	rows, err := s.ds.nodeExecRepo.ListByInstance(adminCtxForLocalUser(t, s.ds), s.id)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	nonce, ok := rows[0].LLMConversation[engine.ConversationKeyNonce].(string)
	require.True(t, ok)
	s.up.set("ok", fmt.Sprintf(`<arbitron:result:%s>{"summary":"real downstream input"}</arbitron:result:%s>`, nonce, nonce))
	return s.accept(t, "complete this session")
}

func assertReceiptDownstream(t *testing.T, ds *domainStack, id uuid.UUID) {
	t.Helper()
	final := waitTerminal(t, ds, id)
	require.Equal(t, instance.StateCompleted, final.State)
	assert.Equal(t, "real downstream input", final.Variables["observed"], "SINK: real downstream transform consumed the completed output")
	rows, err := ds.nodeExecRepo.ListByInstance(adminCtxForLocalUser(t, ds), id)
	require.NoError(t, err)
	counts := map[string]int{}
	var sessions int
	for _, row := range rows {
		counts[row.NodeID]++
		if row.NodeID == "work" && row.LLMConversation != nil {
			sessions++
		}
	}
	// One initialized session row plus the walker's completed-output fast-path
	// trace on resume; the latter must not invoke the provider again.
	assert.Equal(t, map[string]int{"work": 2, "sink": 1}, counts)
	assert.Equal(t, 1, sessions, "the completed session must not initialize twice")
	// The walker makes the terminal state visible (SetCompleted) before it
	// drops the run's cached pins: the release runs later in the same
	// completion step, via OnChildTerminal. waitTerminal above can therefore
	// observe `completed` while the walker still holds the pins, so an
	// instantaneous check races the walker; wait for the release to land,
	// then assert it.
	require.Eventually(t, func() bool { return !ds.pinLookup.Cached(id) }, 10*time.Second, 5*time.Millisecond, "completed run releases real cached pins")
}

func TestInteractiveTurnsE2E_CompletionReceiptFailureStillRunsDownstream(t *testing.T) {
	s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
	r := installReceiptOutage(t, s.ds, false)
	events, unsubscribe := s.ds.bus.Subscribe(s.id)
	defer unsubscribe()
	before := s.up.calls.Load()
	id := completeReceiptSession(t, s)
	joinReceiptTurn(t, s.ds)
	assertReceiptDownstream(t, s.ds, s.id)
	assertReceiptAttempt(t, r, s.id, id, "real downstream input")
	got, err := s.ds.turnRepo.Get(context.Background(), s.id, id)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, got.Status, "failure is stored without restart recovery")
	assert.Equal(t, "INTERNAL_ERROR", got.ErrorCode)
	assert.Equal(t, int64(1), r.completes.Load())
	assert.Equal(t, int64(1), r.fails.Load())
	assert.Equal(t, before+1, s.up.calls.Load(), "the completed session was not retried")
	assertNoReceiptSuccess(t, events, true)
}

func TestInteractiveTurnsE2E_CompletionReceiptFailureReleasesGuardAtNextSession(t *testing.T) {
	manifest := strings.Replace(turnDownstreamManifest, `{"id":"sink"`, `{"id":"next","type":"interactive_llm","config":{"model_profile":"chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}, {"id":"sink"`, 1)
	manifest = strings.Replace(manifest, `{"source":"work","target":"sink"}`, `{"source":"work","target":"next"},{"source":"next","target":"sink"}`, 1)
	s := bootTurnE2EWorkflow(t, manifest)
	r := installReceiptOutage(t, s.ds, false)
	before := s.up.calls.Load()
	first := completeReceiptSession(t, s)
	s.waitTurn(t, first, "failed")
	assertReceiptAttempt(t, r, s.id, first, "real downstream input")
	require.Eventually(t, func() bool {
		i, err := s.ds.instanceRepo.Get(context.Background(), s.id)
		return err == nil && i.State == instance.StateWaiting && i.CurrentNodeID != nil && *i.CurrentNodeID == "next"
	}, 20*time.Second, 50*time.Millisecond)
	// Unlike WaitDetachedTurns (which closes admission), a second real send
	// proves the first turn's guard was released while the server stays live.
	s.ds.conversationHandler.(interface {
		SetTurnStore(instance.InteractiveTurnRepository)
	}).SetTurnStore(s.ds.turnRepo)
	s.up.set("ok", "second session reply")
	next := s.accept(t, "continue the next session")
	res := s.waitTurn(t, next, "completed")
	require.NotNil(t, res.Reply)
	assert.Equal(t, "second session reply", *res.Reply)
	require.Eventually(t, func() bool {
		_, err := s.ds.conversationHandler.EndSession(adminCtxForLocalUser(t, s.ds), s.id)
		if errors.Is(err, instance.ErrInteractiveTurnInProgress) {
			return false
		}
		require.NoError(t, err)
		return true
	}, 20*time.Second, 50*time.Millisecond)
	final := waitTerminal(t, s.ds, s.id)
	assert.Equal(t, instance.StateCompleted, final.State)
	assert.Equal(t, "real downstream input", final.Variables["observed"])
	assert.Equal(t, int64(1), r.completes.Load())
	assert.Equal(t, int64(1), r.fails.Load())
	assert.Equal(t, before+3, s.up.calls.Load(), "one accepted completion, one next-session initialization, one next send")
}

func TestInteractiveTurnsE2E_ReceiptOutageRestartDoesNotRepeatCompletedSession(t *testing.T) {
	s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
	// Freeze dispatch before the accepted completion: this models process loss
	// after the durable queued transition but before its capacity wake runs.
	s.ds.queueMgr.Stop()
	r := installReceiptOutage(t, s.ds, true)
	events, unsubscribe := s.ds.bus.Subscribe(s.id)
	defer unsubscribe()
	before := s.up.calls.Load()
	id := completeReceiptSession(t, s)
	joinReceiptTurn(t, s.ds)
	assertReceiptAttempt(t, r, s.id, id, "real downstream input")
	pending, err := s.ds.turnRepo.Get(context.Background(), s.id, id)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, pending.Status)
	inst, err := s.ds.instanceRepo.Get(context.Background(), s.id)
	require.NoError(t, err)
	require.Equal(t, instance.StateQueued, inst.State)
	assert.Equal(t, "real downstream input", inst.Variables["work"].(map[string]any)["summary"])
	assert.False(t, s.ds.pinLookup.Cached(s.id), "session releases pins even while queued")
	assert.Equal(t, int64(1), r.completes.Load())
	assert.Equal(t, int64(1), r.fails.Load())
	assertNoReceiptSuccess(t, events, false)
	s.close()

	ds2, err := initStartedDomain(context.Background(), s.configPath)
	require.NoError(t, err)
	closeOnce(t, ds2)
	assertReceiptDownstream(t, ds2, s.id)
	got, err := ds2.turnRepo.Get(context.Background(), s.id, id)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, got.Status)
	assert.Equal(t, "TURN_INTERRUPTED", got.ErrorCode)
	assert.Equal(t, before+1, s.up.calls.Load(), "startup must run the downstream, not the completed session/provider")
}

func TestInteractiveTurnsE2E_GroupReceiptFailureStillResumesParent(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) { testGroupReceiptOutage(t, restart) })
	}
}

func testGroupReceiptOutage(t *testing.T, restart bool) {
	t.Helper()
	ds, paths := bootFilesStack(t, map[string]string{"grp-files-conflict": filesConflictManifest})
	parentID := triggerGroupWorkflow(t, ds, "grp-files-conflict")
	run := waitForOpenResolution(t, ds, parentID)
	resolveConflictInStaging(t, run, "resolved\n")
	rows := groupSessionRows(t, ds, parentID)
	require.Len(t, rows, 1)
	nonce, ok := rows[0].LLMConversation[engine.ConversationKeyNonce].(string)
	require.True(t, ok)
	response := fmt.Sprintf(`<arbitron:result:%s>{"summary":"resolved"}</arbitron:result:%s>`, nonce, nonce)
	assistant, err := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": response}}}})
	require.NoError(t, err)
	result, err := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": response, "session_id": "fake-resolver", "modelUsage": map[string]any{"claude-sonnet-4-5": map[string]any{}}})
	require.NoError(t, err)
	// The real agent adapter resumes the actual persisted resolution session.
	// An append-only external counter survives workspace cleanup and restart.
	counter := filepath.Join(paths.root, "accepted-agent-calls")
	// Only an execution (--print) counts: the remote-runners boot also probes
	// the harness (--version, auth status), which must not read as a turn.
	script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\ncase \" $* \" in *' --print '*) printf 'call\\n' >> '%s' ;; esac\nprintf '%%s\\n' '%s' '%s'\n", counter, assistant, result)
	require.NoError(t, os.WriteFile(filepath.Join(paths.root, "fake-claude"), []byte(script), 0o700))
	if restart {
		ds.queueMgr.Stop()
	}
	r := installReceiptOutage(t, ds, true)
	events, unsubscribe := ds.bus.Subscribe(parentID)
	defer unsubscribe()
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	defer srv.Close()
	resp, raw := turnHTTP(t, http.MethodPost, srv.URL+"/api/v1/instances/"+parentID.String()+"/interact/messages", `{"content":"finish the staged resolution"}`)
	require.Equal(t, 202, resp.StatusCode, string(raw))
	var receipt apidto.InteractiveTurnReceipt
	require.NoError(t, json.Unmarshal(raw, &receipt))
	joinReceiptTurn(t, ds)
	assertReceiptAttempt(t, r, parentID, uuid.MustParse(receipt.TurnID), "resolved")
	assertNoReceiptSuccess(t, events, false)
	if restart {
		// Durable attempt/session closure must survive receipt storage failure.
		before := groupRunOf(t, ds, parentID, "group-1")
		require.Len(t, before.Gather.Attempts, 1)
		require.NotNil(t, before.Gather.Attempts[0].EndedAt)
		sessions := groupSessionRows(t, ds, parentID)
		require.Len(t, sessions, 1)
		require.False(t, engine.IsOpenGroupResolutionSession(sessions[0].LLMConversation))
		inst, err := ds.instanceRepo.Get(context.Background(), parentID)
		require.NoError(t, err)
		require.Equal(t, instance.StateQueued, inst.State, "parent wake is durable before restart")
		unsubscribe()
		ds.Close(context.Background())
		ds, err = initStartedDomain(context.Background(), paths.configPath)
		require.NoError(t, err)
		closeOnce(t, ds)
	}
	require.Equal(t, instance.StateCompleted, waitForTerminalState(t, ds, parentID))
	assert.Equal(t, "success", branchVariable(t, ds, parentID))
	assert.Equal(t, "resolved", checkOutput(t, ds, parentID, "check-ok")["shared"], "SINK: parent's downstream reads resolved files")
	assert.Equal(t, "alpha", checkOutput(t, ds, parentID, "check-ok")["a"])
	final := groupRunOf(t, ds, parentID, "group-1")
	require.Len(t, final.Gather.Attempts, 1)
	assert.NotNil(t, final.Gather.Attempts[0].EndedAt)
	assert.Equal(t, "resolved", final.Gather.Attempts[0].Outcome)
	rows = groupSessionRows(t, ds, parentID)
	require.Len(t, rows, 1)
	assert.False(t, engine.IsOpenGroupResolutionSession(rows[0].LLMConversation))
	got, err := ds.turnRepo.Get(context.Background(), parentID, uuid.MustParse(receipt.TurnID))
	require.NoError(t, err)
	if restart {
		assert.Equal(t, instance.TurnFailed, got.Status)
		assert.Equal(t, "TURN_INTERRUPTED", got.ErrorCode)
	} else {
		assert.Equal(t, instance.TurnPending, got.Status)
	}
	assert.Equal(t, int64(1), r.completes.Load())
	assert.Equal(t, int64(1), r.fails.Load())
	calls, err := os.ReadFile(counter)
	require.NoError(t, err)
	assert.Equal(t, "call\n", string(calls), "exactly one accepted agent execution")
	// Same ordering as assertReceiptDownstream: the terminal state becomes
	// visible before the walker's pin release, so wait for the release.
	require.Eventually(t, func() bool { return !ds.pinLookup.Cached(parentID) }, 10*time.Second, 5*time.Millisecond, "completed parent run releases its cached pins")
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

// G-9: a second stack on the same database must not fail the live stack's
// accepted turn. Stack A holds an accepted turn in flight; stack B boots the
// same database through the real composition root and is refused with
// ErrDatabaseInUse before it opens anything, so its turn recovery never runs
// and A's own result is stored as completed. Restart recovery of truly
// orphaned turns is TestInteractiveTurnsE2E_RestartInterruptsPendingAndPrunesOld.
func TestInteractiveTurnsE2E_SecondStackRefusedBeforeRecoveryKeepsLiveTurn(t *testing.T) {
	s := bootTurnE2EStack(t)
	s.up.set("block", "owner's reply")
	turnID := s.accept(t, "held on stack A")
	s.up.waitEntered(t)

	ds2, err := initStartedDomain(context.Background(), s.configPath)
	if ds2 != nil {
		closeOnce(t, ds2)
	}
	require.Error(t, err, "a second stack on a live database must be refused")
	require.True(t, errors.Is(err, adaptsqlite.ErrDatabaseInUse), "refusal must be ErrDatabaseInUse, got %v", err)

	code, body := s.turn(t, turnID)
	require.Equal(t, http.StatusOK, code, string(body))
	var res apidto.InteractiveTurnResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, "pending", res.Status, "the refused stack must not have run turn recovery")

	s.up.unblock()
	res = s.waitTurn(t, turnID, "completed")
	assert.Equal(t, "owner's reply", *res.Reply)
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
