package arbcli

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestMinAPIVersionIsOne(t *testing.T) {
	if MinAPIVersion != 1 {
		t.Fatalf("MinAPIVersion = %d", MinAPIVersion)
	}
}

func TestHandshakeRefusesMissingOrOlderAPIVersion(t *testing.T) {
	cases := []struct {
		name, health string
		contains     []string
	}{
		{"missing apiVersion", `{"status":"ok"}`, []string{"API version unknown", "server version unknown", "arb 0.0.0-test", "requires API version 1 or newer"}},
		{"older apiVersion", `{"status":"ok","version":"0.9.0","apiVersion":0}`, []string{"API version 0", "server version 0.9.0", "arb 0.0.0-test", "requires API version 1 or newer"}},
		{"null apiVersion", `{"status":"ok","version":"0.9.1","apiVersion":null}`, []string{"API version unknown", "server version 0.9.1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, false, healthJSON(tc.health), func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
			res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
			e := stderrEnvelope(t, res.stderr)
			if res.code != ExitError || e.Code != CodeIncompatibleServer {
				t.Fatalf("code=%d envelope=%+v", res.code, e)
			}
			for _, want := range append(tc.contains, f.URL) {
				if !strings.Contains(e.Message, want) {
					t.Errorf("message %q lacks %q", e.Message, want)
				}
			}
			if seen := f.seen(); len(seen) != 1 || seen[0].Method != "GET" || seen[0].Path != "/api/v1/health" {
				t.Fatalf("requests = %+v, want only GET /api/v1/health", seen)
			}
		})
	}
}

func TestHandshakeAcceptsSupportedAPIVersionRegardlessOfBuild(t *testing.T) {
	for name, health := range map[string]string{
		"newer API":    `{"status":"ok","version":"3.0.0","apiVersion":2}`,
		"absent build": `{"status":"ok","apiVersion":1}`,
		"dev build":    `{"status":"ok","version":"dev","apiVersion":1}`,
		"older build":  `{"status":"ok","version":"0.0.1","apiVersion":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, false, healthJSON(health), func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != "/api/v1/things/a" {
					writeJSON(w, 404, `{"error":"x","code":"NOT_FOUND"}`)
					return
				}
				writeJSON(w, 200, `{"ok":true}`)
			})
			res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
			if res.code != 0 || res.stdout != `{"ok":true}`+"\n" || len(f.seen()) != 2 {
				t.Fatalf("code=%d stdout=%q seen=%+v", res.code, res.stdout, f.seen())
			}
		})
	}
}

func TestHandshakeExplicitCallsOnlyOnce(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	c := Command{Path: []string{"probe"}, Marker: MarkerCLIOnly, Short: "Probe health",
		Run: func(ctx context.Context, rc *RunContext, _ []string) error {
			first, err := rc.Handshake(ctx)
			if err != nil {
				return err
			}
			second, err := rc.Handshake(ctx)
			if err != nil {
				return err
			}
			if first != second || second.Version != "9.9.9-test" {
				return NewInternalError("cached health changed: %+v", second)
			}
			return nil
		}}
	res := runTest(t, runOpts{table: []Command{c}, env: onServer(f, nil)}, "probe")
	seen := f.seen()
	if res.code != ExitOK || res.stderr != "" || len(seen) != 1 || seen[0].Path != "/api/v1/health" {
		t.Fatalf("result=%+v requests=%+v", res, seen)
	}
}

func TestHandshakeHealthFailures(t *testing.T) {
	cases := []struct {
		name   string
		health http.HandlerFunc
		exit   int
		code   string
	}{
		{"5xx", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 500, `{"error":"internal server error","code":"INTERNAL_ERROR"}`)
		}, ExitUnavailable, "INTERNAL_ERROR"},
		{"html 503", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(503)
			_, _ = w.Write([]byte("<html>down</html>"))
		}, ExitUnavailable, "UNAVAILABLE"},
		{"malformed 200", healthJSON(`<html>ok</html>`), ExitError, CodeInternal},
		{"null 200", healthJSON(`null`), ExitError, CodeInternal},
		{"empty 200", healthJSON(``), ExitError, CodeInternal},
		{"wrong apiVersion type", healthJSON(`{"apiVersion":"1"}`), ExitError, CodeInternal},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/api/v1/health", http.StatusTemporaryRedirect)
		}, ExitError, "HTTP_307"},
		{"404 (no health route)", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, ExitNotFound, "NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, false, tc.health, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
			res := runTest(t, runOpts{env: onServer(f, nil)}, "thing", "get", "a")
			if e := stderrEnvelope(t, res.stderr); res.code != tc.exit || e.Code != tc.code {
				t.Fatalf("code=%d envelope=%+v", res.code, e)
			}
			if len(f.apiRequests()) != 0 {
				t.Fatalf("API request sent after a failed handshake: %+v", f.apiRequests())
			}
		})
	}
}
