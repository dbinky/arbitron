package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// PendingDefinitionReader reads the journaled profile definitions that are not
// yet stored, without changing them. The set names the aliases whose definition
// is the bundled default's, as their seed record has it.
type PendingDefinitionReader interface {
	ReadPendingProfileDefinitions(ctx context.Context) ([]provider.Profile, map[string]bool, error)
}

// ProfileReadinessReader implements workflow.ProfileReadinessReader over the
// live profile cache and the pending seed journal. It reads connection metadata
// only: no probe, catalog fetch or credential.
type ProfileReadinessReader struct {
	cache   *ProfileCache
	pending PendingDefinitionReader
	bundled []provider.Profile
	store   provider.ConnectionStore
	gate    *provider.ExecutionGate
}

var _ workflow.ProfileReadinessReader = (*ProfileReadinessReader)(nil)

// NewProfileReadinessReader binds the reader's sources. The store may be nil,
// as for NewModelSnapshotter; every named connection is then missing.
func NewProfileReadinessReader(cache *ProfileCache, pending PendingDefinitionReader, bundled []provider.Profile, store provider.ConnectionStore, gate *provider.ExecutionGate) *ProfileReadinessReader {
	if cache == nil || pending == nil || gate == nil {
		panic("provider: NewProfileReadinessReader requires a cache, a pending reader and an execution gate")
	}
	return &ProfileReadinessReader{cache: cache, pending: pending, bundled: bundled, store: store, gate: gate}
}

// ProfileReadiness reads the named aliases under one execution read lease, so a
// seed cannot move from the journal to the store between the two reads. A
// stored profile wins over a pending definition.
func (r *ProfileReadinessReader) ProfileReadiness(ctx context.Context, aliases []string) (map[string]workflow.ProfileReadiness, error) {
	out := make(map[string]workflow.ProfileReadiness, len(aliases))
	err := r.gate.WithRead(ctx, func(ctx context.Context) error {
		pending, fromBundle, err := r.pending.ReadPendingProfileDefinitions(ctx)
		if err != nil {
			return fmt.Errorf("provider: reading pending profile definitions: %w", err)
		}
		journaled := make(map[string]provider.Profile, len(pending))
		for _, p := range pending {
			journaled[p.Alias] = p
		}
		stored := make(map[string]provider.Profile)
		for _, p := range r.cache.SnapshotAll() {
			stored[p.Alias] = p
		}
		for _, alias := range aliases {
			p, isStored := stored[alias]
			if !isStored {
				var ok bool
				if p, ok = journaled[alias]; !ok {
					continue
				}
			}
			readiness := workflow.ProfileReadiness{Kind: string(p.Kind)}
			missing, routeProvider, err := r.connection(ctx, p)
			if err != nil {
				return err
			}
			switch {
			case missing:
				readiness.MissingConnection = p.ConnectionRef
			case !isStored:
				readiness.UnresolvedFamily = r.family(p, routeProvider, fromBundle[alias])
			}
			out[alias] = readiness
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// connection reports whether p's named connection is confirmed missing, and
// otherwise its route provider.
func (r *ProfileReadinessReader) connection(ctx context.Context, p provider.Profile) (bool, string, error) {
	if p.ConnectionRef == "" {
		return false, "", nil
	}
	if r.store == nil {
		return true, "", nil
	}
	conn, err := r.store.Get(ctx, p.ConnectionRef)
	if errors.Is(err, provider.ErrConnectionNotFound) {
		return true, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("provider: profile %q connection: %w", p.Alias, err)
	}
	return false, conn.Provider, nil
}

// family names the vendor a pending definition needs: the followed vendor, else
// the vendor of its model, else, only when the definition is the bundled one,
// that of the bundled default. An override never borrows the bundled vendor.
func (r *ProfileReadinessReader) family(p provider.Profile, routeProvider string, fromBundle bool) string {
	if p.FollowTarget != nil && p.FollowTarget.Provider != "" {
		return p.FollowTarget.Provider
	}
	if family := modelidentity.ClassifyFamily(routeProvider, p.Model); family != modelidentity.FamilyUnresolved {
		return string(family)
	}
	for _, b := range r.bundled {
		if fromBundle && b.Alias == p.Alias && b.FollowTarget != nil {
			return b.FollowTarget.Provider
		}
	}
	return "its configured vendor"
}
