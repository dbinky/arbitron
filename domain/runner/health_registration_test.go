package runner

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type hmRegistrationStub struct {
	once  sync.Once
	first chan struct{}
}

func (r *hmRegistrationStub) Status() RegistrationStatus {
	return RegistrationStatus{State: RegistrationPending, Since: time.Unix(0, 0).UTC()}
}
func (r *hmRegistrationStub) FirstSuccess() <-chan struct{} { return r.first }
func (r *hmRegistrationStub) markReady() {
	if r.first != nil {
		r.once.Do(func() { close(r.first) })
	}
}

func TestHealthMonitor_RegistrationGateDefersLocalAutoProbeAndAdvance(t *testing.T) {
	src := hmSource(hmAnth, CredAnthropicSubscription)
	reset := time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC) // already past at the fixture clock
	src.Health.Capacity, src.Health.ResetAt = CapacityExhausted, &reset
	f := newHMFixture(t, src)
	reg := &hmRegistrationStub{first: make(chan struct{})}
	f.mon.d.Registration = reg

	f.tick(t)
	assert.Zero(t, f.prober.calls[hmAnth], "an unregistered built-in source is not auto-probed")
	assert.Equal(t, CapacityExhausted, f.reg.health(hmAnth).Capacity, "reset due alone does not advance before registration")
	assert.Zero(t, f.reg.records, "no health write happens before registration")

	f.clock.Advance(time.Hour)
	f.tick(t)
	assert.Zero(t, f.prober.calls[hmAnth])
	assert.Equal(t, CapacityExhausted, f.reg.health(hmAnth).Capacity)
	assert.Zero(t, f.reg.records)

	reg.markReady()
	f.tick(t)
	assert.Equal(t, 1, f.prober.calls[hmAnth], "first registration admits the automatic probe")
	assert.Positive(t, f.reg.records, "automatic health advance resumes after registration")
}

func TestHealthMonitor_RegistrationGateLeavesExplicitProbeAvailable(t *testing.T) {
	f := newHMFixture(t, hmSource(hmAnth, CredAnthropicSubscription))
	f.mon.d.Registration = &hmRegistrationStub{first: make(chan struct{})}

	h, err := f.mon.ProbeNow(context.Background(), hmAnth)
	require.NoError(t, err)
	assert.Equal(t, 1, f.prober.calls[hmAnth], "explicit operator probing is not gated")
	assert.Equal(t, AuthOK, h.Auth)
}

func TestHealthMonitor_RegistrationGateTreatsMissingSignalAsAdmitted(t *testing.T) {
	f := newHMFixture(t, hmSource(hmAnth, CredAnthropicSubscription))
	f.mon.d.Registration = &hmRegistrationStub{}
	f.tick(t)
	assert.Equal(t, 1, f.prober.calls[hmAnth], "a reader without a first-success channel stays admitted")
}

func TestHealthMonitor_StartTickerSeamStartsOnceAndStopsOnCancel(t *testing.T) {
	f := newHMFixture(t)
	ticks := make(chan time.Time)
	created := make(chan struct{})
	var mu sync.Mutex
	tickerCalls, stopCalls := 0, 0
	f.mon.d.Ticker = func(d time.Duration) (<-chan time.Time, func()) {
		mu.Lock()
		tickerCalls++
		mu.Unlock()
		assert.Equal(t, f.mon.d.Interval/4, d, "the injected ticker preserves the production cadence")
		close(created)
		return ticks, func() {
			mu.Lock()
			stopCalls++
			mu.Unlock()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.mon.Start(ctx)
	f.mon.Start(ctx)
	select {
	case <-created:
	case <-time.After(time.Second):
		t.Fatal("monitor ticker was never constructed")
	}
	cancel()
	f.mon.Wait()
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, tickerCalls, "Start is start-once")
	assert.Equal(t, 1, stopCalls, "cancellation stops the injected ticker exactly once")
}

type hmSnapshotThenReadyRegistry struct {
	*hmRegistry
	onSnapshot func()
}

func (r *hmSnapshotThenReadyRegistry) Snapshot(ctx context.Context) (PoolSnapshot, error) {
	snap, err := r.hmRegistry.Snapshot(ctx)
	if r.onSnapshot != nil {
		r.onSnapshot()
		r.onSnapshot = nil
	}
	return snap, err
}

func TestHealthMonitor_RegistrationGateUsesEligibilityEstablishedBeforeSnapshot(t *testing.T) {
	src := hmSource(hmAnth, CredAnthropicSubscription)
	reset := time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC)
	src.Health.Capacity, src.Health.ResetAt = CapacityExhausted, &reset
	f := newHMFixture(t, src)
	reg := &hmRegistrationStub{first: make(chan struct{})}
	f.mon.d.Registry = &hmSnapshotThenReadyRegistry{hmRegistry: f.reg, onSnapshot: reg.markReady}
	f.mon.d.Registration = reg

	require.NoError(t, f.mon.Tick(context.Background()))
	assert.Zero(t, f.prober.calls[hmAnth], "a snapshot taken before first success is not processed when registration completes during the snapshot")
	assert.Equal(t, CapacityExhausted, f.reg.health(hmAnth).Capacity)
	assert.Zero(t, f.reg.records)

	f.tick(t)
	assert.Equal(t, 1, f.prober.calls[hmAnth], "the next pass sees the established first success")
	assert.Positive(t, f.reg.records)
}
