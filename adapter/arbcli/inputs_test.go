package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// inputsLookup adds the task-5 rows to testLookup.
func inputsLookup(tool string) (apiparity.Row, bool) {
	rows := map[string]apiparity.Binding{
		"test_trigger": {Method: "POST", Path: "/things/{name}/trigger", Result: apiparity.ResultJSON},
		"test_doc":     {Method: "POST", Path: "/things", Result: apiparity.ResultJSON},
		"test_update":  {Method: "PUT", Path: "/things/{name}", Result: apiparity.ResultJSON},
		"test_write":   {Method: "PUT", Path: "/things/{name}/files/*", Query: "result=json", Result: apiparity.ResultJSON},
		"test_note":    {Method: "POST", Path: "/things/{name}/notes", Result: apiparity.ResultJSON},
		"test_events":  {Method: "GET", Path: "/events", Result: apiparity.ResultJSON},
		"test_connect": {Method: "POST", Path: "/connections", Result: apiparity.ResultJSON},
	}
	if b, ok := rows[tool]; ok {
		return apiparity.Row{Tool: tool, REST: []apiparity.Binding{b}}, true
	}
	return testLookup(tool)
}

func apiKeyArg() Arg {
	return Arg{Name: "api_key", Type: TypeString, Description: "Provider API key", Source: SourceSecret, Dest: DestBody, DestName: "api_key", EnvVar: EnvAPIKey}
}

func inputsTable() []Command {
	return []Command{
		{Path: []string{"thing", "trigger"}, Tool: "test_trigger", Short: "Trigger a thing", QuietField: "id", Args: []Arg{
			nameArg(),
			{Name: "variables", Type: TypeString, Description: "Trigger inputs", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
			{Name: "priority", Type: TypeString, Description: "Priority", Source: SourceFlag, Dest: DestBody, DestName: "priority"},
			apiKeyArg(),
		}},
		{Path: []string{"thing", "create"}, Tool: "test_doc", Short: "Create from a document", Args: []Arg{
			{Name: "definition", Type: TypeString, Required: true, Description: "Thing document", Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: BodyRoot, Conversion: ConvJSONString},
		}},
		{Path: []string{"thing", "update"}, Tool: "test_update", Short: "Update from a document", Args: []Arg{
			nameArg(),
			{Name: "definition", Type: TypeObject, Required: true, Description: "Thing document", Source: SourceDocument, Dest: DestBody, DestName: BodyRoot},
			{Name: "visibility", Type: TypeString, Description: "Visibility", Source: SourceFlag, Dest: DestBody, DestName: "visibility"},
		}},
		{Path: []string{"thing", "write"}, Tool: "test_write", Short: "Write a file", Args: []Arg{
			nameArg(),
			{Name: "path", Type: TypeString, Required: true, Description: "File path", Source: SourcePositional, Dest: DestPath, DestName: "*"},
			{Name: "content", Type: TypeString, Required: true, Description: "File content", Source: SourceContent, Dest: DestBody, DestName: BodyRoot},
		}},
		{Path: []string{"thing", "note"}, Tool: "test_note", Short: "Add a note", Args: []Arg{
			nameArg(),
			{Name: "content", Type: TypeString, Required: true, Description: "Note text", Source: SourceContent, Dest: DestBody, DestName: "content"},
		}},
		{Path: []string{"event", "list"}, Tool: "test_events", Short: "List events", Args: []Arg{
			{Name: "since", Type: TypeString, Description: "Only events at or after this time", Source: SourceFlag, Dest: DestQuery, Conversion: ConvRFC3339},
			{Name: "limit", Type: TypeNumber, Description: "Maximum rows", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
			{Name: "offset", Type: TypeInteger, Description: "Rows to skip", Source: SourceWindow, Dest: DestQuery},
		}},
		{Path: []string{"connection", "create"}, Tool: "test_connect", Short: "Create a connection", Args: []Arg{
			{Name: "name", Type: TypeString, Required: true, Description: "Connection name", Source: SourceFlag, Dest: DestBody, DestName: "name"},
			apiKeyArg(),
		}},
	}
}

// okServer answers every API request with {"id":"inst-1"} and records it.
func okServer(t *testing.T) *fakeServer {
	return newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"id":"inst-1"}`) })
}

func runInputs(t *testing.T, f *fakeServer, env map[string]string, stdin string, args ...string) runResult {
	t.Helper()
	return runTest(t, runOpts{table: inputsTable(), lookup: inputsLookup, env: onServer(f, env), stdin: stdin}, args...)
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// onlyAPI asserts exactly one API request and returns it.
func onlyAPI(t *testing.T, f *fakeServer, res runResult) seenRequest {
	t.Helper()
	api := f.apiRequests()
	if res.code != ExitOK || len(api) != 1 {
		t.Fatalf("code=%d stderr=%q api=%+v", res.code, res.stderr, api)
	}
	return api[0]
}

func assertUsageNoRequest(t *testing.T, f *fakeServer, res runResult, contains string) {
	t.Helper()
	e := stderrEnvelope(t, res.stderr)
	if res.code != ExitUsage || e.Code != CodeUsage || !strings.Contains(e.Message, contains) {
		t.Fatalf("code=%d envelope=%+v, want USAGE containing %q", res.code, e, contains)
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("server saw %d requests: %+v", n, f.seen())
	}
}

func TestRunDocumentFromFileAndStdin(t *testing.T) {
	doc := `{"name":"w1","n":1.50,"nodes":[]}`
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "create", "--file", writeTemp(t, "doc.json", doc+"\n")))
	if got.Method != "POST" || got.Path != "/api/v1/things" || got.Body != doc {
		t.Fatalf("file: %+v", got)
	}
	f = okServer(t)
	got = onlyAPI(t, f, runInputs(t, f, nil, "\n"+doc+"\n", "thing", "create", "--file", "-"))
	if got.Body != doc {
		t.Fatalf("stdin: %+v", got)
	}
}

func TestRunDocumentMergesFlagFields(t *testing.T) {
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "update", "a b", "--file", writeTemp(t, "doc.json", `{"name":"w1","visibility":"private","n":1.50}`), "--visibility", "public"))
	if got.Method != "PUT" || got.Path != "/api/v1/things/a%20b" || got.Body != `{"n":1.50,"name":"w1","visibility":"public"}` {
		t.Fatalf("got %+v", got)
	}
	f = okServer(t)
	res := runInputs(t, f, nil, "", "thing", "update", "a", "--file", writeTemp(t, "arr.json", `[1]`), "--visibility", "public")
	assertUsageNoRequest(t, f, res, "must hold a JSON object")
}

func TestRunDocumentErrorsAreUsage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	cases := map[string]struct {
		args  []string
		stdin string
		want  string
	}{
		"no --file":    {[]string{"thing", "create"}, "", "required flag --file"},
		"unreadable":   {[]string{"thing", "create", "--file", missing}, "", missing},
		"invalid JSON": {[]string{"thing", "create", "--file", writeTemp(t, "bad.json", `{"a":`)}, "", "not valid JSON"},
		"empty file":   {[]string{"thing", "create", "--file", writeTemp(t, "empty.json", " \n")}, "", "is empty"},
		"empty stdin":  {[]string{"thing", "create", "--file", "-"}, "", "is empty"},
		"empty path":   {[]string{"thing", "create", "--file", ""}, "", "needs a file path"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := okServer(t)
			assertUsageNoRequest(t, f, runInputs(t, f, nil, tc.stdin, tc.args...), tc.want)
		})
	}
}

func TestRunContentFromFileAndStdin(t *testing.T) {
	content := "line 1\n\tline 2 \x00\xff\xfe binary-safe\n"
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "write", "w1", "dir/a b.txt", "--file", writeTemp(t, "c.txt", content)))
	if got.Method != "PUT" || got.Path != "/api/v1/things/w1/files/dir/a%20b.txt" || got.Query != "result=json" || got.Body != content {
		t.Fatalf("file: %+v", got)
	}
	f = okServer(t)
	if got := onlyAPI(t, f, runInputs(t, f, nil, content, "thing", "write", "w1", "a.txt")); got.Body != content {
		t.Fatalf("implicit stdin: %+v", got)
	}
	f = okServer(t)
	if got := onlyAPI(t, f, runInputs(t, f, nil, content, "thing", "write", "w1", "a.txt", "--file", "-")); got.Body != content {
		t.Fatalf("--file -: %+v", got)
	}
	f = okServer(t)
	if got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "write", "w1", "empty.txt")); got.Body != "" {
		t.Fatalf("empty content: %+v", got)
	}
}

func TestRunContentAsJSONField(t *testing.T) {
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "hello \"world\"\n", "thing", "note", "w1"))
	if got.Path != "/api/v1/things/w1/notes" || got.Body != `{"content":"hello \"world\"\n"}` {
		t.Fatalf("got %+v", got)
	}
	f = okServer(t)
	assertUsageNoRequest(t, f, runInputs(t, f, nil, "\xff\xfe", "thing", "note", "w1"), "not valid UTF-8")
}

func TestRunInputsMergeWithInputWinning(t *testing.T) {
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "trigger", "w1",
		"--inputs-json", `{"a":1.50,"b":"x","n":{"deep":true}}`, "--input", "b=y", "--input", "c=z=1", "--priority", "high"))
	if got.Method != "POST" || got.Path != "/api/v1/things/w1/trigger" ||
		got.Body != `{"priority":"high","variables":{"a":1.50,"b":"y","c":"z=1","n":{"deep":true}}}` {
		t.Fatalf("got %+v", got)
	}
}

func TestRunInputsJSONFromFileAndStdin(t *testing.T) {
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "trigger", "w1", "--inputs-json", "@"+writeTemp(t, "in.json", `{"k":[1,2]}`)))
	if got.Body != `{"variables":{"k":[1,2]}}` {
		t.Fatalf("@file: %+v", got)
	}
	f = okServer(t)
	got = onlyAPI(t, f, runInputs(t, f, nil, `{"k":"from-stdin"}`, "thing", "trigger", "w1", "--inputs-json", "-", "--input", "j=2"))
	if got.Body != `{"variables":{"j":"2","k":"from-stdin"}}` {
		t.Fatalf("stdin: %+v", got)
	}
	f = okServer(t)
	got = onlyAPI(t, f, runInputs(t, f, nil, "", "thing", "trigger", "w1"))
	if got.Body != `{}` {
		t.Fatalf("no inputs: %+v", got)
	}
}

func TestRunInputsJSONNamedDashFileDoesNotConsumeStdin(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("-", []byte(`{"source":"file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, syntheticKey, "thing", "trigger", "w1", "--inputs-json", "@-", "--api-key-file", "-"))
	if got.Body != `{"api_key":"`+syntheticKey+`","variables":{"source":"file"}}` {
		t.Fatalf("request=%+v", got)
	}
}

func TestRunInputsErrorsAreUsage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	cases := map[string]struct {
		args []string
		want string
	}{
		"invalid JSON":  {[]string{"--inputs-json", `{"a":`}, "JSON object"},
		"not an object": {[]string{"--inputs-json", `[1,2]`}, "JSON object"},
		"null":          {[]string{"--inputs-json", `null`}, "JSON object"},
		"missing @file": {[]string{"--inputs-json", "@" + missing}, missing},
		"no equals":     {[]string{"--input", "novalue"}, "key=value"},
		"empty key":     {[]string{"--input", "=v"}, "key=value"},
		"duplicate key": {[]string{"--input", "a=1", "--input", "a=2"}, "more than once"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := okServer(t)
			res := runInputs(t, f, nil, "", append([]string{"thing", "trigger", "w1"}, tc.args...)...)
			assertUsageNoRequest(t, f, res, tc.want)
		})
	}
}

func TestRunRejectsTwoStdinConsumers(t *testing.T) {
	f := okServer(t)
	res := runInputs(t, f, nil, `{"a":1}`, "thing", "trigger", "w1", "--inputs-json", "-", "--api-key-file", "-")
	assertUsageNoRequest(t, f, res, "--inputs-json - and --api-key-file -")
	if strings.Contains(res.stderr, `{"a":1}`) {
		t.Fatal("stdin was read and echoed")
	}
}

func TestRunTimeValidation(t *testing.T) {
	f := okServer(t)
	got := onlyAPI(t, f, runInputs(t, f, nil, "", "event", "list", "--since", "2026-12-04T10:00:00+01:00"))
	if got.Method != "GET" || got.Path != "/api/v1/events" || got.Query != "since=2026-12-04T10%3A00%3A00%2B01%3A00" {
		t.Fatalf("got %+v", got)
	}
	for _, bad := range []string{"2026-12-04", "yesterday", "2026-12-04 10:00:00", "2026-13-04T10:00:00Z", ""} {
		f := okServer(t)
		assertUsageNoRequest(t, f, runInputs(t, f, nil, "", "event", "list", "--since", bad), "RFC 3339")
	}
}

func TestRunWindowPassesThroughWithoutPaging(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("offset") != "5" {
			writeJSON(w, 400, `{"error":"window not forwarded","code":"BAD_REQUEST"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[{"id":"e6"},{"id":"e7"}]`)
	})
	res := runInputs(t, f, nil, "", "event", "list", "--limit", "2", "--offset", "5")
	got := onlyAPI(t, f, res)
	if got.Query != "limit=2&offset=5" || res.stdout != `[{"id":"e6"},{"id":"e7"}]`+"\n" {
		t.Fatalf("got %+v stdout=%q", got, res.stdout)
	}
	f = okServer(t)
	if got := onlyAPI(t, f, runInputs(t, f, nil, "", "event", "list")); got.Query != "" {
		t.Fatalf("omitted window sent %q", got.Query)
	}
	f = okServer(t)
	if got := onlyAPI(t, f, runInputs(t, f, nil, "", "event", "list", "--offset", "0")); got.Query != "offset=0" {
		t.Fatalf("offset 0 sent %q", got.Query)
	}
	for _, args := range [][]string{{"--limit", "0"}, {"--limit", "-1"}, {"--limit", "x"}, {"--limit", "2.0"}, {"--offset", "-1"}, {"--offset", "1.5"}} {
		f := okServer(t)
		assertUsageNoRequest(t, f, runInputs(t, f, nil, "", append([]string{"event", "list"}, args...)...), args[0])
	}
}

func TestDerivedFlagsForEverySource(t *testing.T) {
	cases := []struct {
		arg  Arg
		want []FlagSpec
	}{
		{Arg{Name: "definition", Type: TypeObject, Required: true, Description: "Doc", Source: SourceDocument, Dest: DestBody},
			[]FlagSpec{{Name: "file", Type: "path", Required: true, Description: "Doc (JSON file, or - for stdin)"}}},
		{Arg{Name: "content", Type: TypeString, Required: true, Description: "Text", Source: SourceContent, Dest: DestBody},
			[]FlagSpec{{Name: "file", Type: "path", Description: "Text (file to read, or - for stdin; stdin when omitted)"}}},
		{apiKeyArg(),
			[]FlagSpec{{Name: "api-key-file", Type: "path", Description: "Provider API key (read from this file, or - for stdin; else the ARB_API_KEY environment variable)"}}},
		{Arg{Name: "limit", Type: TypeInteger, Description: "Max", Source: SourceWindow, Dest: DestQuery},
			[]FlagSpec{{Name: "limit", Type: TypeInteger, Description: "Max"}}},
		{Arg{Name: "since", Type: TypeString, Description: "Since", Source: SourceFlag, Dest: DestQuery, Conversion: ConvRFC3339},
			[]FlagSpec{{Name: "since", Type: TypeString, Description: "Since"}}},
		{Arg{Name: "variables", Type: TypeString, Description: "Inputs", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
			[]FlagSpec{
				{Name: "input", Type: "key=value", Repeatable: true, Description: "Inputs: one string input as key=value (repeatable; wins over --inputs-json per key)"},
				{Name: "inputs-json", Type: "json", Description: "Inputs: typed inputs as a JSON object, @file, or - for stdin"},
			}},
	}
	for _, tc := range cases {
		got := DerivedFlags(tc.arg)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %+v", tc.arg.Name, got)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: flag %d = %+v, want %+v", tc.arg.Name, i, got[i], tc.want[i])
			}
		}
	}
}

func runURL(t *testing.T, f *fakeServer, stdin string, args ...string) runResult {
	t.Helper()
	c := Command{Path: []string{"connection", "create"}, Tool: "test_connect", Short: "Create connection", Args: []Arg{baseURLArg(), apiKeyArg()}}
	return runTest(t, runOpts{table: []Command{c}, lookup: inputsLookup, env: onServer(f, nil), stdin: stdin}, append([]string{"connection", "create"}, args...)...)
}

func TestRunURLSources(t *testing.T) {
	for _, source := range []string{"direct", "file", "stdin"} {
		urls := []string{"https://example.invalid/x", ""}
		if source != "direct" {
			urls = append(urls, "https://user:SYNTHETIC-PW@example.invalid/x?key=QUERY-SYNTHETIC-0001#token=FRAGMENT-SYNTHETIC-0001", "https://example.invalid/#FRAGMENT-SYNTHETIC-0001", "https://example.invalid/x?ordinary=value")
		}
		for _, value := range urls {
			t.Run(source+"/"+value, func(t *testing.T) {
				f := okServer(t)
				args, stdin := []string{"--base-url", value}, ""
				switch source {
				case "file":
					args = []string{"--base-url-file", writeTemp(t, "url", value+"\r\n")}
				case "stdin":
					args, stdin = []string{"--base-url-file", "-"}, value+"\n"
				}
				res := runURL(t, f, stdin, args...)
				got := onlyAPI(t, f, res)
				if got.Method != "POST" || got.Path != "/api/v1/connections" || got.Body != `{"baseUrl":`+strconv.Quote(value)+`}` || res.stdout != "{\"id\":\"inst-1\"}\n" || res.stderr != "" {
					t.Fatalf("request=%+v result=%+v", got, res)
				}
			})
		}
	}
}

func TestRunURLErrorsAreUsage(t *testing.T) {
	for _, value := range []string{
		"https://user:SYNTHETIC-PW@example.invalid/x",
		"https://example.invalid/?key=QUERY-SYNTHETIC-0001", "https://example.invalid/?",
		"https://example.invalid/#FRAGMENT-SYNTHETIC-0001", "https://example.invalid/#token=FRAGMENT-SYNTHETIC-0001", "https://example.invalid/#",
		"https://user:SYNTHETIC-PW@example.invalid/%zz",
	} {
		t.Run(value, func(t *testing.T) {
			f := okServer(t)
			res := runURL(t, f, "", "--base-url", value)
			want := "--base-url must be credential-free"
			if strings.Contains(value, "%zz") {
				want = "base_url is not a valid URL"
			}
			assertUsageNoRequest(t, f, res, want)
			for _, secret := range []string{value, "SYNTHETIC-PW", "QUERY-SYNTHETIC-0001", "FRAGMENT-SYNTHETIC-0001"} {
				if strings.Contains(res.stdout+res.stderr, secret) {
					t.Fatalf("URL exposed: %+v", res)
				}
			}
		})
	}
	for _, tc := range []struct {
		name, stdin, want string
		args              []string
	}{
		{"conflict", "", "mutually exclusive", []string{"--base-url", "https://example.invalid", "--base-url-file", "-"}},
		{"missing", "", "use --base-url or --base-url-file", nil},
		{"empty path", "", "needs a file path", []string{"--base-url-file", ""}},
		{"unreadable", "", "cannot read", []string{"--base-url-file", filepath.Join(t.TempDir(), "missing")}},
		{"UTF-8 stdin", "\xff", "UTF-8", []string{"--base-url-file", "-"}},
		{"UTF-8 file", "", "UTF-8", []string{"--base-url-file", writeTemp(t, "bad-url", "\xff")}},
		{"two stdin", "", "--base-url-file - and --api-key-file -", []string{"--base-url-file", "-", "--api-key-file", "-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := okServer(t)
			assertUsageNoRequest(t, f, runURL(t, f, tc.stdin, tc.args...), tc.want)
		})
	}
}

func TestRunURLRedactsEchoedComponents(t *testing.T) {
	for _, source := range []string{"file", "stdin"} {
		for _, value := range []string{
			"https://user:SYNTHETIC-PW@example.invalid/x?key=QUERY-SYNTHETIC-0001#FRAGMENT-SYNTHETIC-0001",
			"https://user:SYNTHETIC-PW@example.invalid/x?key=QUERY-SYNTHETIC-0001#token=FRAGMENT-SYNTHETIC-0001",
			"https://user:SYNTHETIC%2DPW@example.invalid/x?key=QUERY%2DSYNTHETIC-0001#token=FRAGMENT%2DSYNTHETIC-0001",
		} {
			for _, component := range []string{value, "user", "SYNTHETIC-PW", "QUERY-SYNTHETIC-0001", "FRAGMENT-SYNTHETIC-0001"} {
				t.Run(source+"/"+value+"/"+component, func(t *testing.T) {
					f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
						body, err := json.Marshal(map[string]string{"error": "rejected " + component, "code": "BAD_REQUEST"})
						if err != nil {
							t.Error(err)
							w.WriteHeader(500)
							return
						}
						writeJSON(w, 400, string(body))
					})
					path, stdin := "-", value+"\n"
					if source == "file" {
						path, stdin = writeTemp(t, "url", value+"\n"), ""
					}
					res := runURL(t, f, stdin, "--base-url-file", path)
					e := stderrEnvelope(t, res.stderr)
					if res.code != ExitRejected || e.Message != "rejected [REDACTED]" || res.stdout != "" || strings.Contains(res.stderr, component) {
						t.Fatalf("result=%+v", res)
					}
					api := f.apiRequests()
					if len(api) != 1 || api[0].Body != `{"baseUrl":`+strconv.Quote(value)+`}` {
						t.Fatalf("request=%+v", api)
					}
				})
			}
		}
	}
}

func TestRunURLRedactsEncodedFragmentComponents(t *testing.T) {
	for _, tc := range []struct{ fragment, leaf string }{
		{"token=FRAGMENT%26SYNTHETIC%25VALUE", "FRAGMENT&SYNTHETIC%VALUE"},
		{"token=FRAGMENT%2520SYNTHETIC", "FRAGMENT%20SYNTHETIC"},
		{"token%3DFRAGMENT-SYNTHETIC-0001", "FRAGMENT-SYNTHETIC-0001"},
		{"token=FRAGMENT-SYNTHETIC-0001&invalid=a;b", "FRAGMENT-SYNTHETIC-0001"},
	} {
		for _, source := range []string{"URL file", "URL stdin", "secret file", "secret stdin"} {
			t.Run(source+"/"+tc.fragment, func(t *testing.T) {
				value := "https://example.invalid/x#" + tc.fragment
				f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
					body, _ := json.Marshal(map[string]string{"error": "rejected " + tc.leaf, "code": "BAD_REQUEST"})
					writeJSON(w, 400, string(body))
				})
				path, stdin := "-", value+"\n"
				if strings.HasSuffix(source, "file") {
					path, stdin = writeTemp(t, "url", value), ""
				}
				var res runResult
				field := "baseUrl"
				if strings.HasPrefix(source, "URL") {
					res = runURL(t, f, stdin, "--base-url-file", path)
				} else {
					field = "api_key"
					res = runInputs(t, f, nil, stdin, "thing", "trigger", "w1", "--api-key-file", path)
				}
				e := stderrEnvelope(t, res.stderr)
				if res.code != ExitRejected || e.Message != "rejected [REDACTED]" || res.stdout != "" || strings.Contains(res.stderr, tc.leaf) {
					t.Fatalf("result=%+v", res)
				}
				api := f.apiRequests()
				want := `{"` + field + `":` + strconv.Quote(value) + `}`
				if len(api) != 1 || api[0].Body != want {
					t.Fatalf("request=%+v want=%s", api, want)
				}
			})
		}
	}
}

type countingInput struct {
	io.Reader
	reads int
}

func (r *countingInput) Read(p []byte) (int, error) {
	r.reads++
	return r.Reader.Read(p)
}

func TestRunRejectsTwoStdinConsumersBeforeReading(t *testing.T) {
	for _, tc := range []struct {
		name  string
		arg   Arg
		flags []string
	}{
		{"inputs", Arg{Name: "variables", Type: TypeObject, Description: "Inputs", Source: SourceInputs, Dest: DestBody, DestName: "variables"}, []string{"--inputs-json", "-"}},
		{"document", Arg{Name: "definition", Type: TypeObject, Description: "Document", Source: SourceDocument, Dest: DestBody}, []string{"--file", "-"}},
		{"implicit content", Arg{Name: "content", Type: TypeString, Required: true, Description: "Content", Source: SourceContent, Dest: DestBody, DestName: "content"}, nil},
		{"explicit content", Arg{Name: "content", Type: TypeString, Required: true, Description: "Content", Source: SourceContent, Dest: DestBody, DestName: "content"}, []string{"--file", "-"}},
		{"URL", baseURLArg(), []string{"--base-url-file", "-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := okServer(t)
			c := Command{Path: []string{"connection", "create"}, Tool: "test_connect", Short: "Create", Args: []Arg{tc.arg, apiKeyArg()}}
			input := &countingInput{Reader: strings.NewReader(`{"value":"STDIN-SYNTHETIC-0001"}`)}
			var out, diagnostic bytes.Buffer
			home := t.TempDir()
			code := (runner{table: []Command{c}, lookup: inputsLookup}).run(context.Background(), Env{
				Args: append(append([]string{"connection", "create"}, tc.flags...), "--api-key-file", "-"),
				Getenv: func(k string) string {
					switch k {
					case EnvServer:
						return f.URL
					case "HOME", "XDG_CONFIG_HOME":
						return home
					}
					return ""
				},
				Stdin: input, Stdout: &out, Stderr: &diagnostic,
			})
			assertUsageNoRequest(t, f, runResult{code: code, stdout: out.String(), stderr: diagnostic.String()}, "only one argument may read standard input")
			if input.reads != 0 || out.Len() != 0 {
				t.Fatalf("stdin reads=%d stdout=%q", input.reads, out.String())
			}
		})
	}
}

func TestRunDocumentNullContract(t *testing.T) {
	for _, typ := range []string{TypeObject, TypeArray, TypeString} {
		for _, required := range []bool{false, true} {
			for _, root := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/required=%t/root=%t", typ, required, root), func(t *testing.T) {
					a := Arg{Name: "definition", Type: typ, Required: required, Description: "Document", Source: SourceDocument, Dest: DestBody, DestName: "definition"}
					if root {
						a.DestName = BodyRoot
					}
					if typ == TypeString {
						a.Conversion = ConvJSONString
					}
					f := okServer(t)
					c := Command{Path: []string{"thing", "create"}, Tool: "test_doc", Short: "Create", Args: []Arg{a}}
					res := runTest(t, runOpts{table: []Command{c}, lookup: inputsLookup, env: onServer(f, nil)}, "thing", "create", "--file", writeTemp(t, "null.json", "null"))
					if required || root {
						assertUsageNoRequest(t, f, res, "must hold a JSON")
					} else if got := onlyAPI(t, f, res); got.Body != `{"definition":null}` {
						t.Fatalf("request=%+v", got)
					}
				})
			}
		}
	}
}

func TestValidateTableInputRules(t *testing.T) {
	if err := validateTable(inputsTable(), inputsLookup); err != nil {
		t.Fatalf("inputsTable invalid: %v", err)
	}
	cmd := func(args ...Arg) []Command {
		return []Command{{Path: []string{"event", "list"}, Tool: "test_events", Short: "x", Args: args}}
	}
	cases := map[string]struct {
		table []Command
		want  string
	}{
		"window not limit/offset": {cmd(Arg{Name: "page", Type: TypeInteger, Description: "d", Source: SourceWindow, Dest: DestQuery}), "window"},
		"window in body":          {cmd(Arg{Name: "limit", Type: TypeInteger, Description: "d", Source: SourceWindow, Dest: DestBody}), "window"},
		"document in query":       {cmd(Arg{Name: "d", Type: TypeObject, Description: "d", Source: SourceDocument, Dest: DestQuery}), "document"},
		"two --file readers": {cmd(
			Arg{Name: "d", Type: TypeObject, Description: "d", Source: SourceDocument, Dest: DestBody, DestName: BodyRoot},
			Arg{Name: "c", Type: TypeString, Description: "d", Source: SourceContent, Dest: DestBody, DestName: "c"},
		), "--file"},
		"raw content plus fields": {cmd(
			Arg{Name: "c", Type: TypeString, Description: "d", Source: SourceContent, Dest: DestBody, DestName: BodyRoot},
			Arg{Name: "x", Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: "x"},
		), "raw content"},
		"secret in query":       {cmd(Arg{Name: "api_key", Type: TypeString, Description: "d", Source: SourceSecret, Dest: DestQuery}), "never a path or query"},
		"secret flag not -file": {cmd(Arg{Name: "api_key", Flag: "api-key", Type: TypeString, Description: "d", Source: SourceSecret, Dest: DestBody, DestName: "api_key"}), "--*-file"},
		"inputs wrong type":     {cmd(Arg{Name: "v", Type: TypeBoolean, Description: "d", Source: SourceInputs, Dest: DestBody, DestName: "v"}), "inputs"},
		"inputs whole body":     {cmd(Arg{Name: "v", Type: TypeObject, Description: "d", Source: SourceInputs, Dest: DestBody}), "inputs"},
		"secret whole body":     {cmd(Arg{Name: "api_key", Type: TypeString, Description: "d", Source: SourceSecret, Dest: DestBody}), "named string body field"},
		"time on a number":      {cmd(Arg{Name: "since", Type: TypeNumber, Description: "d", Source: SourceFlag, Dest: DestQuery, Conversion: ConvRFC3339}), "ConvRFC3339"},
		"window flag renamed":   {cmd(Arg{Name: "limit", Flag: "max", Type: TypeNumber, Description: "d", Source: SourceWindow, Dest: DestQuery}), "window"},
	}
	for name, tc := range cases {
		err := validateTable(tc.table, inputsLookup)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}
