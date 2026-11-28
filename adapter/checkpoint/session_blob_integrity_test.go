package checkpoint_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/checkpoint"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionBlobs_SealedRetryReverifiesSizeAndChecksum(t *testing.T) {
	dir := t.TempDir()
	b, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	f := sbFence()
	data := []byte("native bundle")
	sum := engine.BundleChecksum(data)
	require.NoError(t, b.Put(f, data))
	_, err = b.Seal(f, sum, int64(len(data)))
	require.NoError(t, err)
	_, err = b.Seal(f, sum, 1)
	assert.ErrorIs(t, err, engine.ErrBundleChecksum, "idempotency cannot accept a changed descriptor")
	files, err := filepath.Glob(filepath.Join(dir, "sealed", "*"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.WriteFile(files[0], []byte("corrupt bytes"), 0o600))
	_, err = b.Seal(f, sum, int64(len(data)))
	assert.ErrorIs(t, err, engine.ErrBundleChecksum, "a sealed retry is not proof that stored bytes still verify")
}

func TestSessionBlobs_MemoryOwnsImmutableBytesAndChecksRetry(t *testing.T) {
	b := runner.NewSessionBlobs(64, 256)
	f := sbFence()
	data := []byte("abc")
	sum := engine.BundleChecksum(data)
	require.NoError(t, b.Put(f, data))
	data[0] = 'x'
	got, ok := b.Get(f)
	require.True(t, ok)
	assert.Equal(t, "abc", string(got))
	got[0] = 'y'
	ref, err := b.Seal(f, sum, 3)
	require.NoError(t, err)
	got, err = b.Open(ref)
	require.NoError(t, err)
	got[0] = 'z'
	got, err = b.Open(ref)
	require.NoError(t, err)
	assert.Equal(t, "abc", string(got))
	_, err = b.Seal(f, sum, 1)
	assert.ErrorIs(t, err, engine.ErrBundleChecksum)
}

func TestSessionBlobs_GCCancelledLeavesPendingUploadIntact(t *testing.T) {
	b, err := checkpoint.OpenSessionBlobs(t.TempDir(), 64, 256)
	require.NoError(t, err)
	f := sbFence()
	require.NoError(t, b.Put(f, []byte("pending")))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = b.GC(ctx, time.Now().Add(time.Hour), func(string) bool { return false })
	assert.ErrorIs(t, err, context.Canceled)
	got, ok := b.Get(f)
	assert.True(t, ok)
	assert.Equal(t, "pending", string(got))
}
