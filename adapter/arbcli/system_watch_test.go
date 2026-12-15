package arbcli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p4SystemPath = "/api/v1/ws"

func TestCommandTable_SystemWatchIsCLIOnly(t *testing.T) {
	cmd := p4FindCommand(t, "system", "watch")
	assert.Equal(t, MarkerCLIOnly, cmd.Marker)
	assert.Empty(t, cmd.Tool)
	assert.Empty(t, cmd.Args, "system watch takes no arguments or flags")
	require.NotNil(t, cmd.Run)
}

func TestSystemWatch_PrintsEveryFrameUnchangedUntilInterrupt(t *testing.T) {
	srv := newP4Server(t)
	frames := []string{
		p4SystemEvent("11111111-0000-4000-8000-000000000001", "node.started", `{"nodeId":"a"}`),
		p4SystemEvent("22222222-0000-4000-8000-000000000002", "instance.failed", `{"error":"x"}`),
		p4SystemEvent("11111111-0000-4000-8000-000000000001", "instance.completed", `{}`),
	}
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("system watch adds no query, got %q", r.URL.RawQuery)
		}
		p4ServeFrames(t, frames...)(w, r)
	})
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return len(p4RawLines(stdout.String())) == len(frames) })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout}, "system", "watch")

	require.Equal(t, ExitOK, res.Code, "an interrupt is system watch's normal end; stderr: %s", res.Stderr)
	assert.Equal(t, strings.Join(frames, "\n")+"\n", res.Stdout,
		"every frame the server admitted is printed unchanged; the CLI does not filter by instance")
	assert.NotContains(t, res.Stderr, `"error"`)
	assert.Equal(t, []string{"GET /api/v1/health", "WS " + p4SystemPath}, srv.labels(), "one real handshake before the system stream")
}

func TestSystemWatch_ReconnectsThreeTimesThenExits6NamingTheServer(t *testing.T) {
	srv := newP4Server(t)
	var upgrades atomic.Int32
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		if upgrades.Add(1) == 1 {
			if c := p4Accept(t, w, r); c != nil {
				_ = c.CloseNow()
			}
			return
		}
		p4JSON(w, http.StatusBadGateway, `{"error":"upstream down","code":"UNAVAILABLE"}`)
	})
	sleeps := &p4Sleeps{}

	res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "system", "watch")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, sleeps.all())
	lines := p4Lines(t, res.Stdout)
	require.Len(t, lines, 3)
	for i, l := range lines {
		assert.Equal(t, "arb.reconnecting", l["type"])
		assert.EqualValues(t, i+1, l["data"].(map[string]any)["attempt"])
	}
	env := p4ErrorEnvelope(t, res.Stderr)
	assert.Equal(t, "UNREACHABLE", env.Code)
	assert.Contains(t, env.Message, srv.URL)
	assert.EqualValues(t, 4, upgrades.Load())
}

func TestSystemWatch_ReconnectResumesStreaming(t *testing.T) {
	srv := newP4Server(t)
	first := p4SystemEvent("11111111-0000-4000-8000-000000000001", "node.started", `{}`)
	second := p4SystemEvent("11111111-0000-4000-8000-000000000001", "node.completed", `{}`)
	var upgrades atomic.Int32
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		if upgrades.Add(1) == 1 {
			p4Send(t, r, c, first)
			return
		}
		p4Send(t, r, c, second)
		p4Hold(r, c)
	})
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return strings.Contains(stdout.String(), "node.completed") })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout}, "system", "watch")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	raw := p4RawLines(res.Stdout)
	require.Len(t, raw, 3)
	assert.Equal(t, first, raw[0])
	assert.Contains(t, raw[1], `"type":"arb.reconnecting"`)
	assert.Equal(t, second, raw[2])
}

func TestSystemWatch_NormalServerCloseIsReconnected(t *testing.T) {
	srv := newP4Server(t)
	var upgrades atomic.Int32
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		if upgrades.Add(1) == 1 {
			p4ServeFramesThenClose(t)(w, r)
			return
		}
		p4ServeFrames(t, p4SystemEvent("33333333-0000-4000-8000-000000000003", "node.started", `{}`))(w, r)
	})
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return strings.Contains(stdout.String(), "node.started") })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout}, "system", "watch")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Equal(t, 1, strings.Count(res.Stdout, `"type":"arb.reconnecting"`))
	assert.EqualValues(t, 2, upgrades.Load())
}

func TestSystemWatch_UpgradeRefusalIsClassifiedNotRetried(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{{http.StatusUnauthorized, "UNAUTHORIZED"}, {http.StatusForbidden, "FORBIDDEN"}, {http.StatusNotFound, "NOT_FOUND"}} {
		t.Run(tc.code, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, _ *http.Request) {
				p4JSON(w, tc.status, `{"error":"authentication required","code":"`+tc.code+`"}`)
			})
			sleeps := &p4Sleeps{}
			res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "system", "watch")

			require.Equal(t, ExitForStatus(tc.status), res.Code, "stderr: %s", res.Stderr)
			assert.Empty(t, res.Stdout, "no reconnect attempts for a refused upgrade")
			assert.Empty(t, sleeps.all())
			assert.Equal(t, 1, srv.count("WS "+p4SystemPath))
			assert.Equal(t, tc.code, p4ErrorEnvelope(t, res.Stderr).Code)
		})
	}

	t.Run("on reconnect", func(t *testing.T) {
		srv := newP4Server(t)
		var upgrades atomic.Int32
		srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
			if upgrades.Add(1) == 1 {
				if c := p4Accept(t, w, r); c != nil {
					_ = c.CloseNow()
				}
				return
			}
			p4JSON(w, http.StatusUnauthorized, `{"error":"authentication required","code":"UNAUTHORIZED"}`)
		})
		sleeps := &p4Sleeps{}

		res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "system", "watch")

		require.Equal(t, ExitAuth, res.Code, "stderr: %s", res.Stderr)
		assert.Equal(t, []time.Duration{time.Second}, sleeps.all())
		assert.EqualValues(t, 2, upgrades.Load())
	})
}

func TestSystemWatch_InterruptDuringReconnectDelayExits0(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		if c := p4Accept(t, w, r); c != nil {
			_ = c.CloseNow()
		}
	})
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return strings.Contains(stdout.String(), "arb.reconnecting") })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout, Sleep: p4BlockingSleep}, "system", "watch")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	assert.Len(t, p4Lines(t, res.Stdout), 1)
}

func TestSystemWatch_RejectsArguments(t *testing.T) {
	for _, extra := range []string{"extra", "--timeout=1s"} {
		t.Run(extra, func(t *testing.T) {
			srv := newP4Server(t)
			res := p4Run(t, srv.URL, p4Opts{}, "system", "watch", extra)
			require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
			assert.Empty(t, srv.requests(), "local usage errors send no request, including health")
		})
	}
}

func TestSystemWatch_ServerDownAtStartExits6(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()

	res := p4Run(t, base, p4Opts{}, "system", "watch")

	require.Equal(t, ExitUnavailable, res.Code, "stderr: %s", res.Stderr)
	assert.Contains(t, res.Stderr, strings.TrimPrefix(base, "http://"))
}

func TestSystemWatch_UsesTheEnvironmentTokenWithoutEchoingIt(t *testing.T) {
	srv := newP4Server(t)
	srv.handle("GET "+p4SystemPath, p4ServeFrames(t, p4SystemEvent("44444444-0000-4000-8000-000000000004", "node.started", `{}`)))
	stdout := &p4SyncBuffer{}
	interrupt := make(chan struct{})
	p4CloseWhen(interrupt, func() bool { return strings.Contains(stdout.String(), "node.started") })

	res := p4Run(t, srv.URL, p4Opts{Interrupt: interrupt, Stdout: stdout, Env: map[string]string{"ARB_TOKEN": p4Token}}, "system", "watch")

	require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
	sawUpgrade := false
	for _, r := range srv.requests() {
		if r.Upgrade {
			sawUpgrade = true
			assert.Equal(t, "Bearer "+p4Token, r.Auth)
		}
	}
	assert.True(t, sawUpgrade)
	assert.NotContains(t, res.Stdout+res.Stderr, p4Token)
}
