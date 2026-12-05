package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

const (
	arbRootSecret = "sk-test-SYNTHETIC-0001"
	arbRootModel  = "deepseek-v4-flash"

	arbChatManifest = `{"name":"arb-chat","description":"root e2e interactive","inputs":[],
"nodes":[{"id":"chat","type":"interactive_llm","entrypoint":true,
"config":{"model_profile":"e2e-chat","templateFile":"templates/p.md","orchestrationFile":"templates/o.md"}}],"edges":[]}`
	arbTimerManifest = `{"name":"arb-timer","description":"root e2e timer","inputs":[],
"nodes":[{"id":"wait","type":"timer_delay","entrypoint":true,"config":{"durationSeconds":"3600"}},
{"id":"after","type":"transform","config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],
"edges":[{"source":"wait","target":"after"}]}`
	arbFlakyManifest = `{"name":"arb-flaky","description":"root e2e retry","inputs":[],
"nodes":[{"id":"gate","type":"script","entrypoint":true,"config":{"scriptFile":"scripts/gate.sh","interpreter":"/bin/sh","timeoutSeconds":30}}],"edges":[]}`
	arbQuickManifest = `{"name":"arb-quick","description":"root e2e rerun and layout","inputs":[],
"nodes":[{"id":"set","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"done","operation":"set","value":true}]}}],"edges":[]}`

	arbGateScript = "#!/bin/sh\nif [ -f ./go-ahead ]; then echo '{\"ok\":true}'; exit 0; fi\necho 'deliberate failure: no go-ahead' >&2\nexit 3\n"
	arbPrompt     = "You are the root e2e assistant. Answer briefly.\n"
	arbOrchestr   = "orchestrate the root e2e conversation\n"
	arbLibHelper  = "#!/bin/sh\necho root-e2e-helper\n"
	arbLegacyNote = "# Legacy notes\n\nOld runs called\nmcp__arbitron__instance_subscribe to stream events.\n"
)

// bootArbRootStack boots the real local-mode stack (initDomain + Start) with a
// missing browser path, so every layout arrangement fails deterministically
// into a retry-eligible state, and serves the production router behind a
// counting wrapper that records "METHOD request-uri" for every request.
func bootArbRootStack(t *testing.T) (*domainStack, *httptest.Server, func() []string) {
	t.Helper()
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		"layout:\n  maxattempts: 1\n" +
		"  browserpath: " + yamlQuote(filepath.Join(root, "no-such-chromium")) + "\n" +
		"  artifactdir: " + yamlQuote(filepath.Join(root, "layout-artifacts")) + "\n"
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))

	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err, "the composition root must boot and start")
	t.Cleanup(func() { ds.Close(context.Background()) })

	router := adapthttp.NewRouterFromDeps(ds.httpDeps())
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return ds, srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), hits...)
	}
}

// fakeChatUpstream speaks the OpenAI-compatible streaming protocol the ollama
// connection uses. The opening turn (its prompt carries the completion
// sentinel instruction) is answered with a greeting and its nonce is captured;
// a turn containing FINISH is answered with the nonce-bearing sentinel; any
// other turn echoes the user's text.
type fakeChatUpstream struct {
	srv     *httptest.Server
	mu      sync.Mutex
	auths   []string
	prompts []string
	nonce   string
}

var arbNonceRE = regexp.MustCompile(`arbitron:result:([0-9a-f-]{36})`)

func newFakeChatUpstream(t *testing.T) *fakeChatUpstream {
	t.Helper()
	f := &fakeChatUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, arbRootModel)
			return
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/api/tags"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"models":[{"name":%q,"model":%q}]}`, arbRootModel, arbRootModel)
			return
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat/completions"):
		default:
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream || body.Model != arbRootModel {
			http.Error(w, "expected a streaming chat request for the root fixture model", http.StatusBadRequest)
			return
		}
		var all strings.Builder
		last := ""
		for _, m := range body.Messages {
			var s string
			if json.Unmarshal(m.Content, &s) != nil {
				s = string(m.Content)
			}
			all.WriteString(s)
			all.WriteString("\n")
			if m.Role == "user" {
				last = s
			}
		}
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.prompts = append(f.prompts, last)
		opening := arbNonceRE.FindStringSubmatch(all.String())
		if opening != nil && f.nonce == "" {
			f.nonce = opening[1]
		}
		firstTurn := len(f.prompts) == 1
		nonce := f.nonce
		f.mu.Unlock()

		var reply string
		switch {
		case strings.Contains(last, "FINISH"):
			reply = "Done. " + engine.SentinelOpenTag(nonce) + `{"summary":"done-e2e"}` + engine.SentinelCloseTag(nonce)
		case opening != nil:
			// The opening instruction persists in history: FINISH must win.
			if firstTurn {
				reply = "fake-opening: ready for instructions"
			} else {
				reply = "fake-reply: " + last
			}
		default:
			reply = "fake-reply: " + last
		}
		frame, err := json.Marshal(map[string]any{
			"model":   body.Model,
			"choices": []any{map[string]any{"delta": map[string]any{"content": reply}}},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", frame)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeChatUpstream) snapshot() (auths, prompts []string, nonce string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...), append([]string(nil), f.prompts...), f.nonce
}

// buildArbBinary builds the real arb from this checkout.
func buildArbBinary(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	require.NoError(t, err, "the root test builds the real arb binary and needs the go toolchain")
	out := filepath.Join(t.TempDir(), "arb")
	cmd := exec.Command(goBin, "build", "-o", out, "./cmd/arb")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	b, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "go build ./cmd/arb: %s", b)
	return out
}

type arbResult struct {
	stdout, stderr string
	code           int
}

// arbRunner runs the arb binary in a clean environment and keeps a transcript
// of every byte it printed.
type arbRunner struct {
	t          *testing.T
	bin        string
	env        map[string]string
	hits       func() []string
	transcript bytes.Buffer
}

func (r *arbRunner) runEnv(stdin string, override map[string]string, args ...string) arbResult {
	r.t.Helper()
	for _, arg := range args {
		require.NotContains(r.t, arg, arbRootSecret, "API key must never reach argv")
		require.NotContains(r.t, arg, "SYNTHETIC-PW", "URL credentials must never reach argv")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin, args...)
	env := map[string]string{}
	for k, v := range r.env {
		env[k] = v
	}
	for k, v := range override {
		env[k] = v
	}
	cmd.Env = nil
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		require.Truef(r.t, errors.As(err, &ee), "arb %v did not run: %v", args, err)
		code = ee.ExitCode()
	}
	r.transcript.Write(out.Bytes())
	r.transcript.Write(errb.Bytes())
	return arbResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func (r *arbRunner) run(stdin string, args ...string) arbResult {
	r.t.Helper()
	return r.runEnv(stdin, nil, args...)
}

// ok requires exit 0 AND at least one new request at the real router.
func (r *arbRunner) ok(stdin string, args ...string) arbResult {
	r.t.Helper()
	before := len(r.hits())
	res := r.run(stdin, args...)
	require.Equalf(r.t, 0, res.code, "arb %v exited %d\nstdout: %s\nstderr: %s", args, res.code, res.stdout, res.stderr)
	require.Greaterf(r.t, len(r.hits()), before, "arb %v made no request to the server", args)
	return res
}

func (r *arbRunner) okJSON(stdin string, args ...string) map[string]any {
	r.t.Helper()
	res := r.ok(stdin, args...)
	var v map[string]any
	require.NoErrorf(r.t, json.Unmarshal([]byte(res.stdout), &v), "arb %v stdout is not a JSON object: %s", args, res.stdout)
	return v
}

type arbInventoryEntry struct {
	RawPath     json.RawMessage `json:"path"`
	Tool        string          `json:"tool"`
	Marker      string          `json:"marker"`
	Positionals []struct {
		Name     string `json:"name"`
		Required bool   `json:"required"`
	} `json:"positionals"`
	Flags []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"flags"`
	words []string
}

type arbInventory []arbInventoryEntry

// decodeArbPath accepts "instance watch", "arb instance watch" or ["instance","watch"].
func decodeArbPath(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var words []string
	if err := json.Unmarshal(raw, &words); err != nil {
		var s string
		require.NoErrorf(t, json.Unmarshal(raw, &s), "inventory path %s is neither a string nor an array", raw)
		words = strings.Fields(s)
	}
	if len(words) > 0 && words[0] == "arb" {
		words = words[1:]
	}
	return words
}

func loadArbInventory(t *testing.T, r *arbRunner) arbInventory {
	t.Helper()
	before := len(r.hits())
	res := r.run("", "commands", "--json")
	require.Equalf(t, 0, res.code, "arb commands --json: %s", res.stderr)
	require.Equal(t, before, len(r.hits()), "arb commands must not contact the server")
	var inv arbInventory
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &inv))
	for i := range inv {
		inv[i].words = decodeArbPath(t, inv[i].RawPath)
	}
	require.NotEmpty(t, inv)
	return inv
}

func (inv arbInventory) byTool(t *testing.T, tool string) arbInventoryEntry {
	t.Helper()
	for _, e := range inv {
		if e.Tool == tool {
			return e
		}
	}
	t.Fatalf("arb commands --json lists no command for MCP tool %s", tool)
	return arbInventoryEntry{}
}

func (inv arbInventory) byPath(t *testing.T, words ...string) arbInventoryEntry {
	t.Helper()
	for _, e := range inv {
		if strings.Join(e.words, " ") == strings.Join(words, " ") {
			return e
		}
	}
	t.Fatalf("arb commands --json lists no command %q", strings.Join(words, " "))
	return arbInventoryEntry{}
}

// arbKV is one logical argument: names lists accepted spellings ("id|instanceId").
type arbKV struct{ names, value string }

func normArgName(s string) string {
	s = strings.ToLower(strings.TrimLeft(s, "-"))
	return strings.NewReplacer("-", "", "_", "").Replace(s)
}

func (kv arbKV) matches(name string) bool {
	n := normArgName(name)
	for _, alt := range strings.Split(kv.names, "|") {
		if normArgName(alt) == n {
			return true
		}
	}
	return false
}

var arbGlobalFlags = map[string]bool{"quiet": true, "table": true, "server": true, "ca-cert": true}

func (e arbInventoryEntry) hasFlag(name string) bool {
	for _, f := range e.Flags {
		if strings.TrimLeft(f.Name, "-") == name {
			return true
		}
	}
	return arbGlobalFlags[name]
}

// argv builds the command line from the inventory entry: positionals in their
// declared order, every other logical argument as --<flag>=<value>; extras are
// passed through after checking the flag exists.
func (e arbInventoryEntry) argv(t *testing.T, kvs []arbKV, extra ...string) []string {
	t.Helper()
	args := append([]string(nil), e.words...)
	used := make([]bool, len(kvs))
	for _, p := range e.Positionals {
		filled := false
		for i, kv := range kvs {
			if !used[i] && kv.matches(p.Name) {
				args = append(args, kv.value)
				used[i], filled = true, true
				break
			}
		}
		if !filled {
			require.Falsef(t, p.Required, "arb %s: no value for required positional %q", strings.Join(e.words, " "), p.Name)
			break
		}
	}
	for i, kv := range kvs {
		if used[i] {
			continue
		}
		flag := ""
		for _, f := range e.Flags {
			if kv.matches(f.Name) {
				flag = strings.TrimLeft(f.Name, "-")
				break
			}
		}
		require.NotEmptyf(t, flag, "arb %s has no positional or flag for %s", strings.Join(e.words, " "), kv.names)
		args = append(args, "--"+flag+"="+kv.value)
	}
	for _, x := range extra {
		name := strings.TrimLeft(strings.SplitN(x, "=", 2)[0], "-")
		require.Truef(t, e.hasFlag(name), "arb %s has no flag --%s", strings.Join(e.words, " "), name)
		args = append(args, x)
	}
	return args
}

// findJSONKey returns the first value stored under key anywhere in v.
func findJSONKey(v any, key string) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		if got, ok := x[key]; ok {
			return got, true
		}
		for _, child := range x {
			if got, ok := findJSONKey(child, key); ok {
				return got, true
			}
		}
	case []any:
		for _, child := range x {
			if got, ok := findJSONKey(child, key); ok {
				return got, true
			}
		}
	}
	return nil, false
}

func arbDBState(t *testing.T, ds *domainStack, id uuid.UUID) string {
	t.Helper()
	inst, err := ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	return string(inst.State)
}

func arbWaitDBState(t *testing.T, ds *domainStack, id uuid.UUID, want string) {
	t.Helper()
	require.Eventuallyf(t, func() bool {
		inst, err := ds.instanceRepo.Get(context.Background(), id)
		return err == nil && string(inst.State) == want
	}, 30*time.Second, 50*time.Millisecond, "instance %s never reached %s in SQLite", id, want)
}

// TestArbRootE2E drives design §3.11 steps 1–12 through the real arb binary.
func TestArbRootE2E(t *testing.T) {
	ds, srv, hits := bootArbRootStack(t)
	upstream := newFakeChatUpstream(t)
	bin := buildArbBinary(t)
	ctx := adminCtxForLocalUser(t, ds)

	home := filepath.Join(t.TempDir(), "home")
	xdg := filepath.Join(t.TempDir(), "xdg")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.MkdirAll(xdg, 0o700))
	r := &arbRunner{t: t, bin: bin, hits: hits, env: map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": xdg,
		"ARB_SERVER":      srv.URL,
		"PATH":            os.Getenv("PATH"),
		"TMPDIR":          t.TempDir(),
	}}
	t.Cleanup(func() {
		assert.NotContains(t, r.transcript.String(), arbRootSecret)
		assert.NotContains(t, r.transcript.String(), "SYNTHETIC-PW")
	})
	inv := loadArbInventory(t, r)
	id := func(v string) arbKV { return arbKV{"id|instanceId|instance-id", v} }

	// Handshake: arb version (a fixed, documented command) reaches the real
	// server's version endpoint and prints JSON naming the CLI build ("dev").
	ver := r.okJSON("", "version")
	assert.Contains(t, fmt.Sprint(ver), "dev")

	// 1. Connection through --api-key-file - (secret on stdin only).
	r.ok(arbRootSecret, inv.byTool(t, "connection_create").argv(t, []arbKV{
		{"name", "e2e-llm"}, {"provider", "ollama"}, {"baseUrl|base_url|base-url", upstream.srv.URL},
	}, "--api-key-file=-")...)
	conn, err := ds.connSvc.Get(ctx, "e2e-llm")
	require.NoError(t, err)
	assert.Equal(t, "ollama", conn.Provider)
	assert.Equal(t, upstream.srv.URL, conn.BaseURL)
	got := r.ok("", inv.byTool(t, "connection_get").argv(t, []arbKV{{"name", "e2e-llm"}})...)
	assert.Contains(t, got.stdout, "e2e-llm")
	assert.NotContains(t, got.stdout, arbRootSecret)

	// Credential-bearing URLs use stdin, independently of the API-key file.
	keyFile := filepath.Join(t.TempDir(), "api-key")
	require.NoError(t, os.WriteFile(keyFile, []byte(arbRootSecret+"\n"), 0o600))
	for i, url := range []string{
		"https://user:SYNTHETIC-PW@example.invalid/v1?token=SYNTHETIC-PW",
		"https://user:SYNTHETIC-PW@example.invalid/v2?token=SYNTHETIC-PW",
	} {
		tool := "connection_create"
		if i > 0 {
			tool = "connection_update"
		}
		r.ok(url, inv.byTool(t, tool).argv(t, []arbKV{
			{"name", "e2e-url"}, {"provider", "openrouter"},
		}, "--base-url-file=-", "--api-key-file="+keyFile)...)
		stored, err := ds.connSvc.Get(ctx, "e2e-url")
		require.NoError(t, err)
		assert.Equal(t, url, stored.BaseURL)
		assert.Equal(t, "openrouter", stored.Provider)
		key, err := ds.connStore.Reveal(ctx, "e2e-url")
		require.NoError(t, err)
		assert.Equal(t, arbRootSecret, key)
		var cipher, nonce []byte
		require.NoError(t, ds.db.QueryRowContext(ctx, `SELECT api_key_cipher, api_key_nonce FROM connections WHERE name = ?`, "e2e-url").Scan(&cipher, &nonce))
		require.NotEmpty(t, cipher)
		require.NotEmpty(t, nonce)
		assert.NotContains(t, string(cipher), arbRootSecret)
		redacted := r.okJSON("", inv.byTool(t, "connection_get").argv(t, []arbKV{{"name", "e2e-url"}})...)
		assert.NotContains(t, fmt.Sprint(redacted), "SYNTHETIC-PW")
		assert.NotContains(t, fmt.Sprint(redacted), arbRootSecret)
		assert.Equal(t, map[string]any{
			"name": "e2e-url", "provider": "openrouter",
			"baseUrl": fmt.Sprintf("https://example.invalid/v%d?token=REDACTED", i+1),
		}, redacted, "redaction preserves all non-secret metadata")
	}
	r.ok("", inv.byTool(t, "connection_delete").argv(t, []arbKV{{"name", "e2e-url"}})...)
	_, err = ds.connSvc.Get(ctx, "e2e-url")
	require.ErrorIs(t, err, provider.ErrConnectionNotFound)

	// 2. Profile.
	r.ok("", inv.byTool(t, "profile_create").argv(t, []arbKV{
		{"alias", "e2e-chat"}, {"kind", "chat"}, {"connectionRef|connection_ref|connection-ref", "e2e-llm"}, {"model", arbRootModel},
	})...)
	prof, err := ds.profileSvc.Get(ctx, "e2e-chat")
	require.NoError(t, err)
	assert.Equal(t, "e2e-llm", prof.ConnectionRef)
	assert.Equal(t, arbRootModel, prof.Model)

	// 3. Workflows (manifest on stdin), then 4. files, then validate.
	create := inv.byTool(t, "workflow_create")
	for _, m := range []string{arbChatManifest, arbTimerManifest, arbFlakyManifest, arbQuickManifest} {
		r.ok(m, create.argv(t, nil, "--file=-")...)
	}
	write := inv.byTool(t, "workflow_write_file")
	read := inv.byTool(t, "workflow_read_file")
	wfFile := func(wf, path, content string) {
		r.ok(content, write.argv(t, []arbKV{{"name|workflow|workflowName", wf}, {"path", path}}, "--file=-")...)
		onDisk, err := os.ReadFile(filepath.Join(ds.cfg.Workspace.Path, "users", localDefaultUser.String(), wf, filepath.FromSlash(path)))
		require.NoError(t, err)
		assert.Equal(t, content, string(onDisk), "%s/%s on disk", wf, path)
	}
	wfFile("arb-chat", "templates/p.md", arbPrompt)
	wfFile("arb-chat", "templates/o.md", arbOrchestr)
	wfFile("arb-flaky", "scripts/gate.sh", arbGateScript)
	back := r.okJSON("", read.argv(t, []arbKV{{"name|workflow|workflowName", "arb-chat"}, {"path", "templates/p.md"}})...)
	assert.Equal(t, arbPrompt, back["content"])

	r.ok(arbLibHelper, write.argv(t, []arbKV{{"name|workflow|workflowName", "@lib"}, {"path", "e2e/helper.sh"}, {"scope", "private"}}, "--file=-")...)
	private := workflow.Private(localDefaultUser)
	lib, err := ds.workflowSvc.LibraryRead(ctx, &private, "e2e/helper.sh")
	require.NoError(t, err)
	assert.Equal(t, arbLibHelper, string(lib))
	libBack := r.okJSON("", read.argv(t, []arbKV{{"name|workflow|workflowName", "@lib"}, {"path", "e2e/helper.sh"}, {"scope", "private"}})...)
	assert.Equal(t, arbLibHelper, libBack["content"])

	validate := inv.byTool(t, "workflow_validate")
	for _, wf := range []string{"arb-chat", "arb-timer", "arb-flaky", "arb-quick"} {
		v := r.okJSON("", validate.argv(t, []arbKV{{"name|workflow|workflowName", wf}})...)
		assert.Equalf(t, true, v["valid"], "%s must validate: %v", wf, v)
	}

	// Creation aliases must print the name of the object actually persisted.
	for _, step := range []struct {
		tool, from, flag, name string
		scope                  workflow.Scope
	}{
		{"workflow_publish", "arb-quick", "--published-name=arb-published", "arb-published", workflow.Shared()},
		{"workflow_copy", "arb-published", "--new-name=arb-copied", "arb-copied", private},
		{"workflow_duplicate", "arb-quick", "--new-name=arb-duplicated", "arb-duplicated", private},
	} {
		out := r.ok("", inv.byTool(t, step.tool).argv(t, []arbKV{{"name", step.from}}, step.flag, "--quiet")...)
		require.Equal(t, step.name+"\n", out.stdout)
		created, err := ds.workflowSvc.LoadExact(ctx, step.scope, strings.TrimSuffix(out.stdout, "\n"))
		require.NoError(t, err)
		assert.Equal(t, step.name, created.Name)
		assert.NotEqual(t, uuid.Nil, created.ID)
		require.Len(t, created.Nodes, 1)
		assert.Equal(t, "set", created.Nodes[0].ID)
	}

	trigger := inv.byTool(t, "instance_trigger")
	get := inv.byTool(t, "instance_get")
	watch := inv.byPath(t, "instance", "watch")
	start := func(wf string) uuid.UUID {
		res := r.ok("", trigger.argv(t, []arbKV{{"workflowName|workflow|name", wf}}, "--quiet")...)
		u, err := uuid.Parse(strings.TrimSpace(res.stdout))
		require.NoErrorf(t, err, "--quiet must print only the instance id, got %q", res.stdout)
		return u
	}
	waitArbState := func(u uuid.UUID, want string) {
		require.Eventuallyf(t, func() bool {
			res := r.run("", get.argv(t, []arbKV{id(u.String())})...)
			var v map[string]any
			return res.code == 0 && json.Unmarshal([]byte(res.stdout), &v) == nil && v["state"] == want
		}, 30*time.Second, 200*time.Millisecond, "arb instance get %s never reported %s", u, want)
	}

	// 5. Trigger the interactive workflow; the opening turn reaches the upstream.
	chatID := start("arb-chat")
	waitArbState(chatID, "waiting")
	_, _, nonce := upstream.snapshot()
	require.NotEmpty(t, nonce, "the opening prompt must carry the completion sentinel nonce")

	// 6. interactive send waits for the reply; FINISH completes the session.
	send := inv.byPath(t, "interactive", "send")
	turn := r.okJSON("", send.argv(t, []arbKV{id(chatID.String()), {"content|message", "Please greet me"}}, "--timeout=60s")...)
	assert.Equal(t, "completed", turn["status"])
	assert.Equal(t, false, turn["sessionCompleted"])
	reply, _ := turn["reply"].(string)
	assert.Contains(t, reply, "fake-reply: ")
	assert.Contains(t, reply, "Please greet me")
	done := r.okJSON("", send.argv(t, []arbKV{id(chatID.String()), {"content|message", "FINISH now"}}, "--timeout=60s")...)
	assert.Equal(t, true, done["sessionCompleted"])
	hist := r.ok("", inv.byTool(t, "interactive_get_history").argv(t, []arbKV{id(chatID.String())})...)
	assert.Contains(t, hist.stdout, "Please greet me")

	// 7. Watch to completion → 0.
	w := r.ok("", watch.argv(t, []arbKV{id(chatID.String())}, "--timeout=60s")...)
	assert.NotEmpty(t, strings.TrimSpace(w.stdout))
	assert.Equal(t, "completed", arbDBState(t, ds, chatID))

	// 8. Trace and variables, cross-checked with SQLite.
	trace := r.ok("", inv.byTool(t, "trace_get").argv(t, []arbKV{id(chatID.String())})...)
	assert.Contains(t, trace.stdout, `"chat"`)
	varsOut := r.okJSON("", inv.byTool(t, "variables_get").argv(t, []arbKV{id(chatID.String())})...)
	summary, ok := findJSONKey(varsOut, "summary")
	require.True(t, ok, "variables must include chat.summary: %v", varsOut)
	assert.Equal(t, "done-e2e", summary)
	inst, err := ds.instanceRepo.Get(ctx, chatID)
	require.NoError(t, err)
	chatVars, _ := inst.Variables["chat"].(map[string]any)
	assert.Equal(t, "done-e2e", chatVars["summary"])

	// 9a. Pause/resume/cancel on a controllably running (timer) fixture.
	timerID := start("arb-timer")
	arbWaitDBState(t, ds, timerID, "waiting")
	assert.Equal(t, "paused", r.okJSON("", inv.byTool(t, "instance_pause").argv(t, []arbKV{id(timerID.String())})...)["status"])
	arbWaitDBState(t, ds, timerID, "paused")
	assert.Equal(t, "resumed", r.okJSON("", inv.byTool(t, "instance_resume").argv(t, []arbKV{id(timerID.String())})...)["status"])
	arbWaitDBState(t, ds, timerID, "waiting")
	r.ok("", inv.byTool(t, "instance_cancel").argv(t, []arbKV{id(timerID.String())})...)
	arbWaitDBState(t, ds, timerID, "cancelled")
	cancelled := r.run("", watch.argv(t, []arbKV{id(timerID.String())}, "--timeout=30s")...)
	assert.Equalf(t, 7, cancelled.code, "watch on a cancelled run: %s", cancelled.stderr)

	// 9b. Retry on a deliberately failed fixture.
	flakyID := start("arb-flaky")
	arbWaitDBState(t, ds, flakyID, "failed")
	failed := r.run("", watch.argv(t, []arbKV{id(flakyID.String())}, "--timeout=30s")...)
	assert.Equalf(t, 7, failed.code, "watch on a failed run: %s", failed.stderr)
	wfFile("arb-flaky", "scripts/go-ahead", "yes\n")
	assert.Equal(t, "retrying", r.okJSON("", inv.byTool(t, "instance_retry").argv(t, []arbKV{id(flakyID.String())})...)["status"])
	r.ok("", watch.argv(t, []arbKV{id(flakyID.String())}, "--timeout=60s")...)
	assert.Equal(t, "completed", arbDBState(t, ds, flakyID))

	// 9c. Rerun on a terminal fixture.
	quickID := start("arb-quick")
	arbWaitDBState(t, ds, quickID, "completed")
	terminal := r.ok("", watch.argv(t, []arbKV{id(quickID.String())}, "--timeout=30s")...)
	lines := strings.Split(strings.TrimSpace(terminal.stdout), "\n")
	require.Len(t, lines, 1, "an already-finished run prints exactly its final state")
	var stateLine map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &stateLine))
	assert.Equal(t, "arb.state", stateLine["type"])
	rerun := r.okJSON("", inv.byTool(t, "instance_rerun").argv(t, []arbKV{id(quickID.String())})...)
	rerunID, err := uuid.Parse(fmt.Sprint(rerun["instanceId"]))
	require.NoError(t, err)
	require.NotEqual(t, quickID, rerunID)
	r.ok("", watch.argv(t, []arbKV{id(rerunID.String())}, "--timeout=60s")...)
	assert.Equal(t, "completed", arbDBState(t, ds, rerunID))

	quietRerun := r.ok("", inv.byTool(t, "instance_rerun").argv(t, []arbKV{id(quickID.String())}, "--quiet")...)
	quietRerunID, err := uuid.Parse(strings.TrimSuffix(quietRerun.stdout, "\n"))
	require.NoError(t, err)
	require.Equal(t, quietRerunID.String()+"\n", quietRerun.stdout)
	require.NotEqual(t, quickID, quietRerunID)
	require.NotEqual(t, rerunID, quietRerunID)
	r.ok("", watch.argv(t, []arbKV{id(quietRerunID.String())}, "--timeout=60s")...)
	quietInst, err := ds.instanceRepo.Get(ctx, quietRerunID)
	require.NoError(t, err)
	assert.Equal(t, "arb-quick", quietInst.WorkflowName)
	assert.Equal(t, localDefaultUser, quietInst.OwnerID)
	assert.Equal(t, instance.StateCompleted, quietInst.State)
	assert.Equal(t, true, quietInst.Variables["set"].(map[string]any)["done"])

	// 10. Schedule lifecycle, verified in the schedules table.
	sched := r.ok("", inv.byTool(t, "schedule_create").argv(t, []arbKV{
		{"workflowName|workflow|name", "arb-quick"}, {"cronExpr|cron_expr|cron-expr", "0 3 * * *"}, {"timezone", "UTC"},
	}, "--quiet")...)
	schedID := strings.TrimSpace(sched.stdout)
	require.NotEmpty(t, schedID)
	var cronExpr, tz, schedWF string
	require.NoError(t, ds.db.QueryRowContext(ctx, `SELECT cron_expr, timezone, workflow_name FROM schedules WHERE id = ?`, schedID).Scan(&cronExpr, &tz, &schedWF))
	assert.Equal(t, []string{"0 3 * * *", "UTC", "arb-quick"}, []string{cronExpr, tz, schedWF})
	list := r.ok("", inv.byTool(t, "schedule_list").argv(t, nil)...)
	assert.Contains(t, list.stdout, schedID)
	r.ok("", inv.byTool(t, "schedule_update").argv(t, []arbKV{{"id", schedID}, {"cronExpr|cron_expr|cron-expr", "30 4 * * *"}})...)
	require.NoError(t, ds.db.QueryRowContext(ctx, `SELECT cron_expr FROM schedules WHERE id = ?`, schedID).Scan(&cronExpr))
	assert.Equal(t, "30 4 * * *", cronExpr)
	// Keep ordinary JSON and quiet run-now as separate real operations.
	r.ok("", inv.byTool(t, "schedule_update").argv(t, []arbKV{{"id", schedID}, {"workflowName|workflow-name", "arb-timer"}})...)
	runNow := inv.byTool(t, "schedule_run_now")
	fired := r.okJSON("", runNow.argv(t, []arbKV{{"id", schedID}})...)
	require.Equal(t, true, fired["fired"])
	scheduledID, err := uuid.Parse(fmt.Sprint(fired["instanceId"]))
	require.NoError(t, err)
	arbWaitDBState(t, ds, scheduledID, "waiting")
	countRuns := func() int {
		var count int
		require.NoError(t, ds.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM instances`).Scan(&count))
		return count
	}
	beforeRuns := countRuns()
	skipped := r.ok("", runNow.argv(t, []arbKV{{"id", schedID}}, "--quiet")...)
	assert.Empty(t, skipped.stdout, "busy quiet run-now prints zero bytes")
	assert.Equal(t, beforeRuns, countRuns(), "coalesced fire creates no instance")
	forced := r.ok("", runNow.argv(t, []arbKV{{"id", schedID}}, "--force", "--quiet")...)
	forcedID, err := uuid.Parse(strings.TrimSuffix(forced.stdout, "\n"))
	require.NoError(t, err)
	require.Equal(t, forcedID.String()+"\n", forced.stdout)
	require.NotEqual(t, scheduledID, forcedID)
	assert.Equal(t, beforeRuns+1, countRuns())
	for _, u := range []uuid.UUID{scheduledID, forcedID} {
		stored, err := ds.instanceRepo.Get(ctx, u)
		require.NoError(t, err)
		assert.Equal(t, "arb-timer", stored.WorkflowName)
		assert.Equal(t, localDefaultUser, stored.OwnerID)
		assert.Equal(t, instance.OriginRunNow, stored.TriggerSource)
		require.NotNil(t, stored.ScheduleID)
		assert.Equal(t, schedID, stored.ScheduleID.String())
		r.ok("", inv.byTool(t, "instance_cancel").argv(t, []arbKV{id(u.String())})...)
		arbWaitDBState(t, ds, u, "cancelled")
	}
	r.ok("", inv.byTool(t, "schedule_delete").argv(t, []arbKV{{"id", schedID}})...)
	var n int
	require.NoError(t, ds.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schedules WHERE id = ?`, schedID).Scan(&n))
	assert.Zero(t, n)

	// 11. check-refs: clean → 0 with empty stdout; a seeded reference → 5.
	checkRefs := inv.byPath(t, "workflow", "check-refs").argv(t, nil)
	beforeScan := len(hits())
	clean := r.ok("", checkRefs...)
	for _, name := range []string{"arb-published", "arb-copied", "arb-duplicated"} {
		assert.Contains(t, strings.Join(hits()[beforeScan:], "\n"), "/workflows/"+name+"?", "clean scan must include the additional workflow")
	}
	assert.Empty(t, strings.TrimSpace(clean.stdout), "a clean scan prints no findings")
	sc := bufio.NewScanner(strings.NewReader(clean.stderr))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			assert.Truef(t, json.Valid([]byte(line)), "check-refs stderr metadata must be JSON: %s", line)
		}
	}
	wfFile("arb-timer", "notes/legacy.md", arbLegacyNote)
	before := len(hits())
	dirty := r.run("", checkRefs...)
	require.Greater(t, len(hits()), before)
	require.Equalf(t, 5, dirty.code, "findings exit 5: %s", dirty.stderr)
	var finding map[string]any
	for _, line := range strings.Split(strings.TrimSpace(dirty.stdout), "\n") {
		var f map[string]any
		require.NoErrorf(t, json.Unmarshal([]byte(line), &f), "finding is not JSON: %s", line)
		if f["file"] == "notes/legacy.md" {
			finding = f
		}
	}
	require.NotNil(t, finding, "no finding for notes/legacy.md in %s", dirty.stdout)
	assert.Equal(t, "removed_tool", finding["kind"])
	assert.Equal(t, "arb-timer", finding["workflow"])
	assert.Equal(t, "instance_subscribe", finding["tool"])
	assert.EqualValues(t, 4, finding["line"])
	assert.Contains(t, fmt.Sprint(finding["token"]), "instance_subscribe")
	r.ok("", inv.byTool(t, "workflow_delete_file").argv(t, []arbKV{{"name|workflow|workflowName", "arb-timer"}, {"path", "notes/legacy.md"}})...)
	assert.Empty(t, strings.TrimSpace(r.ok("", checkRefs...).stdout))

	// 12. Workflow and instance layout retry with valid expected revisions.
	wfView := r.okJSON("", inv.byTool(t, "workflow_get").argv(t, []arbKV{{"name|workflow|workflowName", "arb-quick"}})...)
	arrangement, ok := wfView["arrangement"].(map[string]any)
	require.True(t, ok, "canonical workflow get must preserve the retained arrangement summary")
	rev, _ := arrangement["savedRevision"].(string)
	require.NotEmpty(t, rev)
	require.Equal(t, manifestRevisionOnDisk(t, ds, "arb-quick"), rev)
	view := waitTerminalWorkflowView(t, ds, ctx, "arb-quick", rev)
	require.True(t, view.RetryEligible, "a failed arrangement (no browser) must be retry-eligible: %+v", view)
	row, err := ds.layout.store.Get(ctx, rev)
	require.NoError(t, err)
	ack := r.okJSON("", inv.byTool(t, "workflow_layout_retry").argv(t, []arbKV{{"name|workflow|workflowName", "arb-quick"}, {"expectedRevision|expected_revision|expected-revision", rev}})...)
	assert.Equal(t, rev, ack["savedRevision"])
	assert.EqualValues(t, row.JobGeneration+1, ack["jobGeneration"])
	waitLayoutSettled := func(revision string, gen int64) {
		require.Eventuallyf(t, func() bool {
			rec, err := ds.layout.store.Get(ctx, revision)
			return err == nil && rec.JobGeneration == gen && rec.State.Terminal()
		}, 2*time.Minute, 50*time.Millisecond, "layout row %s never settled at generation %d", revision, gen)
	}
	waitLayoutSettled(rev, row.JobGeneration+1)

	instView := r.okJSON("", get.argv(t, []arbKV{id(quickID.String())})...)
	instLayout, _ := instView["layout"].(map[string]any)
	instRev, _ := instLayout["savedRevision"].(string)
	require.Equal(t, snapshotRevision(t, ds, quickID), instRev)
	row, err = ds.layout.store.Get(ctx, instRev)
	require.NoError(t, err)
	ack = r.okJSON("", inv.byTool(t, "instance_layout_retry").argv(t, []arbKV{id(quickID.String()), {"expectedRevision|expected_revision|expected-revision", instRev}})...)
	assert.Equal(t, instRev, ack["savedRevision"])
	assert.EqualValues(t, row.JobGeneration+1, ack["jobGeneration"])
	waitLayoutSettled(instRev, row.JobGeneration+1)
	settled, err := ds.layout.query.WorkflowLayout(ctx, "arb-quick")
	require.NoError(t, err)
	assert.False(t, layout.IsActive(settled.DisplayStatus))

	// Error paths of the exit-code contract.
	before = len(hits())
	usage := r.run("", get.words...)
	assert.Equal(t, 2, usage.code, "a missing positional is a usage error")
	assert.Equal(t, before, len(hits()), "a usage error sends no request")
	missing := r.run("", get.argv(t, []arbKV{id(uuid.NewString())})...)
	assert.Equalf(t, 3, missing.code, "an unknown instance is 404 → 3: %s", missing.stderr)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	dead := "http://" + l.Addr().String()
	require.NoError(t, l.Close())
	down := r.runEnv("", map[string]string{"ARB_SERVER": dead}, inv.byTool(t, "workflow_list").argv(t, nil)...)
	assert.Equal(t, 6, down.code)
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoErrorf(t, json.Unmarshal([]byte(strings.TrimSpace(down.stderr)), &envelope), "stderr must be one JSON error: %s", down.stderr)
	assert.Equal(t, "UNREACHABLE", envelope.Error.Code)
	assert.Contains(t, envelope.Error.Message, dead)

	// Final: no secret anywhere arb printed; the upstream got it as a bearer
	// token on every chat request; nothing reached /mcp; no config was written.
	assert.NotContains(t, r.transcript.String(), arbRootSecret)
	auths, _, _ := upstream.snapshot()
	require.NotEmpty(t, auths)
	for _, a := range auths {
		assert.Equal(t, "Bearer "+arbRootSecret, a)
	}
	for _, h := range hits() {
		assert.Falsef(t, strings.Contains(h, " /mcp"), "arb reached the MCP endpoint: %s", h)
	}
	_, err = os.Stat(filepath.Join(xdg, "arb", "config.yaml"))
	assert.True(t, errors.Is(err, os.ErrNotExist), "arb must never write its config file")
	entries, err := os.ReadDir(xdg)
	require.NoError(t, err)
	assert.Empty(t, entries, "XDG_CONFIG_HOME stays empty")
}
