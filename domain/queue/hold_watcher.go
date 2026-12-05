package queue

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// HoldWatcher drains work that was held while the maintenance flag existed.
// It samples the hold on a ticker and evaluates the queue on a clear sample
// when a retry is due or when admissions observed held since the last
// acknowledgement. It is started on the domain stack's Start lifecycle after
// queue recovery and joined on Close.
type HoldWatcher struct {
	hold     Hold
	manager  *Manager
	interval time.Duration
	// newTicker is the private ticker seam used by tests.
	newTicker func(time.Duration) (<-chan time.Time, func())

	mu         sync.Mutex
	retry      bool
	heldSample bool

	startOnce sync.Once
	closeOnce sync.Once
	started   chan struct{}
	done      chan struct{}
	stopCh    chan struct{}
}

// NewHoldWatcher constructs a watcher over hold and manager, sampling every
// interval. One watcher, and one hold instance, is shared with the manager.
func NewHoldWatcher(hold Hold, m *Manager, interval time.Duration) *HoldWatcher {
	return &HoldWatcher{
		hold:     hold,
		manager:  m,
		interval: interval,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		started: make(chan struct{}),
		done:    make(chan struct{}),
		stopCh:  make(chan struct{}),
	}
}

// Start launches the watcher. The first sample is taken immediately, then on
// each tick until ctx is cancelled or Close is called.
func (w *HoldWatcher) Start(ctx context.Context) {
	w.startOnce.Do(func() {
		close(w.started)
		w.requestRetry()
		go w.loop(ctx)
	})
}

// Close stops the watcher and waits for it to return when it was started.
func (w *HoldWatcher) Close() {
	w.closeOnce.Do(func() { close(w.stopCh) })
	select {
	case <-w.started:
		<-w.done
	default:
	}
}

func (w *HoldWatcher) loop(ctx context.Context) {
	defer close(w.done)
	ticks, stop := w.newTicker(w.interval)
	defer stop()

	select {
	case <-ctx.Done():
		return
	case <-w.stopCh:
		return
	default:
	}
	w.tick(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-ticks:
			w.tick(ctx)
		}
	}
}

// requestRetry asks for one queue evaluation on the next clear sample.
func (w *HoldWatcher) requestRetry() {
	w.mu.Lock()
	w.retry = true
	w.mu.Unlock()
}

// tick takes one hold sample and drains pending work on a clear sample.
func (w *HoldWatcher) tick(ctx context.Context) {
	held := w.hold.Held(ctx)

	w.mu.Lock()
	if held {
		w.heldSample = true
		w.mu.Unlock()
		return
	}
	if w.heldSample {
		w.retry = true
		w.heldSample = false
	}
	retry := w.retry
	w.mu.Unlock()

	seq := w.manager.heldSeqSnapshot()
	if !retry && seq <= w.manager.ackSeqSnapshot() {
		return
	}
	if err := w.manager.Evaluate(ctx); err != nil {
		slog.Error("queue hold watcher: evaluation failed; retrying on the next clear sample", "error", err)
		return
	}
	// Acknowledge only the observations seen before this evaluation. Anything
	// the evaluation itself observed stays pending for the next clear tick.
	w.manager.acknowledgeHeld(seq)

	w.mu.Lock()
	w.retry = false
	w.mu.Unlock()
}
