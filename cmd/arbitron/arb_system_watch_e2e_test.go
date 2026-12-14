package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

// arbSyncBuffer lets the test read stdout while arb is still streaming.
type arbSyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *arbSyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *arbSyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// runArbInterruptible drives arbcli.Run with a clean environment and an
// interrupt channel, for commands that only end on Ctrl-C.
func runArbInterruptible(t *testing.T, baseURL string, interrupt <-chan struct{}, stdout io.Writer, args ...string) (string, int) {
	t.Helper()
	home := t.TempDir()
	vars := map[string]string{"ARB_SERVER": baseURL, "HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "xdg")}
	var stderr arbSyncBuffer
	env := arbcli.Env{
		Args:   args,
		Getenv: func(k string) string { return vars[k] },
		Stdin:  strings.NewReader(""), Stdout: stdout, Stderr: &stderr,
		Version: "test", Commit: "none", Date: "unknown",
		Now: time.Now,
		Sleep: func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-timer.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		Interrupt: interrupt,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	code := arbcli.Run(ctx, env)
	return stderr.String(), code
}

func TestArbSystemWatchE2E_StreamsVisibleEventsUntilInterrupt(t *testing.T) {
	ds, srv := bootWatchStack(t, map[string]string{"arb-watch-quick": arbWatchQuickManifest})
	stdout := &arbSyncBuffer{}
	interrupt := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(interrupt) }) }
	defer stop()
	type result struct {
		stderr string
		code   int
	}
	done := make(chan result, 1)
	go func() {
		e, c := runArbInterruptible(t, srv.URL, interrupt, stdout, "system", "watch")
		done <- result{e, c}
	}()

	// The socket subscribes asynchronously: keep triggering real runs until
	// one of their events reaches arb's stdout.
	var ids []string
	seen := ""
	deadline := time.Now().Add(30 * time.Second)
	for seen == "" && time.Now().Before(deadline) {
		id, _, err := ds.eng.Trigger(context.Background(), "arb-watch-quick", map[string]any{}, "normal")
		require.NoError(t, err)
		ids = append(ids, id.String())
		time.Sleep(300 * time.Millisecond)
		out := stdout.String()
		for _, x := range ids {
			if strings.Contains(out, `"instanceId":"`+x+`"`) {
				seen = x
				break
			}
		}
	}
	require.NotEmpty(t, seen, "events from real runs must reach `arb system watch` through /api/v1/ws: %s", stdout.String())
	stop()

	select {
	case r := <-done:
		require.Equal(t, 0, r.code, "Ctrl-C is system watch's normal end; stderr: %s", r.stderr)
		require.Empty(t, r.stderr)
	case <-time.After(30 * time.Second):
		t.Fatal("system watch did not stop on interrupt")
	}
	for _, l := range arbNDJSON(t, stdout.String()) {
		assert.NotEmpty(t, l["instanceId"], "system frames keep instanceId: %v", l)
		assert.NotEmpty(t, l["type"])
		assert.NotEmpty(t, l["timestamp"])
	}
}
