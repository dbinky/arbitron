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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
)

const arbChatModel = "deepseek/deepseek-v4-flash"

// newArbChatUpstream fakes an OpenAI-compatible (openrouter) streaming chat
// endpoint; answer(call) picks the HTTP status and reply text per request
// (call 1 is the interactive node's opening turn).
func newArbChatUpstream(t *testing.T, answer func(call int) (int, string)) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream {
			http.Error(w, "streaming chat request expected", http.StatusBadRequest)
			return
		}
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		status, text := answer(n)
		if status != http.StatusOK {
			http.Error(w, `{"error":{"message":"synthetic upstream failure"}}`, status)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", arbChatModel, text)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// bootArbInteractiveStack boots the real composition root with an
// interactive_llm workflow whose chat profile points at upstreamURL, STARTS it
// (the lifetime context reaches the turn service), serves the real router and
// returns a run waiting in its interactive step.
func bootArbInteractiveStack(t *testing.T, upstreamURL string) (*domainStack, *httptest.Server, uuid.UUID) {
	t.Helper()
	ds, _ := bootSinkRootWithClose(t, "", func(workspace string) {
		writeWorkflow(t, workspace, "arb-chat", `{"name":"arb-chat","nodes":[{"id":"talk","type":"interactive_llm","entrypoint":true,"config":{"model_profile":"chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}],"edges":[]}`)
		writePinTemplate(t, workspace, "arb-chat")
		require.NoError(t, os.WriteFile(filepath.Join(workspace, "users", localDefaultUser.String(), "arb-chat", "templates", "o.md"), []byte("orchestrate"), 0o600))
	})
	ctx := adminCtxForLocalUser(t, ds)
	crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
	require.NoError(t, err)
	conns := newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(ds.db, crypto, provider.AllowAnyURLPolicy), ds.runners.refreshInventory)
	require.NoError(t, conns.Create(ctx, provider.Connection{Name: "arb-chat-api", Provider: "openrouter", BaseURL: upstreamURL}, "sk-test-SYNTHETIC-0001"))
	_, _, err = ds.profileSvc.Create(ctx, provider.Profile{Alias: "chat", Kind: provider.ProfileKindChat, ConnectionRef: "arb-chat-api", Model: arbChatModel})
	require.NoError(t, err)
	require.NoError(t, ds.Start(context.Background()))
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)

	id, _, err := ds.eng.Trigger(ctx, "arb-chat", nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		saved, e := ds.instanceRepo.Get(ctx, id)
		return e == nil && saved.State == instance.StateWaiting
	}, 20*time.Second, 50*time.Millisecond, "the run must reach its interactive wait")
	return ds, srv, id
}

func arbGetTurn(t *testing.T, srv *httptest.Server, id uuid.UUID, turnID string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/v1/instances/" + id.String() + "/interact/turns/" + turnID)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

func TestArbInteractiveSendE2E_PrintsTheAcceptedTurnsReply(t *testing.T) {
	up := newArbChatUpstream(t, func(call int) (int, string) {
		return http.StatusOK, fmt.Sprintf("assistant-reply-%d", call)
	})
	ds, srv, id := bootArbInteractiveStack(t, up.URL)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "my answer", "--timeout", "60s")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	var got apidto.InteractiveTurnResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), "stdout is one JSON value: %q", stdout)
	assert.Equal(t, "completed", got.Status)
	assert.Equal(t, id.String(), got.InstanceID)
	require.NotEmpty(t, got.TurnID)
	require.NotNil(t, got.Reply)
	assert.Contains(t, *got.Reply, "assistant-reply-2", "the reply to THIS message came from the upstream")

	status, stored := arbGetTurn(t, srv, id, got.TurnID)
	require.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, string(stored), stdout, "stdout is exactly the stored turn for the receipt's turnId")
	trace, err := ds.nodeExecRepo.ListByInstance(context.Background(), id)
	require.NoError(t, err)
	require.NotEmpty(t, trace)
	assert.Contains(t, fmt.Sprint(trace[0].LLMConversation), "my answer", "the message reached the real conversation")
}

func TestArbInteractiveSendE2E_NoWaitReturnsTheReceipt(t *testing.T) {
	up := newArbChatUpstream(t, func(call int) (int, string) { return http.StatusOK, fmt.Sprintf("reply-%d", call) })
	_, srv, id := bootArbInteractiveStack(t, up.URL)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "quick", "--no-wait")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	var receipt apidto.InteractiveTurnReceipt
	require.NoError(t, json.Unmarshal([]byte(stdout), &receipt))
	assert.True(t, receipt.Accepted)
	assert.Equal(t, id.String(), receipt.InstanceID)
	require.NotEmpty(t, receipt.TurnID)
	require.Eventually(t, func() bool { // let the detached turn finish before teardown
		status, body := arbGetTurn(t, srv, id, receipt.TurnID)
		var r apidto.InteractiveTurnResult
		return status == http.StatusOK && json.Unmarshal(body, &r) == nil && r.Status != "pending"
	}, 30*time.Second, 100*time.Millisecond)
}

func TestArbInteractiveSendE2E_OverlappingSendExits5(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	up := newArbChatUpstream(t, func(call int) (int, string) {
		if call == 2 {
			entered <- struct{}{}
			<-release
		}
		return http.StatusOK, fmt.Sprintf("reply-%d", call)
	})
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	_, srv, id := bootArbInteractiveStack(t, up.URL)

	type result struct {
		stdout, stderr string
		code           int
	}
	first := make(chan result, 1)
	go func() {
		o, e, c := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "first", "--timeout", "60s")
		first <- result{o, e, c}
	}()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the first turn never reached the upstream")
	}

	_, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "second", "--no-wait")
	require.Equal(t, 5, code, "an overlapping send is a conflict; stderr: %s", stderr)
	assert.Equal(t, "CONFLICT", arbStderrCode(t, stderr))

	once.Do(func() { close(release) })
	select {
	case r := <-first:
		require.Equal(t, 0, r.code, "stderr: %s", r.stderr)
		assert.Contains(t, r.stdout, "reply-2")
	case <-time.After(60 * time.Second):
		t.Fatal("the first send did not finish")
	}
}

func TestArbInteractiveSendE2E_UpstreamFailureAfterAcceptanceExits6(t *testing.T) {
	up := newArbChatUpstream(t, func(call int) (int, string) {
		if call == 1 {
			return http.StatusOK, "opening question"
		}
		return http.StatusInternalServerError, ""
	})
	_, srv, id := bootArbInteractiveStack(t, up.URL)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "my answer", "--timeout", "90s")

	require.Equal(t, 6, code, "a recorded provider failure after acceptance is a server failure; stderr: %s", stderr)
	assert.Empty(t, stdout)
	var env struct {
		Error struct {
			Status int `json:"status"`
		} `json:"error"`
	}
	lines := bytes.Split(bytes.TrimSpace([]byte(stderr)), []byte("\n"))
	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &env))
	assert.GreaterOrEqual(t, env.Error.Status, 500)
}

func TestArbInteractiveSendE2E_UnknownInstanceExits3(t *testing.T) {
	_, srv := bootWatchStack(t, nil)

	_, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", uuid.New().String(), "hello")

	require.Equal(t, 3, code, "stderr: %s", stderr)
	assert.Equal(t, "NOT_FOUND", arbStderrCode(t, stderr))
}

func TestArbInteractiveSendE2E_FinishedRunRefusesWithExit5(t *testing.T) {
	ds, srv := bootWatchStack(t, nil)
	id := ssSeed(t, ds, nil, instance.StateCompleted)

	_, stderr, code := runArb(t, srv.URL, "", nil, "interactive", "send", id.String(), "hello")

	require.Equal(t, 5, code, "a run that is not in an interactive wait refuses the message; stderr: %s", stderr)
}
