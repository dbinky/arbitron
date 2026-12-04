package config_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/config"
)

func intp(v int) *int { return &v }

func TestQueueCapsStore_SwapPartialAndFull(t *testing.T) {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 5, PerUserCap: 2}}
	s := config.NewQueueCapsStore(cfg)

	before, after := s.Swap(intp(9), nil)
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, before)
	assert.Equal(t, config.QueueConfig{GlobalCap: 9, PerUserCap: 2}, after)
	assert.Equal(t, after, cfg.Queue, "the shared *Config is the sink")

	_, after = s.Swap(nil, intp(0))
	assert.Equal(t, config.QueueConfig{GlobalCap: 9, PerUserCap: 0}, after)
	assert.Equal(t, after, s.Caps())

	before, after = s.Swap(nil, nil)
	assert.Equal(t, before, after, "an empty patch changes nothing")
}

func TestQueueCapsStore_SwapIsAtomic(t *testing.T) {
	cfg := &config.Config{}
	s := config.NewQueueCapsStore(cfg)
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); s.Swap(intp(10), nil) }()
		go func() { defer wg.Done(); s.Swap(nil, intp(20)) }()
	}
	wg.Wait()
	assert.Equal(t, config.QueueConfig{GlobalCap: 10, PerUserCap: 20}, s.Caps(), "no partial update is lost")
}

func TestQueueCapsStore_ReadLockedExcludesSwap(t *testing.T) {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 1, PerUserCap: 1}}
	s := config.NewQueueCapsStore(cfg)
	inside := make(chan struct{})
	release := make(chan struct{})
	swapped := make(chan struct{})

	go s.ReadLocked(func() {
		close(inside)
		<-release
	})
	<-inside
	started := make(chan struct{})
	go func() { close(started); s.Swap(intp(7), intp(7)); close(swapped) }()
	<-started
	select {
	case <-swapped:
		close(release)
		t.Fatal("Swap ran while ReadLocked held the lock")
	case <-time.After(50 * time.Millisecond):
	}
	assert.Equal(t, config.QueueConfig{GlobalCap: 1, PerUserCap: 1}, cfg.Queue)
	close(release)
	<-swapped
	assert.Equal(t, config.QueueConfig{GlobalCap: 7, PerUserCap: 7}, cfg.Queue)
}

func TestTeamsSettingsIsTeamsConfig(t *testing.T) {
	var ts config.TeamsSettings = config.TeamsConfig{WebhookURL: "https://example.invalid/webhook/SYNTHETIC-0001", Enabled: true}
	assert.True(t, ts.Enabled)
	assert.Equal(t, "https://example.invalid/webhook/SYNTHETIC-0001", ts.WebhookURL)
}
