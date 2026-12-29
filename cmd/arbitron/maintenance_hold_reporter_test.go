package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// maintenanceHoldQueueRepo yields one eligible row, then drains. Only
// NextEligible is used by this wiring test.
type maintenanceHoldQueueRepo struct {
	instance.QueueRepository
	mu   sync.Mutex
	next *instance.Instance
}

func (r *maintenanceHoldQueueRepo) NextEligible(context.Context, int, int) (*instance.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := r.next
	r.next = nil
	return next, nil
}

type maintenanceHoldClock func(context.Context) (time.Time, error)

func (f maintenanceHoldClock) LatestInstanceUpdate(ctx context.Context) (time.Time, error) {
	return f(ctx)
}

type maintenanceHoldFixedHold bool

func (h maintenanceHoldFixedHold) Held(context.Context) bool { return bool(h) }

// maintenanceHoldStarter blocks after the queue's final clear read, then
// registers a walker and returns while that walker is still alive.
type maintenanceHoldStarter struct {
	id         uuid.UUID
	started    chan struct{}
	release    chan struct{}
	walkerDone chan struct{}

	mu      sync.Mutex
	walkers []engine.WalkerInfo
}

func (s *maintenanceHoldStarter) StartInstance(_ context.Context, id uuid.UUID) error {
	s.id = id
	close(s.started)
	<-s.release
	s.mu.Lock()
	s.walkers = []engine.WalkerInfo{{
		InstanceID: id,
		NodeID:     "node",
		NodeType:   "script",
		Since:      time.Now(),
	}}
	s.mu.Unlock()
	go func() {
		<-s.walkerDone
		s.mu.Lock()
		s.walkers = nil
		s.mu.Unlock()
	}()
	return nil
}

func (s *maintenanceHoldStarter) snapshot() []engine.WalkerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]engine.WalkerInfo(nil), s.walkers...)
}

// TestHoldReporterWiring proves the reporter initDomain builds uses the queue
// manager's real admission barrier: while an admission that passed its final
// clear read is inside StartInstance the held report stays pending, and once
// the starter registers its walker the report completes and lists it. A no-op
// barrier does not stay pending, so the assertion is load-bearing.
func TestHoldReporterWiring(t *testing.T) {
	ctx := identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Role: identity.RoleAdmin})
	id := uuid.New()
	starter := &maintenanceHoldStarter{
		started:    make(chan struct{}),
		release:    make(chan struct{}),
		walkerDone: make(chan struct{}),
	}
	manager := queue.NewManager(
		&maintenanceHoldQueueRepo{next: &instance.Instance{ID: id}},
		nil,
		&config.Config{},
		starter,
	)
	hold := maintenanceHoldFixedHold(true)
	clock := maintenanceHoldClock(func(context.Context) (time.Time, error) { return time.Time{}, nil })
	turns := func() []uuid.UUID { return nil }

	evaluated := make(chan error, 1)
	go func() { evaluated <- manager.Evaluate(ctx) }()
	select {
	case <-starter.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the queue admission never reached the starter")
	}

	var releaseOnce, doneOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(starter.release) }) }
	finishWalker := func() { doneOnce.Do(func() { close(starter.walkerDone) }) }
	t.Cleanup(func() {
		release()
		finishWalker()
	})

	reported := make(chan engine.HoldReport, 1)
	go func() {
		report, err := newMaintenanceHoldReporter(hold, manager.AdmissionBarrier, starter.snapshot, turns, clock, &engine.CleanupActivity{}).Report(ctx)
		if err == nil {
			reported <- report
		}
	}()
	select {
	case <-reported:
		t.Fatal("the held report returned while an admission was still inside StartInstance")
	case <-time.After(150 * time.Millisecond):
	}

	noopDone := make(chan struct{})
	go func() {
		_, _ = newMaintenanceHoldReporter(hold, func() {}, starter.snapshot, turns, clock, &engine.CleanupActivity{}).Report(ctx)
		close(noopDone)
	}()
	select {
	case <-noopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the same pending assertion must fail with a no-op barrier")
	}

	release()
	select {
	case report := <-reported:
		require.Len(t, report.Walkers, 1, "the registered walker is listed once the barrier returns")
		assert.Equal(t, id, report.Walkers[0].InstanceID)
		assert.Equal(t, "node", report.Walkers[0].NodeID)
		assert.Equal(t, "script", report.Walkers[0].NodeType)
		assert.False(t, report.Walkers[0].Since.IsZero())
	case <-time.After(5 * time.Second):
		t.Fatal("the held report did not complete after the admission registered its walker")
	}

	select {
	case err := <-evaluated:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("queue evaluation did not return after the starter released")
	}
}
