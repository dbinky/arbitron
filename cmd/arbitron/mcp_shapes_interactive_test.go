package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
)

var interactiveShapeTools = []string{
	"interactive_send_message",
	"interactive_get_history",
	"interactive_end_session",
	"interactive_abandon_session",
}

var (
	shapeChatRun     = uuid.MustParse("00000000-0000-0000-0000-0000000006a1")
	shapeChatExec    = uuid.MustParse("00000000-0000-0000-0000-0000000006a2")
	shapeChatDoneRun = uuid.MustParse("00000000-0000-0000-0000-0000000006a3")
	shapeChatMissing = uuid.MustParse("00000000-0000-0000-0000-0000000006a4")
)

// seedWaitingInteractive writes, with fixed identifiers and clocks, a run
// parked in an ordinary interactive_llm session at node "talk" plus its
// session record. End and history need no model call, so the seed is
// identical on independently booted stacks.
func seedWaitingInteractive(t *testing.T, ds *domainStack, id, execID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	node := "talk"
	require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
		ID:           id,
		OwnerID:      localDefaultUser,
		WorkflowName: "shape-chat-seeded",
		WorkflowSnapshot: map[string]any{
			"name": "shape-chat-seeded",
			"nodes": []any{map[string]any{
				"id": "talk", "type": "interactive_llm", "entrypoint": true,
				"config": map[string]any{"model_profile": "default-chat"},
			}},
			"edges": []any{},
		},
		ModelPinsVersion:  instance.ModelPinsVersionSnapshot,
		ModelPins:         map[string]string{"default-chat": interactiveShapeModel},
		State:             instance.StateWaiting,
		Priority:          instance.PriorityNormal,
		Variables:         map[string]any{},
		OriginalVariables: map[string]any{},
		CurrentNodeID:     &node,
		CreatedAt:         at,
		UpdatedAt:         at,
	}))
	require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID:         execID,
		InstanceID: id,
		NodeID:     "talk",
		Attempt:    1,
		Status:     instance.NodeStatusSucceeded,
		Output:     map[string]any{"summary": "seeded"},
		LLMConversation: map[string]any{
			engine.ConversationKeySessionID: "shape-session",
			engine.ConversationKeyNonce:     "shape-nonce",
			engine.ConversationKeyMessages: []any{
				map[string]any{"role": "user", "content": "hello"},
				map[string]any{"role": "assistant", "content": "Hi there!"},
			},
		},
		StartedAt: at,
	}))
}

func init() {
	waiting := func(t *testing.T, ds *domainStack) shapeState {
		seedWaitingInteractive(t, ds, shapeChatRun, shapeChatExec)
		return shapeState{"id": shapeChatRun.String()}
	}
	completed := func(t *testing.T, ds *domainStack) shapeState {
		seedCompletedInstance(t, ds, shapeChatDoneRun, localDefaultUser)
		return shapeState{"id": shapeChatDoneRun.String()}
	}
	missing := func(*testing.T, *domainStack) shapeState {
		return shapeState{"id": shapeChatMissing.String()}
	}
	nonOwner := func(*testing.T, *domainStack) context.Context { return shapeUserCtx() }
	idArgs := func(st shapeState) map[string]any { return map[string]any{"instanceId": st["id"]} }
	sendArgs := func(content string) func(shapeState) map[string]any {
		return func(st shapeState) map[string]any { return map[string]any{"instanceId": st["id"], "content": content} }
	}
	rest := func(method, suffix string, body any) func(shapeState) shapeREST {
		return func(st shapeState) shapeREST {
			return shapeREST{Method: method, Target: "/instances/" + st["id"] + suffix, Body: body}
		}
	}

	registerShapeCases(
		// interactive_get_history
		shapeCase{Tool: "interactive_get_history", Name: "waiting session", Seed: waiting,
			MCPArgs: idArgs, REST: rest(http.MethodGet, "/interact/history", nil)},
		shapeCase{Tool: "interactive_get_history", Name: "missing run", Failure: true, Seed: missing,
			MCPArgs: idArgs, REST: rest(http.MethodGet, "/interact/history", nil)},
		shapeCase{Tool: "interactive_get_history", Name: "run invisible to a non-owner", Failure: true, Seed: waiting, Ctx: nonOwner,
			MCPArgs: idArgs, REST: rest(http.MethodGet, "/interact/history", nil)},

		// interactive_end_session
		shapeCase{Tool: "interactive_end_session", Name: "session with captured output", Mutates: true, Seed: waiting,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interact/end", nil)},
		shapeCase{Tool: "interactive_end_session", Name: "run not waiting", Failure: true, Seed: completed,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interact/end", nil)},
		shapeCase{Tool: "interactive_end_session", Name: "missing run", Failure: true, Seed: missing,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interact/end", nil)},
		shapeCase{Tool: "interactive_end_session", Name: "run invisible to a non-owner", Failure: true, Seed: waiting, Ctx: nonOwner,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interact/end", nil)},

		// interactive_abandon_session (success: runInteractiveAbandonGroupEquality)
		shapeCase{Tool: "interactive_abandon_session", Name: "ordinary interactive session", Failure: true, Seed: waiting,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interactive/abandon", nil)},
		shapeCase{Tool: "interactive_abandon_session", Name: "missing run", Failure: true, Seed: missing,
			MCPArgs: idArgs, REST: rest(http.MethodPost, "/interactive/abandon", nil)},

		// interactive_send_message (success: runInteractiveSendTurnEquality)
		shapeCase{Tool: "interactive_send_message", Name: "run not waiting", Failure: true, Seed: completed,
			MCPArgs: sendArgs("hi"), REST: rest(http.MethodPost, "/interact/messages", map[string]any{"content": "hi"})},
		shapeCase{Tool: "interactive_send_message", Name: "missing run", Failure: true, Seed: missing,
			MCPArgs: sendArgs("hi"), REST: rest(http.MethodPost, "/interact/messages", map[string]any{"content": "hi"})},
		shapeCase{Tool: "interactive_send_message", Name: "empty content", Failure: true, Seed: waiting,
			MCPArgs: sendArgs(""), REST: rest(http.MethodPost, "/interact/messages", map[string]any{"content": ""})},
		shapeCase{Tool: "interactive_send_message", Name: "run invisible to a non-owner", Failure: true, Seed: waiting, Ctx: nonOwner,
			MCPArgs: sendArgs("hi"), REST: rest(http.MethodPost, "/interact/messages", map[string]any{"content": "hi"})},
	)
	registerDedicatedSuccess("interactive_send_message", runInteractiveSendTurnEquality)
	registerDedicatedSuccess("interactive_abandon_session", runInteractiveAbandonGroupEquality)
}

func TestMCPShapes_Interactive(t *testing.T) {
	runShapeGroup(t, interactiveShapeTools...)
}

// --- Fake model upstream (OpenRouter SSE protocol) ---

// shapeChatReply is one scripted model response. Hold, when non-nil, delays the
// response until it is closed (to keep a turn in flight).
type shapeChatReply struct {
	Status int
	Text   string
	Hold   <-chan struct{}
}

// shapeChatUpstream records every streamed chat request (the last user message
// of each) and answers from a script keyed by call number and user content.
type shapeChatUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  int
	users  []string
	script func(n int, user string) shapeChatReply
}

func newShapeChatUpstream(t *testing.T) *shapeChatUpstream {
	t.Helper()
	f := &shapeChatUpstream{script: func(n int, user string) shapeChatReply {
		return shapeChatReply{Text: fmt.Sprintf("reply %d: %s", n, user)}
	}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *shapeChatUpstream) setScript(script func(n int, user string) shapeChatReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.script = script
}

func (f *shapeChatUpstream) sawUser(content string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if strings.Contains(u, content) {
			return true
		}
	}
	return false
}

func (f *shapeChatUpstream) serve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream {
		http.Error(w, "invalid execution inputs", http.StatusBadRequest)
		return
	}
	user := ""
	for _, m := range body.Messages {
		if m.Role == "user" {
			user = fmt.Sprint(m.Content)
		}
	}
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.users = append(f.users, user)
	reply := f.script(n, user)
	f.mu.Unlock()
	if reply.Hold != nil {
		select {
		case <-reply.Hold:
		case <-r.Context().Done():
			return
		}
	}
	if reply.Status != 0 && reply.Status != http.StatusOK {
		http.Error(w, reply.Text, reply.Status)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	half := len(reply.Text) / 2
	for _, part := range []string{reply.Text[:half], reply.Text[half:]} {
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", body.Model, part)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

const (
	interactiveShapeWorkflow = "shape-chat"
	interactiveShapeProfile  = "shape-chat"
	interactiveShapeModel    = "deepseek/deepseek-v4-flash"
)

// bootInteractiveShapeStack boots a started local-mode stack whose
// "shape-chat" workflow is one interactive_llm node on a chat profile routed
// to up (an openrouter connection created with the fixture URL policy, as
// model_pins_interactive_http_midstream_wiring_test.go does).
func bootInteractiveShapeStack(t *testing.T, up *shapeChatUpstream) *domainStack {
	t.Helper()
	pinSinkRootEnv(t)
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	writeWorkflow(t, workspaceDir, interactiveShapeWorkflow, `{"name":"shape-chat","nodes":[{"id":"talk","type":"interactive_llm","entrypoint":true,"config":{"model_profile":"shape-chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}],"edges":[]}`)
	writePinTemplate(t, workspaceDir, interactiveShapeWorkflow)
	require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), interactiveShapeWorkflow, "templates", "o.md"), []byte("orchestrate"), 0o600))
	// Never fall through to a host's subscribed CLI.
	bin := filepath.Join(root, "unconfigured-claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		"llm:\n  binarypath: " + yamlQuote(bin) + "\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })

	ctx := adminCtxForLocalUser(t, ds)
	crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
	require.NoError(t, err)
	require.NoError(t, newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(ds.db, crypto, provider.AllowAnyURLPolicy), ds.runners.refreshInventory).Create(ctx,
		provider.Connection{Name: "shape-upstream", Provider: "openrouter", BaseURL: up.server.URL}, "sk-test-SYNTHETIC-0001"))
	_, _, err = ds.profileSvc.Create(ctx, provider.Profile{Alias: interactiveShapeProfile, Kind: provider.ProfileKindChat, ConnectionRef: "shape-upstream", Model: interactiveShapeModel})
	require.NoError(t, err)
	return ds
}

// startWaitingChat triggers shape-chat and waits until its opening turn has
// run and the session is waiting for the user.
func startWaitingChat(t *testing.T, ds *domainStack) uuid.UUID {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	id, _, err := ds.eng.Trigger(ctx, interactiveShapeWorkflow, nil, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		inst, e := ds.instanceRepo.Get(ctx, id)
		return e == nil && (inst.State.IsTerminal() || inst.State == instance.StateWaiting)
	}, 20*time.Second, 50*time.Millisecond)
	inst, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateWaiting, inst.State, "the opening turn must park the run in its session")
	return id
}

// completionSentinel is the assistant text that completes the session with
// output {"summary":"done"}, using the run's own nonce.
func completionSentinel(t *testing.T, ds *domainStack, id uuid.UUID) string {
	t.Helper()
	exec, err := ds.nodeExecRepo.GetByInstanceAndNode(context.Background(), id, "talk")
	require.NoError(t, err)
	nonce, ok := exec.LLMConversation[engine.ConversationKeyNonce].(string)
	require.True(t, ok)
	require.NotEmpty(t, nonce)
	return fmt.Sprintf(`<arbitron:result:%s>{"summary":"done"}</arbitron:result:%s>`, nonce, nonce)
}

func turnGET(id uuid.UUID, turnID string) shapeREST {
	return shapeREST{Method: http.MethodGet, Target: "/instances/" + id.String() + "/interact/turns/" + turnID}
}

// runInteractiveSendTurnEquality is interactive_send_message's success
// equality: each MCP send result equals the canonical REST turn result read
// for its own turnId on the same stack — for back-to-back turns, for a
// session-completing turn, and again after the run has advanced past the node.
func runInteractiveSendTurnEquality(t *testing.T) {
	up := newShapeChatUpstream(t)
	ds := bootInteractiveShapeStack(t, up)
	id := startWaitingChat(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	srv := newMCPServer(ds)
	router := shapeRouter(ds)
	send := func(content string) map[string]any {
		v, ok := mcpValue(t, srv, ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": content}).(map[string]any)
		require.True(t, ok, "the send result is a JSON object")
		return v
	}

	first := send("one")
	second := send("two")
	assert.NotEqual(t, first["turnId"], second["turnId"])
	assert.Contains(t, first["reply"], "one", "the first turn keeps its own reply")
	assert.Contains(t, second["reply"], "two", "the immediately following turn has its own reply")

	sentinel := completionSentinel(t, ds, id)
	up.setScript(func(int, string) shapeChatReply { return shapeChatReply{Text: sentinel} })
	done := send("finish")
	assert.Equal(t, true, done["sessionCompleted"])
	assert.Equal(t, map[string]any{"summary": "done"}, done["output"])
	require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, id).State, "the completion advanced the node and finished the run")

	for _, got := range []map[string]any{first, second, done} {
		assert.Equal(t, "completed", got["status"])
		assert.NotContains(t, got, "accepted", "MCP returns the completed turn, never the 202 receipt")
		turnID, ok := got["turnId"].(string)
		require.True(t, ok)
		requireSameJSON(t, restValue(t, router, ctx, turnGET(id, turnID)), got, "turn %s", turnID)
	}
}

// runInteractiveAbandonGroupEquality is interactive_abandon_session's success
// equality: a real open conflict-resolution session on each of two identically
// configured stacks, abandoned through REST on one and MCP on the other. Run
// ids are generated per stack, so only /instanceId is masked, after asserting
// each side names its own run.
func runInteractiveAbandonGroupEquality(t *testing.T) {
	restStack, _ := bootFilesStack(t, map[string]string{"grp-files-conflict": filesConflictManifest})
	mcpStack, _ := bootFilesStack(t, map[string]string{"grp-files-conflict": filesConflictManifest})
	restParent := triggerGroupWorkflow(t, restStack, "grp-files-conflict")
	mcpParent := triggerGroupWorkflow(t, mcpStack, "grp-files-conflict")
	waitForOpenResolution(t, restStack, restParent)
	waitForOpenResolution(t, mcpStack, mcpParent)

	restV := restValue(t, shapeRouter(restStack), adminCtxForLocalUser(t, restStack),
		shapeREST{Method: http.MethodPost, Target: "/instances/" + restParent.String() + "/interactive/abandon"})
	mcpV := mcpValue(t, newMCPServer(mcpStack), adminCtxForLocalUser(t, mcpStack),
		"interactive_abandon_session", map[string]any{"instanceId": mcpParent.String()})
	assert.Equal(t, restParent.String(), restV.(map[string]any)["instanceId"])
	assert.Equal(t, mcpParent.String(), mcpV.(map[string]any)["instanceId"])
	requireSameJSON(t, maskVolatile(t, restV, "/instanceId"), maskVolatile(t, mcpV, "/instanceId"))

	for _, side := range []struct {
		ds     *domainStack
		parent uuid.UUID
	}{{restStack, restParent}, {mcpStack, mcpParent}} {
		require.Equal(t, instance.StateCompleted, waitForTerminalState(t, side.ds, side.parent))
		assert.Equal(t, "failure", branchVariable(t, side.ds, side.parent), "abandon rolls back and routes failure on both surfaces")
	}
}
