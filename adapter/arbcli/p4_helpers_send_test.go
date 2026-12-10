package arbcli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

// p4ErrRecorder records Errorf calls instead of failing the test.
type p4ErrRecorder struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (r *p4ErrRecorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *p4ErrRecorder) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.errs...)
}

// sendAfterClientGone runs p4Send in a fake server once the request context
// has ended (the client already left, as a watch does once its snapshot shows
// the run finished) and returns what the helper reported.
func sendAfterClientGone(t *testing.T) []string {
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
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		p4Send(rec, r.WithContext(ctx), c, p4Event("state_changed", `{"state":"completed"}`))
	}))
	defer srv.Close()
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	<-done
	_ = c.CloseNow()
	return rec.recorded()
}

// A frame the client no longer waits for is not a test failure: the client's
// own output is what the tests assert on. (This flaked
// TestInstanceWatch_AlreadyTerminalPrintsOneStateLine on a loaded machine.)
func TestP4Send_ClientAlreadyGoneIsNotAFailure(t *testing.T) {
	assert.Empty(t, sendAfterClientGone(t))
}
