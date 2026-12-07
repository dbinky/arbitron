package filesystem

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagFileHold(t *testing.T) {
	ctx := context.Background()

	t.Run("an absent path is clear", func(t *testing.T) {
		hold := NewFlagFileHold(filepath.Join(t.TempDir(), "absent"))
		assert.False(t, hold.Held(ctx))
	})

	t.Run("a regular file is held", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		hold := NewFlagFileHold(path)
		assert.True(t, hold.Held(ctx))
	})

	t.Run("a directory is held", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.Mkdir(path, 0o700))
		hold := NewFlagFileHold(path)
		assert.True(t, hold.Held(ctx))
	})

	t.Run("a dangling symlink is held", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.Symlink("gone", path))
		hold := NewFlagFileHold(path)
		assert.True(t, hold.Held(ctx))
	})

	t.Run("a symlink to a regular file is held", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		require.NoError(t, os.WriteFile(target, nil, 0o600))
		path := filepath.Join(dir, "flag")
		require.NoError(t, os.Symlink(target, path))
		hold := NewFlagFileHold(path)
		assert.True(t, hold.Held(ctx))
	})

	t.Run("an empty path is clear", func(t *testing.T) {
		hold := NewFlagFileHold("")
		assert.False(t, hold.Held(ctx), "an absent path is not an error")
	})

	t.Run("a path whose parent is a regular file is held", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "parent")
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		hold := NewFlagFileHold(filepath.Join(parent, "flag"))
		assert.True(t, hold.Held(ctx), "a stat error other than not-exist fails closed")
	})

	t.Run("one warning per stat-error episode", func(t *testing.T) {
		previous := slog.Default()
		var logs bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(previous) })

		parent := filepath.Join(t.TempDir(), "parent")
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		hold := NewFlagFileHold(filepath.Join(parent, "flag"))

		assert.True(t, hold.Held(ctx))
		assert.True(t, hold.Held(ctx))
		assert.Equal(t, 1, strings.Count(logs.String(), "level=WARN"),
			"repeated errors in one episode log once")

		require.NoError(t, os.Remove(parent))
		assert.False(t, hold.Held(ctx), "the absent observation recovers")

		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		assert.True(t, hold.Held(ctx))
		assert.Equal(t, 2, strings.Count(logs.String(), "level=WARN"),
			"a new error episode logs again after a recovery")
	})

	t.Run("a successful held observation closes an error episode", func(t *testing.T) {
		previous := slog.Default()
		var logs bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(previous) })

		parent := filepath.Join(t.TempDir(), "parent")
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		hold := NewFlagFileHold(filepath.Join(parent, "flag"))

		assert.True(t, hold.Held(ctx))
		assert.True(t, hold.Held(ctx))
		assert.Equal(t, 1, strings.Count(logs.String(), "level=WARN"),
			"repeated errors in one episode log once")

		// A successful held observation (not just an absent one) also closes the
		// episode, so the next stat error logs again.
		require.NoError(t, os.Remove(parent))
		require.NoError(t, os.Mkdir(parent, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(parent, "flag"), nil, 0o600))
		assert.True(t, hold.Held(ctx))
		require.NoError(t, os.RemoveAll(parent))
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		assert.True(t, hold.Held(ctx))
		assert.Equal(t, 2, strings.Count(logs.String(), "level=WARN"),
			"a later error episode logs again after a held success")
	})

	t.Run("concurrent callers are race-free while an error episode comes and goes", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "parent")
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		hold := NewFlagFileHold(filepath.Join(parent, "flag"))

		var wg sync.WaitGroup
		var failed atomic.Bool
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 200; j++ {
					_ = hold.Held(ctx)
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if err := os.Remove(parent); err != nil && !os.IsNotExist(err) {
					failed.Store(true)
					return
				}
				if err := os.WriteFile(parent, nil, 0o600); err != nil {
					failed.Store(true)
					return
				}
			}
		}()
		wg.Wait()
		assert.False(t, failed.Load())
	})
}
