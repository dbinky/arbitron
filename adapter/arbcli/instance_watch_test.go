package arbcli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandTable_InstanceWatchIsCLIOnly(t *testing.T) {
	cmd := p4FindCommand(t, "instance", "watch")
	assert.Equal(t, MarkerCLIOnly, cmd.Marker)
	assert.Empty(t, cmd.Tool, "watch is not tied to a parity row")
	require.NotNil(t, cmd.Run)
	flags := map[string]string{}
	for _, a := range cmd.Args {
		if a.Source == SourceFlag {
			flags[a.Flag] = a.Type
		}
	}
	assert.Equal(t, map[string]string{"subtree": "boolean", "timeout": "string"}, flags)
}

func TestInstanceWatch_CompletedRunPrintsEventsAndExits0(t *testing.T) {
	srv := newP4Server(t)
	frames := []string{p4Event("node.started", `{"nodeId":"n1"}`), p4Event("instance.completed", `{"outcome":"success"}`)}
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, frames...))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, strings.Join(frames, "\n")+"\n", res.Stdout, "each event is one unchanged compact NDJSON line")
	labels := srv.labels()
	assert.Equal(t, "GET /api/v1/health", labels[0], "handshake first")
	assert.Equal(t, 1, srv.count("GET /api/v1/health"), "snapshot reuses the composite handshake")
	wsAt, getAt := p4Index(labels, "WS "+p4WSPath(p4RootID)), p4Index(labels, "GET "+p4InstPath(p4RootID))
	require.GreaterOrEqual(t, wsAt, 0)
	require.Greater(t, getAt, wsAt, "the socket is opened before the snapshot is read")
}

func TestInstanceWatch_FailedOrCancelledRunExits7(t *testing.T) {
	for _, typ := range []string{"instance.failed", "instance.cancelled"} {
		t.Run(typ, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, p4Event(typ, `{}`)))
			srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

			require.Equal(t, ExitRunFailed, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, p4Event(typ, `{}`)+"\n", res.Stdout)
			assert.Equal(t, "RUN_FAILED", p4ErrorEnvelope(t, res.Stderr).Code)
		})
	}
}

func TestInstanceWatch_AlreadyTerminalPrintsOneStateLine(t *testing.T) {
	for _, tc := range []struct {
		state string
		code  int
	}{{"completed", ExitOK}, {"failed", ExitRunFailed}, {"cancelled", ExitRunFailed}} {
		t.Run(tc.state, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), p4ServeFramesThenClose(t, p4Event("state_changed", `{"state":"`+tc.state+`"}`)))
			srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, tc.state))

			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

			require.Equal(t, tc.code, res.Code, "stderr: %s", res.Stderr)
			lines := p4Lines(t, res.Stdout)
			require.Len(t, lines, 1, "an already-finished run reports exactly one line")
			assert.Equal(t, "arb.state", lines[0]["type"])
			assert.Equal(t, "2026-12-04T12:00:00Z", lines[0]["timestamp"])
			data := lines[0]["data"].(map[string]any)
			assert.Equal(t, tc.state, data["state"])
			assert.Equal(t, p4RootID, data["id"], "arb.state carries the GET /instances/{id} body")
		})
	}
}

func TestInstanceWatch_StateChangedTerminalFrameEndsTheWatch(t *testing.T) {
	for _, tc := range []struct {
		data string
		code int
	}{{`{"state":"cancelled"}`, ExitRunFailed}, {`"failed"`, ExitRunFailed}, {`{"state":"completed"}`, ExitOK}} {
		srv := newP4Server(t)
		srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, p4Event("state_changed", tc.data)))
		srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

		res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

		require.Equal(t, tc.code, res.Code, "data %s stderr: %s", tc.data, res.Stderr)
		assert.Equal(t, p4Event("state_changed", tc.data)+"\n", res.Stdout)
	}
}

func TestInstanceWatch_FramesArrivingDuringTheSnapshotAreNotLost(t *testing.T) {
	srv := newP4Server(t)
	sent := make(chan struct{})
	var once sync.Once
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		p4Send(t, r, c, p4Event("instance.completed", `{}`))
		once.Do(func() { close(sent) })
		p4Hold(r, c)
	})
	srv.handle("GET "+p4InstPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-sent:
		case <-time.After(5 * time.Second):
		}
		p4JSON(w, http.StatusOK, p4InstanceBody(p4RootID, "running"))
	})

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Event("instance.completed", `{}`)+"\n", res.Stdout, "a frame buffered while reading the snapshot is still processed")
}

func TestInstanceWatch_SubtreeChildTerminalNeverEndsTheWatch(t *testing.T) {
	srv := newP4Server(t)
	frames := []string{
		p4SubtreeEvent("node.started", p4ChildID, `{"nodeId":"c1"}`),
		p4SubtreeEvent("instance.completed", p4ChildID, `{}`),
		p4SubtreeEvent("instance.failed", p4ChildID, `{}`),
		p4SubtreeEvent("node.completed", p4RootID, `{"nodeId":"r1"}`),
		p4SubtreeEvent("instance.completed", p4RootID, `{}`),
	}
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("subtree") != "1" {
			t.Errorf("--subtree must request ?subtree=1, got %q", r.URL.RawQuery)
		}
		p4ServeFrames(t, frames...)(w, r)
	})
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, "--subtree")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, strings.Join(frames, "\n")+"\n", res.Stdout,
		"child events (with sourceInstanceId) are printed and only the root's own end finishes the watch")
}

func TestInstanceWatch_SubtreeInactiveRereadsTheRoot(t *testing.T) {
	srv := newP4Server(t)
	frames := []string{
		p4SubtreeEvent("instance.completed", p4ChildID, `{}`),
		p4SubtreeEvent("subtree.inactive", p4RootID, `{"rootInstanceId":"`+p4RootID+`","state":"completed"}`),
	}
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFramesThenClose(t, frames...))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running", "completed"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, "--subtree")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 3)
	assert.Equal(t, "subtree.inactive", lines[1]["type"])
	assert.Equal(t, "arb.state", lines[2]["type"], "the root was re-read instead of treating the close as a failure")
	assert.Equal(t, "completed", lines[2]["data"].(map[string]any)["state"])
	assert.Equal(t, 2, srv.count("GET "+p4InstPath(p4RootID)))
	assert.NotContains(t, res.Stdout, "arb.reconnecting")
}

func TestInstanceWatch_ReconciliationRecoversADroppedTerminalEvent(t *testing.T) {
	prev := watchReconcileInterval
	watchReconcileInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchReconcileInterval = prev })

	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running", "running", "failed"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitRunFailed, res.Code, "stderr: %s", res.Stderr)
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 1)
	assert.Equal(t, "arb.state", lines[0]["type"])
	assert.Equal(t, "failed", lines[0]["data"].(map[string]any)["state"])
	assert.GreaterOrEqual(t, srv.count("GET "+p4InstPath(p4RootID)), 3)
}

func TestInstanceWatch_ReconnectsThreeTimesThenExits6NamingTheServer(t *testing.T) {
	srv := newP4Server(t)
	var upgrades atomic.Int32
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
		if upgrades.Add(1) == 1 {
			if c := p4Accept(t, w, r); c != nil {
				_ = c.CloseNow() // abrupt drop of the live stream
			}
			return
		}
		p4JSON(w, http.StatusServiceUnavailable, `{"error":"restarting","code":"UNAVAILABLE"}`)
	})
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))
	sleeps := &p4Sleeps{}

	res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "instance", "watch", p4RootID)

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, sleeps.all())
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 3)
	for i, l := range lines {
		assert.Equal(t, "arb.reconnecting", l["type"])
		data := l["data"].(map[string]any)
		assert.EqualValues(t, i+1, data["attempt"])
		assert.EqualValues(t, 3, data["maxAttempts"])
		assert.EqualValues(t, []int{1000, 2000, 4000}[i], data["delayMs"])
	}
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "UNREACHABLE", env.Code)
	assert.Contains(t, env.Message, srv.URL, "the failure names the server it tried")
	assert.EqualValues(t, 4, upgrades.Load())
}

func TestInstanceWatch_RunFinishedDuringReconnectGapIsDetectedByRefetch(t *testing.T) {
	srv := newP4Server(t)
	var upgrades atomic.Int32
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		if upgrades.Add(1) == 1 {
			return // deferred CloseNow drops the first stream
		}
		p4Hold(r, c)
	})
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running", "completed"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 2)
	assert.Equal(t, "arb.reconnecting", lines[0]["type"])
	assert.Equal(t, "arb.state", lines[1]["type"])
	assert.Equal(t, "completed", lines[1]["data"].(map[string]any)["state"])
}

func TestInstanceWatch_UpgradeRefusalIsClassifiedNotRetried(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		exit   int
	}{
		{http.StatusNotFound, "NOT_FOUND", ExitNotFound},
		{http.StatusForbidden, "FORBIDDEN", ExitAuth},
		{http.StatusUnauthorized, "UNAUTHORIZED", ExitAuth},
	} {
		t.Run("initial "+tc.code, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
				p4JSON(w, tc.status, `{"error":"refused","code":"`+tc.code+`"}`)
			})
			srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			assert.Empty(t, res.Stdout)
			assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Zero(t, srv.count("GET "+p4InstPath(p4RootID)))
		})
	}

	t.Run("on reconnect", func(t *testing.T) {
		srv := newP4Server(t)
		var upgrades atomic.Int32
		srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
			if upgrades.Add(1) == 1 {
				if c := p4Accept(t, w, r); c != nil {
					_ = c.CloseNow()
				}
				return
			}
			p4JSON(w, http.StatusNotFound, `{"error":"instance not found","code":"NOT_FOUND"}`)
		})
		srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))
		sleeps := &p4Sleeps{}

		res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "instance", "watch", p4RootID)

		require.Equal(t, ExitNotFound, res.Code, "stderr: %s", res.Stderr)
		assert.Equal(t, []time.Duration{time.Second}, sleeps.all(), "a 404 upgrade is not retried")
		assert.Len(t, p4Lines(t, res.Stdout), 1)
		assert.EqualValues(t, 2, upgrades.Load())
	})
}

func TestInstanceWatch_TimeoutExits8(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

	start := time.Now()
	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, "--timeout", "150ms")

	require.Equal(t, ExitTimeout, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "TIMEOUT", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestInstanceWatch_TimeoutAlsoBoundsReconnectDelays(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, r *http.Request) {
		if c := p4Accept(t, w, r); c != nil {
			_ = c.CloseNow()
		}
	})
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

	res := p4Run(t, srv.URL, p4Opts{Sleep: p4BlockingSleep}, "instance", "watch", p4RootID, "--timeout", "200ms")

	require.Equal(t, ExitTimeout, res.Code, "the deadline ends a reconnect delay with 8, not 6; stderr: %s", res.Stderr)
	assert.Len(t, p4Lines(t, res.Stdout), 1, "one arb.reconnecting line before the deadline")
}

func TestInstanceWatch_InvalidTimeoutIsUsageWithoutNetwork(t *testing.T) {
	for _, arg := range []string{"--timeout=0s", "--timeout=-3s", "--timeout=soon", "--timeout="} {
		t.Run(arg, func(t *testing.T) {
			srv := newP4Server(t)
			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, arg)

			require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, "USAGE", p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Empty(t, srv.requests(), "invalid timeout is rejected before even the health handshake")
		})
	}
}

func TestInstanceWatch_InterruptExits130(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, p4Event("node.started", `{}`)))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return strings.Contains(stdout.String(), "node.started") })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout}, "instance", "watch", p4RootID)

	require.Equal(t, ExitInterrupted, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "INTERRUPTED", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Equal(t, p4Event("node.started", `{}`)+"\n", res.Stdout)
}

func TestInstanceWatch_ServerDownAtStartExits6(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()

	res := p4Run(t, base, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "UNREACHABLE", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Contains(t, res.Stderr, strings.TrimPrefix(base, "http://"), "the error names the server it tried")
}

func TestInstanceWatch_NormalCloseRereadsTheRoot(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFramesThenClose(t))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running", "completed"))

	res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 1)
	assert.Equal(t, lineTypeState, lines[0]["type"])
	assert.Equal(t, "completed", lines[0]["data"].(map[string]any)["state"])
	assert.Equal(t, 2, srv.count("GET "+p4InstPath(p4RootID)))
	assert.NotContains(t, res.Stdout, lineTypeReconnecting)
}

func TestInstanceWatch_TimeoutBoundsSetupAndSnapshot(t *testing.T) {
	for _, stage := range []string{"health", "socket", "snapshot"} {
		t.Run(stage, func(t *testing.T) {
			var reached atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atStage := (stage == "health" && r.URL.Path == "/api/v1/health") ||
					(stage == "socket" && r.URL.Path == p4WSPath(p4RootID)) ||
					(stage == "snapshot" && r.URL.Path == p4InstPath(p4RootID))
				if atStage {
					reached.Store(true)
					<-r.Context().Done()
					return
				}
				switch r.URL.Path {
				case "/api/v1/health":
					p4JSON(w, http.StatusOK, `{"status":"ok","apiVersion":1}`)
				case p4WSPath(p4RootID):
					p4ServeFrames(t)(w, r)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			t.Cleanup(srv.Close)

			res := p4Run(t, srv.URL, p4Opts{}, "instance", "watch", p4RootID, "--timeout=250ms")

			require.True(t, reached.Load(), "the timed-out production operation must have started")
			require.Equal(t, ExitTimeout, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, CodeTimeout, p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Empty(t, res.Stdout)
		})
	}
}

func TestInstanceWatch_UsesTheEnvironmentTokenWithoutEchoingIt(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, p4Event("instance.completed", `{}`)))
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, "running"))

	res := p4Run(t, srv.URL, p4Opts{Env: map[string]string{"ARB_TOKEN": p4Token}}, "instance", "watch", p4RootID)

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	for _, r := range srv.requests() {
		if r.Upgrade {
			assert.Equal(t, "Bearer "+p4Token, r.Auth, "the websocket upgrade carries ARB_TOKEN like HTTP does")
		}
	}
	assert.NotContains(t, res.Stdout+res.Stderr, p4Token)
}
