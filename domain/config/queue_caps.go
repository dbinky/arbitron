package config

import "sync"

// QueueCapsStore serializes the runtime-mutable queue caps held on a shared
// *Config. The queue manager holds the same *Config, so a Swap is the value
// queue admission and every config read observe. Reads that must not see a
// half-applied update (GET /system/config redaction) go through ReadLocked.
type QueueCapsStore struct {
	mu  sync.Mutex
	cfg *Config
}

// NewQueueCapsStore wraps cfg; cfg must be the pointer the queue manager holds.
func NewQueueCapsStore(cfg *Config) *QueueCapsStore {
	return &QueueCapsStore{cfg: cfg}
}

// Caps returns the current caps.
func (s *QueueCapsStore) Caps() QueueConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Queue
}

// Swap applies a partial update atomically: a nil pointer leaves that cap
// unchanged. It returns the caps before and after the update.
func (s *QueueCapsStore) Swap(globalCap, perUserCap *int) (before, after QueueConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before = s.cfg.Queue
	after = before
	if globalCap != nil {
		after.GlobalCap = *globalCap
	}
	if perUserCap != nil {
		after.PerUserCap = *perUserCap
	}
	s.cfg.Queue = after
	return before, after
}

// ReadLocked runs fn while holding the caps lock, so fn reads a consistent
// *Config with respect to Swap.
func (s *QueueCapsStore) ReadLocked(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}
