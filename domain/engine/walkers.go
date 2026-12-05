package engine

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

// WalkerInfo describes one live walker registration: the instance it drives,
// the node it is executing (empty between nodes), and when it registered.
type WalkerInfo struct {
	InstanceID uuid.UUID
	NodeID     string
	NodeType   string
	Since      time.Time
}

// Walkers reports every walker registration this runtime is currently driving,
// sorted by Since then InstanceID. Registrations are tracked by identity, so
// two walkers under one instance id (a predecessor still inside its node and a
// successor admitted by Resume or Retry) are both listed until each exits.
//
// A registration is live from the running transition that created it until its
// walker has finished everything it does on exit, including panic recovery and
// the terminal write; deregistration is the walker's last deferred step. A
// cancelled or paused walker still inside a node stays listed until the node
// returns. A walker that parks on a pause removes its registration when it
// parks.
//
// The report is a point-in-time observation of THE ONE serving runtime: walker
// ownership is process-local, and nothing enforces a single runtime per
// database yet.
func (e *Engine) Walkers() []WalkerInfo {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	out := make([]WalkerInfo, 0, len(e.registrations))
	for reg := range e.registrations {
		out = append(out, WalkerInfo{
			InstanceID: reg.instanceID,
			NodeID:     reg.nodeID,
			NodeType:   reg.nodeType,
			Since:      reg.since,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].InstanceID.String() < out[j].InstanceID.String()
	})
	return out
}

// setWalkerNode records the node the walker carried by ctx is executing. It is
// a no-op for a context with no registration. Guarded by walkersMu so a read
// (Walkers) can never observe a half-written node.
func (e *Engine) setWalkerNode(ctx context.Context, nodeID, nodeType string) {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	if reg, _ := ctx.Value(walkerRegKey{}).(*walkerReg); reg != nil {
		reg.nodeID, reg.nodeType = nodeID, nodeType
	}
}

// clearWalkerNode marks the walker carried by ctx as between nodes. It is a
// no-op for a context with no registration.
func (e *Engine) clearWalkerNode(ctx context.Context) {
	e.walkersMu.Lock()
	defer e.walkersMu.Unlock()
	if reg, _ := ctx.Value(walkerRegKey{}).(*walkerReg); reg != nil {
		reg.nodeID, reg.nodeType = "", ""
	}
}
