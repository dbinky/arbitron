package arbcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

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

func TestRunRedactsEnvSecretInHelpOutput(t *testing.T) {
	f := okServer(t)
	// Help text is static, so register a word it is known to contain.
	res := runInputs(t, f, map[string]string{"ARB_TOKEN": "Arbitron"}, "", "--help")
	if res.code != ExitOK || strings.Contains(res.stdout, "Arbitron") || !strings.Contains(res.stdout, "[REDACTED]") {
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
