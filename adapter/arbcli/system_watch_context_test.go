package arbcli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runSystemWatchContext exercises the public runner with the same parent
// context the signal-aware binary passes, and waits for the command to finish.
func runSystemWatchContext(t *testing.T, ctx context.Context, base string, sleep func(context.Context, time.Duration) error) p4Result {
	t.Helper()
	home := t.TempDir()
	vars := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "xdg"), "ARB_SERVER": base}
	var stdout, stderr p4SyncBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   []string{"system", "watch"},
			Getenv: func(k string) string { return vars[k] },
			Stdin:  strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
			Sleep: sleep, Now: time.Now,
		})
	}()
	select {
	case code := <-done:
		return p4Result{Code: code, Stdout: stdout.String(), Stderr: stderr.String()}
	case <-time.After(5 * time.Second):
		t.Fatal("system watch left a command goroutine waiting after cancellation")
		return p4Result{}
	}
}

func TestSystemWatch_ParentDeadlineIsTimeoutAtEveryStage(t *testing.T) {
	for _, stage := range []string{"handshake", "upgrade", "live read", "reconnect delay"} {
		t.Run(stage, func(t *testing.T) {
			entered, exited := make(chan struct{}), make(chan struct{})
			var health, upgrades atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/health" {
					health.Add(1)
					if stage == "handshake" {
						close(entered)
						defer close(exited)
						<-r.Context().Done()
						return
					}
					p4JSON(w, http.StatusOK, `{"status":"ok","apiVersion":1}`)
					return
				}
				if !assert.Equal(t, p4SystemPath, r.URL.Path) {
					http.NotFound(w, r)
					return
				}
				upgrades.Add(1)
				if stage == "upgrade" {
					close(entered)
					defer close(exited)
					<-r.Context().Done()
					return
				}
				c := p4Accept(t, w, r)
				if c == nil {
					return
				}
				defer c.CloseNow()
				if stage == "reconnect delay" {
					return
				}
				close(entered)
				defer close(exited)
				p4Send(t, r, c, p4SystemEvent(p4RootID, "node.started", `{}`))
				p4Hold(r, c)
			}))
			defer srv.Close()
			sleep := func(ctx context.Context, _ time.Duration) error {
				close(entered)
				defer close(exited)
				<-ctx.Done()
				return ctx.Err()
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			res := runSystemWatchContext(t, ctx, srv.URL, sleep)

			require.Equal(t, ExitTimeout, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, "TIMEOUT", p4ErrorEnvelope(t, res.Stderr).Code)
			select {
			case <-entered:
			default:
				t.Fatal("deadline occurred before reaching " + stage)
			}
			select {
			case <-exited:
			case <-time.After(time.Second):
				t.Fatal("operation did not stop after deadline at " + stage)
			}
			assert.EqualValues(t, 1, health.Load(), "exactly one production handshake")
			if stage == "handshake" {
				assert.Zero(t, upgrades.Load())
			} else {
				assert.EqualValues(t, 1, upgrades.Load(), "no upgrade retry after deadline")
			}
			switch stage {
			case "live read":
				assert.Equal(t, p4SystemEvent(p4RootID, "node.started", `{}`)+"\n", res.Stdout)
			case "reconnect delay":
				require.Len(t, p4Lines(t, res.Stdout), 1)
				assert.Contains(t, res.Stdout, `"type":"arb.reconnecting"`)
			default:
				assert.Empty(t, res.Stdout)
			}
		})
	}
}

func TestSystemWatch_SignalContextCancellationExits0(t *testing.T) {
	srv := newP4Server(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan struct{})
	srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
		c := p4Accept(t, w, r)
		if c == nil {
			return
		}
		defer c.CloseNow()
		defer close(exited)
		cancel() // signal.NotifyContext's cancellation has the same cause
		p4Hold(r, c)
	})

	res := runSystemWatchContext(t, ctx, srv.URL, p4BlockingSleep)

	require.Equal(t, ExitOK, res.Code, res.Stderr)
	assert.Empty(t, res.Stderr)
	assert.Empty(t, res.Stdout)
	assert.Equal(t, 1, srv.count("WS "+p4SystemPath))
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("socket reader did not end on signal-context cancellation")
	}
}

func TestSystemWatch_MalformedFramesAreFailuresNotSuccessfulEnds(t *testing.T) {
	for _, frame := range []string{"", "not JSON", `{}`, `{"type":"node.started"}`} {
		t.Run(frame, func(t *testing.T) {
			srv := newP4Server(t)
			var upgrades atomic.Int32
			srv.handle("GET "+p4SystemPath, func(w http.ResponseWriter, r *http.Request) {
				if upgrades.Add(1) == 1 {
					p4ServeFrames(t, frame)(w, r)
					return
				}
				p4JSON(w, http.StatusBadGateway, `{"error":"down","code":"UNAVAILABLE"}`)
			})
			sleeps := &p4Sleeps{}

			res := p4Run(t, srv.URL, p4Opts{Sleep: sleeps.sleep}, "system", "watch")

			require.Equal(t, ExitUnavailable, res.Code, res.Stderr)
			assert.Equal(t, "UNREACHABLE", p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, sleeps.all())
			assert.EqualValues(t, 4, upgrades.Load())
			lines := p4Lines(t, res.Stdout)
			require.Len(t, lines, 3)
			for _, line := range lines {
				assert.Equal(t, "arb.reconnecting", line["type"], "malformed frames never reach stdout")
			}
		})
	}
}
