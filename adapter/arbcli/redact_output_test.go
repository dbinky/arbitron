package arbcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// Filtering only the final table write leaks credentials that cell rendering
// has already shortened or sanitized. Echo the key actually sent over REST.
func TestRunTableRedactsBeforeCellFormatting(t *testing.T) {
	for _, key := range []string{
		"SYNTHETIC-LONG-CREDENTIAL-" + strings.Repeat("x", 80),
		"SYNTHETIC-CONTROL-\t\n-CREDENTIAL",
	} {
		for _, shape := range []string{"object", "rows", "scalar", "array", "nested"} {
			t.Run(shape+"/"+strings.Split(key, "-CREDENTIAL")[0], func(t *testing.T) {
				f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						APIKey string `json:"apiKey"`
					}
					if r.Method != http.MethodPost || r.URL.Path != "/api/v1/connections" ||
						json.NewDecoder(r.Body).Decode(&body) != nil || body.APIKey != key {
						writeJSON(w, 400, `{"error":"missing submitted credential","code":"BAD_REQUEST"}`)
						return
					}
					var result any
					switch shape {
					case "object":
						result = map[string]any{body.APIKey: body.APIKey}
					case "rows":
						result = []any{map[string]any{body.APIKey: body.APIKey}}
					case "scalar":
						result = body.APIKey
					case "array":
						result = []string{body.APIKey}
					case "nested":
						result = map[string]any{"nested": map[string]string{"key": body.APIKey}}
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(result)
				})
				res := runTest(t, runOpts{
					table: CommandTable(), lookup: apiparity.Lookup,
					env: onServer(f, nil), stdin: key,
				}, "connection", "create", "c1", "--provider", "openrouter",
					"--base-url", "https://example.invalid", "--api-key-file", "-", "--table")
				if res.code != ExitOK || res.stderr != "" {
					t.Fatalf("code=%d stderr=%q", res.code, res.stderr)
				}
				if strings.Contains(res.stdout, "SYNTHETIC-") || !strings.Contains(res.stdout, "[REDACTED]") {
					t.Fatalf("table exposed a credential fragment: %q", res.stdout)
				}
			})
		}
	}
}

// A registered secret echoed in a SUCCESS body must not reach stdout in any
// output mode (G-12). Fail already redacted diagnostics; Emit did not.
func TestRunRedactsSecretEchoedInSuccessOutput(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"id":"`+syntheticKey+`","name":"`+syntheticKey+`"}`)
	})
	for _, mode := range [][]string{nil, {"--table"}, {"--quiet"}} {
		args := append([]string{"thing", "trigger", "t1", "--api-key-file", "-"}, mode...)
		if mode == nil || mode[0] == "--table" {
			args = append([]string{"connection", "create", "--name", "c1", "--api-key-file", "-"}, mode...)
		}
		res := runInputs(t, f, nil, syntheticKey+"\n", args...)
		if res.code != ExitOK {
			t.Fatalf("%v: code=%d stderr=%q", mode, res.code, res.stderr)
		}
		if strings.Contains(res.stdout, syntheticKey) || !strings.Contains(res.stdout, "[REDACTED]") {
			t.Errorf("%v: stdout=%q", mode, res.stdout)
		}
		if mode == nil && !json.Valid([]byte(res.stdout)) {
			t.Errorf("redacted JSON is invalid: %q", res.stdout)
		}
	}
}

// Help is static text with no runtime values, so it bypasses the credential
// filter: a short environment credential must not rewrite it.
func TestRunHelpBypassesCredentialFilter(t *testing.T) {
	f := okServer(t)
	plain := runInputs(t, f, nil, "", "--help")
	res := runInputs(t, f, map[string]string{"ARB_TOKEN": "Arbitron", "ARB_API_KEY": "a"}, "", "--help")
	if res.code != ExitOK || res.stdout != plain.stdout || strings.Contains(res.stdout, "[REDACTED]") {
		t.Fatalf("code=%d stdout=%q", res.code, res.stdout)
	}
}

func TestRedactWriter(t *testing.T) {
	rc := &RunContext{}
	rc.addCredential(`a"b\c`)
	rc.addCredential("tok")
	var out bytes.Buffer
	w := &redactWriter{rc: rc, w: &out}
	in := `{"x":"a\"b\\c","y":"tok-tok","z":"a\"b\\c"}` + "\n"
	n, err := w.Write([]byte(in))
	if err != nil || n != len(in) {
		t.Fatalf("n=%d err=%v want n=%d", n, err, len(in))
	}
	want := `{"x":"[REDACTED]","y":"[REDACTED]-[REDACTED]","z":"[REDACTED]"}` + "\n"
	if out.String() != want || !json.Valid(out.Bytes()) {
		t.Fatalf("got %q want %q", out.String(), want)
	}
	out.Reset()
	raw := "plain a\"b\\c here\n"
	if _, err := w.Write([]byte(raw)); err != nil || out.String() != "plain [REDACTED] here\n" {
		t.Fatalf("got %q err=%v", out.String(), err)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) { return 0, bytes.ErrTooLarge }

func TestRedactWriterReportsWriterFailures(t *testing.T) {
	rc := &RunContext{}
	rc.addCredential("tok")
	if n, err := (&redactWriter{rc: rc, w: shortWriter{}}).Write([]byte("hello tok")); err == nil || n >= len("hello tok") {
		t.Fatalf("short write: n=%d err=%v", n, err)
	}
	if _, err := (&redactWriter{rc: rc, w: failWriter{}}).Write([]byte("x")); err != bytes.ErrTooLarge {
		t.Fatalf("err=%v", err)
	}
}

// Locator-style secrets (catalog URL, extras) are registered for diagnostics
// only: a server legitimately returns them, so the output filter keeps them.
func TestOutputFilterSkipsLocatorSecrets(t *testing.T) {
	rc := &RunContext{}
	rc.AddSecret("https://catalog.example.invalid/m.json")
	rc.addCredential("sk-credential")
	rc.AddSecret("https://u:pw-secret@host.invalid/x")
	got := string(rc.redactBytes([]byte("https://catalog.example.invalid/m.json sk-credential pw-secret u")))
	want := "https://catalog.example.invalid/m.json [REDACTED] [REDACTED] u"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if rc.redact("https://catalog.example.invalid/m.json") != redactedText {
		t.Fatal("diagnostics lost the locator secret")
	}
}
