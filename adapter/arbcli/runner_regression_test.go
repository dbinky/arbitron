package arbcli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

type failingWriter struct {
	calls    int
	captured bytes.Buffer
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.calls++
	_, _ = w.captured.Write(p)
	return 0, io.ErrClosedPipe
}

func TestRunRequiredStreams(t *testing.T) {
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
	for _, missing := range []string{"stdout", "stderr", "stdin", "getenv", "all"} {
		t.Run(missing, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			env := Env{Args: []string{"thing", "get", "a"}, Getenv: func(string) string { return f.URL }, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &diagnostic}
			switch missing {
			case "stdout":
				env.Stdout = nil
			case "stderr":
				env.Stderr = nil
			case "stdin":
				env.Stdin = nil
			case "getenv":
				env.Getenv = nil
			case "all":
				env = Env{}
			}
			code := runner{table: testTable(), lookup: testLookup}.run(context.Background(), env)
			if code != ExitError || out.Len() != 0 || len(f.seen()) != 0 {
				t.Fatalf("code=%d out=%q seen=%+v", code, out.String(), f.seen())
			}
			if env.Stderr != nil {
				if e := stderrEnvelope(t, diagnostic.String()); e.Code != CodeInternal {
					t.Fatalf("envelope=%+v", e)
				}
			}
		})
	}
}

func TestRunWrappedCancellationAndNilCLIError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		exit int
		code string
	}{
		{"canceled", fmt.Errorf("wrapped: %w", context.Canceled), ExitInterrupted, CodeInterrupted},
		{"nil typed error", (*CLIError)(nil), ExitError, CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
			c := Command{Path: []string{"fail"}, Marker: MarkerCLIOnly, Short: "Fail locally", Run: func(context.Context, *RunContext, []string) error { return tc.err }}
			res := runTest(t, runOpts{table: []Command{c}, env: onServer(f, nil)}, "fail")
			e := stderrEnvelope(t, res.stderr)
			if res.code != tc.exit || e.Code != tc.code || res.stdout != "" || len(f.seen()) != 0 {
				t.Fatalf("result=%+v error=%+v seen=%+v", res, e, f.seen())
			}
		})
	}
}

func TestRunWriterFailuresKeepFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		failOut bool
		exit    int
	}{
		{"stdout", 200, `{"id":"x"}`, true, ExitError},
		{"stderr", 403, `{"error":"denied","code":"FORBIDDEN"}`, false, ExitAuth},
		{"malformed success", 200, `not-json`, false, ExitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tc.status, tc.body) })
			var out, diagnostic bytes.Buffer
			broken := &failingWriter{}
			env := Env{Args: []string{"thing", "get", "a"}, Getenv: func(k string) string {
				switch k {
				case "ARB_SERVER":
					return f.URL
				case "XDG_CONFIG_HOME", "HOME":
					return t.TempDir()
				}
				return ""
			}, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &diagnostic}
			if tc.failOut {
				env.Stdout = broken
			} else if tc.name == "stderr" {
				env.Stderr = broken
			}
			code := runner{table: testTable(), lookup: testLookup}.run(context.Background(), env)
			if code != tc.exit || len(f.apiRequests()) != 1 {
				t.Fatalf("code=%d api=%+v stderr=%q", code, f.apiRequests(), diagnostic.String())
			}
			if tc.name == "malformed success" {
				if out.Len() != 0 || stderrEnvelope(t, diagnostic.String()).Status != 200 {
					t.Fatalf("stdout=%q stderr=%q", out.String(), diagnostic.String())
				}
			} else if broken.calls != 1 {
				t.Fatalf("writes=%d", broken.calls)
			}
			if !tc.failOut && out.Len() != 0 {
				t.Fatalf("stdout=%q", out.String())
			}
		})
	}
}

func TestRunHelpWriterFailure(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"thing"}, {"thing", "get", "--help"}} {
		f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{}`) })
		var diagnostic bytes.Buffer
		broken := &failingWriter{}
		vars := map[string]string{"ARB_SERVER": f.URL, "XDG_CONFIG_HOME": t.TempDir(), "HOME": t.TempDir()}
		code := runner{table: testTable(), lookup: testLookup}.run(context.Background(), Env{
			Args: args, Getenv: func(k string) string { return vars[k] },
			Stdin: strings.NewReader(""), Stdout: broken, Stderr: &diagnostic,
		})
		if code != ExitError || broken.calls != 1 || !strings.Contains(broken.captured.String(), "Usage:") || len(f.seen()) != 0 {
			t.Fatalf("args=%v code=%d writes=%d seen=%+v stderr=%q", args, code, broken.calls, f.seen(), diagnostic.String())
		}
		if e := stderrEnvelope(t, diagnostic.String()); e.Code != CodeInternal || e.Status != 0 {
			t.Fatalf("error=%+v", e)
		}
	}
}

func TestRunRedactsRESTErrorCodeAndMessage(t *testing.T) {
	const secret = "sk-test-SYNTHETIC-0001"
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 409, `{"error":"refused `+secret+`","code":"ERR_`+secret+`"}`)
	})
	res := runTest(t, runOpts{env: onServer(f, map[string]string{"ARB_API_KEY": secret})}, "thing", "get", "a")
	e := stderrEnvelope(t, res.stderr)
	if res.code != ExitRejected || e.Status != 409 || e.Code != "ERR_[REDACTED]" || e.Message != "refused [REDACTED]" || res.stdout != "" || strings.Contains(res.stderr, secret) || len(f.apiRequests()) != 1 {
		t.Fatalf("result=%+v envelope=%+v api=%+v", res, e, f.apiRequests())
	}
}

func TestRunSecretURLFragmentsAreRedacted(t *testing.T) {
	for _, tc := range []struct{ url, leaf string }{
		{"https://example.invalid/x#token=FRAGMENT-SYNTHETIC-0001", "FRAGMENT-SYNTHETIC-0001"},
		{"https://example.invalid/x#BARE-SYNTHETIC-0001", "BARE-SYNTHETIC-0001"},
		{"https://example.invalid/x#token=DECODED%2DSYNTHETIC%2D0001", "DECODED-SYNTHETIC-0001"},
	} {
		var diagnostic bytes.Buffer
		rc := &RunContext{Stderr: &diagnostic}
		rc.AddSecret(tc.url)
		code := rc.Fail(&CLIError{Code: "ERR_" + tc.leaf, Message: tc.leaf, Status: 403, Exit: ExitAuth})
		e := stderrEnvelope(t, diagnostic.String())
		if code != ExitAuth || e.Status != 403 || e.Code != "ERR_[REDACTED]" || e.Message != "[REDACTED]" || strings.Contains(diagnostic.String(), tc.leaf) {
			t.Fatalf("code=%d envelope=%+v", code, e)
		}
	}
}

func TestRunQuietNestedIdentifier(t *testing.T) {
	table := []Command{{Path: []string{"profile", "create"}, Tool: "test_create", Short: "Create profile", QuietField: "profile.alias"}}
	for _, tc := range []struct {
		body, out string
		exit      int
	}{
		{`{"profile":{"alias":"chat"}}`, "chat\n", ExitOK},
		{`{"profile":{}}`, "", ExitError},
	} {
		f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 201, tc.body) })
		res := runTest(t, runOpts{table: table, env: onServer(f, nil)}, "profile", "create", "--quiet")
		if res.code != tc.exit || res.stdout != tc.out || len(f.apiRequests()) != 1 {
			t.Fatalf("result=%+v api=%+v", res, f.apiRequests())
		}
		if tc.exit != 0 {
			if e := stderrEnvelope(t, res.stderr); e.Code != CodeInternal || e.Status != 201 {
				t.Fatalf("error=%+v", e)
			}
		}
	}
}

func TestRunQuietRunNowPolicy(t *testing.T) {
	lookup := func(tool string) (apiparity.Row, bool) { return apiparity.Lookup(tool) }
	c := Command{Path: []string{"schedule", "run-now"}, Tool: "schedule_run_now", Short: "Run schedule", QuietField: "instanceId", QuietAbsentWhenFalse: "fired", Args: []Arg{{Name: "id", Type: TypeString, Required: true, Description: "Schedule id", Source: SourcePositional, Dest: DestPath}}}
	for _, tc := range []struct {
		name, body, out string
		status, exit    int
	}{
		{"skip", `{"fired":false}`, "", 200, ExitOK},
		{"fire", `{"fired":true,"instanceId":"run-1"}`, "run-1\n", 200, ExitOK},
		{"missing predicate", `{"instanceId":"run-1"}`, "", 200, ExitError},
		{"null predicate", `{"fired":null}`, "", 200, ExitError},
		{"wrong predicate", `{"fired":"false"}`, "", 200, ExitError},
		{"missing id", `{"fired":true}`, "", 200, ExitError},
		{"status wins", `{"fired":false,"error":"denied","code":"FORBIDDEN"}`, "", 403, ExitAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, _ := lookup(c.Tool)
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != row.REST[0].Method || r.URL.Path != "/api/v1/schedules/s1/run" {
					t.Errorf("request %s %s", r.Method, r.URL.Path)
				}
				writeJSON(w, tc.status, tc.body)
			})
			res := runTest(t, runOpts{table: []Command{c}, lookup: lookup, env: onServer(f, nil)}, "schedule", "run-now", "s1", "--quiet")
			if res.code != tc.exit || res.stdout != tc.out || len(f.apiRequests()) != 1 {
				t.Fatalf("result=%+v api=%+v", res, f.apiRequests())
			}
			if tc.exit != 0 {
				e := stderrEnvelope(t, res.stderr)
				want := CodeInternal
				if tc.status == 403 {
					want = "FORBIDDEN"
				}
				if e.Code != want || e.Status != tc.status {
					t.Fatalf("error=%+v", e)
				}
			} else if res.stderr != "" {
				t.Fatalf("stderr=%q", res.stderr)
			}
		})
	}
}

func TestValidateTableQuietPolicy(t *testing.T) {
	for _, tc := range []struct{ tool, field, predicate string }{
		{"test_create", "id", "fired"}, {"schedule_run_now", "", "fired"}, {"schedule_run_now", "instanceId", "skipped"},
	} {
		c := Command{Path: []string{"run"}, Tool: tc.tool, Short: "Run", QuietField: tc.field, QuietAbsentWhenFalse: tc.predicate}
		lookup := func(tool string) (apiparity.Row, bool) {
			return apiparity.Row{Tool: tool, REST: []apiparity.Binding{{Method: "POST", Path: "/run", Result: apiparity.ResultJSON}}}, true
		}
		if err := validateTable([]Command{c}, lookup); err == nil || !strings.Contains(err.Error(), "QuietAbsentWhenFalse") {
			t.Fatalf("accepted %+v: %v", c, err)
		}
	}
}
