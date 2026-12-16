package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// ---- test harness (also used by inputs_test.go and secrets_test.go) ----

// seenRequest is what a fake server received.
type seenRequest struct {
	Method, Path, Query, Body, Auth string
}

// fakeServer records every request (health included) and serves
// /api/v1/health with health and everything else with api.
type fakeServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []seenRequest
}

const healthV1 = `{"status":"ok","version":"9.9.9-test","apiVersion":1}` + "\n"

func healthJSON(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func newFake(t *testing.T, tlsServer bool, health, api http.HandlerFunc) *fakeServer {
	t.Helper()
	f := &fakeServer{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, seenRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(body), Auth: r.Header.Get("Authorization")})
		f.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/health" {
			health(w, r)
			return
		}
		api(w, r)
	})
	if tlsServer {
		f.Server = httptest.NewTLSServer(h)
	} else {
		f.Server = httptest.NewServer(h)
	}
	t.Cleanup(f.Close)
	return f
}

// newFakeServer is a plain-HTTP fake with a current (apiVersion 1) health.
func newFakeServer(t *testing.T, api http.HandlerFunc) *fakeServer {
	return newFake(t, false, healthJSON(healthV1), api)
}

func (f *fakeServer) seen() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.requests...)
}

// apiRequests drops the health calls.
func (f *fakeServer) apiRequests() []seenRequest {
	var out []seenRequest
	for _, r := range f.seen() {
		if r.Path != "/api/v1/health" {
			out = append(out, r)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// testLookup is the parity lookup for test tables.
func testLookup(tool string) (apiparity.Row, bool) {
	rows := map[string]apiparity.Binding{
		"test_put":    {Method: "PUT", Path: "/things/{name}/files/*", Query: "result=json", Result: apiparity.ResultJSON},
		"test_get":    {Method: "GET", Path: "/things/{name}", Result: apiparity.ResultJSON},
		"test_create": {Method: "POST", Path: "/things", Result: apiparity.ResultJSON},
		"test_list":   {Method: "GET", Path: "/things", Result: apiparity.ResultJSON},
		"test_legacy": {Method: "GET", Path: "/things.txt", Result: apiparity.ResultLegacyRaw},
	}
	if tool == "test_groups" {
		return apiparity.Row{Tool: tool, REST: []apiparity.Binding{
			{Method: "GET", Path: "/things/{name}/groups", Result: apiparity.ResultJSON},
			{Method: "GET", Path: "/things/{name}/groups/{nodeId}", Result: apiparity.ResultJSON},
			{Method: "GET", Path: "/things/{name}/groups.txt", Result: apiparity.ResultLegacyRaw},
		}}, true
	}
	b, ok := rows[tool]
	if !ok {
		return apiparity.Row{}, false
	}
	return apiparity.Row{Tool: tool, REST: []apiparity.Binding{b}}, true
}

func nameArg() Arg {
	return Arg{Name: "name", Type: TypeString, Required: true, Description: "Thing name", Source: SourcePositional, Dest: DestPath, DestName: "name"}
}

// testTable exercises every task-4 source, type and destination.
func testTable() []Command {
	return []Command{
		{Path: []string{"thing", "put"}, Tool: "test_put", Short: "Write a thing file", Args: []Arg{
			nameArg(),
			{Name: "file_path", Type: TypeString, Required: true, Description: "File path", Source: SourcePositional, Dest: DestPath, DestName: "*"},
			{Name: "workflowScope", Type: TypeString, Description: "Scope", Source: SourceFlag, Dest: DestQuery},
			{Name: "newName", Type: TypeString, Description: "New name", Source: SourceFlag, Dest: DestBody, DestName: "newName"},
			{Name: "priority", Type: TypeInteger, Description: "Priority", Source: SourceFlag, Dest: DestBody, DestName: "priority"},
			{Name: "weight", Type: TypeString, Description: "Weight (an MCP string holding a number)", Source: SourceFlag, Dest: DestBody, DestName: "weight", Conversion: ConvNumberString},
			{Name: "force", Type: TypeBoolean, Description: "Force", Source: SourceFlag, Dest: DestBody, DestName: "force"},
			{Name: "meta", Type: TypeObject, Description: "Metadata", Source: SourceFlag, Dest: DestBody, DestName: "meta"},
			{Name: "labels", Type: TypeString, Description: "Labels (MCP JSON string)", Source: SourceFlag, Dest: DestBody, DestName: "labels", Conversion: ConvJSONString},
		}},
		{Path: []string{"thing", "get"}, Tool: "test_get", Short: "Get a thing", Args: []Arg{nameArg()}},
		{Path: []string{"thing", "list"}, Tool: "test_list", Short: "List things"},
		{Path: []string{"thing", "create"}, Tool: "test_create", Short: "Create a thing", QuietField: "id", Args: []Arg{
			{Name: "name", Type: TypeString, Required: true, Description: "Thing name", Source: SourceFlag, Dest: DestBody, DestName: "name"},
		}},
		{Path: []string{"thing", "groups"}, Tool: "test_groups", Short: "List groups or get one", Args: []Arg{
			nameArg(),
			{Name: "group.nodeId", Type: TypeString, Description: "Group node id (omit to list all)", Source: SourcePositional, Dest: DestPath, DestName: "nodeId"},
		}},
	}
}

type runOpts struct {
	table    []Command
	lookup   func(string) (apiparity.Row, bool)
	env      map[string]string
	stdin    string
	terminal bool
}

type runResult struct {
	stdout, stderr string
	code           int
}

// runTest drives runner.run — the body of Run — with an isolated
// environment: XDG_CONFIG_HOME and HOME point at empty temp dirs.
func runTest(t *testing.T, o runOpts, args ...string) runResult {
	t.Helper()
	vars := map[string]string{"XDG_CONFIG_HOME": t.TempDir(), "HOME": t.TempDir()}
	for k, v := range o.env {
		vars[k] = v
	}
	table, lookup := o.table, o.lookup
	if table == nil {
		table = testTable()
	}
	if lookup == nil {
		lookup = testLookup
	}
	var out, errb bytes.Buffer
	code := runner{table: table, lookup: lookup}.run(context.Background(), Env{
		Args:             args,
		Getenv:           func(k string) string { return vars[k] },
		Stdin:            strings.NewReader(o.stdin),
		Stdout:           &out,
		Stderr:           &errb,
		StdoutIsTerminal: o.terminal,
		Version:          "0.0.0-test",
		Commit:           "c0ffee",
		Date:             "2026-12-04T00:00:00Z",
	})
	return runResult{stdout: out.String(), stderr: errb.String(), code: code}
}

func onServer(f *fakeServer, env map[string]string) map[string]string {
	m := map[string]string{"ARB_SERVER": f.URL}
	for k, v := range env {
		m[k] = v
	}
	return m
}

// stderrEnvelope decodes the single stderr JSON line.
func stderrEnvelope(t *testing.T, stderr string) errorBody {
	t.Helper()
	if strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
		t.Fatalf("stderr is not one JSON line: %q", stderr)
	}
	var env errorEnvelope
	dec := json.NewDecoder(strings.NewReader(stderr))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("stderr %q: %v", stderr, err)
	}
	return env.Error
}

// ---- tests ----

func TestRunGenericRoundTripsPathQueryAndBody(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.EscapedPath() != "/api/v1/things/a%2Fb%20c/files/dir/x%20y.txt" {
			writeJSON(w, 404, `{"error":"no route","code":"NOT_FOUND"}`)
			return
		}
		writeJSON(w, 200, `{"path":"dir/x y.txt","size":1.50}`+"\n")
	})
	res := runTest(t, runOpts{env: onServer(f, nil)},
		"thing", "put", "a/b c", "dir/x y.txt",
		"--workflow-scope", "shared", "--new-name", "n2", "--priority", "7",
		"--weight", "2.5e3", "--force", "--meta", `{"k":1.50}`, "--labels", `null`)
	if res.code != ExitOK || res.stderr != "" {
		t.Fatalf("code=%d stderr=%q", res.code, res.stderr)
	}
	want := []seenRequest{
		{Method: "GET", Path: "/api/v1/health"},
		{Method: "PUT", Path: "/api/v1/things/a%2Fb%20c/files/dir/x%20y.txt", Query: "result=json&workflowScope=shared",
			Body: `{"force":true,"labels":null,"meta":{"k":1.50},"newName":"n2","priority":7,"weight":2.5e3}`},
	}
	got := f.seen()
	if len(got) != len(want) {
		t.Fatalf("requests = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("request %d = %+v\nwant %+v", i, got[i], want[i])
		}
	}
	if res.stdout != `{"path":"dir/x y.txt","size":1.50}`+"\n" {
		t.Fatalf("stdout = %q", res.stdout)
	}
}

func TestRunGenericObjectFlagNullClearsField(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "put", "a", "f.txt", "--meta", " null ")
	api := f.apiRequests()
	if res.code != ExitOK || len(api) != 1 || api[0].Method != "PUT" || api[0].Body != `{"meta":null}` {
		t.Fatalf("code=%d requests=%+v stderr=%q", res.code, api, res.stderr)
	}
	// A required object argument, or the whole request document, is never null.
	for _, a := range []Arg{
		{Name: "meta", Type: TypeObject, Required: true, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: "meta"},
		{Name: "doc", Type: TypeObject, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: BodyRoot},
	} {
		if _, err := jsonValue(a, "--"+a.Name, "null", true); err == nil {
			t.Fatalf("%s: null accepted", a.Name)
		}
	}
}

func TestRunGenericOmitsUnsetOptionalArguments(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "put", "a", "f.txt")
	api := f.apiRequests()
	if res.code != ExitOK || len(api) != 1 || api[0].Query != "result=json" || api[0].Body != `{}` {
		t.Fatalf("code=%d requests=%+v stderr=%q", res.code, api, res.stderr)
	}
	res = runTest(t, runOpts{env: onServer(f, nil)}, "thing", "list")
	api = f.apiRequests()
	if res.code != ExitOK || api[1].Method != "GET" || api[1].Path != "/api/v1/things" || api[1].Body != "" {
		t.Fatalf("list: code=%d requests=%+v", res.code, api)
	}
}

func TestRunSelectsBindingByPathParams(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v1/things/w1/groups":
			writeJSON(w, 200, `[{"nodeId":"g1"}]`)
		case "/api/v1/things/w1/groups/g%201":
			writeJSON(w, 200, `{"nodeId":"g 1"}`)
		default:
			writeJSON(w, 404, `{"error":"no route","code":"NOT_FOUND"}`)
		}
	})
	all := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "groups", "w1")
	one := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "groups", "w1", "g 1")
	if all.code != 0 || all.stdout != `[{"nodeId":"g1"}]`+"\n" || one.code != 0 || one.stdout != `{"nodeId":"g 1"}`+"\n" {
		t.Fatalf("all=%+v one=%+v", all, one)
	}
	api := f.apiRequests()
	if len(api) != 2 || api[0].Path != "/api/v1/things/w1/groups" || api[1].Path != "/api/v1/things/w1/groups/g%201" {
		t.Fatalf("requests = %+v", api)
	}
}

func TestRunUsageErrorsSendZeroRequests(t *testing.T) {
	cases := [][]string{
		{"nosuch"},
		{"thing", "nosuch"},
		{"thing", "get"},
		{"thing", "get", "a", "b"},
		{"thing", "get", ""},
		{"thing", "get", "a", "--bogus"},
		{"thing", "get", "a", "--quiet"},
		{"thing", "put", "a", "f", "--priority", "x"},
		{"thing", "put", "a", "f", "--weight", "1,5"},
		{"thing", "put", "a", "f", "--meta", "{"},
		{"thing", "put", "a", "f", "--meta", "[1]"},
		{"thing", "put", "a", "f", "--labels", "not json"},
		{"thing", "put", "a", "f", "--force=maybe"},
		{"thing", "put", "a", "../f"},
		{"thing", "put", "a", "dir//f"},
		{"thing", "create"},
		{"thing", "create", "--name", "x", "--quiet", "--table"},
		{"thing", "get", "a", "--server", "http://user:SYNTHETIC-PW@example.invalid"},
		{"thing", "get", "a", "--server", "ftp://example.invalid"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"id":"x"}`) })
			res := runTest(t, runOpts{env: onServer(f, nil)}, args...)
			if res.code != ExitUsage {
				t.Fatalf("code = %d, want 2 (stderr %q)", res.code, res.stderr)
			}
			if e := stderrEnvelope(t, res.stderr); e.Code != CodeUsage || e.Status != 0 || e.Message == "" {
				t.Fatalf("envelope = %+v", e)
			}
			if n := len(f.seen()); n != 0 {
				t.Fatalf("server saw %d requests: %+v", n, f.seen())
			}
			if res.stdout != "" || strings.Contains(res.stderr, "SYNTHETIC-PW") {
				t.Fatalf("stdout=%q stderr=%q", res.stdout, res.stderr)
			}
		})
	}
}

func TestRunHelpSendsNoRequest(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	cases := map[string][]string{
		"root":       {"--help"},
		"bare group": {"thing"},
		"leaf":       {"thing", "put", "--help"},
		"no args":    nil,
	}
	for name, args := range cases {
		res := runTest(t, runOpts{env: onServer(f, nil)}, args...)
		if res.code != ExitOK || res.stdout == "" || res.stderr != "" {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q", name, res.code, res.stdout, res.stderr)
		}
	}
	leaf := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "put", "--help").stdout
	for _, want := range []string{"--workflow-scope", "--new-name", "--priority", "--force", "--meta", "--server", "--ca-cert", "--table", "<name>", "<file_path>", "MCP tool: test_put"} {
		if !strings.Contains(leaf, want) {
			t.Errorf("leaf help lacks %q:\n%s", want, leaf)
		}
	}
	if strings.Contains(leaf, "--quiet") {
		t.Errorf("put has no QuietField but help shows --quiet")
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("help sent %d requests", n)
	}
}

func TestRunExitCodeForEveryStatusClass(t *testing.T) {
	cases := []struct {
		status        int
		body          string
		exit          int
		code          string
		msgContains   string
		msgNotContain string
	}{
		{404, `{"error":"thing not found: a","code":"NOT_FOUND"}`, ExitNotFound, "NOT_FOUND", "thing not found: a", ""},
		{401, `{"error":"authentication required","code":"UNAUTHORIZED"}`, ExitAuth, "UNAUTHORIZED", "local-mode", ""},
		{403, `<html><body>Forbidden by proxy</body></html>`, ExitAuth, "FORBIDDEN", "HTTP 403", "<html"},
		{400, `{"error":"invalid request body","code":"BAD_REQUEST"}`, ExitRejected, "BAD_REQUEST", "invalid request body", ""},
		{409, `{"error":"already exists","code":"CONFLICT"}`, ExitRejected, "CONFLICT", "already exists", ""},
		{422, `{"error":"invalid manifest","code":"VALIDATION_FAILED"}`, ExitRejected, "VALIDATION_FAILED", "invalid manifest", ""},
		{429, ``, ExitRejected, "TOO_MANY_REQUESTS", "HTTP 429", ""},
		{500, `{"error":"internal server error","code":"INTERNAL_ERROR"}`, ExitUnavailable, "INTERNAL_ERROR", "server http://127.0.0.1", ""},
		{501, `{"error":"not implemented","code":"NOT_IMPLEMENTED"}`, ExitUnavailable, "NOT_IMPLEMENTED", "not implemented", ""},
		{503, `<html>Service Unavailable</html>`, ExitUnavailable, "UNAVAILABLE", "HTTP 503", "<html"},
		{200, `<html>ok</html>`, ExitError, CodeInternal, "not valid JSON", "<html"},
		{200, ``, ExitError, CodeInternal, "not valid JSON", ""},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status)+" "+tc.code, func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.EscapedPath() != "/api/v1/things/a" {
					writeJSON(w, 418, `{"error":"wrong request","code":"TEST_MISMATCH"}`)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
			e := stderrEnvelope(t, res.stderr)
			if res.code != tc.exit || e.Code != tc.code || e.Status != tc.status || !strings.Contains(e.Message, tc.msgContains) {
				t.Fatalf("code=%d envelope=%+v", res.code, e)
			}
			if tc.msgNotContain != "" && strings.Contains(res.stderr, tc.msgNotContain) {
				t.Fatalf("stderr echoes the body: %q", res.stderr)
			}
			if res.stdout != "" || len(f.apiRequests()) != 1 {
				t.Fatalf("stdout=%q api=%+v", res.stdout, f.apiRequests())
			}
		})
	}
}

func TestRunUnreachableServerExits6NamingURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	res := runTest(t, runOpts{env: map[string]string{"ARB_SERVER": url}}, "thing", "get", "a")
	e := stderrEnvelope(t, res.stderr)
	if res.code != ExitUnavailable || e.Code != CodeUnreachable || !strings.Contains(e.Message, url+"/api/v1/health") {
		t.Fatalf("code=%d envelope=%+v", res.code, e)
	}
}

func TestRunOutputModes(t *testing.T) {
	body := `{"n":1.50,"big":12345678901234567890,"list":[]}` + "\n"
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v1/things/a" {
			writeJSON(w, 404, `{"error":"x","code":"NOT_FOUND"}`)
			return
		}
		writeJSON(w, 200, body)
	})
	term := runTest(t, runOpts{env: onServer(f, nil), terminal: true}, "thing", "get", "a")
	if term.code != 0 || term.stdout != "{\n  \"n\": 1.50,\n  \"big\": 12345678901234567890,\n  \"list\": []\n}\n" {
		t.Fatalf("terminal: %d %q", term.code, term.stdout)
	}
	piped := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
	if piped.code != 0 || piped.stdout != `{"n":1.50,"big":12345678901234567890,"list":[]}`+"\n" {
		t.Fatalf("piped: %d %q", piped.code, piped.stdout)
	}
	table := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a", "--table")
	if table.code != 0 || !strings.HasPrefix(table.stdout, "FIELD") || !strings.Contains(table.stdout, "1.50") || strings.Contains(table.stdout, "\x1b") {
		t.Fatalf("table: %d %q", table.code, table.stdout)
	}
}

func TestRunEmptyListAsRESTReturnsIt(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v1/things" {
			writeJSON(w, 200, "[]\n")
			return
		}
		writeJSON(w, 404, `{"error":"x","code":"NOT_FOUND"}`)
	})
	if res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "list"); res.code != 0 || res.stdout != "[]\n" {
		t.Fatalf("json: %d %q", res.code, res.stdout)
	}
	if res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "list", "--table"); res.code != 0 || res.stdout != "(no rows)\n" {
		t.Fatalf("table: %d %q", res.code, res.stdout)
	}
}

func TestRunQuietPrintsOnlyTheIdentifier(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/api/v1/things" || string(b) != `{"name":"w1"}` {
			writeJSON(w, 400, `{"error":"unexpected request","code":"BAD_REQUEST"}`)
			return
		}
		writeJSON(w, 201, `{"id":"inst-123","name":"w1"}`)
	})
	res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "create", "--name", "w1", "--quiet")
	if res.code != 0 || res.stdout != "inst-123\n" || res.stderr != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
}

func TestRunQuietMissingFieldIsInternal(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"name":"w1"}`) })
	res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "create", "--name", "w1", "--quiet")
	if e := stderrEnvelope(t, res.stderr); res.code != ExitError || e.Code != CodeInternal || e.Status != 200 {
		t.Fatalf("code=%d envelope=%+v", res.code, e)
	}
}

func TestRunServerPrecedence(t *testing.T) {
	ok := func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) }
	flagSrv, envSrv, cfgSrv := newFakeServer(t, ok), newFakeServer(t, ok), newFakeServer(t, ok)
	xdg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(xdg, "arb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "arb", "config.yaml"), []byte("server: "+cfgSrv.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTest(t, runOpts{env: map[string]string{"XDG_CONFIG_HOME": xdg, "ARB_SERVER": envSrv.URL}}, "thing", "get", "a", "--server", flagSrv.URL)
	runTest(t, runOpts{env: map[string]string{"XDG_CONFIG_HOME": xdg, "ARB_SERVER": envSrv.URL}}, "thing", "get", "b")
	runTest(t, runOpts{env: map[string]string{"XDG_CONFIG_HOME": xdg}}, "thing", "get", "c")
	for name, tc := range map[string]struct {
		srv  *fakeServer
		path string
	}{"flag": {flagSrv, "/api/v1/things/a"}, "env": {envSrv, "/api/v1/things/b"}, "config": {cfgSrv, "/api/v1/things/c"}} {
		api := tc.srv.apiRequests()
		if len(api) != 1 || api[0].Path != tc.path {
			t.Errorf("%s server saw %+v, want one request to %s", name, api, tc.path)
		}
	}
}

func TestRunDefaultServerIsLocalhost8080(t *testing.T) {
	var hosts []string
	rt := roundTrip(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Scheme+"://"+r.URL.Host+r.URL.Path)
		body := `{}`
		if r.URL.Path == "/api/v1/health" {
			body = healthV1
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	var out, errb bytes.Buffer
	code := runner{table: testTable(), lookup: testLookup}.run(context.Background(), Env{
		Args: []string{"thing", "get", "a"}, Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return "/nonexistent-arb-test-config"
			}
			return ""
		},
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Transport: rt, Version: "0.0.0-test",
	})
	want := []string{"http://localhost:8080/api/v1/health", "http://localhost:8080/api/v1/things/a"}
	if code != 0 || strings.Join(hosts, " ") != strings.Join(want, " ") {
		t.Fatalf("code=%d hosts=%v stderr=%q", code, hosts, errb.String())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunTLSWithExtraCA(t *testing.T) {
	f := newFake(t, true, healthJSON(healthV1), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v1/things/a" {
			writeJSON(w, 404, `{"error":"x","code":"NOT_FOUND"}`)
			return
		}
		writeJSON(w, 200, `{"ok":true}`)
	})
	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a", "--ca-cert", caPath); res.code != 0 || res.stdout != `{"ok":true}`+"\n" {
		t.Fatalf("--ca-cert: %d %q %q", res.code, res.stdout, res.stderr)
	}
	if res := runTest(t, runOpts{env: onServer(f, map[string]string{"ARB_CA_CERT": caPath})}, "thing", "get", "a"); res.code != 0 {
		t.Fatalf("ARB_CA_CERT: %d %q", res.code, res.stderr)
	}
	xdg := t.TempDir()
	_ = os.MkdirAll(filepath.Join(xdg, "arb"), 0o755)
	if err := os.WriteFile(filepath.Join(xdg, "arb", "config.yaml"), []byte("ca_cert: "+caPath+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := runTest(t, runOpts{env: onServer(f, map[string]string{"XDG_CONFIG_HOME": xdg})}, "thing", "get", "a"); res.code != 0 {
		t.Fatalf("config ca_cert: %d %q", res.code, res.stderr)
	}
	before := len(f.apiRequests())
	res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
	e := stderrEnvelope(t, res.stderr)
	if res.code != ExitUnavailable || e.Code != CodeUnreachable || !strings.Contains(e.Message, f.URL) || !strings.Contains(e.Message, "certificate") {
		t.Fatalf("no CA: code=%d envelope=%+v", res.code, e)
	}
	if len(f.apiRequests()) != before {
		t.Fatal("an untrusted server received an API request")
	}
}

func TestRunBadCACertIsUsage(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	bad := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(bad, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, []byte(" \n\t"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(t.TempDir(), "missing.pem"), empty, bad} {
		for _, args := range [][]string{{"thing", "get", "a"}, {"version"}} {
			res := runTest(t, runOpts{table: append(testTable(), cliOnlyCommands()...), env: onServer(f, nil)}, append(args, "--ca-cert", path)...)
			e := stderrEnvelope(t, res.stderr)
			if res.code != ExitUsage || e.Code != CodeUsage || e.Status != 0 || !strings.Contains(e.Message, path) {
				t.Errorf("%s %v: code=%d envelope=%+v, want local USAGE naming CA file", path, args, res.code, e)
			}
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("server saw %d requests", n)
	}
}

func TestRunMalformedConfigFileIsUsage(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	xdg := t.TempDir()
	_ = os.MkdirAll(filepath.Join(xdg, "arb"), 0o755)
	cfg := filepath.Join(xdg, "arb", "config.yaml")
	if err := os.WriteFile(cfg, []byte("server: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := runTest(t, runOpts{env: map[string]string{"XDG_CONFIG_HOME": xdg}}, "thing", "get", "a")
	if e := stderrEnvelope(t, res.stderr); res.code != ExitUsage || !strings.Contains(e.Message, cfg) {
		t.Fatalf("code=%d envelope=%+v", res.code, e)
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("server saw %d requests", n)
	}
}

func TestRunSendsEnvTokenAndNeverPrintsIt(t *testing.T) {
	const token = "tok-SYNTHETIC-0001"
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v1/things/denied" {
			writeJSON(w, 403, `{"error":"token `+token+` lacks access","code":"FORBIDDEN"}`)
			return
		}
		writeJSON(w, 200, `{"ok":true}`)
	})
	ok := runTest(t, runOpts{env: onServer(f, map[string]string{"ARB_TOKEN": token})}, "thing", "get", "a")
	denied := runTest(t, runOpts{env: onServer(f, map[string]string{"ARB_TOKEN": token})}, "thing", "get", "denied")
	for _, r := range f.seen() {
		if r.Auth != "Bearer "+token {
			t.Fatalf("request %s %s carried Authorization %q", r.Method, r.Path, r.Auth)
		}
	}
	if ok.code != 0 || denied.code != ExitAuth {
		t.Fatalf("codes %d %d", ok.code, denied.code)
	}
	for _, s := range []string{ok.stdout, ok.stderr, denied.stdout, denied.stderr} {
		if strings.Contains(s, token) {
			t.Fatalf("token printed: %q", s)
		}
	}
	if !strings.Contains(denied.stderr, "[REDACTED]") {
		t.Fatalf("redaction marker missing: %q", denied.stderr)
	}
	runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
	if last := f.seen()[len(f.seen())-1]; last.Auth != "" {
		t.Fatalf("Authorization sent without ARB_TOKEN: %q", last.Auth)
	}
}

func TestRunHasNoVerificationBypass(t *testing.T) {
	var errb bytes.Buffer
	rc := &RunContext{Env: &Env{}, Stderr: &errb}
	root := runner{table: testTable(), lookup: testLookup}.buildRoot(rc)
	names := flagNames(root)
	if len(names) < 4 {
		t.Fatalf("flag walk found only %v", names)
	}
	for _, n := range names {
		l := strings.ToLower(n)
		if strings.Contains(l, "insecure") || strings.Contains(l, "skip-verify") || strings.Contains(l, "no-verify") {
			t.Fatalf("flag --%s disables verification", n)
		}
	}
	files, _ := filepath.Glob("*.go")
	checked := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(data))
		if strings.Contains(lower, "insecure") || strings.Contains(lower, "skipverify") {
			t.Fatalf("%s mentions a verification bypass", file)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no production sources checked")
	}
}

// flagNames lists every flag of c and its descendants.
func flagNames(c *cobra.Command) []string {
	var names []string
	add := func(f *pflag.Flag) { names = append(names, f.Name) }
	c.Flags().VisitAll(add)
	c.PersistentFlags().VisitAll(add)
	for _, sub := range c.Commands() {
		names = append(names, flagNames(sub)...)
	}
	return names
}

func TestRunRejectsInvalidTable(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	bad := append(testTable(), Command{Path: []string{"thing", "ghost"}, Tool: "no_such_tool", Short: "Ghost"})
	res := runTest(t, runOpts{table: bad, env: onServer(f, nil)}, "thing", "get", "a")
	if e := stderrEnvelope(t, res.stderr); res.code != ExitError || e.Code != CodeInternal || !strings.Contains(e.Message, "no_such_tool") {
		t.Fatalf("code=%d envelope=%+v", res.code, e)
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("server saw %d requests", n)
	}
}

func TestRunRejectsMissingStreams(t *testing.T) {
	var errb bytes.Buffer
	if code := Run(context.Background(), Env{Stderr: &errb}); code != ExitError || !strings.Contains(errb.String(), `"code":"INTERNAL"`) {
		t.Fatalf("code=%d stderr=%q", code, errb.String())
	}
	if code := Run(context.Background(), Env{}); code != ExitError {
		t.Fatalf("empty Env: code=%d", code)
	}
}

func TestRunNilArgsDoesNotReadProcessArgs(t *testing.T) {
	res := runTest(t, runOpts{})
	if res.code != ExitOK || !strings.Contains(res.stdout, "Usage:") {
		t.Fatalf("code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
}

// TestRunUsesTheRealCommandTable drives the exported Run.
func TestRunUsesTheRealCommandTable(t *testing.T) {
	var out, errb bytes.Buffer
	env := Env{Args: []string{"--help"}, Getenv: func(string) string { return "" }, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb}
	if code := Run(context.Background(), env); code != ExitOK {
		t.Fatalf("--help: code=%d stderr=%q", code, errb.String())
	}
	for _, want := range []string{"--server", "--ca-cert", "--table"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("root help lacks %s:\n%s", want, out.String())
		}
	}
	for _, c := range CommandTable() {
		if !strings.Contains(out.String(), c.Path[0]) {
			t.Fatalf("root help lacks command group %q", c.Path[0])
		}
	}
	out.Reset()
	errb.Reset()
	env.Args = []string{"no-such-command-xyz"}
	if code := Run(context.Background(), env); code != ExitUsage || !strings.Contains(errb.String(), `"code":"USAGE"`) {
		t.Fatalf("unknown command: code=%d stderr=%q", code, errb.String())
	}
}

func TestRunGenericAgainstRealParityRow(t *testing.T) {
	row, ok := apiparity.Lookup("workflow_get")
	if !ok {
		t.Fatal("apiparity has no workflow_get row")
	}
	candidates, err := genericBindings(row)
	if err != nil {
		t.Fatal(err)
	}
	b := candidates[0]
	var args []Arg
	wantPath := "/api/v1" + b.Path
	var cli []string
	for i, p := range pathParamNames(b.Path) {
		args = append(args, Arg{Name: p, Type: TypeString, Required: true, Description: "id", Source: SourcePositional, Dest: DestPath, DestName: p})
		v := "v" + string(rune('a'+i)) + "/x"
		cli = append(cli, v)
		wantPath = strings.Replace(wantPath, "{"+p+"}", "v"+string(rune('a'+i))+"%2Fx", 1)
	}
	table := []Command{{Path: []string{"real", "get"}, Tool: "workflow_get", Short: "Real row", Args: args}}
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != b.Method || r.URL.EscapedPath() != wantPath || r.URL.RawQuery != b.Query {
			writeJSON(w, 404, `{"error":"x","code":"NOT_FOUND"}`)
			return
		}
		writeJSON(w, 200, `{"name":"va/x"}`)
	})
	res := runTest(t, runOpts{table: table, lookup: apiparity.Lookup, env: onServer(f, nil)}, append([]string{"real", "get"}, cli...)...)
	if res.code != 0 || res.stdout != `{"name":"va/x"}`+"\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q api=%+v", res.code, res.stdout, res.stderr, f.apiRequests())
	}
}

func TestRunCompositeHandshakesOnceAndValidatesFirst(t *testing.T) {
	get, _ := testLookup("test_get")
	composite := Command{Path: []string{"thing", "twice"}, Tool: "test_get", Marker: MarkerComposite, Short: "Get twice",
		Args: []Arg{nameArg(), {Name: "mode", Type: TypeString, Description: "Mode", Source: SourceFlag, Dest: DestNone}},
		Run: func(ctx context.Context, rc *RunContext, args []string) error {
			built, err := rc.BuildRequest(args)
			if err != nil {
				return err
			}
			if mode, set := rc.FlagValue("mode"); set && mode != "ok" {
				return NewUsageError("--mode must be ok")
			}
			if _, err := rc.Call(ctx, get.REST[0], built.PathParams, nil, nil); err != nil {
				return err
			}
			resp, err := rc.Call(ctx, get.REST[0], built.PathParams, nil, nil)
			if err != nil {
				return err
			}
			return rc.Emit(resp, "")
		}}
	cliOnly := Command{Path: []string{"hello"}, Marker: MarkerCLIOnly, Short: "Say hello",
		Run: func(ctx context.Context, rc *RunContext, args []string) error {
			if err := rc.Connect(ctx); err != nil {
				return err
			}
			if rc.Client == nil || rc.Server.URL == "" {
				return NewInternalError("cli-only command ran without a client")
			}
			_, err := io.WriteString(rc.Stdout, "hello "+rc.Server.Source+"\n")
			return err
		}}
	table := append(testTable(), composite, cliOnly)
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"n":1}`) })

	res := runTest(t, runOpts{table: table, env: onServer(f, nil)}, "thing", "twice", "a b")
	got := f.seen()
	if res.code != 0 || res.stdout != `{"n":1}`+"\n" || len(got) != 3 || got[0].Path != "/api/v1/health" || got[1].Path != "/api/v1/things/a%20b" || got[2].Path != "/api/v1/things/a%20b" {
		t.Fatalf("code=%d stdout=%q seen=%+v", res.code, res.stdout, got)
	}
	res = runTest(t, runOpts{table: table, env: onServer(f, nil)}, "thing", "twice", "a", "--mode", "bad")
	if res.code != ExitUsage || len(f.seen()) != 3 {
		t.Fatalf("composite usage: code=%d seen=%d", res.code, len(f.seen()))
	}
	res = runTest(t, runOpts{table: table, env: onServer(f, nil)}, "hello")
	if res.code != 0 || res.stdout != "hello env\n" || len(f.seen()) != 3 {
		t.Fatalf("cli-only: code=%d stdout=%q seen=%d", res.code, res.stdout, len(f.seen()))
	}
	res = runTest(t, runOpts{table: table, env: onServer(f, nil)}, "hello", "--server", "http://user:SYNTHETIC-PW@example.invalid")
	if res.code != ExitUsage || strings.Contains(res.stderr, "SYNTHETIC-PW") || len(f.seen()) != 3 {
		t.Fatalf("cli-only bad server: code=%d stderr=%q seen=%d", res.code, res.stderr, len(f.seen()))
	}
}
