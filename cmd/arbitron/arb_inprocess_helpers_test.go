package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
)

// arbExchange is one request/response pair served by the real router.
type arbExchange struct {
	Method   string
	Path     string // r.URL.EscapedPath(): exactly what the client put on the wire
	RawQuery string
	Body     []byte
	Status   int
	RespBody []byte
}

// arbServer is the REAL router (adapthttp.NewRouterFromDeps(ds.httpDeps()))
// behind httptest, recording every exchange so tests can assert the request
// arb sent and compare arb's output with the bytes REST returned.
type arbServer struct {
	DS           *domainStack
	WorkspaceDir string
	URL          string

	mu  sync.Mutex
	log []arbExchange
}

// startArbServer boots a local-mode stack (initStartedDomain through
// bootGroupAuthoringStack) and serves the real router with production auth.
func startArbServer(t *testing.T) *arbServer {
	t.Helper()
	ds, workspaceDir := bootGroupAuthoringStack(t)
	return serveArbRouter(t, ds, workspaceDir, adapthttp.NewRouterFromDeps(ds.httpDeps()))
}

// startArbServerAs serves the real router WITHOUT the local auth middleware and
// injects id as the caller identity (nil = unauthenticated). It is the only way
// a local-mode stack can answer 401/403.
func startArbServerAs(t *testing.T, id *identity.Identity) *arbServer {
	t.Helper()
	ds, workspaceDir := bootGroupAuthoringStack(t)
	deps := ds.httpDeps()
	deps.Auth = nil
	router := adapthttp.NewRouterFromDeps(deps)
	var h http.Handler = router
	if id != nil {
		who := *id
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			router.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), who)))
		})
	}
	return serveArbRouter(t, ds, workspaceDir, h)
}

type arbTeeWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (w *arbTeeWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *arbTeeWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.buf.Write(p)
	return w.ResponseWriter.Write(p)
}

func serveArbRouter(t *testing.T, ds *domainStack, workspaceDir string, h http.Handler) *arbServer {
	t.Helper()
	s := &arbServer{DS: ds, WorkspaceDir: workspaceDir}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		tw := &arbTeeWriter{ResponseWriter: w}
		h.ServeHTTP(tw, r)
		if tw.status == 0 {
			tw.status = http.StatusOK
		}
		s.mu.Lock()
		s.log = append(s.log, arbExchange{
			Method: r.Method, Path: r.URL.EscapedPath(), RawQuery: r.URL.RawQuery,
			Body: body, Status: tw.status, RespBody: append([]byte(nil), tw.buf.Bytes()...),
		})
		s.mu.Unlock()
	}))
	t.Cleanup(hs.Close)
	s.URL = hs.URL
	return s
}

// All returns every recorded exchange, the /health handshake included.
func (s *arbServer) All() []arbExchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]arbExchange(nil), s.log...)
}

// API returns the recorded exchanges other than the /health handshake.
func (s *arbServer) API() []arbExchange {
	var out []arbExchange
	for _, ex := range s.All() {
		if ex.Path != "/api/v1/health" {
			out = append(out, ex)
		}
	}
	return out
}

// LastAPI returns the most recent non-handshake exchange.
func (s *arbServer) LastAPI(t *testing.T) arbExchange {
	t.Helper()
	api := s.API()
	require.NotEmpty(t, api, "arb sent no API request")
	return api[len(api)-1]
}

// Reset forgets the recorded exchanges.
func (s *arbServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = nil
}

// requireNoArbRequests asserts the server saw nothing at all, not even /health.
func requireNoArbRequests(t *testing.T, s *arbServer) {
	t.Helper()
	require.Empty(t, s.All(), "a usage error must be reported before any request")
}

// runArb drives arbcli.Run in-process with piped (non-terminal) stdout. baseURL
// "" leaves ARB_SERVER unset. HOME and XDG_CONFIG_HOME point at empty temp dirs
// so a developer's own arb config never leaks into a test.
func runArb(t *testing.T, baseURL string, stdin string, env map[string]string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runArbWith(t, baseURL, stdin, env, false, args...)
}

// runArbTerminal is runArb with StdoutIsTerminal set.
func runArbTerminal(t *testing.T, baseURL string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runArbWith(t, baseURL, "", nil, true, args...)
}

func runArbWith(t *testing.T, baseURL, stdin string, env map[string]string, terminal bool, args ...string) (string, string, int) {
	t.Helper()
	vars := map[string]string{"HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	if baseURL != "" {
		vars["ARB_SERVER"] = baseURL
	}
	for k, v := range env {
		vars[k] = v
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	code := arbcli.Run(ctx, arbcli.Env{
		Args:             args,
		Getenv:           func(k string) string { return vars[k] },
		Stdin:            strings.NewReader(stdin),
		Stdout:           &out,
		Stderr:           &errOut,
		StdoutIsTerminal: terminal,
		Version:          "test-cli",
		Commit:           "test-commit",
		Date:             "2026-12-04T00:00:00Z",
		Now:              time.Now,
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
	return out.String(), errOut.String(), code
}

// arbErrorEnvelope is arb's stderr scripting envelope.
type arbErrorEnvelope struct {
	Code    string
	Message string
	Status  int
}

func decodeArbError(t *testing.T, stderr string) arbErrorEnvelope {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Status  int    `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stderr)), &env), "stderr is not one JSON envelope: %q", stderr)
	require.NotEmpty(t, env.Error.Code, "stderr envelope has no code: %q", stderr)
	return arbErrorEnvelope{Code: env.Error.Code, Message: env.Error.Message, Status: env.Error.Status}
}

func arbCompactJSON(t *testing.T, b []byte) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, json.Compact(&buf, b), "not JSON: %s", b)
	return buf.String()
}

func arbIndentJSON(t *testing.T, b []byte) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, json.Indent(&buf, bytes.TrimSpace(b), "", "  "), "not JSON: %s", b)
	return buf.String()
}

func arbBodyJSON(t *testing.T, ex arbExchange) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(ex.Body, &m), "request body is not a JSON object: %s", ex.Body)
	return m
}

func writeArbTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

// requireArbMirrorsREST asserts arb reported exactly what the real router answered:
// 2xx → exit 0 and stdout is the response JSON value compacted (piped output);
// otherwise → exit ExitForStatus(status), empty stdout, and a stderr envelope
// carrying the REST status and (when REST sent one) the REST error code.
func requireArbMirrorsREST(t *testing.T, ex arbExchange, stdout, stderr string, code int) {
	t.Helper()
	if ex.Status >= 200 && ex.Status < 300 {
		require.Equal(t, arbcli.ExitOK, code, "stderr: %s", stderr)
		require.Equal(t, arbCompactJSON(t, ex.RespBody)+"\n", stdout)
		return
	}
	require.Equal(t, arbcli.ExitForStatus(ex.Status), code, "REST %d %s; stderr: %s", ex.Status, ex.RespBody, stderr)
	require.Empty(t, stdout)
	env := decodeArbError(t, stderr)
	require.Equal(t, ex.Status, env.Status)
	var rest struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(ex.RespBody, &rest) == nil && rest.Code != "" {
		require.Equal(t, rest.Code, env.Code)
	}
}

// arbExpandBindingPath substitutes {param} and * the way RunContext.Call does.
// It reports false when a parameter the pattern needs is not in params.
func arbExpandBindingPath(pattern string, params map[string]string) (string, bool) {
	segs := strings.Split(pattern, "/")
	for i, s := range segs {
		switch {
		case s == "*":
			v, ok := params["*"]
			if !ok {
				return "", false
			}
			parts := strings.Split(v, "/")
			for j, p := range parts {
				parts[j] = url.PathEscape(p)
			}
			segs[i] = strings.Join(parts, "/")
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}"):
			v, ok := params[strings.Trim(s, "{}")]
			if !ok {
				return "", false
			}
			segs[i] = url.PathEscape(v)
		}
	}
	return strings.Join(segs, "/"), true
}

// requireArbBinding asserts ex hit one of tool's Role "" parity bindings: same
// method, same escaped path, and the binding's fixed query present.
func requireArbBinding(t *testing.T, ex arbExchange, tool string, params map[string]string) {
	t.Helper()
	row, ok := apiparity.Lookup(tool)
	require.True(t, ok, "no parity row for %s", tool)
	var tried []string
	for _, b := range row.REST {
		if b.Role != "" {
			continue
		}
		p, complete := arbExpandBindingPath(b.Path, params)
		if !complete {
			continue
		}
		want := "/api/v1" + p
		tried = append(tried, b.Method+" "+want)
		if ex.Method != b.Method || ex.Path != want {
			continue
		}
		if b.Query != "" {
			got, err := url.ParseQuery(ex.RawQuery)
			require.NoError(t, err)
			fixed, err := url.ParseQuery(b.Query)
			require.NoError(t, err)
			for k, vs := range fixed {
				require.Equal(t, vs, got[k], "%s: fixed query %q missing", tool, k)
			}
		}
		return
	}
	require.Failf(t, "request did not hit a parity binding",
		"%s: got %s %s, want one of %v", tool, ex.Method, ex.Path, tried)
}

// Logical arguments that carry secrets: they must use a file/stdin/env source.
var arbSecretArgs = map[string]bool{"api_key": true, "catalog_url": true, "teams_webhook_url": true, "webhookUrl": true}

// MCP string arguments that are JSON-encoded documents: the CLI reads typed JSON.
var arbJSONEncodedStringArgs = map[string]bool{"manifest": true, "group": true, "variables": true}

// MCP string arguments that carry a decimal integer which REST takes as a JSON
// number (system_update_queue_config). The CLI Arg is an integer, ConvNone.
var arbStringEncodedIntegerArgs = map[string]bool{"globalCap": true, "perUserCap": true}

// arbTypeMatches reports whether a CLI Arg type and conversion carry the MCP
// schema type of the same logical argument.
func arbTypeMatches(a arbcli.Arg, schemaType string) bool {
	switch a.Conversion {
	case arbcli.ConvJSONString:
		return schemaType == "string" && (a.Type == "object" || a.Type == "array")
	case arbcli.ConvNumberString:
		return schemaType == "string" && a.Type == "string"
	case arbcli.ConvRFC3339:
		return schemaType == "string" && a.Type == "string"
	case arbcli.ConvNone:
		switch {
		case a.Type == schemaType:
			return true
		case a.Type == "integer" && schemaType == "number":
			return true
		case a.Type == "integer" && schemaType == "string":
			return arbStringEncodedIntegerArgs[a.Name]
		}
	}
	return false
}

func arbBindingHasParam(row apiparity.Row, name string) bool {
	for _, b := range row.REST {
		if name == "*" && strings.HasSuffix(b.Path, "/*") {
			return true
		}
		if name != "*" && strings.Contains(b.Path, "{"+name+"}") {
			return true
		}
	}
	return false
}

// arbArgViolations compares one Tool-bound command's Args with the live MCP
// schema of its tool, after the declared conversions, and with the parity row's
// bindings. A composite's DestNone value flag that is not an MCP argument is a
// declared CLI extension (a local control such as phase 4's --timeout). An Arg
// named "<mcpArg>.<field>" is a projection: a positional identifier read out of
// a JSON-document argument and bound to a path parameter.
func arbArgViolations(cmd arbcli.Command, tool gomcp.Tool, row apiparity.Row) []string {
	where := strings.Join(cmd.Path, " ")
	var out []string
	bad := func(format string, a ...any) { out = append(out, where+": "+fmt.Sprintf(format, a...)) }

	required := map[string]bool{}
	for _, r := range tool.InputSchema.Required {
		required[r] = true
	}
	seen := map[string]int{}
	for _, a := range cmd.Args {
		if a.Flag == "api-key" {
			bad("arg %s declares the forbidden value flag --api-key", a.Name)
		}
		if a.Description == "" {
			bad("arg %s has no description", a.Name)
		}
		if prop, field, isProjection := strings.Cut(a.Name, "."); isProjection {
			if _, ok := tool.InputSchema.Properties[prop]; !ok || field == "" {
				bad("projection %s does not name a field of an MCP argument of %s", a.Name, tool.Name)
			}
			if a.Source != arbcli.SourcePositional || a.Dest != arbcli.DestPath || !arbBindingHasParam(row, a.DestName) {
				bad("projection %s must be a positional bound to a path parameter of %s", a.Name, row.Tool)
			}
			continue
		}
		if _, isMCP := tool.InputSchema.Properties[a.Name]; !isMCP && a.Dest == arbcli.DestNone &&
			a.Source == arbcli.SourceFlag && cmd.Marker == arbcli.MarkerComposite {
			continue // a declared CLI extension: a composite's local control flag (design §3.11)
		}
		seen[a.Name]++
		raw, ok := tool.InputSchema.Properties[a.Name]
		if !ok {
			bad("arg %s is not an argument of MCP tool %s", a.Name, tool.Name)
			continue
		}
		prop, _ := raw.(map[string]any)
		schemaType, _ := prop["type"].(string)
		if !arbTypeMatches(a, schemaType) {
			bad("arg %s has type %q with conversion %q, MCP schema says %q", a.Name, a.Type, a.Conversion, schemaType)
		}
		if a.Required != required[a.Name] {
			bad("arg %s required=%v, MCP schema required=%v", a.Name, a.Required, required[a.Name])
		}
		switch a.Dest {
		case arbcli.DestPath:
			if !arbBindingHasParam(row, a.DestName) {
				bad("arg %s targets path parameter %q absent from every binding of %s", a.Name, a.DestName, row.Tool)
			}
		case arbcli.DestQuery:
			if a.DestName == "" {
				bad("arg %s has an empty query key", a.Name)
			}
		case arbcli.DestBody:
			if a.DestName == arbcli.BodyRoot && a.Source != arbcli.SourceDocument && a.Source != arbcli.SourceContent {
				bad("arg %s: only a document or file content may be the whole body", a.Name)
			}
		case arbcli.DestNone:
			// A composite places a DestNone arg itself; it must name a path
			// parameter of one of the row's bindings.
			if cmd.Marker != arbcli.MarkerComposite || !arbBindingHasParam(row, a.DestName) {
				bad("arg %s has no REST destination", a.Name)
			}
		default:
			bad("arg %s has no REST destination", a.Name)
		}
		if arbJSONEncodedStringArgs[a.Name] && a.Conversion != arbcli.ConvJSONString {
			bad("arg %s is a JSON-encoded MCP string and must declare ConvJSONString", a.Name)
		}
		switch a.Source {
		case arbcli.SourcePositional, arbcli.SourceFlag:
		case arbcli.SourceDocument, arbcli.SourceContent:
			if a.Flag != "file" {
				bad("arg %s: documents and content are read through --file", a.Name)
			}
		case arbcli.SourceURL:
			if a.Name != "base_url" || a.Type != "string" || a.Flag != "base-url" || a.Dest != arbcli.DestBody || a.DestName != "baseUrl" {
				bad("arg %s: URL source must map one base_url string to baseUrl", a.Name)
			}
		case arbcli.SourceSecret:
			if !strings.HasSuffix(a.Flag, "-file") {
				bad("arg %s: a secret source flag must name a file (--<name>-file)", a.Name)
			}
		case arbcli.SourceInputs:
			if a.Conversion != arbcli.ConvJSONString || a.Dest != arbcli.DestBody {
				bad("arg %s: typed inputs fill a JSON body object", a.Name)
			}
		case arbcli.SourceWindow:
			if (a.Name != "limit" && a.Name != "offset") || a.Dest != arbcli.DestQuery {
				bad("arg %s: list windows are the limit/offset query", a.Name)
			}
		default:
			bad("arg %s has unknown source %q", a.Name, a.Source)
		}
		if arbSecretArgs[a.Name] && a.Source != arbcli.SourceSecret {
			bad("secret arg %s must use a file/stdin/environment source, never a value flag", a.Name)
		}
	}
	for name := range tool.InputSchema.Properties {
		switch seen[name] {
		case 0:
			bad("MCP argument %s of %s has no command Arg", name, tool.Name)
		case 1:
		default:
			bad("MCP argument %s of %s is mapped %d times", name, tool.Name, seen[name])
		}
	}
	sort.Strings(out)
	return out
}

// requireArbCommandsMatchMCP checks that each named tool has exactly one arb
// command and that its Args map every live MCP argument to a REST destination.
func requireArbCommandsMatchMCP(t *testing.T, tools ...string) {
	t.Helper()
	ds, _ := bootGroupAuthoringStack(t)
	live := map[string]gomcp.Tool{}
	for _, tool := range newMCPServer(ds).ListTools() {
		live[tool.Name] = tool
	}
	byTool := map[string][]arbcli.Command{}
	for _, c := range arbcli.CommandTable() {
		if c.Tool != "" {
			byTool[c.Tool] = append(byTool[c.Tool], c)
		}
	}
	for _, name := range tools {
		tool, ok := live[name]
		require.True(t, ok, "MCP tool %s is not registered", name)
		row, ok := apiparity.Lookup(name)
		require.True(t, ok, "no parity row for %s", name)
		require.Len(t, byTool[name], 1, "tool %s must have exactly one arb command", name)
		require.Empty(t, arbArgViolations(byTool[name][0], tool, row))
	}
}
