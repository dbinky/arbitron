package backendhealth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/claudecli"
	"github.com/arbitron/arbitron/domain/config"
)

// countingRunner wraps a scriptRunner and counts how many subprocess Run calls
// it serves, so a TTL-cache test can assert the probe forks at most once per TTL
// regardless of how many times Backends() is called.
type countingRunner struct {
	mu    sync.Mutex
	calls int
	reply func() (lines []string, waitErr error)
}

func (c *countingRunner) Run(ctx context.Context, spec claudecli.RunSpec) (<-chan string, func() error, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	lines, waitErr := c.reply()
	ch := make(chan string)
	go func() {
		defer close(ch)
		for _, l := range lines {
			ch <- l
		}
	}()
	return ch, func() error { return waitErr }, nil
}

func (c *countingRunner) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// readyReplies returns a reply func that alternates version-probe then
// login-status replies for a ready host, so each readiness probe pair succeeds.
func readyReplies() func() ([]string, error) {
	i := 0
	return func() ([]string, error) {
		i++
		if i%2 == 1 {
			return []string{"codex-cli 0.137.0"}, nil // --version
		}
		return []string{"Logged in using ChatGPT"}, nil // login status
	}
}

// TTL CACHE — within the TTL window, repeated Backends() calls must serve the
// CACHED verdict and fork NO new subprocesses. This is the load-bearing fix: the
// unauthenticated GET /system/config route must not fork a codex probe pair per
// request (an un-rate-limited amplification primitive).
func TestChecker_CachesWithinTTL(t *testing.T) {
	r := &countingRunner{reply: readyReplies()}
	now := time.Unix(0, 0)
	clk := func() time.Time { return now }

	c := NewChecker(r, 30*time.Second, clk)

	// First call populates the cache: one readiness probe pair (2 subprocess Runs).
	out := c.Backends(context.Background())
	require.Len(t, out, 1)
	assert.Equal(t, "codex", out[0].Name)
	first := r.count()
	require.Equal(t, 2, first, "first Backends() must run exactly one version+login probe pair")

	// Many more calls within the TTL window: NO new forks.
	for i := 0; i < 50; i++ {
		got := c.Backends(context.Background())
		assert.Equal(t, out, got, "cached verdict must be returned verbatim within the TTL")
	}
	assert.Equal(t, first, r.count(), "no subprocess may fork within the TTL window")
}

// TTL EXPIRY — once the TTL elapses, the next Backends() refreshes (forks a new
// probe pair). This proves the cache is time-bounded, not a one-shot freeze.
func TestChecker_RefreshesAfterTTL(t *testing.T) {
	r := &countingRunner{reply: readyReplies()}
	now := time.Unix(0, 0)
	clk := func() time.Time { return now }

	c := NewChecker(r, 30*time.Second, clk)

	c.Backends(context.Background())
	require.Equal(t, 2, r.count())

	// Advance past the TTL: the next call must refresh.
	now = now.Add(31 * time.Second)
	c.Backends(context.Background())
	assert.Equal(t, 4, r.count(), "a call after the TTL must refresh (one new probe pair)")
}

// CONCURRENCY — concurrent Backends() callers must be safe (the RWMutex guards
// the cache); run under -race to catch a data race on the verdict/expiry.
func TestChecker_ConcurrentCallsAreSafe(t *testing.T) {
	r := &countingRunner{reply: readyReplies()}
	now := time.Unix(0, 0)
	c := NewChecker(r, time.Minute, func() time.Time { return now })

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := c.Backends(context.Background())
			assert.Len(t, out, 1)
		}()
	}
	wg.Wait()
}

// DEFAULTS — a nil clock falls back to time.Now and a non-positive TTL falls back
// to a sane default, so the production composition root can construct with just a
// runner + TTL without wiring a clock.
func TestChecker_NilClockAndZeroTTLDefaults(t *testing.T) {
	r := &countingRunner{reply: readyReplies()}
	c := NewChecker(r, 0, nil)
	out := c.Backends(context.Background())
	require.Len(t, out, 1)
	assert.Equal(t, "codex", out[0].Name)
	assert.Greater(t, c.ttl, time.Duration(0), "a non-positive TTL must fall back to a positive default")
}

func TestChecker_WaitsForTransportReadiness(t *testing.T) {
	var ready atomic.Bool
	now := time.Unix(0, 0)
	clk := func() time.Time { return now }
	r := &countingRunner{reply: readyReplies()}
	c := NewChecker(r, 30*time.Second, clk, ready.Load)

	wantUnchecked := []config.RedactedBackend{{Name: "codex", State: "not yet checked"}}
	assert.Equal(t, wantUnchecked, c.Backends(context.Background()))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.Equal(t, wantUnchecked, c.Backends(context.Background()))
		}()
	}
	wg.Wait()
	assert.Zero(t, r.count(), "closed readiness launches nothing")
	now = now.Add(31 * time.Second)
	assert.Equal(t, wantUnchecked, c.Backends(context.Background()), "unchecked is never cached")
	assert.Zero(t, r.count())

	ready.Store(true)
	out := c.Backends(context.Background())
	require.Len(t, out, 1)
	assert.Equal(t, config.RedactedBackend{Name: "codex", State: "ready"}, out[0])
	assert.Equal(t, 2, r.count(), "one version/login pair immediately after admission")
	for i := 0; i < 5; i++ {
		assert.Equal(t, out, c.Backends(context.Background()))
	}
	assert.Equal(t, 2, r.count(), "inside TTL no new launches")
	now = now.Add(31 * time.Second)
	assert.Equal(t, out, c.Backends(context.Background()))
	assert.Equal(t, 4, r.count(), "after TTL a new pair runs")
}

func TestChecker_ReadyVerdictsAndFaultAfterAdmission(t *testing.T) {
	now := time.Unix(0, 0)
	clk := func() time.Time { return now }
	ready := func() bool { return true }

	t.Run("not logged in state", func(t *testing.T) {
		i := 0
		r := &countingRunner{reply: func() ([]string, error) {
			i++
			if i%2 == 1 {
				return []string{"codex-cli 0.163.0"}, nil
			}
			return nil, errors.New("exit status 1")
		}}
		c := NewChecker(r, 30*time.Second, clk, ready)
		out := c.Backends(context.Background())
		require.Len(t, out, 1)
		assert.Equal(t, config.RedactedBackend{Name: "codex", State: "not-logged-in"}, out[0])
	})
	t.Run("probe fault omits entry", func(t *testing.T) {
		// A start fault on the login probe after version success is a genuine
		// fault omitted from the backend list.
		fault := &startFaultRunner{first: []string{"codex-cli 0.163.0"}}
		c := NewChecker(fault, 30*time.Second, clk, ready)
		assert.Empty(t, c.Backends(context.Background()))
	})
}

type startFaultRunner struct {
	first []string
	calls int
}

func (r *startFaultRunner) Run(_ context.Context, _ claudecli.RunSpec) (<-chan string, func() error, error) {
	r.calls++
	if r.calls == 1 {
		ch := make(chan string, len(r.first))
		for _, l := range r.first {
			ch <- l
		}
		close(ch)
		return ch, func() error { return nil }, nil
	}
	return nil, nil, errors.New("login probe failed to start")
}

func TestChecker_ExplicitNilAdmissionKeepsAlwaysAdmitted(t *testing.T) {
	r := &countingRunner{reply: readyReplies()}
	c := NewChecker(r, 30*time.Second, func() time.Time { return time.Unix(0, 0) }, nil)
	out := c.Backends(context.Background())
	require.Len(t, out, 1)
	assert.Equal(t, config.RedactedBackend{Name: "codex", State: "ready"}, out[0])
	assert.Equal(t, 2, r.count(), "an explicit nil admission preserves the historical admitted behavior")
}
