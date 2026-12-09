package arbcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

func credContext(creds ...string) *RunContext {
	rc := &RunContext{}
	for _, c := range creds {
		rc.addCredential(c)
	}
	return rc
}

// Credentials that collide with JSON syntax or literals must not change the
// document's shape: keys, booleans, null, other numbers (with their exact
// lexemes), key order and string escapes survive; only string VALUES (by
// substring) and exact credential-valued numbers are rewritten.
func TestRedactJSON_PreservesSyntaxAndTypes(t *testing.T) {
	const doc = `{"required":true,"opt":false,"nil":null,"n":1,"big":12345678901234567890,"f":1.50,"e":1E+2,` +
		`"true":"keyed","a":["a",true,null,12],"s":"a<b>&é \"q\"","nested":{"x":{"y":"deep true"}}}`
	tests := []struct {
		name  string
		creds []string
		want  string
	}{
		{"no credentials", nil, doc},
		{"true literal", []string{"true"},
			`{"required":true,"opt":false,"nil":null,"n":1,"big":12345678901234567890,"f":1.50,"e":1E+2,` +
				`"true":"keyed","a":["a",true,null,12],"s":"a<b>&é \"q\"","nested":{"x":{"y":"deep [REDACTED]"}}}`},
		{"single letter", []string{"a"},
			`{"required":true,"opt":false,"nil":null,"n":1,"big":12345678901234567890,"f":1.50,"e":1E+2,` +
				`"true":"keyed","a":["[REDACTED]",true,null,12],"s":"[REDACTED]<b>&é \"q\"","nested":{"x":{"y":"deep true"}}}`},
		{"null and false literals", []string{"null", "false"}, doc},
		{"exact number becomes a string", []string{"1"},
			`{"required":true,"opt":false,"nil":null,"n":"[REDACTED]","big":12345678901234567890,"f":1.50,"e":1E+2,` +
				`"true":"keyed","a":["a",true,null,12],"s":"a<b>&é \"q\"","nested":{"x":{"y":"deep true"}}}`},
		{"big number lexeme", []string{"12345678901234567890"},
			`{"required":true,"opt":false,"nil":null,"n":1,"big":"[REDACTED]","f":1.50,"e":1E+2,` +
				`"true":"keyed","a":["a",true,null,12],"s":"a<b>&é \"q\"","nested":{"x":{"y":"deep true"}}}`},
		{"delimiters", []string{":", ",", "{", "[", `"`},
			`{"required":true,"opt":false,"nil":null,"n":1,"big":12345678901234567890,"f":1.50,"e":1E+2,` +
				`"true":"keyed","a":["a",true,null,12],"s":"a<b>&é [REDACTED]q[REDACTED]","nested":{"x":{"y":"deep true"}}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := credContext(tc.creds...).redactJSON([]byte(doc))
			require.True(t, ok)
			assert.Equal(t, tc.want, string(out))
			assert.True(t, json.Valid(out), "%s", out)
		})
	}
}

func TestRedactJSON_RejectsInvalidDocuments(t *testing.T) {
	_, ok := credContext("a").redactJSON([]byte(`{"a":`))
	assert.False(t, ok)
}

// Whatever reaches the structured sink, a credential never survives: valid
// documents are filtered by value, anything else fails closed by bytes.
func TestStructuredWriter_PreservesLinesAndFailsClosed(t *testing.T) {
	rc := credContext("true", "secret-tok")
	var out bytes.Buffer
	w := &structuredWriter{rc: rc, w: &out}

	in := "{\"ok\":true,\"s\":\"secret-tok\"}\n{\"t\":\"is true\"}\n"
	n, err := w.Write([]byte(in))
	require.NoError(t, err)
	assert.Equal(t, len(in), n, "the caller sees the length it submitted")
	assert.Equal(t, "{\"ok\":true,\"s\":\"[REDACTED]\"}\n{\"t\":\"is [REDACTED]\"}\n", out.String())

	out.Reset()
	indented := "{\n  \"ok\": true,\n  \"s\": \"secret-tok\"\n}\n"
	_, err = w.Write([]byte(indented))
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"ok\": true,\n  \"s\": \"[REDACTED]\"\n}\n", out.String(), "indented documents keep their layout")

	out.Reset()
	_, err = w.Write([]byte("not json secret-tok\n"))
	require.NoError(t, err)
	assert.Equal(t, "not json [REDACTED]\n", out.String())
}

func decodeUseNumber(t *testing.T, s string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var m map[string]any
	require.NoError(t, dec.Decode(&m), "%q", s)
	return m
}

// The reproduced bug: ARB_API_KEY=true (or "a") corrupted `arb commands --json`
// because the byte filter rewrote the inventory's booleans. The inventory is
// static, so it is not filtered at all.
func TestRun_CommandsInventoryIgnoresCollidingCredentials(t *testing.T) {
	baseline := runTest(t, runOpts{table: CommandTable(), lookup: apiparity.Lookup}, "commands", "--json")
	require.Equal(t, ExitOK, baseline.code, baseline.stderr)
	for _, creds := range []map[string]string{
		{"ARB_API_KEY": "true"},
		{"ARB_API_KEY": "a", "ARB_TOKEN": "false"},
		{"ARB_API_KEY": "required", "ARB_TOKEN": "name"},
	} {
		res := runTest(t, runOpts{table: CommandTable(), lookup: apiparity.Lookup, env: creds}, "commands", "--json")
		require.Equal(t, ExitOK, res.code, "%v: %s", creds, res.stderr)
		assert.Equal(t, baseline.stdout, res.stdout, "%v", creds)
		var entries []struct {
			Positionals []struct {
				Required bool `json:"required"`
			} `json:"positionals"`
		}
		require.NoError(t, json.Unmarshal([]byte(res.stdout), &entries), "%v", creds)
	}
}

func TestRun_StaticHelpIgnoresCollidingCredentials(t *testing.T) {
	baseline := runTest(t, runOpts{}, "thing", "get", "--help")
	res := runTest(t, runOpts{env: map[string]string{"ARB_API_KEY": "a", "ARB_TOKEN": "true"}}, "thing", "get", "--help")
	require.Equal(t, ExitOK, res.code, res.stderr)
	assert.Equal(t, baseline.stdout, res.stdout)
}

const collidingBody = `{"ok":true,"n":1,"big":12345678901234567890,"f":1.50,"nil":null,"s":"xtruex1","k1":"v"}`

func collidingServer(t *testing.T, status int, body string) *fakeServer {
	return newFakeServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, status, body) })
}

// Success sink, both environment credentials registered, both colliding with
// JSON values: the output parses and every non-string keeps its type.
func TestRun_SuccessJSONSurvivesCollidingCredentials(t *testing.T) {
	f := collidingServer(t, 200, collidingBody)
	env := map[string]string{"ARB_TOKEN": "1", "ARB_API_KEY": "true"}

	piped := runTest(t, runOpts{env: onServer(f, env)}, "thing", "get", "a")
	require.Equal(t, ExitOK, piped.code, piped.stderr)
	assert.Equal(t,
		`{"ok":true,"n":"[REDACTED]","big":12345678901234567890,"f":1.50,"nil":null,"s":"x[REDACTED]x[REDACTED]","k1":"v"}`+"\n",
		piped.stdout)
	got := decodeUseNumber(t, piped.stdout)
	assert.Equal(t, true, got["ok"], "boolean stays a boolean")
	assert.Nil(t, got["nil"])
	assert.Equal(t, json.Number("12345678901234567890"), got["big"], "numeric precision is preserved")
	assert.Equal(t, json.Number("1.50"), got["f"])
	assert.Contains(t, got, "k1", "keys are never rewritten")

	term := runTest(t, runOpts{env: onServer(f, env), terminal: true}, "thing", "get", "a")
	require.Equal(t, ExitOK, term.code, term.stderr)
	assert.Equal(t, "{\n  \"ok\": true,\n  \"n\": \"[REDACTED]\",\n  \"big\": 12345678901234567890,\n  \"f\": 1.50,\n  \"nil\": null,\n  \"s\": \"x[REDACTED]x[REDACTED]\",\n  \"k1\": \"v\"\n}\n", term.stdout)

	quiet := runInputs(t, collidingServer(t, 200, `{"id":"inst-true-1"}`), env, "", "thing", "trigger", "t1", "--quiet")
	require.Equal(t, ExitOK, quiet.code, quiet.stderr)
	assert.Equal(t, "inst-[REDACTED]-[REDACTED]\n", quiet.stdout, "quiet text keeps substring protection")
}

// Error sink: the envelope stays one valid JSON object with its numeric status.
func TestRun_ErrorEnvelopeSurvivesCollidingCredentials(t *testing.T) {
	f := collidingServer(t, 400, `{"error":"bad true value 1","code":"BAD_REQUEST"}`)
	res := runTest(t, runOpts{env: onServer(f, map[string]string{"ARB_TOKEN": "1", "ARB_API_KEY": "true"})}, "thing", "get", "a")
	require.Equal(t, ExitForStatus(400), res.code, res.stderr)
	env := stderrEnvelope(t, res.stderr)
	assert.Equal(t, "BAD_REQUEST", env.Code)
	assert.Equal(t, "bad [REDACTED] value [REDACTED]", env.Message)
	assert.Equal(t, 400, env.Status)
	assert.Empty(t, res.stdout)
}

// Actual credential submission and echo with BOTH environment credentials
// present: the real values go to the server (bearer header and request body)
// and never come back out, while the echo stays valid JSON with its types.
func TestRun_CredentialSubmissionAndEchoWithBothEnvironmentCredentials(t *testing.T) {
	const token, apiKey = "tok-env-SYNTHETIC-0002", "sk-env-SYNTHETIC-0001"
	f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			APIKey string `json:"api_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.APIKey != apiKey ||
			r.Header.Get("Authorization") != "Bearer "+token {
			writeJSON(w, 400, `{"error":"credential not submitted unchanged","code":"BAD_REQUEST"}`)
			return
		}
		writeJSON(w, 200, `{"name":"c1","api_key":"`+req.APIKey+`","auth":"Bearer `+token+`","ok":true,"n":2}`)
	})
	for _, mode := range [][]string{nil, {"--table"}} {
		args := append([]string{"connection", "create", "--name", "c1"}, mode...)
		res := runInputs(t, f, map[string]string{"ARB_TOKEN": token, "ARB_API_KEY": apiKey}, "", args...)
		require.Equal(t, ExitOK, res.code, "%v: %s", mode, res.stderr)
		assert.NotContains(t, res.stdout, apiKey, "%v", mode)
		assert.NotContains(t, res.stdout, token, "%v", mode)
		assert.Contains(t, res.stdout, "[REDACTED]", "%v", mode)
		if mode == nil {
			got := decodeUseNumber(t, res.stdout)
			assert.Equal(t, true, got["ok"])
			assert.Equal(t, json.Number("2"), got["n"])
			assert.Equal(t, "[REDACTED]", got["api_key"])
			assert.Equal(t, "Bearer [REDACTED]", got["auth"])
		}
	}
	for _, r := range f.apiRequests() {
		assert.Equal(t, "Bearer "+token, r.Auth)
		assert.Contains(t, r.Body, apiKey, "the credential is submitted, not redacted from the request")
	}
}

// Watch sinks: frames, the arb.state line and reconnect notices all stay valid
// NDJSON; arb's own envelope fields are static and only server values filter.
func TestWatch_FramesSurviveCollidingCredentials(t *testing.T) {
	env := map[string]string{"ARB_TOKEN": p4Token, "ARB_API_KEY": "true"}

	t.Run("instance frames", func(t *testing.T) {
		srv := newP4Server(t)
		frames := []string{
			p4Event("node.started", `{"flag":true,"count":1,"nothing":null,"text":"says true","tok":"`+p4Token+`"}`),
			p4Event("instance.completed", `{"outcome":"success"}`),
		}
		srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, frames...))
		srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))
		res := p4Run(t, srv.URL, p4Opts{Env: env}, "instance", "watch", p4RootID)
		require.Equal(t, ExitOK, res.Code, res.Stderr)
		lines := p4Lines(t, res.Stdout)
		require.Len(t, lines, 2)
		data := lines[0]["data"].(map[string]any)
		assert.Equal(t, true, data["flag"])
		assert.EqualValues(t, 1, data["count"])
		assert.Nil(t, data["nothing"])
		assert.Equal(t, "says [REDACTED]", data["text"])
		assert.Equal(t, "[REDACTED]", data["tok"])
		assert.NotContains(t, res.Stdout+res.Stderr, p4Token)
	})

	t.Run("system frames", func(t *testing.T) {
		srv := newP4Server(t)
		frame := p4SystemEvent("11111111-0000-4000-8000-000000000001", "node.started", `{"flag":true,"text":"is true"}`)
		srv.handle("GET "+p4SystemPath, p4ServeFrames(t, frame))
		stdout := &p4SyncBuffer{}
		interrupt := make(chan struct{})
		p4CloseWhen(interrupt, func() bool { return len(p4RawLines(stdout.String())) == 1 })
		res := p4Run(t, srv.URL, p4Opts{Env: env, Interrupt: interrupt, Stdout: stdout}, "system", "watch")
		require.Equal(t, ExitOK, res.Code, res.Stderr)
		lines := p4Lines(t, res.Stdout)
		require.Len(t, lines, 1)
		data := lines[0]["data"].(map[string]any)
		assert.Equal(t, true, data["flag"])
		assert.Equal(t, "is [REDACTED]", data["text"])
	})

	t.Run("arb.state keeps its envelope", func(t *testing.T) {
		srv := newP4Server(t)
		srv.handle("GET "+p4WSPath(p4RootID), p4ServeFramesThenClose(t, p4Event("state_changed", `{"state":"cancelled"}`)))
		srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "cancelled"))
		res := p4Run(t, srv.URL, p4Opts{Env: map[string]string{"ARB_API_KEY": "a"}}, "instance", "watch", p4RootID)
		require.Equal(t, ExitRunFailed, res.Code, res.Stderr)
		lines := p4Lines(t, res.Stdout)
		require.Len(t, lines, 1)
		assert.Equal(t, "arb.state", lines[0]["type"], "arb's own envelope is not filtered")
		assert.Equal(t, "2026-12-04T12:00:00Z", lines[0]["timestamp"])
		assert.Equal(t, "c[REDACTED]ncelled", lines[0]["data"].(map[string]any)["state"], "the server snapshot is")
	})

	t.Run("reconnect notices and unreachable error", func(t *testing.T) {
		srv := newP4Server(t)
		var upgrades atomic.Int32
		srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
			if upgrades.Add(1) == 1 { // connect once, then lose the server
				if c := p4Accept(t, w, r); c != nil {
					_ = c.CloseNow()
				}
				return
			}
			p4JSON(w, http.StatusBadGateway, `{"error":"upstream down","code":"UNAVAILABLE"}`)
		})
		res := p4Run(t, srv.URL, p4Opts{Env: map[string]string{"ARB_API_KEY": "1", "ARB_TOKEN": "true"}}, "system", "watch")
		require.Equal(t, ExitUnavailable, res.Code, res.Stderr)
		lines := p4Lines(t, res.Stdout)
		require.Len(t, lines, 3)
		for i, l := range lines {
			assert.Equal(t, "arb.reconnecting", l["type"])
			assert.EqualValues(t, i+1, l["data"].(map[string]any)["attempt"], "arb's counters are numbers, not credentials")
		}
		assert.Equal(t, "UNREACHABLE", p4ErrorEnvelope(t, res.Stderr).Code)
	})
}

// check-refs findings and the scope report are JSON lines on stdout/stderr:
// they stay parseable and typed when a credential collides with their values.
func TestCheckRefsOutputSurvivesCollidingCredentials(t *testing.T) {
	var out, errb bytes.Buffer
	rc := credContext("1", "true")
	rc.Stdout, rc.Stderr = &redactWriter{rc: rc, w: &out}, &redactWriter{rc: rc, w: &errb}
	rc.JSONOut, rc.JSONErr = &structuredWriter{rc: rc, w: &out}, &structuredWriter{rc: rc, w: &errb}
	line, err := json.Marshal(refFinding{Kind: "removed_tool", Workflow: "wf-true", Scope: "private", File: "p.md", Line: 1, Tool: "t", Token: "t", Confidence: "confirmed"})
	require.NoError(t, err)
	_, err = rc.jsonOut().Write(append(line, '\n'))
	require.NoError(t, err)
	got := decodeUseNumber(t, out.String())
	assert.Equal(t, "wf-[REDACTED]", got["workflow"])
	assert.Equal(t, "[REDACTED]", got["line"], "an exact credential-valued number is emitted as a string")
	assert.Equal(t, "removed_tool", got["kind"])
}
