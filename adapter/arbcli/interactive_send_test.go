package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

const (
	p4TurnID       = "turn-1"
	p4MessagesPath = "/api/v1/instances/" + p4RootID + "/interact/messages"
	p4Receipt      = `{"accepted":true,"instanceId":"` + p4RootID + `","turnId":"` + p4TurnID + `"}`
)

func p4TurnPath(turnID string) string {
	return "/api/v1/instances/" + p4RootID + "/interact/turns/" + turnID
}

func p4Turn(status, extra string) string {
	return `{"turnId":"` + p4TurnID + `","instanceId":"` + p4RootID + `","nodeId":"talk","status":"` + status +
		`","sessionCompleted":false,"createdAt":"2026-12-04T12:00:00Z"` + extra + `}`
}

var (
	p4Pending   = p4Turn("pending", "")
	p4Completed = p4Turn("completed", `,"reply":"Hello back","completedAt":"2026-12-04T12:00:05Z"`)
)

func p4Failed(code string, status int) string {
	b, _ := json.Marshal(map[string]any{"code": code, "message": "the turn failed: " + code, "status": status})
	return p4Turn("failed", `,"error":`+string(b)+`,"completedAt":"2026-12-04T12:00:05Z"`)
}

func p4Compact(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, json.Compact(&b, []byte(s)))
	return b.String()
}

// p4Sequence answers successive requests with bodies in order, repeating the last.
func p4Sequence(bodies ...string) http.HandlerFunc {
	var n atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		if i >= len(bodies) {
			i = len(bodies) - 1
		}
		p4JSON(w, http.StatusOK, bodies[i])
	}
}

// p4AcceptMessage asserts the POST body is {"content": want} and answers status/body.
func p4AcceptMessage(t *testing.T, want string, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Content != want {
			t.Errorf("POST body content = %q (err %v), want %q", req.Content, err, want)
		}
		p4JSON(w, status, body)
	}
}

// newP4InteractiveServer wires the routes a waiting send uses. Reads of any
// other turn and of history fail the test: the result must come from the
// receipt's turnId only.
func newP4InteractiveServer(t *testing.T, ws, turns http.HandlerFunc, states ...string) *p4Server {
	t.Helper()
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), ws)
	srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", http.StatusAccepted, p4Receipt))
	srv.handle("GET "+p4TurnPath(p4TurnID), turns)
	srv.handle("GET /api/v1/instances/{id}/interact/turns/{turnId}", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("read of an unrelated turn: %s", r.URL.Path)
		p4JSON(w, http.StatusOK, strings.ReplaceAll(p4Completed, "Hello back", "WRONG TURN"))
	})
	srv.handle("GET /api/v1/instances/{id}/interact/history", func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("the result must be read by turnId, never from history")
		p4JSON(w, http.StatusOK, `{}`)
	})
	if len(states) == 0 {
		states = []string{"waiting"}
	}
	srv.handle("GET "+p4InstPath(p4RootID), p4StateSequence(p4RootID, states...))
	return srv
}

func p4WithPoll(t *testing.T, d time.Duration) {
	t.Helper()
	prev := turnPollInterval
	turnPollInterval = d
	t.Cleanup(func() { turnPollInterval = prev })
}

func p4AssertNoCancellation(t *testing.T, srv *p4Server) {
	t.Helper()
	for _, l := range srv.labels() {
		for _, forbidden := range []string{"/cancel", "/interact/end", "/interactive/abandon"} {
			assert.NotContains(t, l, forbidden, "arb never cancels the accepted turn")
		}
	}
	assert.Equal(t, 1, srv.count("POST "+p4MessagesPath), "the message is posted exactly once")
}

func TestCommandTable_InteractiveSendIsCompositeTiedToRow(t *testing.T) {
	cmd := p4FindCommand(t, "interactive", "send")
	assert.Equal(t, "interactive_send_message", cmd.Tool)
	assert.Equal(t, MarkerComposite, cmd.Marker)
	require.NotNil(t, cmd.Run)
	row, ok := apiparity.Lookup("interactive_send_message")
	require.True(t, ok)
	roles := map[string]bool{}
	for _, b := range row.REST {
		roles[b.Role] = true
	}
	assert.True(t, roles["accept"] && roles["result"], "the row supplies both the acceptance and the result-read bindings")
	names := map[string]Dest{}
	for _, a := range cmd.Args {
		names[a.Name] = a.Dest
	}
	assert.Equal(t, map[string]Dest{"instanceId": DestPath, "content": DestBody, "noWait": DestNone, "timeout": DestNone}, names)
}

func TestInteractiveSend_PrintsTheCompletedTurnAndExits0(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t,
		p4ServeFrames(t, p4Event("interactive.message", `{"role":"assistant","content":"Hello back","turnId":"`+p4TurnID+`"}`)),
		p4Sequence(p4Pending, p4Completed))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout, "stdout is exactly the canonical stored turn result")
	labels := srv.labels()
	wsAt, postAt := p4Index(labels, "WS "+p4WSPath(p4RootID)), p4Index(labels, "POST "+p4MessagesPath)
	require.GreaterOrEqual(t, wsAt, 0)
	require.Greater(t, postAt, wsAt, "the socket is opened before posting")
	assert.Equal(t, 2, srv.count("GET "+p4TurnPath(p4TurnID)), "read immediately, then once on the assistant event")
	p4AssertNoCancellation(t, srv)
}

func TestInteractiveSend_ReplyBeforeSubscriptionIsRecoveredFromTheTurn(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Completed))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "no event ever arrives, the immediate read finds it; stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout)
}

func TestInteractiveSend_SessionEndedResultIsPrinted(t *testing.T) {
	p4WithPoll(t, time.Hour)
	ended := p4Turn("completed", `,"sessionCompleted":true,"output":{"summary":"done"},"completedAt":"2026-12-04T12:00:05Z"`)
	ended = strings.Replace(ended, `"sessionCompleted":false,`, ``, 1)
	srv := newP4InteractiveServer(t,
		p4ServeFrames(t, p4Event("interactive.ended", `{"nodeId":"talk"}`)),
		p4Sequence(p4Pending, ended))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Stdout), &got))
	assert.Equal(t, true, got["sessionCompleted"])
	assert.Equal(t, map[string]any{"summary": "done"}, got["output"], "interactive.ended without a message still yields the stored completion")
}

func TestInteractiveSend_IgnoresTokensAndUnrelatedTurns(t *testing.T) {
	p4WithPoll(t, time.Hour)
	var frames []string
	for i := 0; i < 20; i++ {
		frames = append(frames, p4Event("interactive.token", `{"token":"t"}`))
	}
	frames = append(frames,
		p4Event("interactive.message", `{"role":"assistant","content":"someone else","turnId":"turn-OTHER"}`),
		p4Event("interactive.error", `{"message":"x","code":"UPSTREAM_ERROR","turnId":"turn-OTHER"}`),
		p4Event("interactive.message", `{"role":"assistant","content":"Hello back","turnId":"`+p4TurnID+`"}`),
	)
	srv := newP4InteractiveServer(t, p4ServeFrames(t, frames...), p4Sequence(p4Pending, p4Completed))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout)
	assert.Equal(t, 2, srv.count("GET "+p4TurnPath(p4TurnID)), "token and other-turn frames never trigger a read")
}

func TestInteractiveSend_ResultSurvivesNodeAdvanceGroupSessionsAndOtherTurns(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t, p4ServeFrames(t,
		p4Event("node.completed", `{"nodeId":"talk"}`),
		p4Event("node.started", `{"nodeId":"next-talk"}`),
		p4Event("interactive.history", `{"nodeId":"fan","messages":[],"sessionKind":"group_resolution","groupRunId":"g-1"}`),
		p4Event("interactive.message", `{"role":"assistant","content":"second-turn-reply","turnId":"turn-2"}`),
	), p4Sequence(p4Pending, p4Completed))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Contains(t, res.Stdout, `"reply":"Hello back"`)
	assert.NotContains(t, res.Stdout, "second-turn-reply")
}

func TestInteractiveSend_RecordedFailureExitsByStatus(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		exit   int
	}{
		{"UPSTREAM_ERROR", 502, ExitUnavailable},
		{"TURN_INTERRUPTED", 503, ExitUnavailable},
		{"INTERNAL_ERROR", 500, ExitUnavailable},
		{"NOT_INTERACTIVE_WAIT", 409, ExitRejected},
		{"FORBIDDEN", 403, ExitAuth},
		{"UPSTREAM_ERROR", 0, ExitUnavailable},
	} {
		t.Run(tc.code, func(t *testing.T) {
			p4WithPoll(t, time.Hour)
			srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Failed(tc.code, tc.status)))

			res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			assert.Empty(t, res.Stdout)
			assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
		})
	}
}

func TestInteractiveSend_InteractiveErrorWakesTheRecordedFailure(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t,
		p4ServeFrames(t, p4Event("interactive.error", `{"message":"An error occurred processing your request","code":"UPSTREAM_ERROR","turnId":"`+p4TurnID+`"}`)),
		p4Sequence(p4Pending, p4Failed("UPSTREAM_ERROR", 502)))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "UPSTREAM_ERROR", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Equal(t, 2, srv.count("GET "+p4TurnPath(p4TurnID)))
}

func TestInteractiveSend_MissedErrorEventIsRecoveredByPolling(t *testing.T) {
	p4WithPoll(t, 10*time.Millisecond)
	srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Pending, p4Pending, p4Failed("UPSTREAM_ERROR", 502)))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "UPSTREAM_ERROR", p4ErrorEnvelope(t, res.Stderr).Code)
}

func TestInteractiveSend_RunFailedBeforeTheResultExits7(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t,
		p4ServeFrames(t, p4Event("instance.failed", `{"error":"boom"}`)),
		p4Sequence(p4Pending), "failed")

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitRunFailed, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "RUN_FAILED", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Empty(t, res.Stdout)
	assert.Equal(t, 3, srv.count("GET "+p4TurnPath(p4TurnID)), "the exact turn is re-read before the run end is interpreted")
}

func TestInteractiveSend_CompletedResultWinsOverALaterRunFailure(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t,
		p4ServeFrames(t, p4Event("instance.cancelled", `{}`)),
		p4Sequence(p4Pending, p4Pending, p4Completed), "cancelled")

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout)
}

func TestInteractiveSend_RefusalsMapToExitCodes(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		exit   int
	}{
		{http.StatusNotFound, "NOT_FOUND", ExitNotFound},
		{http.StatusForbidden, "FORBIDDEN", ExitAuth},
		{http.StatusConflict, "CONFLICT", ExitRejected},
		{http.StatusConflict, "NOT_INTERACTIVE_WAIT", ExitRejected},
	} {
		t.Run(tc.code, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t))
			srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", tc.status, `{"error":"refused","code":"`+tc.code+`"}`))

			res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Equal(t, 1, srv.count("POST "+p4MessagesPath))
			assert.Zero(t, srv.count("GET "+p4TurnPath(p4TurnID)))
		})
	}
}

func TestInteractiveSend_UnknownInstanceIsRefusedAtUpgradeBeforePosting(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
		p4JSON(w, http.StatusNotFound, `{"error":"instance not found","code":"NOT_FOUND"}`)
	})
	srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", http.StatusAccepted, p4Receipt))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitNotFound, res.Code, "stderr: %s", res.Stderr)
	assert.Zero(t, srv.count("POST "+p4MessagesPath))
}

func TestInteractiveSend_NoWaitPostsOnceWithoutASocket(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("--no-wait must not open a websocket")
		w.WriteHeader(http.StatusTeapot)
	})
	srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", http.StatusAccepted, p4Receipt))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer", "--no-wait")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Receipt)+"\n", res.Stdout, "the 202 receipt is printed as-is")
	assert.Equal(t, 1, srv.count("POST "+p4MessagesPath))
	assert.Zero(t, srv.count("WS "+p4WSPath(p4RootID)))
	assert.Zero(t, srv.count("GET "+p4TurnPath(p4TurnID)))
}

func TestInteractiveSend_NoWaitRefusalExits5(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", http.StatusConflict, `{"error":"A turn is already in progress","code":"CONFLICT"}`))

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer", "--no-wait")

	require.Equal(t, ExitRejected, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "CONFLICT", p4ErrorEnvelope(t, res.Stderr).Code)
}

func TestInteractiveSend_TimeoutExits8WithoutCancellingTheTurn(t *testing.T) {
	p4WithPoll(t, 10*time.Millisecond)
	srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Pending))

	start := time.Now()
	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer", "--timeout", "150ms")

	require.Equal(t, ExitTimeout, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "TIMEOUT", p4ErrorEnvelope(t, res.Stderr).Code)
	assert.Less(t, time.Since(start), 5*time.Second)
	p4AssertNoCancellation(t, srv)
}

func TestInteractiveSend_InterruptExits130WithoutCancellingTheTurn(t *testing.T) {
	p4WithPoll(t, time.Hour)
	srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Pending))
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return srv.count("GET "+p4TurnPath(p4TurnID)) >= 1 })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitInterrupted, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, "INTERRUPTED", p4ErrorEnvelope(t, res.Stderr).Code)
	p4AssertNoCancellation(t, srv)
}

func TestInteractiveSend_InvalidInputIsUsageWithoutMutation(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.txt")
	for name, args := range map[string][]string{
		"no message":         {"interactive", "send", p4RootID},
		"no id":              {"interactive", "send"},
		"message and --file": {"interactive", "send", p4RootID, "my answer", "--file", missing},
		"blank message":      {"interactive", "send", p4RootID, "   "},
		"zero timeout":       {"interactive", "send", p4RootID, "my answer", "--timeout=0s"},
		"bogus timeout":      {"interactive", "send", p4RootID, "my answer", "--timeout=later"},
		"unreadable file":    {"interactive", "send", p4RootID, "--file", missing},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "", http.StatusAccepted, p4Receipt))

			res := p4Run(t, srv.URL, p4Opts{}, args...)

			require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
			assert.Zero(t, srv.count("POST "+p4MessagesPath), "no mutation on a usage error")
			assert.Zero(t, srv.count("WS "+p4WSPath(p4RootID)))
		})
	}
}

func TestInteractiveSend_ContentFromFileAndStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "msg.txt")
	require.NoError(t, os.WriteFile(path, []byte("from a file\n"), 0o600))
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"file", "", []string{"interactive", "send", p4RootID, "--file", path, "--no-wait"}, "from a file\n"},
		{"stdin", "from stdin", []string{"interactive", "send", p4RootID, "--file", "-", "--no-wait"}, "from stdin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, tc.want, http.StatusAccepted, p4Receipt))

			res := p4Run(t, srv.URL, p4Opts{Stdin: tc.stdin}, tc.args...)

			require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, 1, srv.count("POST "+p4MessagesPath))
		})
	}
}

func TestInteractiveSend_DropReconnectsAndRereadsTheSameTurnWithoutReposting(t *testing.T) {
	p4WithPoll(t, time.Hour)
	var upgrades atomic.Int32
	ws := func(w http.ResponseWriter, r *http.Request) {
		// Count before accepting: once the upgrade is answered the client can
		// read the completed turn and exit before this handler runs again.
		n := upgrades.Add(1)
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		if n == 1 {
			return // the first live stream drops
		}
		p4Hold(r, c)
	}
	srv := newP4InteractiveServer(t, ws, p4Sequence(p4Pending, p4Pending, p4Completed))
	sleeps := &p4Sleeps{}

	res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout, "stdout stays one JSON value; reconnect lines go to stderr")
	assert.Equal(t, 1, strings.Count(res.Stderr, `"type":"arb.reconnecting"`))
	assert.Equal(t, []time.Duration{time.Second}, sleeps.all())
	assert.EqualValues(t, 2, upgrades.Load())
	p4AssertNoCancellation(t, srv)
}

func TestInteractiveSend_ReconnectExhaustionExits6(t *testing.T) {
	p4WithPoll(t, time.Hour)
	var upgrades atomic.Int32
	ws := func(w http.ResponseWriter, r *http.Request) {
		if upgrades.Add(1) == 1 {
			if c := p4Accept(t, w, r); c != nil {
				_ = c.CloseNow()
			}
			return
		}
		p4JSON(w, http.StatusServiceUnavailable, `{"error":"restarting","code":"UNAVAILABLE"}`)
	}
	srv := newP4InteractiveServer(t, ws, p4Sequence(p4Pending))
	sleeps := &p4Sleeps{}

	res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Empty(t, res.Stdout)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, sleeps.all())
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "UNREACHABLE", env.Code)
	assert.Contains(t, env.Message, srv.URL)
	p4AssertNoCancellation(t, srv)
}

// A blocked reconnect must not prevent REST from delivering the accepted
// turn's outcome, detecting a run end, or honouring the caller's stop signal.
func TestInteractiveSend_PollsDuringReconnectBackoff(t *testing.T) {
	for _, tc := range []struct {
		name, turn, state, code string
		exit                    int
		interrupt               bool
	}{
		{"completed", p4Completed, "waiting", "", ExitOK, false},
		{"failed", p4Failed("TURN_INTERRUPTED", 503), "waiting", "TURN_INTERRUPTED", ExitUnavailable, false},
		{"run cancelled", p4Pending, "cancelled", "RUN_FAILED", ExitRunFailed, false},
		{"timeout", p4Pending, "waiting", "TIMEOUT", ExitTimeout, false},
		{"interrupt", p4Pending, "waiting", "INTERRUPTED", ExitInterrupted, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p4WithPoll(t, 10*time.Millisecond)
			var reconnecting, joined atomic.Bool
			interrupt := make(chan struct{})
			ws := func(w http.ResponseWriter, r *http.Request) {
				if c := p4Accept(t, w, r); c != nil {
					_ = c.CloseNow()
				}
			}
			turns := func(w http.ResponseWriter, _ *http.Request) {
				body := p4Pending
				if reconnecting.Load() {
					body = tc.turn
				}
				p4JSON(w, 200, body)
			}
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), ws)
			srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", 202, p4Receipt))
			srv.handle("GET "+p4TurnPath(p4TurnID), turns)
			srv.handle("GET "+p4InstPath(p4RootID), func(w http.ResponseWriter, _ *http.Request) {
				state := "waiting"
				if reconnecting.Load() {
					state = tc.state
				}
				p4JSON(w, 200, p4InstanceBody(p4RootID, state))
			})
			sleep := func(ctx context.Context, _ time.Duration) error {
				reconnecting.Store(true)
				if tc.interrupt {
					close(interrupt)
				}
				<-ctx.Done()
				joined.Store(true)
				return ctx.Err()
			}

			res := p4Run(t, srv.URL, p4Opts{Sleep: sleep, Interrupt: interrupt},
				"interactive", "send", p4RootID, "my answer", "--timeout", "500ms")

			require.Equal(t, tc.exit, res.Code, "stderr: %s", res.Stderr)
			if tc.exit == ExitOK {
				assert.Equal(t, p4Compact(t, p4Completed)+"\n", res.Stdout)
			} else {
				assert.Empty(t, res.Stdout)
				assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
			}
			assert.True(t, joined.Load(), "the reconnect worker must finish before the command returns")
			assert.Equal(t, 1, srv.count("WS "+p4WSPath(p4RootID)), "the backoff never completed")
			p4AssertNoCancellation(t, srv)
		})
	}
}

func TestInteractiveSend_PostTransportFailureIsNeverReposted(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t))
	srv.handle("POST "+p4MessagesPath, func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hj.Hijack()
		require.NoError(t, err)
		_ = conn.Close() // the connection dies after the request was sent
	})

	res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, 1, srv.count("POST "+p4MessagesPath), "acceptance may have happened: never repost")
	assert.Zero(t, srv.count("GET "+p4TurnPath(p4TurnID)))
}
