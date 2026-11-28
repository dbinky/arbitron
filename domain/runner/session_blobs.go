package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
)

// TransferSessionData is the transfer-token direction for session bundle
// bytes (PUT/GET /api/v1/runners/transfers/sessions/{jobId}).
const TransferSessionData = "session"

var (
	ErrSessionBlobTooLarge = errors.New("runner: session bundle exceeds the transfer limit")
	ErrSessionBlobsFull    = errors.New("runner: session bundle staging is full")
)

// SessionBlobs stages session bundle bytes in memory, keyed by the exact job
// fence that may read or write them. The hub stages imports before the offer
// and deletes them when the op ends; the transfer handler stages exports.
type SessionBlobs struct {
	mu      sync.Mutex
	perBlob int64
	total   int64
	used    int64
	m       map[Fence][]byte
	sealed  map[string][]byte
}

// NewSessionBlobs bounds one bundle to perBlob bytes and all staged bundles
// together to total bytes.
func NewSessionBlobs(perBlob, total int64) *SessionBlobs {
	if perBlob <= 0 || total <= 0 || perBlob > total {
		panic("runner: NewSessionBlobs requires 0 < perBlob <= total")
	}
	return &SessionBlobs{perBlob: perBlob, total: total, m: map[Fence][]byte{}}
}

func (b *SessionBlobs) Put(f Fence, data []byte) error {
	n := int64(len(data))
	if n > b.perBlob {
		return ErrSessionBlobTooLarge
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	old := int64(len(b.m[f]))
	if b.used-old+n > b.total {
		return ErrSessionBlobsFull
	}
	b.m[f] = bytes.Clone(data)
	b.used += n - old
	return nil
}

func (b *SessionBlobs) Get(f Fence) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d, ok := b.m[f]
	return bytes.Clone(d), ok
}

func (b *SessionBlobs) Delete(f Fence) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used -= int64(len(b.m[f]))
	delete(b.m, f)
}

// ErrSessionBundleMissing means no uploaded bytes or sealed artifact exists.
var ErrSessionBundleMissing = errors.New("runner: session bundle was not uploaded")

// SessionStaging seals an exact job's verified upload into a durable immutable ref.
type SessionStaging interface {
	Put(f Fence, data []byte) error
	Get(f Fence) ([]byte, bool)
	Delete(f Fence)
	Seal(f Fence, checksum string, size int64) (string, error)
	Open(ref string) ([]byte, error)
	GC(ctx context.Context, before time.Time, keep func(ref string) bool) (int, error)
}

// StagedBundleRef names a sealed bundle: staged:<jobID>/<generation>/<checksum>.
func StagedBundleRef(f Fence, checksum string) string {
	return fmt.Sprintf("staged:%s/%d/%s", f.JobID, f.Generation, checksum)
}

// ParseStagedBundleRef validates and splits a staged ref.
func ParseStagedBundleRef(ref string) (uuid.UUID, int64, string, error) {
	rest, ok := strings.CutPrefix(ref, "staged:")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 3 {
		return uuid.Nil, 0, "", fmt.Errorf("%w: malformed staged ref %q", ErrSessionBundleMissing, ref)
	}
	job, err := uuid.Parse(parts[0])
	gen, gerr := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || gerr != nil || gen < 1 || len(parts[2]) != 64 || strings.Trim(parts[2], "0123456789abcdef") != "" {
		return uuid.Nil, 0, "", fmt.Errorf("%w: malformed staged ref %q", ErrSessionBundleMissing, ref)
	}
	return job, gen, parts[2], nil
}

// Seal verifies the upload and retains it under its immutable ref.
func (b *SessionBlobs) Seal(f Fence, checksum string, size int64) (string, error) {
	ref := StagedBundleRef(f, checksum)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sealed == nil {
		b.sealed = map[string][]byte{}
	}
	if data, ok := b.sealed[ref]; ok {
		if int64(len(data)) != size || engine.BundleChecksum(data) != checksum {
			return "", engine.ErrBundleChecksum
		}
		return ref, nil
	}
	data, ok := b.m[f]
	if !ok {
		return "", ErrSessionBundleMissing
	}
	if int64(len(data)) != size || engine.BundleChecksum(data) != checksum {
		return "", engine.ErrBundleChecksum
	}
	b.sealed[ref] = data
	delete(b.m, f)
	return ref, nil
}

// Open returns bytes of a sealed bundle.
func (b *SessionBlobs) Open(ref string) ([]byte, error) {
	if _, _, _, err := ParseStagedBundleRef(ref); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.sealed[ref]
	if !ok {
		return nil, ErrSessionBundleMissing
	}
	return bytes.Clone(data), nil
}

// GC drops sealed refs not retained by keep in this in-memory test double.
func (b *SessionBlobs) GC(_ context.Context, _ time.Time, keep func(string) bool) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for ref, data := range b.sealed {
		if !keep(ref) {
			b.used -= int64(len(data))
			delete(b.sealed, ref)
			n++
		}
	}
	return n, nil
}
