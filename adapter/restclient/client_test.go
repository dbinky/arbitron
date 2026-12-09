package restclient

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// seen records what the fake server received so tests assert every
// load-bearing part of the request.
type seen struct {
	method, escapedPath, rawQuery, body, contentType, accept, auth string
	calls                                                          int
}

func recordingServer(t *testing.T, status int, respBody string, got *seen) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = seen{
			method: r.Method, escapedPath: r.URL.EscapedPath(), rawQuery: r.URL.RawQuery,
			body: string(b), contentType: r.Header.Get("Content-Type"),
			accept: r.Header.Get("Accept"), auth: r.Header.Get("Authorization"), calls: got.calls + 1,
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func mustNew(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestDoSendsMethodEscapedPathQueryBodyAndHeaders(t *testing.T) {
	var got seen
	srv := recordingServer(t, http.StatusOK, `{"ok":true}`, &got)
	c := mustNew(t, Config{BaseURL: srv.URL + "/", Token: "tok-SYNTHETIC-0001"})

	resp, err := c.Do(context.Background(), Request{
		Method: http.MethodPut,
		Path:   "/workflows/a%2Fb%20c/files/dir/x%20y.txt",
		Query:  url.Values{"workflowScope": {"shared"}, "result": {"json"}},
		Body:   []byte(`{"k":1.50}`),
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	want := seen{
		method: "PUT", escapedPath: "/api/v1/workflows/a%2Fb%20c/files/dir/x%20y.txt",
		rawQuery: "result=json&workflowScope=shared", body: `{"k":1.50}`,
		contentType: "application/json", accept: "application/json", auth: "Bearer tok-SYNTHETIC-0001", calls: 1,
	}
	if got != want {
		t.Fatalf("server saw %+v\nwant %+v", got, want)
	}
	if resp.Status != 200 || string(resp.Body) != `{"ok":true}` || resp.Envelope != nil {
		t.Fatalf("response = %+v", resp)
	}
}

func TestDoWithoutTokenSendsNoAuthorization(t *testing.T) {
	var got seen
	srv := recordingServer(t, http.StatusOK, `[]`, &got)
	c := mustNew(t, Config{BaseURL: srv.URL})
	if _, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/workflows"}); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got.auth != "" || got.method != "GET" || got.escapedPath != "/api/v1/workflows" || got.rawQuery != "" || got.body != "" || got.contentType != "" {
		t.Fatalf("server saw %+v", got)
	}
}

func TestDoRawBodyIsOctetStream(t *testing.T) {
	var got seen
	srv := recordingServer(t, http.StatusOK, `{}`, &got)
	c := mustNew(t, Config{BaseURL: srv.URL})
	if _, err := c.Do(context.Background(), Request{Method: http.MethodPut, Path: "/x", Body: []byte("plain text\n")}); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got.body != "plain text\n" || got.contentType != "application/octet-stream" {
		t.Fatalf("server saw %+v", got)
	}
}

func TestDoDecodesFlatErrorEnvelope(t *testing.T) {
	var got seen
	srv := recordingServer(t, http.StatusNotFound, `{"error":"workflow not found: x","code":"NOT_FOUND"}`+"\n", &got)
	c := mustNew(t, Config{BaseURL: srv.URL})
	resp, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/workflows/x"})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got.escapedPath != "/api/v1/workflows/x" {
		t.Fatalf("path = %q", got.escapedPath)
	}
	if resp.Status != 404 || resp.Envelope == nil || resp.Envelope.Code != "NOT_FOUND" || resp.Envelope.Error != "workflow not found: x" {
		t.Fatalf("response = %+v envelope=%+v", resp, resp.Envelope)
	}
}

func TestDoMalformedErrorBodyKeepsStatus(t *testing.T) {
	for _, body := range []string{"<html><body>Service Unavailable</body></html>", "", `{"error":{"code":"X"}}`, `{}`} {
		var got seen
		srv := recordingServer(t, http.StatusServiceUnavailable, body, &got)
		c := mustNew(t, Config{BaseURL: srv.URL})
		resp, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/health"})
		if err != nil {
			t.Fatalf("Do(%q): %v", body, err)
		}
		if resp.Status != 503 || resp.Envelope != nil || string(resp.Body) != body {
			t.Fatalf("body %q: response = %+v", body, resp)
		}
	}
}

func TestDoUnreachableNamesTriedURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	c := mustNew(t, Config{BaseURL: base})
	_, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/workflows/a", Query: url.Values{"q": {"secret-ish"}}})
	var ue *UnreachableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v (%T), want *UnreachableError", err, err)
	}
	if ue.URL != base+"/api/v1/workflows/a" {
		t.Fatalf("URL = %q", ue.URL)
	}
	if !strings.Contains(err.Error(), base+"/api/v1/workflows/a") || strings.Contains(err.Error(), "secret-ish") {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestDoCancelledContextReturnsContextError(t *testing.T) {
	var got seen
	srv := recordingServer(t, http.StatusOK, `{}`, &got)
	c := mustNew(t, Config{BaseURL: srv.URL})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/x"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got.calls != 0 {
		t.Fatalf("cancelled request reached server: %+v", got)
	}
}

func TestDoRejectsEmptyMethodAndRelativePath(t *testing.T) {
	calls := 0
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected request")
	})
	c := mustNew(t, Config{BaseURL: "http://example.invalid", Transport: rt})
	if _, err := c.Do(context.Background(), Request{Path: "/x"}); err == nil {
		t.Fatal("empty method accepted")
	}
	if _, err := c.Do(context.Background(), Request{Method: "GET", Path: "x"}); err == nil {
		t.Fatal("relative path accepted")
	}
	if calls != 0 {
		t.Fatalf("invalid input caused %d requests", calls)
	}
}

func TestInjectedTransportIsUsed(t *testing.T) {
	var gotURL string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotURL = r.URL.String()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"ok","version":"1.2.3","apiVersion":2}`)), Header: http.Header{}}, nil
	})
	c := mustNew(t, Config{BaseURL: "http://localhost:8080", Transport: rt})
	h, resp, err := c.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if gotURL != "http://localhost:8080/api/v1/health" || resp.Status != 200 || h.APIVersion != 2 || h.Version != "1.2.3" || h.Status != "ok" {
		t.Fatalf("url=%q health=%+v", gotURL, h)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewValidatesBaseURL(t *testing.T) {
	cases := map[string]string{
		"":                      "empty",
		"ftp://example.invalid": "http or https",
		"http://":               "no host",
		"http://user:SYNTHETIC-PW@example.invalid":   "credentials",
		"http://example.invalid/?q=1":                "query",
		"http://example.invalid/#SYNTHETIC-FRAGMENT": "fragment",
		"localhost:8080":                             "http or https",
	}
	for raw, want := range cases {
		_, err := New(Config{BaseURL: raw})
		if err == nil || !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), want) {
			t.Errorf("New(%q) err = %v, want %q", raw, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTHETIC-PW") {
			t.Errorf("New(%q) echoed the credential: %v", raw, err)
		}
	}
}

func TestNewNormalizesBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"http://localhost:8080/":    "http://localhost:8080",
		"https://example.invalid":   "https://example.invalid",
		"http://example.invalid/x/": "http://example.invalid/x",
	} {
		if got := mustNew(t, Config{BaseURL: raw}).BaseURL(); got != want {
			t.Errorf("BaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestTLSNeedsTheExtraCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/health" || r.Method != http.MethodGet {
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok","version":"1","apiVersion":1}`)
	}))
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	without := mustNew(t, Config{BaseURL: srv.URL})
	_, _, err := without.Health(context.Background())
	var ue *UnreachableError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("without CA: err = %v, want certificate *UnreachableError", err)
	}

	with := mustNew(t, Config{BaseURL: srv.URL, CACertPEM: caPEM})
	h, resp, err := with.Health(context.Background())
	if err != nil || resp.Status != 200 || h.APIVersion != 1 {
		t.Fatalf("with CA: health=%+v resp=%+v err=%v", h, resp, err)
	}
}

func TestNewRejectsBadCA(t *testing.T) {
	if _, err := New(Config{BaseURL: "https://example.invalid", CACertPEM: []byte("not a certificate")}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("non-PEM CA: err = %v", err)
	}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("unused") })
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if _, err := New(Config{BaseURL: srv.URL, CACertPEM: caPEM, Transport: rt}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("CA with non-*http.Transport: err = %v", err)
	}
}

func TestHealthCases(t *testing.T) {
	cases := []struct {
		name, body  string
		status      int
		wantAPI     int
		wantErr     error
		wantVersion string
	}{
		{"current", `{"status":"ok","version":"1.2.3","apiVersion":1}`, 200, 1, nil, "1.2.3"},
		{"pre-handshake server", `{"status":"ok"}`, 200, 0, nil, ""},
		{"empty object is an old server", `{}`, 200, 0, nil, ""},
		{"null", `null`, 200, 0, ErrMalformedHealth, ""},
		{"array", `[]`, 200, 0, ErrMalformedHealth, ""},
		{"string", `"ok"`, 200, 0, ErrMalformedHealth, ""},
		{"empty", ``, 200, 0, ErrMalformedHealth, ""},
		{"whitespace", " \n\t", 200, 0, ErrMalformedHealth, ""},
		{"malformed JSON", `{"status":`, 200, 0, ErrMalformedHealth, ""},
		{"trailing JSON", `{} {}`, 200, 0, ErrMalformedHealth, ""},
		{"wrong field type", `{"apiVersion":"1"}`, 200, 0, ErrMalformedHealth, ""},
		{"malformed", `<html>ok</html>`, 200, 0, ErrMalformedHealth, ""},
		{"server error", `{"error":"internal server error","code":"INTERNAL_ERROR"}`, 500, 0, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got seen
			srv := recordingServer(t, tc.status, tc.body, &got)
			h, resp, err := mustNew(t, Config{BaseURL: srv.URL}).Health(context.Background())
			if got.calls != 1 || got.method != "GET" || got.escapedPath != "/api/v1/health" {
				t.Fatalf("server saw %+v", got)
			}
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if resp == nil || resp.Status != tc.status || string(resp.Body) != tc.body || h.APIVersion != tc.wantAPI || h.Version != tc.wantVersion {
				t.Fatalf("health=%+v resp=%+v", h, resp)
			}
		})
	}
}

// A body read failure is a transport failure at any status, unless the
// caller's context is done. No failed read may cause a retry or leak a body.
func TestHealthBodyReadFailure(t *testing.T) {
	readErr := errors.New("synthetic body read failure")
	for _, status := range []int{http.StatusOK, http.StatusForbidden, http.StatusServiceUnavailable} {
		for _, cancelled := range []bool{false, true} {
			t.Run(http.StatusText(status)+"/cancelled="+strconv.FormatBool(cancelled), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				body := &failingBody{err: readErr}
				if cancelled {
					body.onRead = cancel
				}
				calls := 0
				rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method != http.MethodGet || r.URL.String() != "http://example.invalid/api/v1/health" {
						t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
					}
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: body}, nil
				})
				c := mustNew(t, Config{BaseURL: "http://example.invalid", Transport: rt})
				h, resp, err := c.Health(ctx)
				if resp != nil || h.Status != "" || h.Version != "" || h.APIVersion != 0 {
					t.Fatalf("failed transport yielded health=%+v resp=%+v", h, resp)
				}
				var ue *UnreachableError
				if cancelled {
					if !errors.Is(err, context.Canceled) || errors.As(err, &ue) {
						t.Fatalf("cancelled read: err=%v, want context.Canceled", err)
					}
				} else if !errors.As(err, &ue) || !errors.Is(err, readErr) || ue.URL != c.BaseURL()+APIPrefix+"/health" {
					t.Fatalf("read error=%v, want wrapped read failure naming tried URL", err)
				}
				if calls != 1 || !body.closed {
					t.Fatalf("calls=%d body closed=%v", calls, body.closed)
				}
			})
		}
	}
}

type failingBody struct {
	err    error
	onRead func()
	closed bool
}

func (b *failingBody) Read([]byte) (int, error) {
	if b.onRead != nil {
		b.onRead()
	}
	return 0, b.err
}

func (b *failingBody) Close() error { b.closed = true; return nil }

// TestPackageHasNoVerificationBypass pins the spec rule "certificate
// verification cannot be disabled": no production source in this package may
// mention an insecure mode or the tls field that skips verification.
func TestPackageHasNoVerificationBypass(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(data))
		for _, banned := range []string{"insecure", "skipverify", "skip-verify"} {
			if strings.Contains(lower, banned) {
				t.Errorf("%s mentions %q", f, banned)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no production source files checked")
	}
}

// A redirect is never followed: Go's default policy still forwards
// Authorization to another port of the same host, so the client must stop at
// the 3xx and hand it back as a Response.
func TestDoDoesNotFollowRedirectsOrForwardTheToken(t *testing.T) {
	var other seen
	otherSrv := recordingServer(t, http.StatusOK, `{"leaked":true}`, &other)
	var origin seen
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin.calls++
		origin.auth = r.Header.Get("Authorization")
		http.Redirect(w, r, otherSrv.URL+"/api/v1/health", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(originSrv.Close)

	c := mustNew(t, Config{BaseURL: originSrv.URL, Token: "tok-SYNTHETIC-0002"})
	resp, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/health"})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if resp.Status != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want the 307 handed back", resp.Status)
	}
	if origin.auth != "Bearer tok-SYNTHETIC-0002" || origin.calls != 1 {
		t.Fatalf("origin saw %+v", origin)
	}
	if other.calls != 0 || other.auth != "" {
		t.Fatalf("redirect target was contacted: %+v", other)
	}
}
