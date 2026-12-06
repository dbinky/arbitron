package queue

import (
	"context"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An admission that passed its final clear hold read is inside StartInstance,
// still holding the manager's admission lock. The barrier must wait for it, so
// that when the barrier returns every admitted walker is registered.
func TestAdmissionBarrier(t *testing.T) {
	ctx := context.Background()
	owner := uuid.New()
	id := uuid.New()

	qr := newHoldQueueRepo()
	qr.eligible = []*instance.Instance{{ID: id, OwnerID: owner, State: instance.StateQueued}}
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id, owner, instance.StateQueued)

	startReached := make(chan struct{})
	releaseStart := make(chan struct{})
	starter := &holdStarter{onStart: func(uuid.UUID) {
		close(startReached)
		<-releaseStart
	}}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)

	evaluated := make(chan error, 1)
	go func() { evaluated <- m.Evaluate(ctx) }()
	<-startReached

	barriered := make(chan struct{})
	go func() {
		m.AdmissionBarrier()
		close(barriered)
	}()
	select {
	case <-barriered:
		t.Fatal("AdmissionBarrier returned while an admission was still inside StartInstance")
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseStart)
	require.NoError(t, <-evaluated)
	select {
	case <-barriered:
	case <-time.After(5 * time.Second):
		t.Fatal("AdmissionBarrier did not return after the admission finished")
	}
	assert.Equal(t, []uuid.UUID{id}, starter.callIDs())
}

// Enqueue is the other path that runs the final hold read and StartInstance
// under the admission lock. A barrier must wait for it too, not only for a
// drain-loop admission.
func TestAdmissionBarrier_WaitsForEnqueue(t *testing.T) {
	ctx := context.Background()
	owner := uuid.New()
	id := uuid.New()

	qr := newHoldQueueRepo()
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id, owner, instance.StateQueued)

	startReached := make(chan struct{})
	releaseStart := make(chan struct{})
	starter := &holdStarter{onStart: func(uuid.UUID) {
		close(startReached)
		<-releaseStart
	}}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)

	type enqueueResult struct {
		started bool
		err     error
	}
	enqueued := make(chan enqueueResult, 1)
	go func() {
		started, err := m.Enqueue(ctx, id, owner)
		enqueued <- enqueueResult{started: started, err: err}
	}()
	<-startReached

	barriered := make(chan struct{})
	go func() {
		m.AdmissionBarrier()
		close(barriered)
	}()
	select {
	case <-barriered:
		t.Fatal("AdmissionBarrier returned while an Enqueue admission was still inside StartInstance")
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseStart)
	result := <-enqueued
	require.NoError(t, result.err)
	assert.True(t, result.started)
	select {
	case <-barriered:
	case <-time.After(5 * time.Second):
		t.Fatal("AdmissionBarrier did not return after the Enqueue admission finished")
	}
}

// With no admission in flight the barrier returns immediately.
func TestAdmissionBarrier_IdleReturns(t *testing.T) {
	m := NewManager(newHoldQueueRepo(), newHoldInstanceRepo(), holdTestConfig(10, 5), &holdStarter{})

	done := make(chan struct{})
	go func() {
		m.AdmissionBarrier()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("AdmissionBarrier blocked with no admission in flight")
	}
}
