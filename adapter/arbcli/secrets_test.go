package arbcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

const syntheticKey = "sk-test-SYNTHETIC-0001"

func TestRunDocumentSecretsAreRedacted(t *testing.T) {
	const password = "PASSWORD-SYNTHETIC-0001"
	const nestedKey = "KEY-SYNTHETIC-0002"
	const opaque = "OPAQUE-SYNTHETIC-0003"
	const fragment = "FRAGMENT-SYNTHETIC-0001"
	const query = "QUERY-SYNTHETIC-0001"
	doc := `{"extras":{"nested":[{"password":"` + password + `","key":"` + nestedKey + `"},"` + opaque + `"]},"catalog_url":"https://user:SYNTHETIC-PW@example.invalid/x?key=` + query + `#token=` + fragment + `","name":"c1","n":1e999,"large":9007199254740993}`
	for _, root := range []bool{false, true} {
		for _, leaf := range []string{password, nestedKey, opaque, "SYNTHETIC-PW", query, fragment} {
			t.Run(fmt.Sprintf("root=%t/%s", root, leaf), func(t *testing.T) {
				a := Arg{Name: "extras", Type: TypeObject, Required: true, Description: "Connection extras", Source: SourceDocument, Dest: DestBody, DestName: "extras"}
				if root {
					a.Name, a.DestName = "definition", BodyRoot
				}
				f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
					writeJSON(w, 400, `{"error":"rejected `+leaf+`","code":"BAD_REQUEST"}`)
				})
				res := runTest(t, runOpts{table: []Command{{Path: []string{"connection", "create"}, Tool: "test_connect", Short: "Create", Args: []Arg{a}}}, lookup: inputsLookup, env: onServer(f, nil)}, "connection", "create", "--file", writeTemp(t, "extras.json", doc))
				e := stderrEnvelope(t, res.stderr)
				if res.code != ExitRejected || e.Message != "rejected [REDACTED]" || res.stdout != "" || strings.Contains(res.stderr, leaf) {
					t.Fatalf("code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
				}
				want := doc
				if !root {
					want = `{"extras":` + doc + `}`
				}
				api := f.apiRequests()
				if len(api) != 1 || api[0].Body != want {
					t.Fatalf("request=%+v want body=%s", api, want)
				}
			})
		}
	}
}

func TestRunSecretExactNewlineHandling(t *testing.T) {
	for _, source := range []string{"file", "stdin"} {
		for _, tc := range []struct{ name, raw, want string }{
			{"LF", syntheticKey + "\n", syntheticKey},
			{"CRLF", syntheticKey + "\r\n", syntheticKey},
			{"two LF", syntheticKey + "\n\n", syntheticKey + "\n"},
			{"two CRLF", syntheticKey + "\r\n\r\n", syntheticKey + "\r\n"},
			{"bare CR", syntheticKey + "\r", syntheticKey + "\r"},
			{"empty", "", ""}, {"newline only", "\n", ""}, {"two newlines only", "\n\n", "\n"},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				f := okServer(t)
				path, stdin := "-", tc.raw
				if source == "file" {
					path, stdin = writeTemp(t, "key", tc.raw), ""
				}
				got := onlyAPI(t, f, runInputs(t, f, map[string]string{EnvAPIKey: "ENV-SYNTHETIC-0001"}, stdin, "connection", "create", "--name", "c1", "--api-key-file", path))
				want := `{"api_key":` + strconv.Quote(tc.want) + `,"name":"c1"}`
				if got.Body != want {
					t.Fatalf("body=%q want=%q", got.Body, want)
				}
			})
		}
	}
	for _, source := range []string{"file", "stdin", "env"} {
		t.Run("invalid UTF-8/"+source, func(t *testing.T) {
			f := okServer(t)
			var env map[string]string
			stdin := ""
			args := []string{"connection", "create", "--name", "c1"}
			switch source {
			case "file":
				args = append(args, "--api-key-file", writeTemp(t, "key", "\xff"))
			case "stdin":
				stdin = "\xff"
				args = append(args, "--api-key-file", "-")
			case "env":
				env = map[string]string{EnvAPIKey: "\xff"}
			}
			assertUsageNoRequest(t, f, runInputs(t, f, env, stdin, args...), "UTF-8")
		})
	}
}

func TestRunSecretSources(t *testing.T) {
	cases := map[string]struct {
		env   map[string]string
		stdin string
		args  []string
		body  string
	}{
		"file":         {nil, "", []string{"--api-key-file", "FILE"}, `{"api_key":"` + syntheticKey + `","name":"c1"}`},
		"stdin":        {nil, syntheticKey + "\r\n", []string{"--api-key-file", "-"}, `{"api_key":"` + syntheticKey + `","name":"c1"}`},
		"env":          {map[string]string{"ARB_API_KEY": syntheticKey}, "", nil, `{"api_key":"` + syntheticKey + `","name":"c1"}`},
		"file wins":    {map[string]string{"ARB_API_KEY": "sk-test-SYNTHETIC-ENV"}, "", []string{"--api-key-file", "FILE"}, `{"api_key":"` + syntheticKey + `","name":"c1"}`},
		"omitted":      {nil, "", nil, `{"name":"c1"}`},
		"empty clears": {nil, "", []string{"--api-key-file", "EMPTY"}, `{"api_key":"","name":"c1"}`},
	}
	keyFile := writeTemp(t, "key", syntheticKey+"\n")
	emptyFile := writeTemp(t, "empty", "")
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			args := []string{"connection", "create", "--name", "c1"}
			for _, a := range tc.args {
				a = strings.ReplaceAll(a, "FILE", keyFile)
				args = append(args, strings.ReplaceAll(a, "EMPTY", emptyFile))
			}
			f := okServer(t)
			res := runInputs(t, f, tc.env, tc.stdin, args...)
			got := onlyAPI(t, f, res)
			if got.Method != "POST" || got.Path != "/api/v1/connections" || got.Body != tc.body {
				t.Fatalf("got %+v, want body %s", got, tc.body)
			}
			if strings.Contains(res.stdout, syntheticKey) || strings.Contains(res.stderr, syntheticKey) {
				t.Fatalf("secret printed: stdout=%q stderr=%q", res.stdout, res.stderr)
			}
		})
	}
}

// The selected file value must reach REST, and registering an overlapping env
// value first must not leave a suffix of the submitted credential in stderr.
func TestRunSecretSourcesRedactOverlappingCredentials(t *testing.T) {
	for _, tc := range []struct{ name, envKey, fileKey string }{
		{"file longer", "x", "xSYNTHETIC-PRIVATE-SUFFIX"},
		{"env longer", "xSYNTHETIC-PRIVATE-SUFFIX", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					APIKey string `json:"apiKey"`
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/connections" ||
					json.NewDecoder(r.Body).Decode(&body) != nil || body.APIKey != tc.fileKey {
					writeJSON(w, 400, `{"error":"wrong submitted credential","code":"BAD_REQUEST"}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "rejected " + body.APIKey, "code": "BAD_REQUEST",
				})
			})
			res := runTest(t, runOpts{
				table: CommandTable(), lookup: apiparity.Lookup,
				env: onServer(f, map[string]string{EnvAPIKey: tc.envKey}),
			}, "connection", "create", "c1", "--provider", "openrouter",
				"--base-url", "https://example.invalid", "--api-key-file", writeTemp(t, "key", tc.fileKey))
			e := stderrEnvelope(t, res.stderr)
			if res.code != ExitRejected || res.stdout != "" || e.Code != "BAD_REQUEST" ||
				e.Status != http.StatusBadRequest || e.Message != "rejected [REDACTED]" || len(f.apiRequests()) != 1 {
				t.Fatalf("result=%+v envelope=%+v requests=%+v", res, e, f.apiRequests())
			}
		})
	}
}

func TestRunSecretErrorsAreUsage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-key")
	dir := t.TempDir()
	f := okServer(t)
	assertUsageNoRequest(t, f, runInputs(t, f, nil, "", "connection", "create", "--name", "c1", "--api-key-file", missing), missing)
	f = okServer(t)
	assertUsageNoRequest(t, f, runInputs(t, f, nil, "", "connection", "create", "--name", "c1", "--api-key-file", dir), dir)
	f = okServer(t)
	assertUsageNoRequest(t, f, runInputs(t, f, nil, "\xff\xfe", "connection", "create", "--name", "c1", "--api-key-file", "-"), "UTF-8")
}

func TestRunHasNoSecretValueFlag(t *testing.T) {
	f := okServer(t)
	res := runInputs(t, f, nil, "", "connection", "create", "--name", "c1", "--api-key", syntheticKey)
	assertUsageNoRequest(t, f, res, "unknown flag: --api-key")
	if strings.Contains(res.stderr, syntheticKey) {
		t.Fatalf("stderr echoes the secret: %q", res.stderr)
	}
	f = okServer(t)
	res = runInputs(t, f, nil, "", "connection", "create", "--name", "c1", "--api-key="+syntheticKey)
	assertUsageNoRequest(t, f, res, "unknown flag: --api-key")
	if strings.Contains(res.stderr, syntheticKey) {
		t.Fatalf("stderr echoes the secret: %q", res.stderr)
	}
}

func TestRunRedactsSecretsEchoedInDiagnostics(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, `{"error":"provider rejected key `+syntheticKey+` for c1","code":"BAD_REQUEST"}`)
	})
	keyFile := writeTemp(t, "key", syntheticKey+"\n")
	res := runInputs(t, f, nil, "", "connection", "create", "--name", "c1", "--api-key-file", keyFile)
	e := stderrEnvelope(t, res.stderr)
	if res.code != ExitRejected || e.Message != "provider rejected key [REDACTED] for c1" {
		t.Fatalf("code=%d envelope=%+v", res.code, e)
	}
	if api := f.apiRequests(); len(api) != 1 || !strings.Contains(api[0].Body, syntheticKey) {
		t.Fatalf("the server did not receive the key: %+v", api)
	}
	env := map[string]string{"ARB_API_KEY": syntheticKey}
	res = runInputs(t, f, env, "", "connection", "create", "--name", "c1")
	if strings.Contains(res.stderr, syntheticKey) || !strings.Contains(res.stderr, "[REDACTED]") {
		t.Fatalf("env secret not redacted: %q", res.stderr)
	}
}

func TestRunRejectsServerCredentialsFromEverySource(t *testing.T) {
	const cred = "SYNTHETIC-PW"
	bad := "https://user:" + cred + "@example.invalid/x"
	xdg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(xdg, "arb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "arb", "config.yaml"), []byte("server: "+bad+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := okServer(t)
	for name, run := range map[string]func() runResult{
		"flag": func() runResult {
			return runTest(t, runOpts{table: inputsTable(), lookup: inputsLookup, env: map[string]string{"ARB_SERVER": f.URL}}, "event", "list", "--server", bad)
		},
		"env": func() runResult {
			return runTest(t, runOpts{table: inputsTable(), lookup: inputsLookup, env: map[string]string{"ARB_SERVER": bad}}, "event", "list")
		},
		"config": func() runResult {
			return runTest(t, runOpts{table: inputsTable(), lookup: inputsLookup, env: map[string]string{"XDG_CONFIG_HOME": xdg}}, "event", "list")
		},
	} {
		res := run()
		e := stderrEnvelope(t, res.stderr)
		if res.code != ExitUsage || !strings.Contains(e.Message, "must not contain credentials") || strings.Contains(res.stderr, cred) || res.stdout != "" {
			t.Errorf("%s: code=%d stderr=%q", name, res.code, res.stderr)
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("a server saw %d requests", n)
	}
}

func TestIsSecretName(t *testing.T) {
	for _, name := range []string{"api_key", "apiKey", "token", "teams_webhook_url", "webhookUrl", "catalog_url", "password", "client_secret", "extras", "private_key"} {
		if !isSecretName(name) {
			t.Errorf("%s not treated as secret", name)
		}
	}
	for _, name := range []string{"name", "maxOutputTokens", "newName", "workflowName", "limit", "base_url", "priority"} {
		if isSecretName(name) {
			t.Errorf("%s treated as secret", name)
		}
	}
}
