package main

import (
	"bufio"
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

	"github.com/arbitron/arbitron/adapter/claudecli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	settingsdomain "github.com/arbitron/arbitron/domain/settings"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const startupCatalogFixture = `{"anthropic":{"id":"anthropic","models":{
 "claude-sonnet-4-5":{"id":"claude-sonnet-4-5","release_date":"2025-09-29"},
 "claude-sonnet-4-6":{"id":"claude-sonnet-4-6","release_date":"2026-02-17"}}}}`

type startupRunCall struct {
	Bin  string
	Args []string
}

type startupCountedRunner struct {
	mu        sync.Mutex
	calls     []startupRunCall
	versCalls int
	authCalls int
	holdPath  string
	release   chan struct{}
	releaseOn sync.Once
	entered   chan startupRunCall
}

func newStartupCountedRunner(holdSubstring string) *startupCountedRunner {
	return &startupCountedRunner{holdPath: holdSubstring, release: make(chan struct{}), entered: make(chan startupRunCall, 64)}
}

func (r *startupCountedRunner) Release() { r.releaseOn.Do(func() { close(r.release) }) }

func (r *startupCountedRunner) Run(ctx context.Context, spec claudecli.RunSpec) (<-chan string, func() error, error) {
	call := startupRunCall{Bin: spec.Bin, Args: append([]string(nil), spec.Args...)}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	isVersion := len(spec.Args) == 1 && spec.Args[0] == "--version"
	isAuth := (len(spec.Args) == 2 && spec.Args[0] == "auth" && spec.Args[1] == "status") ||
		(len(spec.Args) == 2 && spec.Args[0] == "login" && spec.Args[1] == "status")
	if isVersion {
		r.versCalls++
	}
	if isAuth {
		r.authCalls++
	}
	hold := isVersion && r.holdPath != "" && strings.Contains(spec.Bin, r.holdPath)
	r.mu.Unlock()
	select {
	case r.entered <- call:
	default:
	}
	if hold {
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	var lines []string
	switch {
	case isVersion:
		if strings.Contains(strings.ToLower(spec.Bin), "codex") {
			lines = []string{"codex-cli 0.163.0"}
		} else {
			lines = []string{"2.1.330 (Claude Code)"}
		}
	case len(spec.Args) == 2 && spec.Args[0] == "auth":
		lines = []string{`{"loggedIn":true}`}
	case len(spec.Args) == 2 && spec.Args[0] == "login":
		lines = []string{"Logged in using ChatGPT"}
	default:
		model := ""
		for i, a := range spec.Args {
			if a == "--model" && i+1 < len(spec.Args) {
				model = spec.Args[i+1]
			}
		}
		if model == "" {
			model = "claude-sonnet-4-6"
		}
		lines = []string{fmt.Sprintf(`{"type":"result","is_error":false,"result":"ok","session_id":"s","modelUsage":{%q:{}}}`, model)}
	}
	ch := make(chan string, len(lines))
	for _, l := range lines {
		ch <- l
	}
	close(ch)
	return ch, func() error { return nil }, nil
}

func (r *startupCountedRunner) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *startupCountedRunner) counts() (versions, auth int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.versCalls, r.authCalls
}

func (r *startupCountedRunner) codexCounts() (vers, login int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if !strings.Contains(strings.ToLower(c.Bin), "codex") {
			continue
		}
		if len(c.Args) == 1 && c.Args[0] == "--version" {
			vers++
		}
		if len(c.Args) == 2 && c.Args[0] == "login" && c.Args[1] == "status" {
			login++
		}
	}
	return vers, login
}

func (r *startupCountedRunner) modelProbeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		if len(c.Args) > 0 && c.Args[0] == "--version" {
			continue
		}
		if len(c.Args) == 2 && (c.Args[0] == "auth" || c.Args[0] == "login") {
			continue
		}
		n++
	}
	return n
}

type startupFixture struct {
	root        string
	configPath  string
	workspace   string
	dbPath      string
	claudeBin   string
	isolatedBin string
	sentinelLog string
}

func newStartupFixture(t *testing.T, probeInterval int) *startupFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	ws := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0o700))
	fakeDir := filepath.Join(root, "fake")
	require.NoError(t, os.MkdirAll(fakeDir, 0o700))
	claudeBin := filepath.Join(fakeDir, "claude")
	require.NoError(t, os.WriteFile(claudeBin, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	isolated := filepath.Join(root, "bin")
	require.NoError(t, os.MkdirAll(isolated, 0o700))
	sentinelLog := filepath.Join(root, "sentinel.log")
	codex := filepath.Join(isolated, "codex")
	script := "#!/bin/sh\necho \"$*\" >> " + sentinelLog + "\nexit 1\n"
	require.NoError(t, os.WriteFile(codex, []byte(script), 0o700))
	t.Setenv("PATH", isolated)
	if probeInterval <= 0 {
		probeInterval = 60
	}
	configPath := filepath.Join(root, "config.yaml")
	cfg := "server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: local\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(ws) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: error\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 20\n  perusercap: 20\n" +
		"llm:\n  binarypath: " + yamlQuote(claudeBin) + "\n" +
		"runners:\n  probeintervalseconds: " + fmt.Sprintf("%d", probeInterval) + "\n  probejitterseconds: 0\n" +
		"profiles:\n" +
		"  - alias: fixed\n    kind: chat\n    model: claude-sonnet-4-5\n" +
		"  - alias: worker\n    kind: chat\n    selection_mode: following\n    follow_target:\n      provider: anthropic\n      tier: sonnet\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	dbPath := filepath.Join(root, "arbitron.db")
	premigrateDatabase(t, dbPath)
	return &startupFixture{root: root, configPath: configPath, workspace: ws, dbPath: dbPath, claudeBin: claudeBin, isolatedBin: isolated, sentinelLog: sentinelLog}
}

func (f *startupFixture) deps(r *startupCountedRunner, fetches, providerCalls *atomic.Int32) ModelDependencies {
	blocking := func(counter *atomic.Int32, body string) http.RoundTripper {
		return catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
			counter.Add(1)
			if body == "" {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})
	}
	return ModelDependencies{FetchTransport: blocking(fetches, startupCatalogFixture), ProviderTransport: blocking(providerCalls, ""), Runner: r}
}

type startupPipe struct {
	t         *testing.T
	cancel    context.CancelFunc
	inputW    *os.File
	outputR   *os.File
	outputS   *os.File
	inputR    *os.File
	lines     chan string
	done      chan error
	closeOnce sync.Once
	writeMu   sync.Mutex
}

func startStartupPipe(t *testing.T, ds *domainStack) *startupPipe {
	t.Helper()
	srv := newMCPServer(ds)
	base, err := ds.stdioContext(context.Background())
	require.NoError(t, err)
	inputR, inputW, err := os.Pipe()
	require.NoError(t, err)
	outputR, outputS, err := os.Pipe()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(base)
	p := &startupPipe{t: t, cancel: cancel, inputW: inputW, outputR: outputR, outputS: outputS, inputR: inputR,
		lines: make(chan string, 128), done: make(chan error, 1)}
	go func() {
		scanner := bufio.NewScanner(outputR)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		for scanner.Scan() {
			select {
			case p.lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { p.done <- srv.Listen(ctx, inputR, outputS) }()
	t.Cleanup(p.close)
	return p
}

func (p *startupPipe) close() {
	p.closeOnce.Do(func() {
		p.cancel()
		_ = p.inputW.Close()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			p.t.Error("stdio Listen did not stop")
		}
		_ = p.inputR.Close()
		_ = p.outputS.Close()
		_ = p.outputR.Close()
	})
}

func (p *startupPipe) send(msg map[string]any) {
	p.t.Helper()
	b, err := json.Marshal(msg)
	require.NoError(p.t, err)
	p.writeMu.Lock()
	_, err = p.inputW.Write(append(b, '\n'))
	p.writeMu.Unlock()
	require.NoError(p.t, err)
}

func (p *startupPipe) response(id any, timeout time.Duration) json.RawMessage {
	p.t.Helper()
	want, err := json.Marshal(id)
	require.NoError(p.t, err)
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-p.lines:
			require.True(p.t, ok, "stdout ended before response %s", want)
			var frame map[string]json.RawMessage
			require.NoError(p.t, json.Unmarshal([]byte(line), &frame), line)
			if _, notification := frame["method"]; notification {
				continue
			}
			require.JSONEq(p.t, string(want), string(frame["id"]), line)
			require.NotContains(p.t, frame, "error", line)
			return frame["result"]
		case <-deadline:
			p.t.Fatalf("stdio response %s timed out", want)
		}
	}
}

type startupToolResult struct {
	IsError bool
	Code    string
	Message string
	Text    string
}

func (p *startupPipe) call(id any, tool string, args map[string]any, timeout time.Duration) startupToolResult {
	p.t.Helper()
	p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	raw := p.response(id, timeout)
	var res gomcp.CallToolResult
	require.NoError(p.t, json.Unmarshal(raw, &res))
	text := ""
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(gomcp.TextContent); ok {
			text = tc.Text
		}
	}
	out := startupToolResult{IsError: res.IsError, Text: text}
	if res.IsError {
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(p.t, json.Unmarshal([]byte(text), &body), text)
		out.Code, out.Message = body.Error.Code, body.Error.Message
	}
	return out
}

func (p *startupPipe) initialize(timeout time.Duration) {
	p.t.Helper()
	p.send(map[string]any{"jsonrpc": "2.0", "id": "initialize", "method": "initialize", "params": map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "startup-root", "version": "1"},
	}})
	var result map[string]any
	require.NoError(p.t, json.Unmarshal(p.response("initialize", timeout), &result))
	require.NotEmpty(p.t, result["protocolVersion"])
}

func (p *startupPipe) initialized() {
	p.t.Helper()
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
}

func awaitStartupRegistration(t *testing.T, ds *domainStack, timeout time.Duration) {
	t.Helper()
	select {
	case <-ds.runners.registration.FirstSuccess():
	case <-time.After(timeout):
		t.Fatal("first runner registration timed out")
	}
}

func systemConfigBackends(t *testing.T, res startupToolResult) []config.RedactedBackend {
	t.Helper()
	require.False(t, res.IsError, res.Text)
	var body struct {
		Backends []config.RedactedBackend `json:"backends"`
	}
	require.NoError(t, json.Unmarshal([]byte(res.Text), &body), res.Text)
	return body.Backends
}

func requireNotReady(t *testing.T, res startupToolResult) {
	t.Helper()
	require.True(t, res.IsError, res.Text)
	assert.Equal(t, "UNAVAILABLE", res.Code, res.Text)
	assert.Equal(t, "runner inventory not ready", res.Message, res.Text)
}

// TestRunnerStartupNoNetworkRoot is the slice root: the production stdio
// startup makes no harness launch, catalog fetch or provider call before the
// transport readiness boundary, and explicit operations refuse retryably
// without launching I/O until that boundary is reached.
func TestRunnerStartupNoNetworkRoot(t *testing.T) {
	t.Run("startup_and_idle", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		var fetches, providerCalls atomic.Int32
		runnerFake := newStartupCountedRunner("claude")
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		var ds *domainStack
		var err error
		go func() { defer close(done); ds, err = startMCPStack(ctx, f.configPath, deps) }()
		// Join startup and close whatever it returned even when an assertion or
		// the watchdog below fails the test first.
		t.Cleanup(func() {
			cancel()
			runnerFake.Release()
			select {
			case <-done:
				if ds != nil {
					ds.Close(context.Background())
				}
			case <-time.After(30 * time.Second):
				t.Error("startup cleanup did not join")
			}
		})
		select {
		case <-done:
			require.NoError(t, err)
		case call := <-runnerFake.entered:
			t.Fatalf("probe launched before transport readiness: %+v", call)
		case <-time.After(5 * time.Second):
			t.Fatal("startup did not return within watchdog")
		}
		assert.Zero(t, runnerFake.total(), "startup launches no harness")
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())

		pipe := startStartupPipe(t, ds)
		// Idle boundary reads and real background passes must not trigger or
		// wait on detection.
		admin := adminCtxForLocalUser(t, ds)
		_, err = ds.runners.registry.ListRunners(admin)
		require.NoError(t, err)
		_, err = ds.runners.registry.Snapshot(admin)
		require.NoError(t, err)
		_, _, _ = ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
		_, err = ds.runners.service.List(admin)
		require.NoError(t, err)
		hctx, hcancel := context.WithTimeout(admin, 2*time.Second)
		require.NoError(t, ds.remote.Hub.Tick(hctx))
		require.NoError(t, ds.mobility.Drain.Tick(hctx))
		hcancel()
		assert.Zero(t, runnerFake.total())

		pipe.initialize(2 * time.Second)
		assert.Zero(t, runnerFake.total(), "initialize response launches nothing")
		list := pipe.call("list-before", "runner_list", map[string]any{}, 2*time.Second)
		require.False(t, list.IsError, list.Text)
		assert.Zero(t, runnerFake.total())

		pipe.initialized()
		select {
		case call := <-runnerFake.entered:
			assert.Equal(t, "--version", strings.Join(call.Args, " "))
		case <-time.After(5 * time.Second):
			t.Fatal("initialized notification did not admit the version probe")
		}
		assert.Equal(t, 1, runnerFake.total())
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())
		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)

		_, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
		require.NoError(t, err)
		ids := map[runner.SourceID]bool{}
		for _, s := range sources {
			ids[s.ID] = true
		}
		assert.True(t, ids[rwAnthropic])
		assert.True(t, ids[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredOpenAISubscription, "")])
		assert.True(t, ids[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredNone, "")])
		assert.True(t, ids[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredLocalHarness, "pi")])
		after := pipe.call("list-after", "runner_list", map[string]any{}, 2*time.Second)
		require.False(t, after.IsError, after.Text)
		assert.Contains(t, after.Text, "claude-code")
		assert.Zero(t, fetches.Load(), "standalone MCP registers no automatic catalog loop")
	})

	t.Run("early_explicit_requests", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		// Establish a known persisted subscription source on an earlier admitted boot.
		var f1, p1 atomic.Int32
		firstRunner := newStartupCountedRunner("claude")
		ds1, err := startMCPStack(context.Background(), f.configPath, f.deps(firstRunner, &f1, &p1))
		require.NoError(t, err)
		pipe1 := startStartupPipe(t, ds1)
		pipe1.initialize(2 * time.Second)
		pipe1.initialized()
		<-firstRunner.entered
		firstRunner.Release()
		awaitStartupRegistration(t, ds1, 10*time.Second)
		admin1 := adminCtxForLocalUser(t, ds1)
		require.NoError(t, ds1.runners.monitor.ApplyOutcome(admin1, rwAnthropic, runner.SourceOutcome{Class: runner.OutcomeNone}))
		pipe1.close()
		ds1.Close(context.Background())

		var fetches, providerCalls atomic.Int32
		runnerFake := newStartupCountedRunner("claude")
		ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		admin := adminCtxForLocalUser(t, ds)
		catalogURL := "https://catalog.example.com/api.json"
		_, err = ds.SystemSettings.Update(admin, settingsdomain.Patch{CatalogURL: &catalogURL})
		require.NoError(t, err)
		beforeFixed, err := ds.profileSvc.Get(admin, "fixed")
		require.NoError(t, err)

		pipe := startStartupPipe(t, ds)
		checkClosed := func(prefix string) {
			t.Helper()
			requireNotReady(t, pipe.call(prefix+"-probe", "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)}, 3*time.Second))
			requireNotReady(t, pipe.call(prefix+"-refresh", "model_catalog_refresh", map[string]any{}, 3*time.Second))
			requireNotReady(t, pipe.call(prefix+"-models", "connection_models", map[string]any{"name": "absent"}, 3*time.Second))
			requireNotReady(t, pipe.call(prefix+"-create", "profile_create", map[string]any{
				"alias": "cold-follow", "kind": "chat", "selection_mode": "following",
				"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
			}, 3*time.Second))
			requireNotReady(t, pipe.call(prefix+"-update", "profile_update", map[string]any{
				"alias": "fixed", "selection_mode": "following",
				"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
			}, 3*time.Second))
			_, err := ds.profileSvc.Get(admin, "cold-follow")
			require.ErrorIs(t, err, provider.ErrProfileNotFound)
			got, err := ds.profileSvc.Get(admin, "fixed")
			require.NoError(t, err)
			assert.Equal(t, beforeFixed, got, "refused update left the stored profile and revision intact")
			assert.Zero(t, runnerFake.total())
			assert.Zero(t, fetches.Load())
			assert.Zero(t, providerCalls.Load())
		}
		checkClosed("before-init")
		// Reads keep working without initialization.
		require.False(t, pipe.call("list-early", "runner_list", map[string]any{}, 3*time.Second).IsError)
		require.False(t, pipe.call("get-early", "runner_get", map[string]any{"id": "builtin"}, 3*time.Second).IsError)
		require.False(t, pipe.call("catalog-early", "model_catalog_list", map[string]any{}, 3*time.Second).IsError)

		pipe.initialize(3 * time.Second)
		checkClosed("after-initialize")
		pipe.initialized()
		versionSeen := false
		versionDeadline := time.After(5 * time.Second)
		for !versionSeen {
			select {
			case call := <-runnerFake.entered:
				if len(call.Args) == 1 && call.Args[0] == "--version" && strings.Contains(strings.ToLower(call.Bin), "claude") {
					versionSeen = true
				}
			case <-versionDeadline:
				t.Fatal("initialized notification did not launch automatic inventory")
			}
		}
		// The admitted monitor's immediate first Tick observes the persisted
		// healthy subscription sources; wait for it before measuring request I/O.
		require.Eventually(t, func() bool {
			vers, auth := runnerFake.counts()
			codexVers, codexLogin := runnerFake.codexCounts()
			return vers == 2 && auth == 2 && codexVers == 1 && codexLogin == 1
		}, 5*time.Second, 20*time.Millisecond, "the monitor immediate first Tick completes")
		assert.Equal(t, 4, runnerFake.total(), "automatic version launch is held; the rest is the immediate monitor Tick")
		_, authBefore := runnerFake.counts()

		// Replay the explicit operations at the transport boundary while first
		// registration is still incomplete.
		create := pipe.call("create", "profile_create", map[string]any{
			"alias": "cold-follow", "kind": "chat", "selection_mode": "following",
			"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
		}, 10*time.Second)
		require.False(t, create.IsError, create.Text)
		p, err := ds.profileSvc.Get(admin, "cold-follow")
		require.NoError(t, err)
		assert.Equal(t, "claude-sonnet-4-6", p.Model)
		assert.GreaterOrEqual(t, fetches.Load(), int32(1))
		assert.GreaterOrEqual(t, runnerFake.modelProbeCount(), 1)

		update := pipe.call("update", "profile_update", map[string]any{
			"alias": "fixed", "selection_mode": "following",
			"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
		}, 10*time.Second)
		require.False(t, update.IsError, update.Text)

		probe := pipe.call("probe", "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)}, 10*time.Second)
		require.False(t, probe.IsError, probe.Text)
		refresh := pipe.call("refresh", "model_catalog_refresh", map[string]any{}, 10*time.Second)
		require.False(t, refresh.IsError, refresh.Text)
		models := pipe.call("models", "connection_models", map[string]any{"name": "absent"}, 5*time.Second)
		require.True(t, models.IsError)
		assert.Equal(t, "NOT_FOUND", models.Code, models.Text)
		_, authAfter := runnerFake.counts()
		assert.Equal(t, authBefore+1, authAfter, "only the explicit source probe adds one read-only auth launch")

		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)
		_, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
		require.NoError(t, err)
		assert.NotEmpty(t, sources)
	})

	t.Run("system_config_readiness", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		var fetches, providerCalls atomic.Int32
		runnerFake := newStartupCountedRunner("claude")
		ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		pipe := startStartupPipe(t, ds)
		assertUnchecked := func(res startupToolResult) {
			t.Helper()
			backends := systemConfigBackends(t, res)
			require.Equal(t, []config.RedactedBackend{{Name: "codex", State: "not yet checked"}}, backends)
		}
		restConfig := func() {
			t.Helper()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
			adapthttp.NewRouterFromDeps(ds.httpDeps()).ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var body struct {
				Backends []config.RedactedBackend `json:"backends"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, []config.RedactedBackend{{Name: "codex", State: "not yet checked"}}, body.Backends)
		}
		assertUnchecked(pipe.call("cfg-before", "system_config", map[string]any{}, 3*time.Second))
		restConfig()
		assert.Zero(t, runnerFake.total())
		_, statErr := os.Stat(f.sentinelLog)
		assert.True(t, os.IsNotExist(statErr), "the real codex sentinel must never execute")
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())

		pipe.initialize(3 * time.Second)
		assertUnchecked(pipe.call("cfg-after-init", "system_config", map[string]any{}, 3*time.Second))
		restConfig()
		assert.Zero(t, runnerFake.total())

		pipe.initialized()
		<-runnerFake.entered // automatic Claude version launch, held
		assert.Equal(t, 1, runnerFake.total())
		ready := pipe.call("cfg-ready", "system_config", map[string]any{}, 5*time.Second)
		backends := systemConfigBackends(t, ready)
		require.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, backends)
		codexVers, codexLogin := runnerFake.codexCounts()
		assert.Equal(t, 1, codexVers)
		assert.Equal(t, 1, codexLogin)
		assert.Equal(t, 3, runnerFake.total(), "exactly the codex version/login pair joined the held Claude version")
		_, statErr = os.Stat(f.sentinelLog)
		assert.True(t, os.IsNotExist(statErr), "probes go through the injected runner")
		// Shared TTL cache: the other surface at the same clock instant reuses it.
		again := pipe.call("cfg-again", "system_config", map[string]any{}, 2*time.Second)
		assert.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, systemConfigBackends(t, again))
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
		adapthttp.NewRouterFromDeps(ds.httpDeps()).ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, 3, runnerFake.total(), "no additional launches within the shared TTL")

		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)
	})

	t.Run("persisted_inventory_monitor_idle", func(t *testing.T) {
		f := newStartupFixture(t, 5)
		var f1, p1 atomic.Int32
		firstRunner := newStartupCountedRunner("claude")
		ds1, err := startMCPStack(context.Background(), f.configPath, f.deps(firstRunner, &f1, &p1))
		require.NoError(t, err)
		pipe1 := startStartupPipe(t, ds1)
		pipe1.initialize(2 * time.Second)
		pipe1.initialized()
		<-firstRunner.entered
		firstRunner.Release()
		awaitStartupRegistration(t, ds1, 10*time.Second)
		admin1 := adminCtxForLocalUser(t, ds1)
		reset := time.Now().Add(time.Hour).UTC()
		require.NoError(t, ds1.runners.monitor.ApplyOutcome(admin1, rwAnthropic, runner.SourceOutcome{
			Class: runner.OutcomeExhausted, Model: "claude-sonnet-4-5", ResetAt: &reset,
		}))
		pipe1.close()
		ds1.Close(context.Background())

		var fetches, providerCalls atomic.Int32
		runnerFake := newStartupCountedRunner("claude")
		ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		admin := adminCtxForLocalUser(t, ds)
		healthBefore, err := ds.runners.registry.GetSource(admin, rwAnthropic)
		require.NoError(t, err)
		assert.Equal(t, runner.CapacityExhausted, healthBefore.Health.Capacity)
		require.NotNil(t, healthBefore.Health.ResetAt)

		// A real monitor interval elapses before the notification: nothing probes
		// or advances the persisted exhausted row.
		time.Sleep(1400 * time.Millisecond)
		vers, auth := runnerFake.counts()
		assert.Zero(t, vers)
		assert.Zero(t, auth, "no automatic auth probe before readiness")
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())
		still, err := ds.runners.registry.GetSource(admin, rwAnthropic)
		require.NoError(t, err)
		assert.Equal(t, healthBefore.Health.Capacity, still.Health.Capacity)
		assert.Equal(t, healthBefore.Health.ResetAt, still.Health.ResetAt)
		assert.Equal(t, healthBefore.Health.Revision, still.Health.Revision)

		pipe := startStartupPipe(t, ds)
		pipe.initialize(2 * time.Second)
		time.Sleep(1400 * time.Millisecond)
		_, auth = runnerFake.counts()
		assert.Zero(t, auth, "withholding initialized keeps the monitor unadmitted")
		pipe.initialized()
		<-runnerFake.entered
		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)
		require.Eventually(t, func() bool {
			_, auth := runnerFake.counts()
			return auth > 0
		}, 10*time.Second, 20*time.Millisecond, "the admitted monitor probes the known subscription source")
		vers, auth = runnerFake.counts()
		assert.GreaterOrEqual(t, vers, 1)
		assert.GreaterOrEqual(t, auth, 1)
	})
}
