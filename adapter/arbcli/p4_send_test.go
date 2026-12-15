package arbcli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

// p4ErrRecorder captures Errorf so a helper's verdict can be asserted without
// failing the enclosing test.
type p4ErrRecorder struct {
	testing.TB
	errs []string
}

func (r *p4ErrRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

// p4SendVerdict runs p4Send inside a real WebSocket handler and returns what it
// reported. cancelFirst cancels the request context before the write, which is
// what happens when the CLI under test has already exited.
func p4SendVerdict(t *testing.T, cancelFirst bool) []string {
	t.Helper()
	rec := &p4ErrRecorder{TB: t}
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer c.CloseNow()
		if cancelFirst {
			ctx, cancel := context.WithCancel(r.Context())
			cancel()
			r = r.WithContext(ctx)
		}
		p4Send(rec, r, c, `{"type":"x"}`)
	}))
	defer srv.Close()
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer c.CloseNow()
	<-done
	return rec.errs
}

// HAPPY: a write to a connected peer reports nothing.
func TestP4Send_ConnectedPeerReportsNothing(t *testing.T) {
	assert.Empty(t, p4SendVerdict(t, false))
}

// EDGE: the client already exited (request context canceled). Losing that race
// is not a test failure: the test asserts on what the CLI printed.
func TestP4Send_PeerAlreadyGoneIsNotAFailure(t *testing.T) {
	assert.Empty(t, p4SendVerdict(t, true), "a write the exited client can no longer receive must not fail the test")
}
