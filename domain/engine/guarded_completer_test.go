package engine_test

import (
	"context"
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
)

// guardedCompleter is the unit-test double of the production
// instance.InteractiveWaitCompleter (*sqlite.QueueRepo). It honours the same
// contract over the in-memory repositories: the guard "the run is still waiting
// at nodeID" is evaluated first, every write is applied all-or-nothing, and a
// refused guard or a failed write leaves the persisted records exactly as they
// were. Unit builders install it so the unit suite exercises the guarded atomic
// path production uses, never an unguarded fallback.
type guardedCompleter struct {
	instances instance.InstanceRepository
	nodes     instance.NodeExecutionRepository

	mu sync.Mutex
	// Failure injection.
	completeErr error // returned by CompleteInteractiveWaitAtNode before any write
	persistErr  error // returned by PersistInteractiveTurnAtNode before any write
	// beforeGuard runs just before the guard is evaluated: tests use it to land
	// an operator pause/cancel while a turn is streaming.
	beforeGuard func()
	// Observations.
	completes, persists, refusals int
}

func newGuardedCompleter(instances instance.InstanceRepository, nodes instance.NodeExecutionRepository) *guardedCompleter {
	return &guardedCompleter{instances: instances, nodes: nodes}
}

var _ instance.InteractiveWaitCompleter = (*guardedCompleter)(nil)

func (c *guardedCompleter) waiting(ctx context.Context, id uuid.UUID, nodeID string) (bool, error) {
	return c.atNode(ctx, id, nodeID, instance.StateWaiting)
}

// atNode mirrors the SQLite guard: the run is in one of states at nodeID.
// A reply is also recorded while paused there (owner decision G-37).
func (c *guardedCompleter) atNode(ctx context.Context, id uuid.UUID, nodeID string, states ...instance.State) (bool, error) {
	if c.beforeGuard != nil {
		c.beforeGuard()
	}
	inst, err := c.instances.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if inst.CurrentNodeID == nil || *inst.CurrentNodeID != nodeID {
		return false, nil
	}
	for _, st := range states {
		if inst.State == st {
			return true, nil
		}
	}
	return false, nil
}

// writeAtomically applies write; if it fails, restore puts back what it changed.
func (c *guardedCompleter) snapshotExec(ctx context.Context, exec *instance.NodeExecution) (*instance.NodeExecution, error) {
	before, err := c.nodes.GetByInstanceAndNode(ctx, exec.InstanceID, exec.NodeID)
	if err != nil {
		return nil, err
	}
	cp := *before
	return &cp, nil
}

func (c *guardedCompleter) CompleteInteractiveWaitAtNode(ctx context.Context, id uuid.UUID, nodeID string, variables map[string]any, exec *instance.NodeExecution) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.completeErr != nil {
		return false, c.completeErr
	}
	if exec == nil || nodeID == "" {
		return false, errors.New("guardedCompleter: node execution and node id are required")
	}
	ok, err := c.waiting(ctx, id, nodeID)
	if err != nil || !ok {
		if err == nil {
			c.refusals++
		}
		return false, err
	}
	pre, err := c.snapshotExec(ctx, exec)
	if err != nil {
		return false, err
	}
	if err := c.nodes.Update(ctx, exec); err != nil {
		return false, err
	}
	if err := c.instances.UpdateVariables(ctx, id, variables); err != nil {
		_ = c.nodes.Update(ctx, pre) // roll the record back
		return false, err
	}
	if err := c.instances.UpdateState(ctx, id, instance.StateQueued); err != nil {
		_ = c.nodes.Update(ctx, pre)
		return false, err
	}
	c.completes++
	return true, nil
}

func (c *guardedCompleter) PersistInteractiveTurnAtNode(ctx context.Context, id uuid.UUID, nodeID string, exec *instance.NodeExecution) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.persistErr != nil {
		return false, c.persistErr
	}
	if exec == nil || nodeID == "" {
		return false, errors.New("guardedCompleter: node execution and node id are required")
	}
	ok, err := c.atNode(ctx, id, nodeID, instance.StateWaiting, instance.StatePaused)
	if err != nil || !ok {
		if err == nil {
			c.refusals++
		}
		return false, err
	}
	if err := c.nodes.Update(ctx, exec); err != nil {
		return false, err
	}
	c.persists++
	return true, nil
}

func (c *guardedCompleter) counts() (completes, persists, refusals int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.completes, c.persists, c.refusals
}

// newGuardedConversationHandler is engine.NewConversationHandler plus the
// guarded completer production installs, over the same repositories.
func newGuardedConversationHandler(
	instances instance.InstanceRepository,
	nodes instance.NodeExecutionRepository,
	selector engine.InteractiveStreamSelector,
	resolver provider.ProfileResolver,
	bus engine.EventBus,
	queue engine.QueueManager,
) engine.ConversationHandler {
	h, _ := newGuardedConversationHandlerWith(instances, nodes, selector, resolver, bus, queue)
	return h
}

// newGuardedConversationHandlerWith also returns the completer for tests that
// inject refusals/failures or assert its writes.
func newGuardedConversationHandlerWith(
	instances instance.InstanceRepository,
	nodes instance.NodeExecutionRepository,
	selector engine.InteractiveStreamSelector,
	resolver provider.ProfileResolver,
	bus engine.EventBus,
	queue engine.QueueManager,
) (engine.ConversationHandler, *guardedCompleter) {
	h := engine.NewConversationHandler(instances, nodes, selector, resolver, bus, queue)
	completer := newGuardedCompleter(instances, nodes)
	h.(interface {
		SetWaitCompleter(instance.InteractiveWaitCompleter)
	}).SetWaitCompleter(completer)
	return h, completer
}
