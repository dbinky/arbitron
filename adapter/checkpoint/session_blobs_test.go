package checkpoint_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/checkpoint"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
)

var _ runner.SessionStaging = (*checkpoint.SessionBlobs)(nil)

func sbFence() runner.Fence { return runner.Fence{JobID: uuid.New(), RunnerID: "mac-a", Generation: 3} }

func TestSessionBlobs_DurableUploadAndAckSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	b, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	f := sbFence()
	data := []byte("bundle-bytes")
	require.NoError(t, b.Put(f, data))
	got, ok := b.Get(f)
	require.True(t, ok)
	assert.Equal(t, data, got)

	ref, err := b.Seal(f, engine.BundleChecksum(data), int64(len(data)))
	require.NoError(t, err)
	assert.Equal(t, "staged:"+f.JobID.String()+"/3/"+engine.BundleChecksum(data), ref, "immutable ref keyed by job/generation/checksum")
	_, ok = b.Get(f)
	assert.False(t, ok, "sealing consumes the mutable upload")

	again, err := checkpoint.OpenSessionBlobs(dir, 64, 256) // server restart
	require.NoError(t, err)
	read, err := again.Open(ref)
	require.NoError(t, err)
	assert.Equal(t, data, read)
	ref2, err := again.Seal(f, engine.BundleChecksum(data), int64(len(data)))
	require.NoError(t, err, "sealing the same verified bytes again is idempotent")
	assert.Equal(t, ref, ref2)
}

func TestSessionBlobs_SealVerifiesBytesAndOpenDetectsTampering(t *testing.T) {
	dir := t.TempDir()
	b, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	f := sbFence()
	_, err = b.Seal(f, engine.BundleChecksum([]byte("x")), 1)
	assert.ErrorIs(t, err, runner.ErrSessionBundleMissing, "nothing was uploaded")

	require.NoError(t, b.Put(f, []byte("actual")))
	_, err = b.Seal(f, engine.BundleChecksum([]byte("claimed")), 6)
	assert.ErrorIs(t, err, engine.ErrBundleChecksum)
	_, err = b.Seal(f, engine.BundleChecksum([]byte("actual")), 99)
	assert.ErrorIs(t, err, engine.ErrBundleChecksum, "size mismatch")

	ref, err := b.Seal(f, engine.BundleChecksum([]byte("actual")), 6)
	require.NoError(t, err)
	matches, _ := filepath.Glob(filepath.Join(dir, "sealed", "*"))
	require.Len(t, matches, 1)
	require.NoError(t, os.WriteFile(matches[0], []byte("evil!!"), 0o600))
	_, err = b.Open(ref)
	assert.ErrorIs(t, err, engine.ErrBundleChecksum)
	for _, bad := range []string{"", "staged:", "staged:../../etc/3/x", "local:abc"} {
		_, err = b.Open(bad)
		assert.Error(t, err, bad)
	}
}

func TestSessionBlobs_BoundsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	b, err := checkpoint.OpenSessionBlobs(dir, 10, 15)
	require.NoError(t, err)
	assert.ErrorIs(t, b.Put(sbFence(), make([]byte, 11)), runner.ErrSessionBlobTooLarge)
	require.NoError(t, b.Put(sbFence(), make([]byte, 10)))
	again, err := checkpoint.OpenSessionBlobs(dir, 10, 15)
	require.NoError(t, err)
	assert.ErrorIs(t, again.Put(sbFence(), make([]byte, 6)), runner.ErrSessionBlobsFull, "reopen recounts staged bytes")
	_, err = checkpoint.OpenSessionBlobs(dir, 0, 10)
	assert.Error(t, err)
}

func TestSessionBlobs_GCRetainsInboxAndPendingTurnRefs(t *testing.T) {
	dir := t.TempDir()
	b, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	seal := func(data string) string {
		f := sbFence()
		require.NoError(t, b.Put(f, []byte(data)))
		ref, err := b.Seal(f, engine.BundleChecksum([]byte(data)), int64(len(data)))
		require.NoError(t, err)
		return ref
	}
	kept, orphan := seal("referenced"), seal("orphan")
	stale, fresh := sbFence(), sbFence()
	require.NoError(t, b.Put(stale, []byte("old upload")))
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "pending", stale.JobID.String()+"-3"), old, old))
	require.NoError(t, b.Put(fresh, []byte("in flight")))

	removed, err := b.GC(context.Background(), time.Now().Add(-time.Hour), func(ref string) bool { return ref == kept })
	require.NoError(t, err)
	assert.Equal(t, 2, removed)
	_, err = b.Open(kept)
	assert.NoError(t, err, "a ref named by an inbox result, pending intent or move is retained")
	_, err = b.Open(orphan)
	assert.Error(t, err)
	_, ok := b.Get(fresh)
	assert.True(t, ok, "an upload younger than the retention window is in flight")
	_, ok = b.Get(stale)
	assert.False(t, ok)
}
