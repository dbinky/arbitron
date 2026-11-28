package checkpoint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
)

// SessionBlobs is the durable session staging store (contracts §24): uploads
// land in pending/<job>-<gen>; a verified upload is sealed into
// sealed/<job>-<gen>-<checksum>, which survives restart until GC.
type SessionBlobs struct {
	mu             sync.Mutex
	dir            string
	perBlob, total int64
	used           int64
}

var _ runner.SessionStaging = (*SessionBlobs)(nil)

// OpenSessionBlobs opens (creating) dir and recounts staged bytes.
func OpenSessionBlobs(dir string, perBlob, total int64) (*SessionBlobs, error) {
	if perBlob <= 0 || total <= 0 || perBlob > total {
		return nil, errors.New("checkpoint: session staging requires 0 < perBlob <= total")
	}
	b := &SessionBlobs{dir: dir, perBlob: perBlob, total: total}
	for _, sub := range []string{"pending", "sealed"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("checkpoint: session staging: %w", err)
		}
		entries, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				_ = os.Remove(filepath.Join(dir, sub, e.Name())) // torn write from a crash
				continue
			}
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
				b.used += info.Size()
			}
		}
	}
	return b, nil
}

func (b *SessionBlobs) pendingPath(f runner.Fence) string {
	return filepath.Join(b.dir, "pending", fmt.Sprintf("%s-%d", f.JobID, f.Generation))
}

func (b *SessionBlobs) sealedPath(ref string) (string, error) {
	job, gen, sum, err := runner.ParseStagedBundleRef(ref)
	if err != nil {
		return "", err
	}
	return filepath.Join(b.dir, "sealed", fmt.Sprintf("%s-%d-%s", job, gen, sum)), nil
}

// writeAtomic writes data to a temp file in dir, fsyncs it and renames it
// into place, then fsyncs the directory.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func fileSize(path string) int64 {
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}

func (b *SessionBlobs) Put(f runner.Fence, data []byte) error {
	n := int64(len(data))
	if n > b.perBlob {
		return runner.ErrSessionBlobTooLarge
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pendingPath(f)
	old := fileSize(p)
	if b.used-old+n > b.total {
		return runner.ErrSessionBlobsFull
	}
	if err := writeAtomic(p, data); err != nil {
		return fmt.Errorf("checkpoint: stage session bundle: %w", err)
	}
	b.used += n - old
	return nil
}

func (b *SessionBlobs) Get(f runner.Fence) ([]byte, bool) {
	data, err := os.ReadFile(b.pendingPath(f))
	return data, err == nil
}

func (b *SessionBlobs) Delete(f runner.Fence) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pendingPath(f)
	n := fileSize(p)
	if os.Remove(p) == nil {
		b.used -= n
	}
}

// Seal verifies the pending upload against the reported checksum and size
// and renames it into its immutable sealed path. Idempotent per ref.
func (b *SessionBlobs) Seal(f runner.Fence, checksum string, size int64) (string, error) {
	ref := runner.StagedBundleRef(f, checksum)
	dst, err := b.sealedPath(ref)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if data, err := os.ReadFile(dst); err == nil {
		if int64(len(data)) != size || engine.BundleChecksum(data) != checksum {
			return "", engine.ErrBundleChecksum
		}
		return ref, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("checkpoint: read sealed session bundle: %w", err)
	}
	data, err := os.ReadFile(b.pendingPath(f))
	if err != nil {
		return "", runner.ErrSessionBundleMissing
	}
	if int64(len(data)) != size || engine.BundleChecksum(data) != checksum {
		return "", engine.ErrBundleChecksum
	}
	if err := os.Rename(b.pendingPath(f), dst); err != nil {
		return "", fmt.Errorf("checkpoint: seal session bundle: %w", err)
	}
	if err := syncDir(filepath.Dir(dst)); err != nil {
		return "", err
	}
	if err := syncDir(filepath.Dir(b.pendingPath(f))); err != nil {
		return "", err
	}
	return ref, nil
}

// Open returns the sealed bytes, re-verifying them against the ref checksum.
func (b *SessionBlobs) Open(ref string) ([]byte, error) {
	p, err := b.sealedPath(ref)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", runner.ErrSessionBundleMissing, ref)
	}
	if _, _, sum, _ := runner.ParseStagedBundleRef(ref); engine.BundleChecksum(data) != sum {
		return nil, engine.ErrBundleChecksum
	}
	return data, nil
}

// GC removes sealed bundles that keep does not retain and pending uploads
// older than before. keep must consult every live reference: retained inbox
// results, pending turn intents, in-progress moves and committed sessions.
func (b *SessionBlobs) GC(ctx context.Context, before time.Time, keep func(ref string) bool) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	removed := 0
	sealed, err := os.ReadDir(filepath.Join(b.dir, "sealed"))
	if err != nil {
		return 0, err
	}
	for _, e := range sealed {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		// <uuid: 5 dash groups>-<gen>-<sum>
		parts := strings.SplitN(e.Name(), "-", 6)
		if len(parts) != 6 {
			continue
		}
		rest := strings.SplitN(parts[5], "-", 2)
		if len(rest) != 2 {
			continue
		}
		ref := fmt.Sprintf("staged:%s/%s/%s", strings.Join(parts[:5], "-"), rest[0], rest[1])
		if keep(ref) {
			continue
		}
		p := filepath.Join(b.dir, "sealed", e.Name())
		n := fileSize(p)
		if os.Remove(p) == nil {
			b.used -= n
			removed++
		}
	}
	pending, err := os.ReadDir(filepath.Join(b.dir, "pending"))
	if err != nil {
		return removed, err
	}
	for _, e := range pending {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue
		}
		p := filepath.Join(b.dir, "pending", e.Name())
		if os.Remove(p) == nil {
			b.used -= info.Size()
			removed++
		}
	}
	return removed, nil
}
