package arbcli

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A failed post-reconnect snapshot must not discard a healthy stream or disable
// reconciliation. Reverting the transient-read guard loses the root outcome.
func TestInstanceWatch_PostReconnectSnapshotFailure(t *testing.T) {
	previous := watchReconcileInterval
	watchReconcileInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchReconcileInterval = previous })

	for _, tc := range []struct {
		name, body, state, code string
		status, exit            int
		live, persistent        bool
	}{
		{name: "reconcile completed", status: 503, state: "completed", exit: 0},
		{name: "reconcile failed", status: 503, state: "failed", exit: 7, code: "RUN_FAILED"},
		{name: "reconcile cancelled", status: 503, state: "cancelled", exit: 7, code: "RUN_FAILED"},
		{name: "buffered completion", status: 503, state: "completed", live: true, exit: 0},
		{name: "persistent outage times out", status: 503, persistent: true, exit: 8, code: "TIMEOUT"},
		{name: "unauthorized", status: 401, exit: 4, code: "UNAUTHORIZED"},
		{name: "forbidden", status: 403, exit: 4, code: "FORBIDDEN"},
		{name: "not found", status: 404, exit: 3, code: "NOT_FOUND"},
		{name: "null snapshot", status: 200, body: `null`, exit: 1, code: "INTERNAL"},
		{name: "empty snapshot", status: 200, body: `{}`, exit: 1, code: "INTERNAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newP4Server(t)
			var upgrades, recoveredReads atomic.Int32
			initialSnapshot, recoverySnapshot := make(chan struct{}), make(chan struct{})
			var initialOnce sync.Once
			srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
				attempt := upgrades.Add(1)
				c := p4Accept(t, w, r)
				if c == nil {
					return
				}
				defer c.CloseNow()
				if attempt == 1 {
					select {
					case <-initialSnapshot:
					case <-r.Context().Done():
					}
					return // Lose the terminal event while the socket is down.
				}
				if tc.live {
					select {
					case <-recoverySnapshot:
						p4Send(t, r, c, p4Event("instance.completed", `{}`))
					case <-r.Context().Done():
						return
					}
				}
				p4Hold(r, c)
			})
			srv.handle("GET "+p4InstPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
				if upgrades.Load() < 2 {
					p4JSON(w, 200, p4InstanceBody(p4RootID, "running"))
					initialOnce.Do(func() { close(initialSnapshot) })
					return
				}
				n := recoveredReads.Add(1)
				if n == 1 || tc.persistent {
					body := tc.body
					if body == "" {
						body = `{"error":"snapshot unavailable"}`
					}
					p4JSON(w, tc.status, body)
					if n == 1 {
						close(recoverySnapshot)
					}
					return
				}
				state := tc.state
				if tc.live {
					state = "running" // Only the live frame can supply the outcome.
				}
				p4JSON(w, 200, p4InstanceBody(p4RootID, state))
			})

			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, "--timeout=500ms")

			require.EqualValues(t, 2, upgrades.Load(), "must exercise a recovered socket")
			require.GreaterOrEqual(t, recoveredReads.Load(), int32(1))
			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			if tc.code != "" {
				assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
			} else {
				assert.Empty(t, res.Stderr)
			}
			lines := p4Lines(t, res.Stdout)
			require.NotEmpty(t, lines)
			assert.Equal(t, "arb.reconnecting", lines[0]["type"])
			if tc.state != "" {
				if tc.live {
					assert.Equal(t, "instance.completed", lines[len(lines)-1]["type"])
				} else {
					assert.Equal(t, "arb.state", lines[len(lines)-1]["type"])
					assert.Equal(t, tc.state, lines[len(lines)-1]["data"].(map[string]any)["state"])
				}
			} else if !tc.persistent {
				assert.EqualValues(t, 1, recoveredReads.Load(), "permanent errors are not retried")
				assert.Len(t, lines, 1)
			}
		})
	}
}
