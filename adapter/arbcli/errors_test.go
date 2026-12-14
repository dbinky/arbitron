package arbcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/arbitron/arbitron/adapter/restclient"
)

func TestWriteErrorEnvelopeShape(t *testing.T) {
	var buf bytes.Buffer
	if err := writeErrorEnvelope(&buf, &CLIError{Code: CodeUsage, Message: "needs <name> & more", Status: 0, Exit: ExitUsage}); err != nil {
		t.Fatal(err)
	}
	want := `{"error":{"code":"USAGE","message":"needs <name> & more","status":0}}` + "\n"
	if buf.String() != want {
		t.Fatalf("envelope = %q, want %q", buf.String(), want)
	}
}

func TestErrorFromResponseKeepsFlatEnvelope(t *testing.T) {
	resp := &restclient.Response{Status: 409, Body: []byte(`{"error":"already exists","code":"CONFLICT"}`), Envelope: &restclient.ErrorEnvelope{Error: "already exists", Code: "CONFLICT"}}
	got := errorFromResponse(resp, "http://localhost:8080")
	want := CLIError{Code: "CONFLICT", Message: "already exists", Status: 409, Exit: ExitRejected}
	if *got != want {
		t.Fatalf("got %+v, want %+v", *got, want)
	}
}

func TestErrorFromResponseMalformedBodiesKeepStatusExit(t *testing.T) {
	cases := []struct {
		status         int
		body           string
		env            *restclient.ErrorEnvelope
		exit           int
		code, contains string
	}{
		{403, "<html><body>Forbidden</body></html>", nil, ExitAuth, "FORBIDDEN", "local-mode"},
		{401, `{"error":"authentication required","code":"UNAUTHORIZED"}`, &restclient.ErrorEnvelope{Error: "authentication required", Code: "UNAUTHORIZED"}, ExitAuth, "UNAUTHORIZED", "local-mode"},
		{503, "<html>Service Unavailable</html>", nil, ExitUnavailable, "UNAVAILABLE", "server http://srv.invalid:8080"},
		{500, `{"error":"internal server error","code":"INTERNAL_ERROR"}`, &restclient.ErrorEnvelope{Error: "internal server error", Code: "INTERNAL_ERROR"}, ExitUnavailable, "INTERNAL_ERROR", "server http://srv.invalid:8080"},
		{404, "", nil, ExitNotFound, "NOT_FOUND", "HTTP 404 Not Found"},
		{418, "short and stout", nil, ExitRejected, "HTTP_418", "HTTP 418"},
		{400, `{"error":"","code":"BAD_REQUEST"}`, &restclient.ErrorEnvelope{Code: "BAD_REQUEST"}, ExitRejected, "BAD_REQUEST", "HTTP 400"},
	}
	for _, tc := range cases {
		got := errorFromResponse(&restclient.Response{Status: tc.status, Body: []byte(tc.body), Envelope: tc.env}, "http://srv.invalid:8080")
		if got.Exit != tc.exit || got.Code != tc.code || got.Status != tc.status || !strings.Contains(got.Message, tc.contains) {
			t.Errorf("status %d: got %+v", tc.status, *got)
		}
		if strings.Contains(got.Message, "<html") || (tc.body != "" && tc.env == nil && strings.Contains(got.Message, tc.body)) {
			t.Errorf("status %d: body echoed in %q", tc.status, got.Message)
		}
	}
}

func TestAsCLIErrorClassifies(t *testing.T) {
	usage := NewUsageError("bad %s", "flag")
	if got := asCLIError(fmt.Errorf("wrapped: %w", usage)); got != usage {
		t.Fatalf("wrapped CLIError not passed through: %+v", got)
	}
	un := asCLIError(&restclient.UnreachableError{URL: "http://localhost:8080/api/v1/health", Err: errors.New("connection refused")})
	if un.Code != CodeUnreachable || un.Exit != ExitUnavailable || !strings.Contains(un.Message, "http://localhost:8080/api/v1/health") {
		t.Fatalf("unreachable = %+v", un)
	}
	if in := asCLIError(context.Canceled); in.Code != CodeInterrupted || in.Exit != ExitInterrupted {
		t.Fatalf("canceled = %+v", in)
	}
	if other := asCLIError(errors.New("boom")); other.Code != CodeInternal || other.Exit != ExitError || other.Message != "boom" {
		t.Fatalf("other = %+v", other)
	}
	if none := asCLIError(nil); none.Code != CodeInternal || none.Exit != ExitError {
		t.Fatalf("nil = %+v", none)
	}
}

// Feed the primitives from the real HTTP client and assert final stream bytes,
// rather than accepting a hand-populated Response.Envelope as integration.
func TestOutputFromRESTResponse(t *testing.T) {
	cases := []struct {
		name             string
		status           int
		body             string
		write            func(io.Writer, []byte) error
		wantOut, wantErr string
		exit             int
	}{
		{"json", 200, lexemeBody, func(w io.Writer, b []byte) error { return WriteJSONValue(w, b, false) }, strings.TrimSpace(lexemeBody) + "\n", "", ExitOK},
		{"quiet", 201, `{"profile":{"alias":"chat"}}`, func(w io.Writer, b []byte) error { return writeQuiet(w, b, "profile.alias") }, "chat\n", "", ExitOK},
		{"table", 200, `["a","b"]`, WriteTable, "VALUE\na\nb\n", "", ExitOK},
		{"REST error", 409, `{"error":"already exists","code":"CONFLICT"}`, nil, "", `{"error":{"code":"CONFLICT","message":"already exists","status":409}}` + "\n", ExitRejected},
		{"proxy error", 404, "<html>private diagnostic</html>", nil, "", `{"error":{"code":"NOT_FOUND","message":"server returned HTTP 404 Not Found without a JSON error body","status":404}}` + "\n", ExitNotFound},
		{"malformed success", 200, "<html>private diagnostic</html>", func(w io.Writer, b []byte) error { return WriteJSONValue(w, b, false) }, "", `{"error":{"code":"INTERNAL","message":"server returned a success response that is not valid JSON","status":0}}` + "\n", ExitError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/probe" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			client, err := restclient.New(restclient.Config{BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(context.Background(), restclient.Request{Method: http.MethodGet, Path: "/probe"})
			if err != nil {
				t.Fatal(err)
			}
			var out, diagnostic bytes.Buffer
			exit := ExitForStatus(resp.Status)
			if tc.write == nil {
				err = errorFromResponse(resp, client.BaseURL())
			} else {
				err = tc.write(&out, resp.Body)
			}
			if err != nil {
				ce := asCLIError(err)
				exit = ce.Exit
				if err := writeErrorEnvelope(&diagnostic, ce); err != nil {
					t.Fatal(err)
				}
			}
			if requests.Load() != 1 || out.String() != tc.wantOut || diagnostic.String() != tc.wantErr || exit != tc.exit {
				t.Fatalf("requests=%d stdout=%q stderr=%q exit=%d; want stdout=%q stderr=%q exit=%d", requests.Load(), out.String(), diagnostic.String(), exit, tc.wantOut, tc.wantErr, tc.exit)
			}
		})
	}
}

func TestNewUsageAndInternalErrors(t *testing.T) {
	if u := NewUsageError("x %d", 1); u.Code != CodeUsage || u.Exit != ExitUsage || u.Message != "x 1" || u.Status != 0 {
		t.Fatalf("usage = %+v", u)
	}
	if i := NewInternalError("y"); i.Code != CodeInternal || i.Exit != ExitError || i.Error() != "INTERNAL: y" {
		t.Fatalf("internal = %+v", i)
	}
}
