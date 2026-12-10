package arbcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// G-13 writer contract: the filtered writers are record-buffered. A Write
// emits only the bytes that can no longer become part of a credential; the
// rest is held and prefixed to the next Write, and Flush emits it (filtered).
// So a credential split across two Writes never reaches the sink, even in
// part, at any moment.

func writeAll(t *testing.T, w interface{ Write([]byte) (int, error) }, parts ...string) {
	t.Helper()
	for _, p := range parts {
		n, err := w.Write([]byte(p))
		require.NoError(t, err)
		require.Equal(t, len(p), n, "the caller sees the length it submitted")
	}
}

func TestRedactWriter_SplitCredentialNeverLeaks(t *testing.T) {
	const cred = "tok-SPLIT-secret"
	tests := []struct {
		name  string
		creds []string
		parts []string
		want  string
	}{
		{"split mid credential", []string{cred}, []string{"a tok-SP", "LIT-sec", "ret b\n"}, "a [REDACTED] b\n"},
		{"split one byte at a time", []string{cred}, strings.Split("x "+cred+" y\n", ""), "x [REDACTED] y\n"},
		{"split at an embedded newline", []string{"top\nhalf"}, []string{"v top\n", "half w\n"}, "v [REDACTED] w\n"},
		{"overlapping credentials across the cut", []string{"abc", "cd"}, []string{"x ab", "cd y\n"}, "x [REDACTED]d y\n"},
		{"escaped form split", []string{`q"t`}, []string{`{"v":"q\`, `"t"}` + "\n"}, `{"v":"[REDACTED]"}` + "\n"},
		{"held tail released by flush", []string{cred}, []string{"ends tok-SP"}, "ends tok-SP"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			w := &redactWriter{rc: credContext(tc.creds...), w: &out}
			for _, p := range tc.parts {
				writeAll(t, w, p)
				for _, c := range tc.creds {
					if len(c) > 3 {
						assert.NotContains(t, out.String(), c[:len(c)-1], "no prefix of %q is emitted before it can be judged", c)
					}
				}
			}
			require.NoError(t, w.Flush())
			assert.Equal(t, tc.want, out.String())
		})
	}
}

// A structured Write that does not complete its JSON documents is held until
// they do, so redaction runs on decoded values even across Writes, and
// one-character, overlapping and JSON-structural credentials never corrupt
// the document.
func TestStructuredWriter_SplitDocumentsKeepJSONAwareRedaction(t *testing.T) {
	doc := `{"ok":true,"n":1,"s":"a tok-SPLIT-secret {x}: [y], \"q\"","list":["abcd",null]}` + "\n"
	tests := []struct {
		name  string
		creds []string
		want  string
	}{
		{"split credential", []string{"tok-SPLIT-secret"},
			`{"ok":true,"n":1,"s":"a [REDACTED] {x}: [y], \"q\"","list":["abcd",null]}` + "\n"},
		{"one character", []string{"a"},
			`{"ok":true,"n":1,"s":"[REDACTED] tok-SPLIT-secret {x}: [y], \"q\"","list":["[REDACTED]bcd",null]}` + "\n"},
		{"overlapping", []string{"abc", "bcd"},
			`{"ok":true,"n":1,"s":"a tok-SPLIT-secret {x}: [y], \"q\"","list":["[REDACTED]d",null]}` + "\n"},
		{"structural characters", []string{"{", "}", ":", ",", "[", "]", `"`, "true", "1"},
			`{"ok":true,"n":"[REDACTED]","s":"a tok-SPLIT-secret [REDACTED]x[REDACTED][REDACTED] [REDACTED]y[REDACTED][REDACTED] [REDACTED]q[REDACTED]","list":["abcd",null]}` + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for cut := 1; cut < len(doc); cut++ {
				var out bytes.Buffer
				w := &structuredWriter{rc: credContext(tc.creds...), w: &out}
				writeAll(t, w, doc[:cut], doc[cut:])
				require.NoError(t, w.Flush())
				require.Equal(t, tc.want, out.String(), "cut at %d", cut)
				require.True(t, json.Valid(out.Bytes()), "cut at %d: %s", cut, out.String())
			}
		})
	}
}

// A complete document is emitted by the Write that completes it: watch frames
// stream without waiting for Flush.
func TestStructuredWriter_CompleteDocumentsAreNotDelayed(t *testing.T) {
	var out bytes.Buffer
	w := &structuredWriter{rc: credContext("tok"), w: &out}
	writeAll(t, w, `{"a":"tok"}`+"\n")
	assert.Equal(t, `{"a":"[REDACTED]"}`+"\n", out.String())
	writeAll(t, w, `{"b":`)
	assert.Equal(t, `{"a":"[REDACTED]"}`+"\n", out.String(), "an incomplete document is held")
	writeAll(t, w, `"tok"}`+"\n")
	assert.Equal(t, `{"a":"[REDACTED]"}`+"\n"+`{"b":"[REDACTED]"}`+"\n", out.String())
}

// Text that never becomes JSON is not held forever: Flush releases it
// through the byte filter (fail closed).
func TestStructuredWriter_FlushFailsClosed(t *testing.T) {
	var out bytes.Buffer
	w := &structuredWriter{rc: credContext("secret-tok"), w: &out}
	writeAll(t, w, `{"unterminated":"secret-`, "tok")
	assert.Empty(t, out.String())
	require.NoError(t, w.Flush())
	assert.Equal(t, `{"unterminated":"[REDACTED]`, out.String())
}

// Run flushes every filtered writer before it returns and before Fail writes
// the error envelope, so held bytes are never lost or reordered after it.
func TestRunContextFlushOutputReleasesHeldBytesBeforeFail(t *testing.T) {
	var out, errb bytes.Buffer
	rc := credContext("tok-SPLIT-secret")
	rc.Stdout, rc.Stderr = &redactWriter{rc: rc, w: &out}, &redactWriter{rc: rc, w: &errb}
	rc.JSONOut, rc.JSONErr = &structuredWriter{rc: rc, w: &out}, &structuredWriter{rc: rc, w: &errb}
	writeAll(t, rc.Stdout, "id tok-SP")
	writeAll(t, rc.Stderr, "note tok-SPLIT")
	require.NoError(t, rc.flushOutput())
	assert.Equal(t, "id tok-SP", out.String())

	errb.Reset()
	writeAll(t, rc.Stderr, "warn tok-SPLIT-sec")
	code := rc.Fail(NewUsageError("bad"))
	require.Equal(t, ExitUsage, code)
	assert.True(t, strings.HasPrefix(errb.String(), "warn tok-SPLIT-sec{"), "held stderr bytes precede the envelope: %q", errb.String())
}

// Owner decision 2026-12-09 (G-13): URL locator parts the server itself
// returns on a 2xx (username, query and fragment of webhook, catalog and base
// URLs) are NOT redacted from successful output; arb stays faithful to REST.
// The URL's password is a credential and is. On the error sink every
// registered secret, locator included, is redacted.
func TestRunLocatorPartsOnSuccessStayFaithfulToREST(t *testing.T) {
	const locator = "https://catalog-user:pw-SYNTHETIC-0003@catalog.example.invalid/m.json?team=blue&view=all#frag-section"
	const echoed = "https://catalog-user:[REDACTED]@catalog.example.invalid/m.json?team=blue&view=all#frag-section"
	for _, tc := range []struct {
		name   string
		status int
	}{{"success", 200}, {"error", 400}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				out, _ := json.Marshal(map[string]string{"catalogUrl": body["catalogUrl"]})
				if tc.status != 200 {
					out, _ = json.Marshal(map[string]string{"error": "refused " + body["catalogUrl"], "code": "BAD_REQUEST"})
				}
				writeJSON(w, tc.status, string(out))
			})
			res := runTest(t, runOpts{table: CommandTable(), lookup: apiparity.Lookup, env: onServer(f, nil), stdin: locator + "\n"},
				"system", "settings", "update", "--catalog-url-file", "-")
			require.Len(t, f.apiRequests(), 1)
			var sent map[string]string
			require.NoError(t, json.Unmarshal([]byte(f.apiRequests()[0].Body), &sent))
			assert.Equal(t, locator, sent["catalogUrl"], "the locator is submitted unchanged")
			assert.NotContains(t, res.stdout+res.stderr, "pw-SYNTHETIC-0003")
			if tc.status == 200 {
				require.Equal(t, ExitOK, res.code, res.stderr)
				var got map[string]string
				require.NoError(t, json.Unmarshal([]byte(res.stdout), &got), res.stdout)
				assert.Equal(t, map[string]string{"catalogUrl": echoed}, got)
				return
			}
			require.Equal(t, ExitForStatus(400), res.code)
			assert.Equal(t, "refused [REDACTED]", stderrEnvelope(t, res.stderr).Message)
		})
	}
}
