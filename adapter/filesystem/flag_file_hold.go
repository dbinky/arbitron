package filesystem

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync"
)

// FlagFileHold is a maintenance hold backed by the existence of a flag file.
// It is held whenever the path exists, whatever its type (including a dangling
// symlink). Only a not-exist error means clear; any other stat error fails
// closed and is held.
type FlagFileHold struct {
	path string

	// readFlag holds the bounded read of the flag file; tests replace it.
	readFlag func() ([]byte, error)

	mu          sync.Mutex
	warned      bool // a stat-error episode is open and already logged
	fenceWarned bool // a fence-read episode is open and already logged
}

// NewFlagFileHold constructs a hold over path. One instance is shared by the
// queue manager and the hold watcher.
func NewFlagFileHold(path string) *FlagFileHold {
	h := &FlagFileHold{path: path}
	h.readFlag = h.boundedRead
	return h
}

// Held reports whether the flag file exists. It is safe for concurrent callers.
func (h *FlagFileHold) Held(context.Context) bool {
	_, err := os.Lstat(h.path)
	if err == nil {
		h.resetWarning()
		return true
	}
	if errors.Is(err, fs.ErrNotExist) {
		h.resetWarning()
		return false
	}
	h.warnOnce(err)
	return true
}

// resetWarning closes an open stat-error episode after a successful
// observation, so a later error logs again.
func (h *FlagFileHold) resetWarning() {
	h.mu.Lock()
	h.warned = false
	h.mu.Unlock()
}

// warnOnce logs the first error of an episode and suppresses repeats.
func (h *FlagFileHold) warnOnce(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.warned {
		return
	}
	h.warned = true
	slog.Warn("maintenance hold: cannot stat flag file; treating queue as held",
		"path", h.path, "error", err)
}
