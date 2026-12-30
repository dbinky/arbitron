package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/claudecli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/instance"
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

func (f *startupFixture) deps(r claudecli.CommandRunner, fetches, providerCalls *atomic.Int32) ModelDependencies {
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

type retryCountedRunner struct {
	mu                 sync.Mutex
	holdMu             sync.Mutex
	hold               bool
	holdBin            string
	calls              []startupRunCall
	versCalls          int
	authCalls          int
	modelCalls         int
	activeModels       int
	maxActiveModels    int
	modelGate          <-chan struct{}
	resultText         string
	claudeVersionCalls int
	entered            chan startupRunCall
	release            chan struct{}
}

func newRetryCountedRunner(holdBin string) *retryCountedRunner {
	return &retryCountedRunner{
		holdBin: holdBin,
		entered: make(chan startupRunCall, 32),
		release: make(chan struct{}, 8),
	}
}

func (r *retryCountedRunner) SetHold(hold bool) {
	r.holdMu.Lock()
	r.hold = hold
	r.holdMu.Unlock()
}

func (r *retryCountedRunner) holding() bool {
	r.holdMu.Lock()
	defer r.holdMu.Unlock()
	return r.hold
}

func (r *retryCountedRunner) ReleaseOne() { r.release <- struct{}{} }

func (r *retryCountedRunner) waitHeld(t *testing.T, timeout time.Duration) startupRunCall {
	t.Helper()
	select {
	case call := <-r.entered:
		return call
	case <-time.After(timeout):
		t.Fatal("held inventory version call did not start")
		return startupRunCall{}
	}
}

func (r *retryCountedRunner) Run(ctx context.Context, spec claudecli.RunSpec) (<-chan string, func() error, error) {
	call := startupRunCall{Bin: spec.Bin, Args: append([]string(nil), spec.Args...)}
	isVersion := len(spec.Args) == 1 && spec.Args[0] == "--version"
	isAuth := (len(spec.Args) == 2 && spec.Args[0] == "auth" && spec.Args[1] == "status") ||
		(len(spec.Args) == 2 && spec.Args[0] == "login" && spec.Args[1] == "status")
	isModel := !isVersion && !isAuth
	gate := isVersion && spec.Bin == r.holdBin && r.holding()
	r.mu.Lock()
	r.calls = append(r.calls, call)
	if isVersion {
		r.versCalls++
		if spec.Bin == r.holdBin {
			r.claudeVersionCalls++
		}
	}
	if isAuth {
		r.authCalls++
	}
	modelGate := r.modelGate
	resultText := r.resultText
	if isModel {
		r.modelCalls++
		r.activeModels++
		if r.activeModels > r.maxActiveModels {
			r.maxActiveModels = r.activeModels
		}
	}
	r.mu.Unlock()
	releaseModel := func() {
		if !isModel {
			return
		}
		r.mu.Lock()
		r.activeModels--
		r.mu.Unlock()
	}
	if gate {
		select {
		case r.entered <- call:
		default:
		}
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	if isModel && modelGate != nil {
		select {
		case <-modelGate:
		case <-ctx.Done():
			releaseModel()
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
		if resultText == "" {
			resultText = "ok"
		}
		lines = []string{fmt.Sprintf(`{"type":"result","is_error":false,"result":%q,"session_id":"s","modelUsage":{%q:{}}}`, resultText, model)}
	}
	ch := make(chan string, len(lines))
	for _, l := range lines {
		ch <- l
	}
	close(ch)
	releaseModel()
	return ch, func() error { return nil }, nil
}

func (r *retryCountedRunner) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *retryCountedRunner) claudeVersions() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claudeVersionCalls
}

func (r *retryCountedRunner) SetModelGate(gate <-chan struct{}) {
	r.mu.Lock()
	r.modelGate = gate
	r.mu.Unlock()
}

func (r *retryCountedRunner) SetResult(text string) {
	r.mu.Lock()
	r.resultText = text
	r.mu.Unlock()
}

func (r *retryCountedRunner) modelConcurrency() (calls, active, max int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.modelCalls, r.activeModels, r.maxActiveModels
}

func (r *retryCountedRunner) counts() (versions, auth, models int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.versCalls, r.authCalls, r.modelCalls
}

func (r *retryCountedRunner) codexCounts() (vers, login int) {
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

func sqliteQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func installBuiltinRunnerFault(t *testing.T, db *sql.DB, marker string) func() {
	t.Helper()
	markerSQL := sqliteQuote(marker)
	for _, spec := range []struct{ name, timing string }{
		{"registration_fault_runner_insert", "INSERT"},
		{"registration_fault_runner_update", "UPDATE"},
	} {
		_, err := db.Exec(fmt.Sprintf(
			`CREATE TRIGGER %s BEFORE %s ON runners WHEN NEW.id = 'builtin' BEGIN SELECT RAISE(ABORT, %s); END`,
			spec.name, spec.timing, markerSQL))
		require.NoError(t, err)
	}
	return func() {
		for _, name := range []string{"registration_fault_runner_insert", "registration_fault_runner_update"} {
			_, _ = db.Exec("DROP TRIGGER IF EXISTS " + name)
		}
	}
}

func installBuiltinSourceFault(t *testing.T, db *sql.DB, marker string) func() {
	t.Helper()
	markerSQL := sqliteQuote(marker)
	_, err := db.Exec(fmt.Sprintf(
		`CREATE TRIGGER registration_fault_source_insert BEFORE INSERT ON runner_sources WHEN NEW.runner_id = 'builtin' BEGIN SELECT RAISE(ABORT, %s); END`,
		markerSQL))
	require.NoError(t, err)
	_, err = db.Exec(fmt.Sprintf(
		`CREATE TRIGGER registration_fault_source_update BEFORE UPDATE ON runner_sources
		 WHEN NEW.runner_id = 'builtin' AND NEW.auth = OLD.auth AND NEW.capacity = OLD.capacity
		  AND NEW.reset_at IS OLD.reset_at AND NEW.last_probe_at IS OLD.last_probe_at
		  AND NEW.revision = OLD.revision AND NEW.detail IS OLD.detail
		 BEGIN SELECT RAISE(ABORT, %s); END`, markerSQL))
	require.NoError(t, err)
	return func() {
		for _, name := range []string{"registration_fault_source_insert", "registration_fault_source_update"} {
			_, _ = db.Exec("DROP TRIGGER IF EXISTS " + name)
		}
	}
}

func enableFixtureDebugLogging(t *testing.T, f *startupFixture) {
	t.Helper()
	b, err := os.ReadFile(f.configPath)
	require.NoError(t, err)
	updated := strings.Replace(string(b), "logging:\n  level: error", "logging:\n  level: debug", 1)
	require.NotEqual(t, string(b), updated)
	require.NoError(t, os.WriteFile(f.configPath, []byte(updated), 0o600))
}

type registrationObject struct {
	State     string
	LastError string
	Since     string
	Raw       map[string]any
}

func parseRegistration(t *testing.T, raw any) registrationObject {
	t.Helper()
	m, ok := raw.(map[string]any)
	require.True(t, ok, "registration must be an object: %#v", raw)
	state, ok := m["state"].(string)
	require.True(t, ok, "registration.state: %#v", m)
	require.Contains(t, []string{"pending", "ready", "failing"}, state)
	since, ok := m["since"].(string)
	require.True(t, ok, "registration.since: %#v", m)
	parsed, err := time.Parse(time.RFC3339, since)
	require.NoError(t, err, "registration.since must be an API timestamp")
	require.False(t, parsed.IsZero())
	lastError, _ := m["lastError"].(string)
	if v, ok := m["lastError"]; ok {
		require.IsType(t, "", v, "registration.lastError must be a string when present")
		require.NotEmpty(t, lastError)
	}
	return registrationObject{State: state, LastError: lastError, Since: since, Raw: m}
}

func registrationFromBody(t *testing.T, body map[string]any) registrationObject {
	t.Helper()
	raw, ok := body["registration"]
	require.True(t, ok, "response must carry top-level registration: %#v", body)
	return parseRegistration(t, raw)
}

func restRunnerRequest(t *testing.T, ds *domainStack, base context.Context, method, target string) (int, map[string]any, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(base, 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(method, target, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	adapthttp.NewRouterFromDeps(ds.httpDeps()).ServeHTTP(rec, req)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return rec.Code, body, rec.Body.String()
}

func mcpRunnerTool(t *testing.T, ds *domainStack, base context.Context, tool string, args map[string]any) (bool, map[string]any, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(base, 2*time.Second)
	defer cancel()
	res := callMCPTool(t, newMCPServer(ds), ctx, tool, args)
	text := mcpText(t, res)
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &body), text)
	return res.IsError, body, text
}

func waitRegistrationState(t *testing.T, ds *domainStack, base context.Context, want string, timeout time.Duration) (registrationObject, map[string]any) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		code, body, raw := restRunnerRequest(t, ds, base, http.MethodGet, "/api/v1/runners")
		require.Equal(t, http.StatusOK, code, raw)
		reg := registrationFromBody(t, body)
		if reg.State == want {
			return reg, body
		}
		if time.Now().After(deadline) {
			t.Fatalf("registration did not enter %q (last %q): %s", want, reg.State, raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runnerListIDs(t *testing.T, body map[string]any) []string {
	t.Helper()
	rows, ok := body["runners"].([]any)
	require.True(t, ok, "%#v", body)
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		require.True(t, ok)
		id, ok := m["id"].(string)
		require.True(t, ok)
		ids = append(ids, id)
	}
	return ids
}

func runnerDetailSourceIDs(t *testing.T, body map[string]any) []string {
	t.Helper()
	srcs, ok := body["sources"].([]any)
	require.True(t, ok, "%#v", body)
	ids := make([]string, 0, len(srcs))
	for _, s := range srcs {
		m, ok := s.(map[string]any)
		require.True(t, ok)
		id, ok := m["id"].(string)
		require.True(t, ok)
		ids = append(ids, id)
	}
	return ids
}

func requireBuiltinSourceIDs(t *testing.T, ids []string) {
	t.Helper()
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	assert.True(t, set[string(rwAnthropic)], "anthropic subscription source: %v", ids)
	assert.True(t, set[string(runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredOpenAISubscription, ""))], "openai subscription source: %v", ids)
	assert.True(t, set[string(runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredNone, ""))], "process-slot source: %v", ids)
	assert.True(t, set[string(runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredLocalHarness, "pi"))], "local pi harness source: %v", ids)
}

func assertNoFaultLeak(t *testing.T, marker, markerPath, markerNote string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		assert.NotContains(t, text, marker)
		assert.NotContains(t, text, markerPath)
		assert.NotContains(t, text, markerNote)
	}
}

// configureFixturePort replaces the fixture's ephemeral port with a known one
// so an in-process serveHTTP listener can be reached.
func configureFixturePort(t *testing.T, f *startupFixture, port int) {
	t.Helper()
	b, err := os.ReadFile(f.configPath)
	require.NoError(t, err)
	updated := strings.Replace(string(b), "port: 0", "port: "+strconv.Itoa(port), 1)
	require.NotEqual(t, string(b), updated)
	require.NoError(t, os.WriteFile(f.configPath, []byte(updated), 0o600))
}

func fixtureFreePort(t *testing.T, f *startupFixture) (int, string) {
	t.Helper()
	addr := listenAddr(t)
	port, err := strconv.Atoi(addr[strings.LastIndex(addr, ":")+1:])
	require.NoError(t, err)
	configureFixturePort(t, f, port)
	return port, "http://" + addr
}

// newServeStdioPipe creates a real pipe pair for runServeWith --mcp-stdio,
// returning the client helper plus the server-side reader/writer.
func newServeStdioPipe(t *testing.T) (*startupPipe, *os.File, *os.File, func()) {
	t.Helper()
	inputR, inputW, err := os.Pipe()
	require.NoError(t, err)
	outputR, outputS, err := os.Pipe()
	require.NoError(t, err)
	p := &startupPipe{t: t, inputW: inputW, outputR: outputR, outputS: outputS, inputR: inputR, lines: make(chan string, 256)}
	go func() {
		scanner := bufio.NewScanner(outputR)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		for scanner.Scan() {
			p.lines <- scanner.Text()
		}
	}()
	closeOnce := sync.Once{}
	closeFn := func() {
		closeOnce.Do(func() {
			_ = inputW.Close()
			_ = outputR.Close()
			_ = inputR.Close()
			_ = outputS.Close()
		})
	}
	return p, inputR, outputS, closeFn
}

func waitHTTPStatus(t *testing.T, client *http.Client, url string, want int) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == want {
				return string(b)
			}
			if time.Now().After(deadline) {
				t.Fatalf("GET %s: status %d want %d: %s", url, resp.StatusCode, want, b)
			}
		} else if time.Now().After(deadline) {
			t.Fatalf("GET %s never became reachable: %v", url, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func blockingCatalogTransport(counter *atomic.Int32, entered chan struct{}, release func() <-chan struct{}) http.RoundTripper {
	var once sync.Once
	return catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
		counter.Add(1)
		once.Do(func() { close(entered) })
		select {
		case <-release():
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(startupCatalogFixture)), Request: r}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
}

func waitChannel(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s timed out", what)
	}
}

func admitServeRun(t *testing.T, f *startupFixture, deps ModelDependencies, mcpStdio bool, inR, outS *os.File, beforeServe func(context.Context)) (*serveTestRun, *domainStack) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := newServeCmd()
	require.NoError(t, cmd.Flags().Set("mcp-stdio", strconv.FormatBool(mcpStdio)))
	cmd.SetContext(ctx)
	t.Setenv("ARBITRON_CONFIG", f.configPath)
	stackCh := make(chan *domainStack, 1)
	done := make(chan error, 1)
	go func() {
		done <- runServeWith(cmd, deps, serveRuntimeOptions{
			beforeServe: beforeServe,
			onStack:     func(ds *domainStack) { stackCh <- ds },
			stdioIn:     inR,
			stdioOut:    outS,
		})
	}()
	run := &serveTestRun{cancel: cancel, done: done}
	select {
	case ds := <-stackCh:
		return run, ds
	case err := <-done:
		run.doneOnce.Do(func() { run.err = err })
		cancel()
		t.Fatalf("serve exited before Start returned: %v", err)
		return run, nil
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("serve Start did not return")
		return run, nil
	}
}

type serveTestRun struct {
	cancel   context.CancelFunc
	done     chan error
	doneOnce sync.Once
	err      error
}

func (r *serveTestRun) wait(t *testing.T) error {
	t.Helper()
	r.doneOnce.Do(func() {
		select {
		case r.err = <-r.done:
		case <-time.After(20 * time.Second):
			r.err = fmt.Errorf("serve did not stop")
		}
	})
	return r.err
}

func (r *serveTestRun) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	return r.wait(t)
}

func TestServeRunnerWorkersWaitForHTTPReadiness(t *testing.T) {
	// Serve runs with the production policy: Start and HTTP readiness never
	// wait on the first discovery pass.
	commandLikeProduction(t)

	t.Run("plain_serve", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		setStartupRunnerHeartbeat(t, f)
		_, base := fixtureFreePort(t, f)
		var fetches, providerCalls, tickers atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		fetchEntered := make(chan struct{})
		fetchReleaseCh := make(chan struct{})
		var fetchReleaseOnce sync.Once
		releaseFetch := func() { fetchReleaseOnce.Do(func() { close(fetchReleaseCh) }) }
		releaseFetchCh := func() <-chan struct{} { return fetchReleaseCh }
		healthTicks := make(chan time.Time, 8)
		hubTicks := make(chan struct{}, 16)
		drainTicks := make(chan struct{}, 16)
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.FetchTransport = blockingCatalogTransport(&fetches, fetchEntered, releaseFetchCh)
		deps.HubTickDone = func() {
			select {
			case hubTicks <- struct{}{}:
			default:
			}
		}
		deps.DrainTickDone = func() {
			select {
			case drainTicks <- struct{}{}:
			default:
			}
		}
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		}
		runnerFake.SetHold(true)

		bound := make(chan struct{})
		releaseServeCh := make(chan struct{})
		var releaseServeOnce sync.Once
		releaseServe := func() { releaseServeOnce.Do(func() { close(releaseServeCh) }) }
		run, ds := admitServeRun(t, f, deps, false, nil, nil, func(ctx context.Context) {
			close(bound)
			select {
			case <-releaseServeCh:
			case <-ctx.Done():
			}
		})
		t.Cleanup(func() {
			releaseFetch()
			releaseServe()
			runnerFake.ReleaseOne()
			_ = run.stop(t)
		})
		waitChannel(t, bound, "HTTP listener bind")

		assert.Zero(t, runnerFake.total(), "no harness launch before HTTP readiness")
		assert.Zero(t, fetches.Load(), "no catalog fetch before HTTP readiness")
		assert.Zero(t, providerCalls.Load())
		assert.Zero(t, tickers.Load(), "no scheduled refresh ticker before HTTP readiness")

		admin := adminCtxForLocalUser(t, ds)
		dropTick := func(ch chan struct{}) {
			for {
				select {
				case <-ch:
				default:
					return
				}
			}
		}
		// Observe the automatic Hub loop and the Drain notifier wake through
		// the real workers started by Start while HTTP readiness is withheld.
		dropTick(hubTicks)
		select {
		case <-hubTicks:
		case <-time.After(5 * time.Second):
			t.Fatal("automatic Hub worker pass did not complete before HTTP readiness")
		}
		dropTick(drainTicks)
		ds.runners.notifier.Notify()
		select {
		case <-drainTicks:
		case <-time.After(5 * time.Second):
			t.Fatal("automatic Drain worker pass did not complete before HTTP readiness")
		}
		assert.Zero(t, runnerFake.total(), "automatic Hub/Drain passes trigger no detection")
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())

		releaseServe()
		client := &http.Client{Timeout: 15 * time.Second}
		waitHTTPStatus(t, client, base+"/api/v1/health", http.StatusOK)
		call := runnerFake.waitHeld(t, 20*time.Second)
		assert.Equal(t, "--version", strings.Join(call.Args, " "))
		assert.Contains(t, call.Bin, "claude")
		waitChannel(t, fetchEntered, "scheduled catalog fetch after readiness")
		assert.Equal(t, int32(1), tickers.Load(), "serve owns exactly one scheduled refresh ticker")

		list := waitHTTPStatus(t, client, base+"/api/v1/runners", http.StatusOK)
		var listBody map[string]any
		require.NoError(t, json.Unmarshal([]byte(list), &listBody), list)
		assert.Equal(t, "pending", registrationFromBody(t, listBody).State)

		runnerFake.ReleaseOne()
		releaseFetch()
		awaitStartupRegistration(t, ds, 20*time.Second)
		require.Eventually(t, func() bool {
			code, body, _ := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners")
			return code == http.StatusOK && registrationFromBody(t, body).State == "ready"
		}, 20*time.Second, 20*time.Millisecond)
		_, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
		require.NoError(t, err)
		assert.NotEmpty(t, sources)

		_, authBefore, _ := runnerFake.counts()
		select {
		case healthTicks <- time.Now():
		case <-time.After(15 * time.Second):
			t.Fatal("health monitor tick did not complete")
		}
		require.Eventually(t, func() bool {
			_, auth, _ := runnerFake.counts()
			return auth > authBefore
		}, 20*time.Second, 20*time.Millisecond, "automatic health probe runs after HTTP readiness")
		require.NoError(t, run.stop(t))
	})

	seedPersistedInventory := func(t *testing.T, f *startupFixture) {
		t.Helper()
		var f1, p1 atomic.Int32
		firstRunner := newRetryCountedRunner(f.claudeBin)
		ds1, err := startMCPStack(context.Background(), f.configPath, f.deps(firstRunner, &f1, &p1))
		require.NoError(t, err)
		pipe1 := startStartupPipe(t, ds1)
		pipe1.initialize(15 * time.Second)
		pipe1.initialized()
		awaitStartupRegistration(t, ds1, 20*time.Second)
		pipe1.close()
		ds1.Close(context.Background())
	}

	t.Run("combined_early_stdio_then_http_readiness", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		setStartupRunnerHeartbeat(t, f)
		seedPersistedInventory(t, f)
		_, base := fixtureFreePort(t, f)

		var fetches, providerCalls, tickers atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		fetchEntered := make(chan struct{})
		fetchReleaseCh := make(chan struct{})
		var fetchReleaseOnce sync.Once
		releaseFetch := func() { fetchReleaseOnce.Do(func() { close(fetchReleaseCh) }) }
		releaseFetchCh := func() <-chan struct{} { return fetchReleaseCh }
		healthTicks := make(chan time.Time, 8)
		hubTicks := make(chan struct{}, 16)
		drainTicks := make(chan struct{}, 16)
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.FetchTransport = blockingCatalogTransport(&fetches, fetchEntered, releaseFetchCh)
		deps.HubTickDone = func() {
			select {
			case hubTicks <- struct{}{}:
			default:
			}
		}
		deps.DrainTickDone = func() {
			select {
			case drainTicks <- struct{}{}:
			default:
			}
		}
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		}
		runnerFake.SetHold(true)

		stdio, stdioIn, stdioOut, closeStdio := newServeStdioPipe(t)
		t.Cleanup(closeStdio)
		bound := make(chan struct{})
		releaseServeCh := make(chan struct{})
		var releaseServeOnce sync.Once
		releaseServe := func() { releaseServeOnce.Do(func() { close(releaseServeCh) }) }
		run, ds := admitServeRun(t, f, deps, true, stdioIn, stdioOut, func(ctx context.Context) {
			close(bound)
			select {
			case <-releaseServeCh:
			case <-ctx.Done():
			}
		})
		t.Cleanup(func() {
			releaseFetch()
			releaseServe()
			select {
			case runnerFake.release <- struct{}{}:
			default:
			}
			_ = run.stop(t)
		})
		waitChannel(t, bound, "HTTP listener bind")

		assert.Zero(t, runnerFake.total())
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())
		assert.Zero(t, tickers.Load())
		admin := adminCtxForLocalUser(t, ds)

		// Known persisted row is visible pre-handshake, pending, with no
		// automatic calls.
		earlyList := stdio.call("list-early", "runner_list", map[string]any{}, 15*time.Second)
		require.False(t, earlyList.IsError, earlyList.Text)
		var earlyBody map[string]any
		require.NoError(t, json.Unmarshal([]byte(earlyList.Text), &earlyBody))
		assert.Equal(t, "pending", registrationFromBody(t, earlyBody).State)
		assert.Contains(t, runnerListIDs(t, earlyBody), "builtin")

		checkClosed := func(prefix string) {
			t.Helper()
			requireNotReady(t, stdio.call(prefix+"-probe", "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)}, 15*time.Second))
			requireNotReady(t, stdio.call(prefix+"-refresh", "model_catalog_refresh", map[string]any{}, 15*time.Second))
			requireNotReady(t, stdio.call(prefix+"-models", "connection_models", map[string]any{"name": "absent"}, 15*time.Second))
			requireNotReady(t, stdio.call(prefix+"-create", "profile_create", map[string]any{
				"alias": "cold-follow", "kind": "chat", "selection_mode": "following",
				"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
			}, 15*time.Second))
			requireNotReady(t, stdio.call(prefix+"-update", "profile_update", map[string]any{
				"alias": "fixed", "selection_mode": "following",
				"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
			}, 15*time.Second))
		}
		unchecked := func(res startupToolResult) {
			t.Helper()
			require.Equal(t, []config.RedactedBackend{{Name: "codex", State: "not yet checked"}}, systemConfigBackends(t, res))
		}
		checkNoExternal := func() {
			t.Helper()
			assert.Zero(t, runnerFake.total())
			assert.Zero(t, fetches.Load())
			assert.Zero(t, providerCalls.Load())
			assert.Zero(t, tickers.Load())
			_, statErr := os.Stat(f.sentinelLog)
			assert.True(t, os.IsNotExist(statErr))
		}
		dropTick := func(ch chan struct{}) {
			for {
				select {
				case <-ch:
				default:
					return
				}
			}
		}
		observeIdlePasses := func(label string) {
			t.Helper()
			dropTick(hubTicks)
			select {
			case <-hubTicks:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: automatic Hub worker pass did not complete before HTTP readiness", label)
			}
			dropTick(drainTicks)
			ds.runners.notifier.Notify()
			select {
			case <-drainTicks:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: automatic Drain worker pass did not complete before HTTP readiness", label)
			}
		}
		// Automatic Hub and Drain worker passes run while HTTP readiness is
		// withheld; persisted inventory triggers no external calls.
		observeIdlePasses("before stdio initialization")
		checkNoExternal()
		checkClosed("before-init")
		unchecked(stdio.call("cfg-before", "system_config", map[string]any{}, 15*time.Second))
		checkNoExternal()
		// Local pinned writes remain available pre-readiness.
		pinned := stdio.call("pinned-create", "profile_create", map[string]any{
			"alias": "serve-pinned", "kind": "chat", "model": "claude-haiku-4-5",
		}, 15*time.Second)
		require.False(t, pinned.IsError, pinned.Text)
		gotPinned, err := ds.profileSvc.Get(admin, "serve-pinned")
		require.NoError(t, err)
		assert.Equal(t, "claude-haiku-4-5", gotPinned.Model)

		stdio.initialize(15 * time.Second)
		unchecked(stdio.call("cfg-after-init", "system_config", map[string]any{}, 15*time.Second))
		checkClosed("after-initialize")
		stdio.initialized()
		unchecked(stdio.call("cfg-after-initialized", "system_config", map[string]any{}, 15*time.Second))
		checkClosed("after-initialized")
		// The stdio initialized notification must not admit shared workers.
		time.Sleep(150 * time.Millisecond)
		observeIdlePasses("after stdio initialized before HTTP readiness")
		checkNoExternal()

		// HTTP readiness admits the shared workers.
		releaseServe()
		client := &http.Client{Timeout: 15 * time.Second}
		waitHTTPStatus(t, client, base+"/api/v1/health", http.StatusOK)
		call := runnerFake.waitHeld(t, 20*time.Second)
		assert.Equal(t, "--version", strings.Join(call.Args, " "))
		waitChannel(t, fetchEntered, "scheduled catalog fetch")
		assert.Equal(t, int32(1), tickers.Load())

		// After HTTP readiness the cold checker probes Codex through the
		// injected runner even while inventory and the catalog cycle are held.
		readyConfig := stdio.call("cfg-ready", "system_config", map[string]any{}, 5*time.Second)
		require.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, systemConfigBackends(t, readyConfig))
		codexVers, codexLogin := runnerFake.codexCounts()
		assert.Equal(t, 1, codexVers)
		assert.Equal(t, 1, codexLogin)
		assert.Equal(t, 3, runnerFake.total(), "only the held Claude version plus the Codex pair")
		_, statErr := os.Stat(f.sentinelLog)
		assert.True(t, os.IsNotExist(statErr))
		// Shared TTL through both surfaces.
		again := stdio.call("cfg-again", "system_config", map[string]any{}, 2*time.Second)
		assert.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, systemConfigBackends(t, again))
		restCfg := waitHTTPStatus(t, client, base+"/api/v1/system/config", http.StatusOK)
		var restCfgBody struct {
			Backends []config.RedactedBackend `json:"backends"`
		}
		require.NoError(t, json.Unmarshal([]byte(restCfg), &restCfgBody))
		assert.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, restCfgBody.Backends)
		assert.Equal(t, 3, runnerFake.total(), "shared TTL adds no probes")

		// Let the held scheduled catalog cycle finish before replaying manual
		// refresh and cold following writes.
		releaseFetch()
		initial := ds.modelRefresh.initialPass()
		require.NotNil(t, initial)
		waitChannel(t, initial, "scheduled model refresh initial pass")

		probe := stdio.call("probe", "runner_source_probe", map[string]any{"sourceId": string(rwAnthropic)}, 20*time.Second)
		require.False(t, probe.IsError, probe.Text)
		refresh := stdio.call("refresh", "model_catalog_refresh", map[string]any{}, 20*time.Second)
		require.False(t, refresh.IsError, refresh.Text)
		models := stdio.call("models", "connection_models", map[string]any{"name": "absent"}, 5*time.Second)
		require.True(t, models.IsError)
		assert.Equal(t, "NOT_FOUND", models.Code, models.Text)
		create := stdio.call("create", "profile_create", map[string]any{
			"alias": "cold-follow", "kind": "chat", "selection_mode": "following",
			"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
		}, 20*time.Second)
		require.False(t, create.IsError, create.Text)
		created, err := ds.profileSvc.Get(admin, "cold-follow")
		require.NoError(t, err)
		assert.Equal(t, "claude-sonnet-4-6", created.Model)
		update := stdio.call("update", "profile_update", map[string]any{
			"alias": "fixed", "selection_mode": "following",
			"follow_target": map[string]any{"provider": "anthropic", "tier": "sonnet"},
		}, 20*time.Second)
		require.False(t, update.IsError, update.Text)

		// Finish first registration and observe the automatic health probe.
		runnerFake.ReleaseOne()
		awaitStartupRegistration(t, ds, 20*time.Second)
		_, authBefore, _ := runnerFake.counts()
		select {
		case healthTicks <- time.Now():
		case <-time.After(15 * time.Second):
			t.Fatal("health tick did not complete")
		}
		require.Eventually(t, func() bool {
			_, auth, _ := runnerFake.counts()
			return auth > authBefore
		}, 20*time.Second, 20*time.Millisecond)
		claudeVersions := runnerFake.claudeVersions()
		stdio.initialized()
		time.Sleep(150 * time.Millisecond)
		assert.Equal(t, int32(1), tickers.Load(), "no second refresh worker")
		assert.Equal(t, claudeVersions, runnerFake.claudeVersions(), "no second inventory worker")
		require.NoError(t, run.stop(t))
	})

	t.Run("combined_without_stdio_handshake", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		_, base := fixtureFreePort(t, f)
		var fetches, providerCalls, tickers atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		fetchEntered := make(chan struct{})
		fetchReleaseCh := make(chan struct{})
		var fetchReleaseOnce sync.Once
		releaseFetch := func() { fetchReleaseOnce.Do(func() { close(fetchReleaseCh) }) }
		releaseFetchCh := func() <-chan struct{} { return fetchReleaseCh }
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.FetchTransport = blockingCatalogTransport(&fetches, fetchEntered, releaseFetchCh)
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		}
		runnerFake.SetHold(true)
		stdio, stdioIn, stdioOut, closeStdio := newServeStdioPipe(t)
		t.Cleanup(closeStdio)
		bound := make(chan struct{})
		releaseServeCh := make(chan struct{})
		var releaseServeOnce sync.Once
		releaseServe := func() { releaseServeOnce.Do(func() { close(releaseServeCh) }) }
		run, _ := admitServeRun(t, f, deps, true, stdioIn, stdioOut, func(ctx context.Context) {
			close(bound)
			select {
			case <-releaseServeCh:
			case <-ctx.Done():
			}
		})
		t.Cleanup(func() {
			releaseFetch()
			releaseServe()
			select {
			case runnerFake.release <- struct{}{}:
			default:
			}
			_ = run.stop(t)
		})
		waitChannel(t, bound, "HTTP listener bind")

		// No client handshake has occurred; nothing is admitted yet.
		assert.Zero(t, tickers.Load())
		assert.Zero(t, runnerFake.total())
		releaseServe()
		client := &http.Client{Timeout: 15 * time.Second}
		waitHTTPStatus(t, client, base+"/api/v1/health", http.StatusOK)
		_ = runnerFake.waitHeld(t, 20*time.Second)
		waitChannel(t, fetchEntered, "scheduled catalog fetch")
		assert.Equal(t, int32(1), tickers.Load(), "HTTP readiness starts the one refresh loop without a stdio handshake")

		// System config probes after HTTP readiness even with no stdio init.
		cfg := stdio.call("cfg", "system_config", map[string]any{}, 5*time.Second)
		require.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, systemConfigBackends(t, cfg))
		codexVers, codexLogin := runnerFake.codexCounts()
		assert.Equal(t, 1, codexVers)
		assert.Equal(t, 1, codexLogin)
		restCfg := waitHTTPStatus(t, client, base+"/api/v1/system/config", http.StatusOK)
		var restBody struct {
			Backends []config.RedactedBackend `json:"backends"`
		}
		require.NoError(t, json.Unmarshal([]byte(restCfg), &restBody))
		assert.Equal(t, []config.RedactedBackend{{Name: "codex", State: "ready"}}, restBody.Backends)
		assert.Equal(t, 3, runnerFake.total(), "shared TTL across stdio and REST")

		// A later stdio handshake does not start another worker.
		claudeVersions := runnerFake.claudeVersions()
		stdio.initialize(15 * time.Second)
		stdio.initialized()
		time.Sleep(150 * time.Millisecond)
		assert.Equal(t, int32(1), tickers.Load())
		assert.Equal(t, claudeVersions, runnerFake.claudeVersions())
		require.NoError(t, run.stop(t))
	})

	t.Run("listener_bind_failure", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		blocker := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer blocker.Listener.Close()
		addr := blocker.Listener.Addr().String()
		port, err := strconv.Atoi(addr[strings.LastIndex(addr, ":")+1:])
		require.NoError(t, err)
		configureFixturePort(t, f, port)

		var fetches, providerCalls, tickers atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		}
		cmd := newServeCmd()
		cmd.SetContext(context.Background())
		t.Setenv("ARBITRON_CONFIG", f.configPath)
		stackCh := make(chan *domainStack, 1)
		done := make(chan error, 1)
		go func() {
			done <- runServeWith(cmd, deps, serveRuntimeOptions{
				onStack: func(ds *domainStack) { stackCh <- ds },
			})
		}()
		var ds *domainStack
		select {
		case ds = <-stackCh:
		case <-time.After(15 * time.Second):
			t.Fatal("serve Start did not return")
		}
		var serveErr error
		select {
		case serveErr = <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("bind failure did not return from serve")
		}
		require.ErrorContains(t, serveErr, "server error")
		assert.Zero(t, runnerFake.total())
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())
		assert.Zero(t, tickers.Load(), "bind failure admits no workers")
		require.Error(t, ds.db.Ping(), "failed serve closes the stack")
		lock, err := adaptsqlite.AcquireOwner(f.dbPath)
		require.NoError(t, err, "bind failure releases the owner lock")
		require.NoError(t, lock.Release())
	})

	t.Run("cancel_before_readiness", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		fixtureFreePort(t, f)
		var fetches, providerCalls, tickers atomic.Int32
		runnerFake := newRetryCountedRunner(f.claudeBin)
		fetchEntered := make(chan struct{})
		fetchReleaseCh := make(chan struct{})
		var fetchReleaseOnce sync.Once
		releaseFetch := func() { fetchReleaseOnce.Do(func() { close(fetchReleaseCh) }) }
		releaseFetchCh := func() <-chan struct{} { return fetchReleaseCh }
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.FetchTransport = blockingCatalogTransport(&fetches, fetchEntered, releaseFetchCh)
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		}
		bound := make(chan struct{})
		run, ds := admitServeRun(t, f, deps, false, nil, nil, func(ctx context.Context) {
			close(bound)
			<-ctx.Done()
		})
		t.Cleanup(func() {
			releaseFetch()
			_ = run.stop(t)
		})
		waitChannel(t, bound, "HTTP listener bind before cancellation")
		assert.Zero(t, runnerFake.total())
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())
		assert.Zero(t, tickers.Load())
		require.NoError(t, run.stop(t))
		assert.Zero(t, runnerFake.total(), "cancellation admits no probe")
		assert.Zero(t, fetches.Load(), "cancellation admits no fetch")
		assert.Zero(t, tickers.Load(), "cancellation admits no worker")
		require.Error(t, ds.db.Ping(), "cancelled serve closes the stack and joins workers")
		lock, err := adaptsqlite.AcquireOwner(f.dbPath)
		require.NoError(t, err, "cancellation releases the owner lock")
		require.NoError(t, lock.Release())
	})
}

func setStartupRunnerHeartbeat(t *testing.T, f *startupFixture) {
	t.Helper()
	b, err := os.ReadFile(f.configPath)
	require.NoError(t, err)
	old := "runners:\n  probeintervalseconds:"
	replacement := "runners:\n  heartbeatseconds: 1\n  suspectafterseconds: 2\n  lostafterseconds: 3\n  offerttlseconds: 2\n  probeintervalseconds:"
	require.Contains(t, string(b), old)
	require.NoError(t, os.WriteFile(f.configPath, []byte(strings.Replace(string(b), old, replacement, 1)), 0o600))
}

// TestRunnerStartupNoNetworkRoot is the slice root: the production stdio
// startup makes no harness launch, catalog fetch or provider call before the
// transport readiness boundary, and explicit operations refuse retryably
// without launching I/O until that boundary is reached.
func TestRunnerStartupNoNetworkRoot(t *testing.T) {
	t.Run("startup_and_idle", func(t *testing.T) {
		f := newStartupFixture(t, 60)
		setStartupRunnerHeartbeat(t, f)
		var fetches, providerCalls, invTickers, healthTickers, catalogTickers atomic.Int32
		hubTicks := make(chan struct{}, 16)
		drainTicks := make(chan struct{}, 16)
		runnerFake := newStartupCountedRunner("claude")
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.HubTickDone = func() {
			select {
			case hubTicks <- struct{}{}:
			default:
			}
		}
		deps.DrainTickDone = func() {
			select {
			case drainTicks <- struct{}{}:
			default:
			}
		}
		deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) {
			invTickers.Add(1)
			return make(chan time.Time), func() {}
		}
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) {
			healthTickers.Add(1)
			return make(chan time.Time), func() {}
		}
		deps.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			catalogTickers.Add(1)
			return make(chan time.Time), func() {}
		}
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
		assert.Zero(t, catalogTickers.Load(), "standalone MCP registers no catalog ticker before the handshake")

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
		// Observe the automatic Hub loop and the Drain notifier wake through
		// the real workers started by Start, not only the direct Ticks above.
		dropTick := func(ch chan struct{}) {
			for {
				select {
				case <-ch:
				default:
					return
				}
			}
		}
		dropTick(hubTicks)
		dropTick(drainTicks)
		select {
		case <-hubTicks:
		case <-time.After(5 * time.Second):
			t.Fatal("automatic Hub worker pass did not complete while idle")
		}
		ds.runners.notifier.Notify()
		select {
		case <-drainTicks:
		case <-time.After(5 * time.Second):
			t.Fatal("automatic Drain worker pass did not complete while idle")
		}
		assert.Zero(t, runnerFake.total(), "automatic Hub/Drain passes trigger no detection")
		assert.Zero(t, fetches.Load())
		assert.Zero(t, providerCalls.Load())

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
		assert.Zero(t, catalogTickers.Load(), "the stdio handshake registers no catalog ticker")
		// Repeated notifications on the real stdio transport must not start a
		// second inventory or monitor worker while the first launch is held.
		pipe.initialized()
		pipe.initialized()
		select {
		case call := <-runnerFake.entered:
			t.Fatalf("repeated initialized notification launched duplicate inventory: %+v", call)
		case <-time.After(250 * time.Millisecond):
		}
		assert.Equal(t, 1, runnerFake.total(), "repeated initialized notifications do not duplicate inventory")
		assert.Zero(t, catalogTickers.Load(), "repeated initialized notifications register no catalog ticker")
		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)
		require.Eventually(t, func() bool { return invTickers.Load() == 1 }, 2*time.Second, 10*time.Millisecond, "one inventory worker ticker")
		require.Eventually(t, func() bool { return healthTickers.Load() == 1 }, 2*time.Second, 10*time.Millisecond, "one health worker ticker")
		// Drain the remaining launches of the single initial inventory pass
		// (Claude then Codex detection) before measuring repeated notifications.
		drainEntered := func() {
			for {
				select {
				case <-runnerFake.entered:
				default:
					return
				}
			}
		}
		drainEntered()
		baselineLaunches := runnerFake.total()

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
		pipe.initialized()
		pipe.initialized()
		after := pipe.call("list-after", "runner_list", map[string]any{}, 2*time.Second)
		require.False(t, after.IsError, after.Text)
		assert.Contains(t, after.Text, "claude-code")
		select {
		case call := <-runnerFake.entered:
			t.Fatalf("post-ready repeated notification or tool activity launched duplicate inventory: %+v", call)
		case <-time.After(250 * time.Millisecond):
		}
		assert.Equal(t, baselineLaunches, runnerFake.total(), "repeated initialized notifications and list activity do not duplicate inventory")
		assert.Equal(t, int32(1), invTickers.Load(), "only one inventory worker ticker exists")
		assert.Equal(t, int32(1), healthTickers.Load(), "only one health worker ticker exists")
		assert.Zero(t, fetches.Load(), "standalone MCP registers no automatic catalog loop")
		assert.Zero(t, catalogTickers.Load(), "standalone MCP registers no scheduled catalog ticker")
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
		healthTicks := make(chan time.Time)
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) { return healthTicks, func() {} }
		ds, err := startMCPStack(context.Background(), f.configPath, deps)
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
		// Reads keep working without initialization, and both carry the boot's
		// pending registration object for the known persisted row.
		earlyList := pipe.call("list-early", "runner_list", map[string]any{}, 3*time.Second)
		require.False(t, earlyList.IsError, earlyList.Text)
		var earlyListBody map[string]any
		require.NoError(t, json.Unmarshal([]byte(earlyList.Text), &earlyListBody))
		earlyListReg := registrationFromBody(t, earlyListBody)
		assert.Equal(t, "pending", earlyListReg.State)
		assert.Contains(t, runnerListIDs(t, earlyListBody), "builtin")
		earlyGet := pipe.call("get-early", "runner_get", map[string]any{"id": "builtin"}, 3*time.Second)
		require.False(t, earlyGet.IsError, earlyGet.Text)
		var earlyGetBody map[string]any
		require.NoError(t, json.Unmarshal([]byte(earlyGet.Text), &earlyGetBody))
		assert.Equal(t, earlyListReg.Raw, registrationFromBody(t, earlyGetBody).Raw)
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
		// The admitted monitor's automatic built-in checks wait for first
		// registration. An unbuffered tick send blocks until the loop has
		// completed a Tick and returned to select, so two sends prove the
		// immediate and a real interval pass both ran while still pending.
		for i := 0; i < 2; i++ {
			select {
			case healthTicks <- time.Now():
			case <-time.After(5 * time.Second):
				t.Fatalf("monitor tick %d did not complete", i+1)
			}
		}
		vers, auth := runnerFake.counts()
		codexVers, codexLogin := runnerFake.codexCounts()
		assert.Equal(t, 1, vers, "only the held inventory version launch")
		assert.Zero(t, auth, "automatic monitor deferred built-in auth probes before first registration")
		assert.Zero(t, codexVers, "automatic monitor deferred Codex version probing before first registration")
		assert.Zero(t, codexLogin)
		assert.Equal(t, 1, runnerFake.total(), "automatic version launch is held; the monitor deferred its probes")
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
		setStartupRunnerHeartbeat(t, f)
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
		hubTicks := make(chan struct{}, 16)
		drainTicks := make(chan struct{}, 16)
		deps := f.deps(runnerFake, &fetches, &providerCalls)
		deps.HubTickDone = func() {
			select {
			case hubTicks <- struct{}{}:
			default:
			}
		}
		deps.DrainTickDone = func() {
			select {
			case drainTicks <- struct{}{}:
			default:
			}
		}
		ds, err := startMCPStack(context.Background(), f.configPath, deps)
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(context.Background()) })
		admin := adminCtxForLocalUser(t, ds)
		healthBefore, err := ds.runners.registry.GetSource(admin, rwAnthropic)
		require.NoError(t, err)
		assert.Equal(t, runner.CapacityExhausted, healthBefore.Health.Capacity)
		require.NotNil(t, healthBefore.Health.ResetAt)

		dropTick := func(ch chan struct{}) {
			for {
				select {
				case <-ch:
				default:
					return
				}
			}
		}
		observeIdlePasses := func(label string) {
			t.Helper()
			dropTick(hubTicks)
			select {
			case <-hubTicks:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: automatic Hub worker pass did not complete", label)
			}
			dropTick(drainTicks)
			ds.runners.notifier.Notify()
			select {
			case <-drainTicks:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: automatic Drain worker pass did not complete", label)
			}
		}

		assertIdleHealth := func(label string) {
			t.Helper()
			vers, auth := runnerFake.counts()
			assert.Zero(t, vers, label)
			assert.Zero(t, auth, label+": no automatic auth probe before readiness")
			codexVers, codexLogin := runnerFake.codexCounts()
			assert.Zero(t, codexVers, label)
			assert.Zero(t, codexLogin, label)
			assert.Zero(t, runnerFake.total(), label)
			assert.Zero(t, fetches.Load(), label)
			assert.Zero(t, providerCalls.Load(), label)
			_, statErr := os.Stat(f.sentinelLog)
			assert.True(t, os.IsNotExist(statErr), label)
			still, err := ds.runners.registry.GetSource(admin, rwAnthropic)
			require.NoError(t, err)
			assert.Equal(t, healthBefore.Health.Capacity, still.Health.Capacity, label)
			assert.Equal(t, healthBefore.Health.ResetAt, still.Health.ResetAt, label)
			assert.Equal(t, healthBefore.Health.Revision, still.Health.Revision, label)
		}

		// Automatic Hub and Drain worker passes run while readiness is withheld;
		// nothing probes or advances the persisted exhausted row.
		idleStart := time.Now()
		observeIdlePasses("before notification")
		assertIdleHealth("before notification")

		pipe := startStartupPipe(t, ds)
		pipe.initialize(2 * time.Second)
		// Wait past the configured five-second health interval while initialized
		// readiness is still withheld.
		for time.Since(idleStart) < 5*time.Second {
			observeIdlePasses("after initialize before initialized")
		}
		assert.GreaterOrEqual(t, time.Since(idleStart), 5*time.Second, "configured health interval elapsed before readiness")
		assertIdleHealth("after configured health interval before initialized")
		pipe.initialized()
		<-runnerFake.entered
		runnerFake.Release()
		awaitStartupRegistration(t, ds, 10*time.Second)
		require.Eventually(t, func() bool {
			_, auth := runnerFake.counts()
			return auth > 0
		}, 10*time.Second, 20*time.Millisecond, "the admitted monitor probes the known subscription source")
		vers, auth := runnerFake.counts()
		assert.GreaterOrEqual(t, vers, 1)
		assert.GreaterOrEqual(t, auth, 1)
	})

	t.Run("registration_retry", func(t *testing.T) {
		markerDir := t.TempDir()
		markerPath := filepath.Join(markerDir, "private-registration-note")
		markerNote := "arbitron-noncredential-registration-marker"
		marker := markerNote + " " + markerPath + " arbitrary detail"

		t.Run("fresh_database", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			enableFixtureDebugLogging(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ctx, cancel := context.WithCancel(context.Background())
			ds, err := startMCPStack(ctx, f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() {
				cancel()
				ds.Close(context.Background())
			})
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)

			// Pre-handshake reads through both real surfaces: known empty
			// inventory, pending registration, existing not-found envelopes.
			code, restList, restListText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners")
			require.Equal(t, http.StatusOK, code, restListText)
			restReg := registrationFromBody(t, restList)
			assert.Equal(t, "pending", restReg.State)
			assert.Empty(t, restReg.LastError)
			assert.Empty(t, runnerListIDs(t, restList))
			mcpIsErr, mcpList, mcpListText := mcpRunnerTool(t, ds, admin, "runner_list", map[string]any{})
			require.False(t, mcpIsErr, mcpListText)
			mcpReg := registrationFromBody(t, mcpList)
			assert.Equal(t, restReg.Raw, mcpReg.Raw, "REST and MCP list report the same registration")
			assert.Empty(t, runnerListIDs(t, mcpList))

			code, restMissing, restMissingText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusNotFound, code, restMissingText)
			assert.Equal(t, "NOT_FOUND", restMissing["code"])
			assert.Equal(t, "runner not found", restMissing["error"])
			assert.Equal(t, restReg.Raw, registrationFromBody(t, restMissing).Raw, "built-in not-found carries the same registration object")
			mcpIsErr, mcpMissing, mcpMissingText := mcpRunnerTool(t, ds, admin, "runner_get", map[string]any{"id": "builtin"})
			require.True(t, mcpIsErr, mcpMissingText)
			errObj, ok := mcpMissing["error"].(map[string]any)
			require.True(t, ok, mcpMissingText)
			assert.Equal(t, "NOT_FOUND", errObj["code"])
			assert.Equal(t, "runner not found", errObj["message"])
			assert.Equal(t, restReg.Raw, registrationFromBody(t, mcpMissing).Raw)

			_, restRemote, restRemoteText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/remote-absent")
			assert.Equal(t, "NOT_FOUND", restRemote["code"])
			_, hasReg := restRemote["registration"]
			assert.False(t, hasReg, "an unrelated missing remote runner does not disclose registration: %s", restRemoteText)
			mcpIsErr, mcpRemote, mcpRemoteText := mcpRunnerTool(t, ds, admin, "runner_get", map[string]any{"id": "remote-absent"})
			require.True(t, mcpIsErr, mcpRemoteText)
			_, hasReg = mcpRemote["registration"]
			assert.False(t, hasReg, "MCP unrelated missing remote runner does not disclose registration: %s", mcpRemoteText)

			pipe.initialize(2 * time.Second)
			before := pipe.call("status-pre-init", "runner_list", map[string]any{}, 2*time.Second)
			require.False(t, before.IsError, before.Text)
			var preInitBody map[string]any
			require.NoError(t, json.Unmarshal([]byte(before.Text), &preInitBody))
			assert.Equal(t, restReg.Raw, registrationFromBody(t, preInitBody).Raw, "notification has not yet been sent")

			// Fault every built-in runner insert/upsert, hold detection, then
			// admit the production worker with the initialized notification.
			dropRunnerFault := installBuiltinRunnerFault(t, ds.db, marker)
			runnerFake.SetHold(true)
			pipe.initialized()
			held := runnerFake.waitHeld(t, 5*time.Second)
			assert.Equal(t, "--version", strings.Join(held.Args, " "))
			assert.Equal(t, 1, runnerFake.claudeVersions())

			// Reads complete during the active Sync and never start a probe.
			code, activeList, activeText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners")
			require.Equal(t, http.StatusOK, code, activeText)
			assert.Equal(t, "pending", registrationFromBody(t, activeList).State)
			mcpIsErr, activeMCP, activeMCPText := mcpRunnerTool(t, ds, admin, "runner_list", map[string]any{})
			require.False(t, mcpIsErr, activeMCPText)
			assert.Equal(t, "pending", registrationFromBody(t, activeMCP).State)
			pipeList := pipe.call("active-list", "runner_list", map[string]any{}, 2*time.Second)
			require.False(t, pipeList.IsError, pipeList.Text)
			assert.Equal(t, 1, runnerFake.claudeVersions(), "reads do not launch detection")

			runnerFake.ReleaseOne()
			failedReg, failedList := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, failedReg.LastError, "failure is surfaced with a message")
			assert.Empty(t, runnerListIDs(t, failedList))
			code, failedDetail, failedDetailText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusNotFound, code, failedDetailText)
			assert.Equal(t, failedReg.Raw, registrationFromBody(t, failedDetail).Raw)
			mcpIsErr, failedGet, failedGetText := mcpRunnerTool(t, ds, admin, "runner_get", map[string]any{"id": "builtin"})
			require.True(t, mcpIsErr, failedGetText)
			errObj, ok = failedGet["error"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "NOT_FOUND", errObj["code"])
			assert.Equal(t, "runner not found", errObj["message"])
			assert.Equal(t, failedReg.Raw, registrationFromBody(t, failedGet).Raw)
			mcpIsErr, failedMCPList, failedMCPListText := mcpRunnerTool(t, ds, admin, "runner_list", map[string]any{})
			require.False(t, mcpIsErr, failedMCPListText)
			assert.Equal(t, failedReg.Raw, registrationFromBody(t, failedMCPList).Raw)
			assertNoFaultLeak(t, marker, markerPath, markerNote, restListText, mcpListText, restMissingText, mcpMissingText, restRemoteText, mcpRemoteText, activeText, activeMCPText, pipeList.Text, failedDetailText, failedGetText, failedMCPListText)

			// A second serialized attempt starts on the normal inventory tick;
			// reads stay prompt and do not launch probes while it is held.
			ticks <- time.Now()
			_ = runnerFake.waitHeld(t, 5*time.Second)
			assert.Equal(t, 2, runnerFake.claudeVersions())
			code, heldList, heldText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners")
			require.Equal(t, http.StatusOK, code, heldText)
			assert.Equal(t, "failing", registrationFromBody(t, heldList).State)
			mcpIsErr, _, heldMCPText := mcpRunnerTool(t, ds, admin, "runner_list", map[string]any{})
			require.False(t, mcpIsErr, heldMCPText)
			assert.Equal(t, 2, runnerFake.claudeVersions(), "reads never trigger another probe")
			runnerFake.ReleaseOne()
			// Buffer the next tick; it runs only after the held attempt finishes
			// failing while the fault is still installed.
			ticks <- time.Now()
			_ = runnerFake.waitHeld(t, 5*time.Second)
			assert.Equal(t, 3, runnerFake.claudeVersions(), "the normal tick retried the real Sync while failing")
			stillFailed, _ := waitRegistrationState(t, ds, admin, "failing", 2*time.Second)
			assert.NotEmpty(t, stillFailed.LastError)
			dropRunnerFault()
			runnerFake.ReleaseOne()
			readyReg, readyList := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, readyReg.LastError, "successful retry clears lastError")
			assert.Contains(t, runnerListIDs(t, readyList), "builtin")
			awaitStartupRegistration(t, ds, 5*time.Second)
			_, readyDetail, readyDetailText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			sourceIDs := runnerDetailSourceIDs(t, readyDetail)
			requireBuiltinSourceIDs(t, sourceIDs)
			assert.Equal(t, readyReg.Raw, registrationFromBody(t, readyDetail).Raw)
			mcpIsErr, readyMCPList, readyMCPListText := mcpRunnerTool(t, ds, admin, "runner_list", map[string]any{})
			require.False(t, mcpIsErr, readyMCPListText)
			assert.Equal(t, readyReg.Raw, registrationFromBody(t, readyMCPList).Raw)

			// A runner_sources fault after Upsert leaves the runner row and last
			// committed sources visible while state is failing.
			runnerFake.SetHold(false)
			dropSourceFault := installBuiltinSourceFault(t, ds.db, marker)
			ticks <- time.Now()
			sourceFailed, sourceFailedList := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, sourceFailed.LastError)
			assert.Contains(t, runnerListIDs(t, sourceFailedList), "builtin", "the runner row survives a source replacement failure")
			_, sourceDetail, sourceDetailText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			readySince, sinceErr := time.Parse(time.RFC3339, readyReg.Since)
			require.NoError(t, sinceErr)
			failedSince, sinceErr := time.Parse(time.RFC3339, sourceFailed.Since)
			require.NoError(t, sinceErr)
			assert.False(t, failedSince.Before(readySince), "ready -> failing never moves since backwards")
			assert.ElementsMatch(t, sourceIDs, runnerDetailSourceIDs(t, sourceDetail), "ReplaceSources is transactional; last committed sources survive")
			assert.Equal(t, sourceFailed.Raw, registrationFromBody(t, sourceDetail).Raw)
			mcpIsErr, sourceMCP, sourceMCPText := mcpRunnerTool(t, ds, admin, "runner_get", map[string]any{"id": "builtin"})
			require.False(t, mcpIsErr, sourceMCPText)
			assert.Equal(t, sourceFailed.Raw, registrationFromBody(t, sourceMCP).Raw)
			dropSourceFault()
			ticks <- time.Now()
			restoredReg, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restoredReg.LastError)
			select {
			case <-ds.runners.registration.FirstSuccess():
			default:
				t.Fatal("first-success signal must remain closed after later refresh failures")
			}

			logs, err := os.ReadFile(filepath.Join(f.root, "arbitron.log"))
			require.NoError(t, err)
			assertNoFaultLeak(t, marker, markerPath, markerNote, string(logs), heldText, heldMCPText, readyDetailText, readyMCPListText, sourceDetailText, sourceMCPText)
		})

		t.Run("persisted_inventory", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			enableFixtureDebugLogging(t, f)
			// Establish a complete real inventory on an earlier admitted boot.
			var f1, p1 atomic.Int32
			firstRunner := newRetryCountedRunner(f.claudeBin)
			ds1, err := startMCPStack(context.Background(), f.configPath, f.deps(firstRunner, &f1, &p1))
			require.NoError(t, err)
			pipe1 := startStartupPipe(t, ds1)
			pipe1.initialize(2 * time.Second)
			pipe1.initialized()
			awaitStartupRegistration(t, ds1, 5*time.Second)
			admin1 := adminCtxForLocalUser(t, ds1)
			_, persistedDetail, persistedDetailText := restRunnerRequest(t, ds1, admin1, http.MethodGet, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusOK, http.StatusOK, persistedDetailText)
			persistedSources := runnerDetailSourceIDs(t, persistedDetail)
			requireBuiltinSourceIDs(t, persistedSources)
			pipe1.close()
			ds1.Close(context.Background())

			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ds, err := startMCPStack(context.Background(), f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() { ds.Close(context.Background()) })
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)

			code, preList, preText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners")
			require.Equal(t, http.StatusOK, code, preText)
			preReg := registrationFromBody(t, preList)
			assert.Equal(t, "pending", preReg.State, "no persisted row marks this boot ready")
			assert.Contains(t, runnerListIDs(t, preList), "builtin")

			dropRunnerFault := installBuiltinRunnerFault(t, ds.db, marker)
			pipe.initialize(2 * time.Second)
			pipe.initialized()
			failedReg, failedList := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, failedReg.LastError)
			assert.Contains(t, runnerListIDs(t, failedList), "builtin", "previous rows remain visible while failing")
			code, failedDetail, failedDetailText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			require.Equal(t, http.StatusOK, code, failedDetailText)
			assert.Equal(t, failedReg.Raw, registrationFromBody(t, failedDetail).Raw)
			assert.ElementsMatch(t, persistedSources, runnerDetailSourceIDs(t, failedDetail), "known previous sources remain visible before first success")
			mcpIsErr, failedMCP, failedMCPText := mcpRunnerTool(t, ds, admin, "runner_get", map[string]any{"id": "builtin"})
			require.False(t, mcpIsErr, failedMCPText)
			assert.Equal(t, failedReg.Raw, registrationFromBody(t, failedMCP).Raw)
			select {
			case <-ds.runners.registration.FirstSuccess():
				t.Fatal("first success must stay open before the first successful Sync")
			default:
			}

			dropRunnerFault()
			ticks <- time.Now()
			readyReg, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, readyReg.LastError)
			awaitStartupRegistration(t, ds, 5*time.Second)
			_, readyDetail, readyDetailText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			committedSources := runnerDetailSourceIDs(t, readyDetail)
			requireBuiltinSourceIDs(t, committedSources)

			// A later periodic ReplaceSources failure changes only status/error;
			// the first-success signal remains closed and committed facts remain.
			dropSourceFault := installBuiltinSourceFault(t, ds.db, marker)
			ticks <- time.Now()
			laterFailed, _ := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, laterFailed.LastError)
			select {
			case <-ds.runners.registration.FirstSuccess():
			default:
				t.Fatal("post-success refresh failure must leave first success closed")
			}
			_, failedSourcesDetail, failedSourcesText := restRunnerRequest(t, ds, admin, http.MethodGet, "/api/v1/runners/builtin")
			assert.ElementsMatch(t, committedSources, runnerDetailSourceIDs(t, failedSourcesDetail))
			assert.Equal(t, laterFailed.Raw, registrationFromBody(t, failedSourcesDetail).Raw)
			dropSourceFault()
			ticks <- time.Now()
			restoredReg, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restoredReg.LastError)

			logs, err := os.ReadFile(filepath.Join(f.root, "arbitron.log"))
			require.NoError(t, err)
			assertNoFaultLeak(t, marker, markerPath, markerNote, string(logs), preText, failedDetailText, failedMCPText, readyDetailText, failedSourcesText)
		})

		t.Run("dispatch_waits_for_registration", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			writeStartupKeylessWorkflow(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ctx, cancel := context.WithCancel(context.Background())
			ds, err := startMCPStack(ctx, f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() {
				cancel()
				ds.Close(context.Background())
			})
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)

			// Pending before readiness: a real keyless workflow is queued through
			// the routed chat port but launches no detection and executes nothing.
			id, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			pendingJob := waitStartupWait(t, ds, id, true, 5*time.Second)
			assert.Equal(t, runner.WaitCapacity, pendingJob.Wait.Kind)
			assert.Zero(t, runnerFake.total(), "pending dispatch launches no detection")
			assert.Zero(t, startupAttemptCount(t, ds, pendingJob.ID), "no slot or offer is taken")
			require.Eventually(t, func() bool {
				st, ok := rwExecutionOf(admin, ds, id)
				return ok && st.State == instance.ExecWaitingCapacity
			}, 5*time.Second, 20*time.Millisecond)
			assert.Equal(t, 0, rwCountJobs(ds.db, "state IN ('offered','running')"))

			// Fault every runner upsert and hold detection. Repeated failing
			// retries leave the same queued logical job and workflow attempt.
			dropRunnerFault := installBuiltinRunnerFault(t, ds.db, "arbitron-task3-marker")
			runnerFake.SetHold(true)
			pipe.initialize(2 * time.Second)
			assert.Zero(t, runnerFake.total(), "initialize alone admits nothing")
			pipe.initialized()
			_ = runnerFake.waitHeld(t, 5*time.Second)
			runnerFake.ReleaseOne()
			waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			for i := 0; i < 2; i++ {
				ticks <- time.Now()
				_ = runnerFake.waitHeld(t, 5*time.Second)
				runnerFake.ReleaseOne()
				require.Eventually(t, func() bool {
					j := startupJobsByNode(t, ds, id)["ask"]
					return j.State == runner.JobQueued && j.ID == pendingJob.ID
				}, 3*time.Second, 10*time.Millisecond)
				assert.Zero(t, startupAttemptCount(t, ds, pendingJob.ID), "failing registration never offers the job")
				assert.Equal(t, "failing", mustRegistrationState(t, ds, admin))
			}
			assert.Equal(t, 3, runnerFake.claudeVersions(), "the production interval retried the real Sync")
			assert.Equal(t, pendingJob.ID, startupJobsByNode(t, ds, id)["ask"].ID, "same queued logical job")

			// Remove the fault and drive the normal interval: readiness wakes the
			// real dispatcher before its safety recheck and the workflow completes.
			dropRunnerFault()
			runnerFake.SetHold(false)
			started := time.Now()
			ticks <- time.Now()
			awaitStartupRegistration(t, ds, 5*time.Second)
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, id).State)
			assert.Less(t, time.Since(started), 10*time.Second, "notify wakes dispatch before the 30s recheck")
			byNode := requireStartupJobsCompleted(t, ds, id)
			assert.Equal(t, pendingJob.ID, byNode["ask"].ID)
			execs, err := ds.nodeExecRepo.ListByInstance(admin, id)
			require.NoError(t, err)
			byExec := map[string]instance.NodeExecution{}
			for _, e := range execs {
				byExec[e.NodeID] = e
			}
			assert.Equal(t, map[string]any{"response": "ok"}, byExec["ask"].Output)
			assert.Equal(t, map[string]any{"answer": float64(42)}, byExec["run"].Output)
			require.NotNil(t, byExec["ask"].RunnerID)
			assert.Equal(t, "builtin", *byExec["ask"].RunnerID)

			// The first placement sees the complete inventory: detected harness
			// versions and unavailable reasons for missing local harnesses.
			rn, sources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
			require.NoError(t, err)
			assert.Equal(t, "2.1.330", rn.HarnessVersions["claude-code"])
			assert.Equal(t, "0.163.0", rn.HarnessVersions["codex"])
			srcByID := map[runner.SourceID]runner.Source{}
			for _, src := range sources {
				srcByID[src.ID] = src
			}
			assert.True(t, srcByID[rwAnthropic].UnavailableReason == "")
			assert.Equal(t, "harness_not_found", string(srcByID[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredLocalHarness, "pi")].UnavailableReason))
			assert.Equal(t, "harness_not_found", string(srcByID[runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredLocalHarness, "opencode")].UnavailableReason))
		})

		t.Run("dispatch_registration_timeout_abandons", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			setStartupLLMTimeout(t, f, 1)
			writeStartupKeylessWorkflow(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
			require.NoError(t, err)
			t.Cleanup(func() { ds.Close(context.Background()) })
			admin := adminCtxForLocalUser(t, ds)
			id, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			job := waitStartupWait(t, ds, id, true, 5*time.Second)
			require.Eventually(t, func() bool {
				j := startupJobsByNode(t, ds, id)["ask"]
				return j.ID == job.ID && j.State == runner.JobFailed && j.Wait == nil
			}, 4*time.Second, 20*time.Millisecond, "configured registration wait timeout abandons the intent")
			assert.Zero(t, startupAttemptCount(t, ds, job.ID), "timeout consumes no offer or transient attempt")
			assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
			assert.Zero(t, runnerFake.total(), "expiry launches no detection")
		})

		t.Run("dispatch_registration_cancel_abandons", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			writeStartupKeylessWorkflow(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			ds, err := startMCPStack(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
			require.NoError(t, err)
			t.Cleanup(func() { ds.Close(context.Background()) })
			admin := adminCtxForLocalUser(t, ds)
			id, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			job := waitStartupWait(t, ds, id, true, 5*time.Second)
			require.NoError(t, ds.eng.Cancel(admin, id))
			require.Eventually(t, func() bool {
				j := startupJobsByNode(t, ds, id)["ask"]
				return j.ID == job.ID && j.State == runner.JobFailed && j.Wait == nil
			}, 4*time.Second, 20*time.Millisecond)
			assert.Zero(t, startupAttemptCount(t, ds, job.ID))
			assert.Zero(t, rwCountJobs(ds.db, "state IN ('offered','running')"))
			assert.Zero(t, runnerFake.total())
		})

		t.Run("post_ready_refresh_failure", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			writeStartupKeylessWorkflow(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ctx, cancel := context.WithCancel(context.Background())
			ds, err := startMCPStack(ctx, f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() {
				cancel()
				ds.Close(context.Background())
			})
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)
			pipe.initialize(2 * time.Second)
			pipe.initialized()
			awaitStartupRegistration(t, ds, 5*time.Second)
			waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			_, committedSources, err := ds.runners.registry.GetRunner(admin, runner.BuiltInRunnerID)
			require.NoError(t, err)

			// Control job completes before any refresh failure.
			controlID, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, controlID).State)
			requireStartupJobsCompleted(t, ds, controlID)

			dropSourceFault := installBuiltinSourceFault(t, ds.db, "arbitron-task3-source-marker")
			ticks <- time.Now()
			failedReg, _ := waitRegistrationState(t, ds, admin, "failing", 5*time.Second)
			assert.NotEmpty(t, failedReg.LastError)
			// Hold the fault across another inventory tick.
			ticks <- time.Now()
			require.Eventually(t, func() bool {
				return mustRegistrationState(t, ds, admin) == "failing"
			}, 3*time.Second, 10*time.Millisecond)

			// A new job on the last committed eligible source still offers,
			// executes and completes while the reported refresh stays failing.
			jobID, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, jobID).State)
			byNode := requireStartupJobsCompleted(t, ds, jobID)
			assert.Equal(t, rwAnthropic, byNode["ask"].SourceID)
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin))
			still, err := ds.runners.registry.GetSource(admin, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredAnthropicSubscription, ""))
			require.NoError(t, err)
			_ = committedSources
			assert.True(t, still.UnavailableReason == "")

			dropSourceFault()
			ticks <- time.Now()
			restored, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restored.LastError)
		})

		t.Run("post_ready_refresh_failure_ordinary_wait", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			setStartupLLMTimeout(t, f, 1)
			writeStartupKeylessWorkflow(t, f)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ctx, cancel := context.WithCancel(context.Background())
			ds, err := startMCPStack(ctx, f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() {
				cancel()
				ds.Close(context.Background())
			})
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)
			pipe.initialize(2 * time.Second)
			pipe.initialized()
			awaitStartupRegistration(t, ds, 5*time.Second)
			waitRegistrationState(t, ds, admin, "ready", 5*time.Second)

			require.NoError(t, ds.runners.service.Cordon(admin, runner.BuiltInRunnerID))
			waitingID, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			waitingJob := waitStartupWait(t, ds, waitingID, false, 5*time.Second)
			assert.NotContains(t, waitingJob.Wait.Detail, "registration")
			assert.Zero(t, startupAttemptCount(t, ds, waitingJob.ID))

			dropSourceFault := installBuiltinSourceFault(t, ds.db, "arbitron-task3-wait-marker")
			ticks <- time.Now()
			waitRegistrationState(t, ds, admin, "failing", 5*time.Second)

			// Hold the constraint past the configured 1s operation timeout: an
			// ordinary capacity wait never inherits the registration budget.
			time.Sleep(1300 * time.Millisecond)
			stillWaiting := startupJobsByNode(t, ds, waitingID)["ask"]
			assert.Equal(t, waitingJob.ID, stillWaiting.ID, "same queued intent")
			assert.Equal(t, runner.JobQueued, stillWaiting.State, "ordinary wait is not abandoned")
			require.NotNil(t, stillWaiting.Wait)
			assert.NotContains(t, stillWaiting.Wait.Detail, "registration")
			assert.Zero(t, startupAttemptCount(t, ds, waitingJob.ID))
			assert.Zero(t, rwCountJobs(ds.db, "run_id = '"+waitingID.String()+"' AND state IN ('offered','running')"))
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin))

			// Release only the operator constraint while the refresh still fails.
			require.NoError(t, ds.runners.service.Uncordon(admin, runner.BuiltInRunnerID))
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, waitingID).State)
			requireStartupJobsCompleted(t, ds, waitingID)
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin), "completion does not clear the refresh failure")

			dropSourceFault()
			ticks <- time.Now()
			restored, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restored.LastError)
		})

		t.Run("post_ready_refresh_failure_slot_wait", func(t *testing.T) {
			f := newStartupFixture(t, 5)
			setStartupLLMTimeout(t, f, 1)
			writeStartupKeylessWorkflow(t, f)
			writeWorkflow(t, f.workspace, "startup-slot-holder", `{
  "name": "startup-slot-holder", "description": "hold the only runner slot", "inputs": [
    {"name": "gateDir", "type": "string", "description": "gate directory", "required": true}
  ],
  "nodes": [
    {"id": "hold", "type": "tool_call", "entrypoint": true,
     "config": {"command": "/bin/sh", "args": ["-c", "printf '' > \"$1/hold.reached\"; while [ ! -f \"$1/hold.release\" ]; do /bin/sleep 0.05; done; printf '{}'", "sh", "{{gateDir}}"], "timeoutSeconds": 30}}
  ],
  "edges": []
}`)
			var fetches, providerCalls atomic.Int32
			runnerFake := newRetryCountedRunner(f.claudeBin)
			deps := f.deps(runnerFake, &fetches, &providerCalls)
			ticks := make(chan time.Time, 16)
			deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
			ctx, cancel := context.WithCancel(context.Background())
			ds, err := startMCPStack(ctx, f.configPath, deps)
			require.NoError(t, err)
			t.Cleanup(func() {
				cancel()
				ds.Close(context.Background())
			})
			gateDir := f.root
			t.Cleanup(func() { _ = os.WriteFile(filepath.Join(gateDir, "hold.release"), nil, 0o600) })
			admin := adminCtxForLocalUser(t, ds)
			pipe := startStartupPipe(t, ds)
			pipe.initialize(2 * time.Second)
			pipe.initialized()
			awaitStartupRegistration(t, ds, 5*time.Second)
			waitRegistrationState(t, ds, admin, "ready", 5*time.Second)

			limit := 1
			_, err = ds.runners.service.Update(admin, runner.BuiltInRunnerID, runner.RunnerConfigPatch{StepLimit: &limit})
			require.NoError(t, err)
			holderID, _, err := ds.eng.Trigger(admin, "startup-slot-holder", map[string]any{"gateDir": gateDir}, "normal")
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				_, err := os.Stat(filepath.Join(gateDir, "hold.reached"))
				return err == nil
			}, 5*time.Second, 10*time.Millisecond, "the holder process reaches its gate")
			require.Eventually(t, func() bool {
				for _, j := range startupJobs(t, ds, holderID) {
					if j.State == runner.JobRunning {
						return true
					}
				}
				return false
			}, 3*time.Second, 10*time.Millisecond, "the holder job holds the only slot")

			waitingID, _, err := ds.eng.Trigger(admin, startupKeylessWorkflow, map[string]any{}, "normal")
			require.NoError(t, err)
			waitingJob := waitStartupWait(t, ds, waitingID, false, 5*time.Second)
			assert.Equal(t, runner.WaitSlot, waitingJob.Wait.Kind, "ordinary slot wait")
			assert.NotContains(t, waitingJob.Wait.Detail, "registration")
			assert.Zero(t, startupAttemptCount(t, ds, waitingJob.ID))
			require.Eventually(t, func() bool {
				st, ok := rwExecutionOf(admin, ds, waitingID)
				return ok && st.State == instance.ExecQueuedSlot
			}, 3*time.Second, 20*time.Millisecond)

			dropSourceFault := installBuiltinSourceFault(t, ds.db, "arbitron-task3-slot-wait-marker")
			ticks <- time.Now()
			waitRegistrationState(t, ds, admin, "failing", 5*time.Second)

			// Hold the slot constraint past the configured 1s operation timeout:
			// an ordinary slot wait never inherits the registration budget.
			time.Sleep(1300 * time.Millisecond)
			stillWaiting := startupJobsByNode(t, ds, waitingID)["ask"]
			assert.Equal(t, waitingJob.ID, stillWaiting.ID, "same queued intent")
			assert.Equal(t, runner.JobQueued, stillWaiting.State, "ordinary slot wait is not abandoned")
			require.NotNil(t, stillWaiting.Wait)
			assert.Equal(t, runner.WaitSlot, stillWaiting.Wait.Kind)
			assert.NotContains(t, stillWaiting.Wait.Detail, "registration")
			assert.Zero(t, startupAttemptCount(t, ds, waitingJob.ID))
			assert.Zero(t, rwCountJobs(ds.db, "run_id = '"+waitingID.String()+"' AND state IN ('offered','running')"))
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin))
			st, ok := rwExecutionOf(admin, ds, waitingID)
			require.True(t, ok)
			assert.Equal(t, instance.ExecQueuedSlot, st.State)

			// Release the held execution while refresh still fails.
			require.NoError(t, os.WriteFile(filepath.Join(gateDir, "hold.release"), nil, 0o600))
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, holderID).State)
			require.Equal(t, instance.StateCompleted, waitTerminal(t, ds, waitingID).State)
			requireStartupJobsCompleted(t, ds, waitingID)
			assert.Equal(t, "failing", mustRegistrationState(t, ds, admin), "completion does not clear the refresh failure")

			dropSourceFault()
			ticks <- time.Now()
			restored, _ := waitRegistrationState(t, ds, admin, "ready", 5*time.Second)
			assert.Empty(t, restored.LastError)
		})
	})
}

func mustRegistrationState(t *testing.T, ds *domainStack, base context.Context) string {
	t.Helper()
	code, body, raw := restRunnerRequest(t, ds, base, http.MethodGet, "/api/v1/runners")
	require.Equal(t, http.StatusOK, code, raw)
	return registrationFromBody(t, body).State
}

func TestRunnerStartupCancelledBeforeReadinessDoesNotAdmit(t *testing.T) {
	f := newStartupFixture(t, 60)
	var fetches, providerCalls, invTickers, healthTickers atomic.Int32
	runnerFake := newStartupCountedRunner("claude")
	deps := f.deps(runnerFake, &fetches, &providerCalls)
	deps.RunnerTicker = func(time.Duration) (<-chan time.Time, func()) {
		invTickers.Add(1)
		return make(chan time.Time), func() {}
	}
	deps.RunnerHealthTicker = func(time.Duration) (<-chan time.Time, func()) {
		healthTickers.Add(1)
		return make(chan time.Time), func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ds, err := startMCPStack(ctx, f.configPath, deps)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	assert.Zero(t, runnerFake.total())

	cancel()
	select {
	case <-ds.lifecycleContext().Done():
	case <-time.After(2 * time.Second):
		t.Fatal("lifecycle context did not cancel")
	}
	ds.startReadyWorkers(ds.lifecycleContext())
	assert.False(t, ds.transportReady(), "a cancelled lifecycle context never publishes readiness")
	assert.Equal(t, runner.RegistrationPending, ds.runners.registration.Status().State)
	select {
	case call := <-runnerFake.entered:
		t.Fatalf("cancelled readiness admitted a probe: %+v", call)
	case <-time.After(300 * time.Millisecond):
	}
	assert.Zero(t, runnerFake.total(), "cancelled readiness launches no harness")
	assert.Zero(t, invTickers.Load(), "cancelled readiness starts no inventory worker")
	assert.Zero(t, healthTickers.Load(), "cancelled readiness starts no health worker")
}
