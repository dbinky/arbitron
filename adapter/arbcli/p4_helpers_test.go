package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

const p4Token = "sk-test-SYNTHETIC-0001"

const (
	p4RootID  = "0b6f1d2e-4c55-4c0a-9d6e-000000000aa1"
	p4ChildID = "0b6f1d2e-4c55-4c0a-9d6e-000000000cc2"
)

// p4Request is one request the fake server saw, in arrival order.
type p4Request struct {
	Method  string
	Path    string
	Query   string
	Auth    string
	Upgrade bool
	Body    string
}

// label renders "WS /path?query" for websocket upgrades, else "METHOD /path?query".
func (r p4Request) label() string {
	verb := r.Method
	if r.Upgrade {
		verb = "WS"
	}
	if r.Query != "" {
		return verb + " " + r.Path + "?" + r.Query
	}
	return verb + " " + r.Path
}

// p4Server is a fake REST + websocket server. It answers the /health
// handshake, records every request in arrival order and routes the rest to
// per-test handlers registered with Go 1.22+ method patterns.
type p4Server struct {
	URL  string
	mux  *http.ServeMux
	mu   sync.Mutex
	reqs []p4Request
}

func newP4Server(t *testing.T) *p4Server {
	t.Helper()
	s := &p4Server{mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		p4JSON(w, http.StatusOK, `{"status":"ok","version":"test","apiVersion":1}`)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.mu.Lock()
		s.reqs = append(s.reqs, p4Request{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
			Auth:    r.Header.Get("Authorization"),
			Upgrade: strings.EqualFold(r.Header.Get("Upgrade"), "websocket"),
			Body:    string(body),
		})
		s.mu.Unlock()
		s.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

func (s *p4Server) handle(pattern string, h http.HandlerFunc) { s.mux.HandleFunc(pattern, h) }

func (s *p4Server) requests() []p4Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]p4Request(nil), s.reqs...)
}

func (s *p4Server) labels() []string {
	var out []string
	for _, r := range s.requests() {
		out = append(out, r.label())
	}
	return out
}

func (s *p4Server) count(label string) int {
	n := 0
	for _, l := range s.labels() {
		if l == label {
			n++
		}
	}
	return n
}

func p4Index(labels []string, label string) int { return slices.Index(labels, label) }

func p4JSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body+"\n")
}

// p4SyncBuffer lets a test read stdout while the command is still writing.
type p4SyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *p4SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *p4SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type p4Opts struct {
	Stdin     string
	Env       map[string]string
	Interrupt <-chan struct{}
	Sleep     func(context.Context, time.Duration) error
	Stdout    *p4SyncBuffer
}

type p4Result struct {
	Stdout string
	Stderr string
	Code   int
}

// p4Run drives arbcli.Run in-process with a clean environment pointed at
// baseURL (ARB_SERVER), a fixed clock and an immediate-return Sleep.
func p4Run(t *testing.T, baseURL string, o p4Opts, args ...string) p4Result {
	t.Helper()
	home := t.TempDir()
	vars := map[string]string{
		"ARB_SERVER":      baseURL,
		"HOME":            home,
		"XDG_CONFIG_HOME": filepath.Join(home, "xdg"),
	}
	for k, v := range o.Env {
		vars[k] = v
	}
	sleep := o.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	}
	stdout := o.Stdout
	if stdout == nil {
		stdout = &p4SyncBuffer{}
	}
	var stderr p4SyncBuffer
	env := Env{
		Args:      args,
		Getenv:    func(k string) string { return vars[k] },
		Stdin:     strings.NewReader(o.Stdin),
		Stdout:    stdout,
		Stderr:    &stderr,
		Version:   "test",
		Commit:    "none",
		Date:      "unknown",
		Now:       func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) },
		Sleep:     sleep,
		Interrupt: o.Interrupt,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code := Run(ctx, env)
	return p4Result{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}
}

// p4Sleeps records each requested delay and returns at once.
type p4Sleeps struct {
	mu  sync.Mutex
	got []time.Duration
}

func (s *p4Sleeps) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.got = append(s.got, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *p4Sleeps) all() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.got...)
}

// p4BlockingSleep never finishes a delay on its own: only the deadline or an
// interrupt ends it.
func p4BlockingSleep(ctx context.Context, _ time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}

func p4RawLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// p4Lines decodes every stdout line; a line that is not a JSON object fails.
func p4Lines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, l := range p4RawLines(out) {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &m), "not an NDJSON object line: %q", l)
		lines = append(lines, m)
	}
	return lines
}

type p4Envelope struct {
	Code    string
	Message string
	Status  int
}

// p4ErrorEnvelope returns the last {"error":{…}} line on stderr.
func p4ErrorEnvelope(t *testing.T, stderr string) p4Envelope {
	t.Helper()
	lines := p4RawLines(stderr)
	for i := len(lines) - 1; i >= 0; i-- {
		var env struct {
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Status  int    `json:"status"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(lines[i]), &env) == nil && env.Error != nil {
			return p4Envelope{Code: env.Error.Code, Message: env.Error.Message, Status: env.Error.Status}
		}
	}
	t.Fatalf("no error envelope on stderr: %q", stderr)
	return p4Envelope{}
}

func p4Accept(t *testing.T, w http.ResponseWriter, r *http.Request) *websocket.Conn {
	t.Helper()
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		t.Errorf("websocket accept: %v", err)
		return nil
	}
	return c
}

func p4Send(t testing.TB, r *http.Request, c *websocket.Conn, frames ...string) {
	t.Helper()
	for _, f := range frames {
		if err := c.Write(r.Context(), websocket.MessageText, []byte(f)); err != nil {
			// The request context ends when the client under test has already
			// exited (e.g. it found the run terminal and never read the stream).
			// Losing that race is not a failure: tests assert on the CLI's output.
			if r.Context().Err() == nil {
				t.Errorf("websocket write: %v", err)
			}
			return
		}
	}
}

// p4Hold keeps the socket open until the client closes it.
func p4Hold(r *http.Request, c *websocket.Conn) { <-c.CloseRead(r.Context()).Done() }

// p4ServeFrames accepts, sends frames and keeps the stream open.
func p4ServeFrames(t *testing.T, frames ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		p4Send(t, r, c, frames...)
		p4Hold(r, c)
	}
}

// p4ServeFramesThenClose accepts, sends frames and closes normally (1000).
func p4ServeFramesThenClose(t *testing.T, frames ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		p4Send(t, r, c, frames...)
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}
}

func p4Event(typ, data string) string {
	return `{"type":"` + typ + `","timestamp":"2026-12-04T12:00:00Z","data":` + data + `}`
}

func p4SubtreeEvent(typ, source, data string) string {
	return `{"type":"` + typ + `","timestamp":"2026-12-04T12:00:00Z","data":` + data + `,"sourceInstanceId":"` + source + `"}`
}

func p4SystemEvent(instanceID, typ, data string) string {
	return `{"instanceId":"` + instanceID + `","type":"` + typ + `","timestamp":"2026-12-04T12:00:00Z","data":` + data + `}`
}

func p4WSPath(id string) string   { return "/api/v1/instances/" + id + "/ws" }
func p4InstPath(id string) string { return "/api/v1/instances/" + id }

func p4InstanceBody(id, state string) string {
	return `{"id":"` + id + `","workflowName":"wf","state":"` + state + `"}`
}

// p4StateSequence serves GET /instances/{id} with states in order, then
// repeats the last one. Register it on the literal instance path.
func p4StateSequence(id string, states ...string) http.HandlerFunc {
	var mu sync.Mutex
	n := 0
	return func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		st := states[len(states)-1]
		if n < len(states) {
			st = states[n]
		}
		n++
		mu.Unlock()
		p4JSON(w, http.StatusOK, p4InstanceBody(id, st))
	}
}

func p4FindCommand(t *testing.T, path ...string) Command {
	t.Helper()
	for _, c := range CommandTable() {
		if slices.Equal(c.Path, path) {
			return c
		}
	}
	t.Fatalf("CommandTable() has no %q command", strings.Join(path, " "))
	return Command{}
}

// p4CloseWhen closes ch once cond holds (or after 10s, so a broken test ends).
func p4CloseWhen(ch chan struct{}, cond func() bool) {
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && !cond() {
			time.Sleep(5 * time.Millisecond)
		}
		close(ch)
	}()
}
