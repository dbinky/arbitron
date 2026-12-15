package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
)

// InteractiveTurnService accepts detached messages and reads their durable,
// correlated results. Synchronous callers can capture the same result directly.
type InteractiveTurnService interface {
	AcceptMessage(ctx context.Context, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error)
	TurnResult(ctx context.Context, instanceID, turnID uuid.UUID) (instance.InteractiveTurn, error)
	History(ctx context.Context, instanceID uuid.UUID) (InteractiveHistory, error)
	SendMessageSync(ctx context.Context, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error)
	SetLifetimeContext(ctx context.Context)
}

// InteractiveHistory is the current session, not a substitute for a receipt.
type InteractiveHistory struct {
	InstanceID   uuid.UUID
	NodeID       string
	Conversation map[string]any
}

var (
	// ErrTurnServiceNotStarted rejects detached sends without live server wiring.
	ErrTurnServiceNotStarted = errors.New("interactive turns are not available until the server has started")
	// ErrEmptyMessage rejects empty or whitespace-only message content.
	ErrEmptyMessage = errors.New("interactive message content is empty")
)

const (
	turnCodeNotFound           = "NOT_FOUND"
	turnCodeForbidden          = "FORBIDDEN"
	turnCodeNotInteractiveWait = "NOT_INTERACTIVE_WAIT"
	turnCodeConflict           = "CONFLICT"
	turnCodeUpstream           = "UPSTREAM_ERROR"
	turnCodeInterrupted        = "TURN_INTERRUPTED"
	turnCodeInternal           = "INTERNAL_ERROR"
)

// Messages preserve the websocket's existing wire text.
const (
	turnMsgNotFound   = "Session not found"
	turnMsgNotWaiting = "No active interactive session"
	turnMsgInProgress = "A turn is already in progress; wait for the current response before sending again."
	turnMsgDefault    = "An error occurred processing your request"
	turnMsgHeld       = "The server is held for maintenance; try again after it is released."
)

// Outcome writes survive request/shutdown cancellation but remain bounded.
const turnStoreTimeout = 10 * time.Second

var _ InteractiveTurnService = (*conversationHandler)(nil)

// turnUpstreamError preserves legacy error text and the errors.Is chain while
// distinguishing provider/stream and malformed model-output failures.
type turnUpstreamError struct{ err error }

func (e *turnUpstreamError) Error() string { return e.err.Error() }
func (e *turnUpstreamError) Unwrap() error { return e.err }

// ClassifyTurnFailure returns stable codes and the existing websocket's safe
// messages. Cancellation takes precedence even when a provider wraps it.
// TurnCodeMaintenanceHold is the client code of a send refused while the server
// is held for maintenance: temporary, so a client may retry after the release.
const TurnCodeMaintenanceHold = "MAINTENANCE_HOLD"

func ClassifyTurnFailure(err error) (code, message string) {
	var upstream *turnUpstreamError
	switch {
	case err == nil:
		return "", ""
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return turnCodeInterrupted, turnMsgDefault
	case errors.Is(err, ErrMaintenanceHold):
		return TurnCodeMaintenanceHold, turnMsgHeld
	case errors.Is(err, instance.ErrNotFound):
		return turnCodeNotFound, turnMsgNotFound
	case errors.Is(err, instance.ErrForbidden):
		return turnCodeForbidden, turnMsgDefault
	case errors.Is(err, instance.ErrNotInteractiveWait):
		return turnCodeNotInteractiveWait, turnMsgNotWaiting
	case errors.Is(err, instance.ErrInteractiveTurnInProgress):
		return turnCodeConflict, turnMsgInProgress
	case errors.As(err, &upstream):
		return turnCodeUpstream, turnMsgDefault
	default:
		return turnCodeInternal, turnMsgDefault
	}
}

// SetTurnStore installs the composition root's durable receipt repository.
func (h *conversationHandler) SetTurnStore(repo instance.InteractiveTurnRepository) {
	if repo == nil {
		panic("engine: conversation SetTurnStore requires a non-nil repository")
	}
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	h.turns = repo
}

// SetLifetimeContext installs the server cancellation source for detached turns.
func (h *conversationHandler) SetLifetimeContext(ctx context.Context) {
	if ctx == nil {
		panic("engine: conversation SetLifetimeContext requires a non-nil context")
	}
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	h.lifetime = ctx
}

// WaitDetachedTurns closes admission before joining accepted turns. Cancel the
// lifetime before calling it and keep the repository open until it returns.
func (h *conversationHandler) WaitDetachedTurns(timeout time.Duration) bool {
	h.turnMu.Lock()
	h.closing = true
	h.turnMu.Unlock()
	done := make(chan struct{})
	go func() { h.detached.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (h *conversationHandler) turnStore() instance.InteractiveTurnRepository {
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	return h.turns
}

// reserveDetached serializes admission with joining, including synchronous
// validation/storage before the detached goroutine has been launched.
func (h *conversationHandler) reserveDetached() (context.Context, instance.InteractiveTurnRepository, error) {
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	if h.turns == nil || h.lifetime == nil || h.closing || h.lifetime.Err() != nil {
		return nil, nil, ErrTurnServiceNotStarted
	}
	h.detached.Add(1)
	return h.lifetime, h.turns, nil
}

func (h *conversationHandler) AcceptMessage(ctx context.Context, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error) {
	lifetime, store, err := h.reserveDetached()
	if err != nil {
		return instance.InteractiveTurn{}, err
	}
	launched := false
	defer func() {
		if !launched {
			h.detached.Done()
		}
	}()
	if strings.TrimSpace(content) == "" {
		return instance.InteractiveTurn{}, ErrEmptyMessage
	}
	_, target, err := h.claimTurn(ctx, instanceID)
	if err != nil {
		return instance.InteractiveTurn{}, err
	}
	turn, err := recordAcceptedTurn(ctx, store, instanceID, target)
	if err != nil {
		h.endTurn(instanceID)
		return instance.InteractiveTurn{}, err
	}
	// The turn outlives the request but not its lease: it runs under the lease
	// context (request values, no request cancellation) and stops on a lost
	// lease or on the handler's lifetime.
	detachedCtx, cancel := detachedLeaseContext(target.leaseCtx, lifetime)
	h.attachTurn(instanceID, cancel)
	launched = true
	go h.runAcceptedTurn(detachedCtx, cancel, store, turn, target, content)
	return turn, nil
}

// SendMessageSync captures the result before releasing the turn guard; failure
// is returned directly rather than published as an interactive.error event.
func (h *conversationHandler) SendMessageSync(ctx context.Context, instanceID uuid.UUID, content string) (instance.InteractiveTurn, error) {
	store := h.turnStore()
	if store == nil {
		return instance.InteractiveTurn{}, ErrTurnServiceNotStarted
	}
	if strings.TrimSpace(content) == "" {
		return instance.InteractiveTurn{}, ErrEmptyMessage
	}
	runCtx, target, err := h.claimTurn(ctx, instanceID)
	if err != nil {
		return instance.InteractiveTurn{}, err
	}
	defer h.endTurn(instanceID)
	runCtx, cancel := context.WithCancel(runCtx)
	defer cancel()
	h.attachTurn(instanceID, cancel)
	turn, err := recordAcceptedTurn(ctx, store, instanceID, target)
	if err != nil {
		return instance.InteractiveTurn{}, err
	}
	var captured *instance.InteractiveTurn
	runErr := h.runTurn(runCtx, instanceID, target, content, func(out turnOutcome) error {
		done, err := completeTurn(runCtx, store, turn, out)
		if err == nil {
			captured = &done
		}
		return err
	})
	if runErr != nil {
		failed, storeErr := h.failTurn(runCtx, store, turn, target, interruptedCause(runCtx, runErr), false)
		return failed, errors.Join(runErr, storeErr)
	}
	if captured == nil {
		return instance.InteractiveTurn{}, fmt.Errorf("conversation: turn %s finished without a captured result", turn.ID)
	}
	return *captured, nil
}

func (h *conversationHandler) TurnResult(ctx context.Context, instanceID, turnID uuid.UUID) (instance.InteractiveTurn, error) {
	store := h.turnStore()
	if store == nil {
		return instance.InteractiveTurn{}, ErrTurnServiceNotStarted
	}
	if _, err := h.viewableInstance(ctx, instanceID); err != nil {
		return instance.InteractiveTurn{}, err
	}
	turn, err := store.Get(ctx, instanceID, turnID)
	if err != nil {
		return instance.InteractiveTurn{}, fmt.Errorf("conversation: turn %s: %w", turnID, err)
	}
	return *turn, nil
}

// History uses visibility, not intervention rights, and reads the session row
// rather than a parallel group's wait trace. Results do not depend on this read.
func (h *conversationHandler) History(ctx context.Context, instanceID uuid.UUID) (InteractiveHistory, error) {
	inst, err := h.viewableInstance(ctx, instanceID)
	if err != nil {
		return InteractiveHistory{}, err
	}
	if inst.CurrentNodeID == nil || *inst.CurrentNodeID == "" {
		return InteractiveHistory{}, fmt.Errorf("conversation: instance %s has no current node: %w", instanceID, instance.ErrNotInteractiveWait)
	}
	nodeID := *inst.CurrentNodeID
	node, err := FindNodeByID(inst.WorkflowSnapshot, nodeID)
	if err != nil {
		return InteractiveHistory{}, fmt.Errorf("conversation: %w", err)
	}
	var exec *instance.NodeExecution
	switch {
	case workflow.IsInteractive(node.Type):
		exec, err = h.nodeExecs.GetByInstanceAndNode(ctx, instanceID, nodeID)
		if errors.Is(err, instance.ErrNotFound) {
			return InteractiveHistory{}, fmt.Errorf("conversation: instance %s node %s has no conversation yet: %w", instanceID, nodeID, instance.ErrNotInteractiveWait)
		}
		if err != nil {
			return InteractiveHistory{}, fmt.Errorf("conversation: load node execution: %w", err)
		}
	case node.Type == workflow.NodeTypeParallelGroup:
		exec, err = latestNodeExecution(ctx, h.nodeExecs, instanceID, nodeID)
		if err != nil {
			return InteractiveHistory{}, fmt.Errorf("conversation: load node execution: %w", err)
		}
		if exec == nil {
			return InteractiveHistory{}, fmt.Errorf("conversation: parallel_group %q has no session record: %w", nodeID, instance.ErrNotInteractiveWait)
		}
		if _, ok := GroupResolutionIdentityOf(exec.LLMConversation); !ok {
			return InteractiveHistory{}, fmt.Errorf("conversation: parallel_group %q has no conflict-resolution session: %w", nodeID, instance.ErrNotInteractiveWait)
		}
	default:
		return InteractiveHistory{}, fmt.Errorf("conversation: node %s is not interactive (type: %s): %w", nodeID, node.Type, instance.ErrNotInteractiveWait)
	}
	conv := exec.LLMConversation
	if conv == nil {
		conv = map[string]any{}
	}
	return InteractiveHistory{InstanceID: instanceID, NodeID: nodeID, Conversation: conv}, nil
}

func (h *conversationHandler) viewableInstance(ctx context.Context, instanceID uuid.UUID) (*instance.Instance, error) {
	inst, err := h.instances.Get(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("conversation: load instance: %w", err)
	}
	if inst == nil || !canView(ctx, inst) {
		return nil, fmt.Errorf("conversation: instance %s: %w", instanceID, instance.ErrNotFound)
	}
	return inst, nil
}

func recordAcceptedTurn(ctx context.Context, store instance.InteractiveTurnRepository, instanceID uuid.UUID, target turnTarget) (instance.InteractiveTurn, error) {
	turn := instance.InteractiveTurn{
		ID:              uuid.New(),
		InstanceID:      instanceID,
		NodeID:          target.nodeID,
		NodeExecutionID: target.nodeExec.ID,
		Status:          instance.TurnPending,
		CreatedAt:       time.Now().UTC().Truncate(time.Second),
	}
	if err := store.Create(ctx, &turn); err != nil {
		return instance.InteractiveTurn{}, fmt.Errorf("conversation: record accepted turn: %w", err)
	}
	return turn, nil
}

// turnSlot is the per-instance in-flight guard value. It also carries the
// turn's cancel, so a committed run cancel reaches a turn whose context
// is detached from the request. An interrupt that arrives before the turn
// attaches its cancel is remembered and applied on attach.
type turnSlot struct {
	mu          sync.Mutex
	interrupted bool
	cancel      context.CancelFunc
	// lease is the durable turn lease claimTurn took for this operation; the
	// slot owns it, so every endTurn releases it exactly once.
	lease *turnLeaseHold
	// cleanups release what claimTurn tied to the caller (its context bridge).
	cleanups []func()
}

func (s *turnSlot) addCleanup(f func()) {
	s.mu.Lock()
	s.cleanups = append(s.cleanups, f)
	s.mu.Unlock()
}

func (s *turnSlot) runCleanups() {
	s.mu.Lock()
	fs := s.cleanups
	s.cleanups = nil
	s.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

func (s *turnSlot) setLease(l *turnLeaseHold) {
	s.mu.Lock()
	s.lease = l
	s.mu.Unlock()
}

func (s *turnSlot) releaseLease() {
	s.mu.Lock()
	l := s.lease
	s.lease = nil
	s.mu.Unlock()
	if l != nil {
		l.Release()
	}
}

func (s *turnSlot) attach(cancel context.CancelFunc) {
	s.mu.Lock()
	s.cancel = cancel
	fire := s.interrupted
	s.mu.Unlock()
	if fire {
		cancel()
	}
}

func (s *turnSlot) interrupt() {
	s.mu.Lock()
	s.interrupted = true
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// turnSlotFor returns the instance's registered turn slot, or nil. The slot's
// own mutex orders attach and interrupt, so turnMu is held only for the lookup
// and never while a cancel runs.
func (h *conversationHandler) turnSlotFor(instanceID uuid.UUID) *turnSlot {
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	return h.turnInProgress[instanceID]
}

// attachTurn binds the claimed turn's cancel to the guard claimTurn stored.
func (h *conversationHandler) attachTurn(instanceID uuid.UUID, cancel context.CancelFunc) {
	if slot := h.turnSlotFor(instanceID); slot != nil {
		slot.attach(cancel)
	}
}

// InterruptTurn cancels the instance's in-flight turn, if any; the turn then
// stores TURN_INTERRUPTED. The engine calls it after committing a cancel
// (never a pause, G-37). claimTurn stores the slot before re-reading state, so a turn racing
// that write either sees the new state or is interrupted here.
func (h *conversationHandler) InterruptTurn(instanceID uuid.UUID) {
	if slot := h.turnSlotFor(instanceID); slot != nil {
		slot.interrupt()
	}
}

// detachedLeaseContext runs a detached turn under its lease context: cancelled
// when the lease is lost (cause kept for turnLeaseErr) or when lifetime ends.
func detachedLeaseContext(lease, lifetime context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(lease)
	stop := context.AfterFunc(lifetime, func() { cancel(context.Canceled) })
	return ctx, func() { stop(); cancel(nil) }
}

func (h *conversationHandler) runAcceptedTurn(ctx context.Context, cancel context.CancelFunc, store instance.InteractiveTurnRepository, turn instance.InteractiveTurn, target turnTarget, content string) {
	defer h.detached.Done()
	defer cancel()
	defer h.endTurn(turn.InstanceID)
	err := h.runTurn(ctx, turn.InstanceID, target, content, func(out turnOutcome) error {
		_, err := completeTurn(ctx, store, turn, out)
		return err
	})
	if err != nil {
		if _, storeErr := h.failTurn(ctx, store, turn, target, interruptedCause(ctx, err), true); storeErr != nil {
			slog.Error("interactive turn remains pending for restart recovery", "instanceID", turn.InstanceID, "turnID", turn.ID, "code", turnCodeInternal)
		}
	}
}

func interruptedCause(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil && !errors.Is(err, cerr) {
		return errors.Join(err, cerr)
	}
	return err
}

func completeTurn(ctx context.Context, store instance.InteractiveTurnRepository, turn instance.InteractiveTurn, out turnOutcome) (instance.InteractiveTurn, error) {
	reply := out.reply
	now := time.Now().UTC().Truncate(time.Second)
	turn.Status = instance.TurnCompleted
	turn.Reply = &reply
	turn.SessionCompleted = out.sessionCompleted
	turn.Output = out.output
	turn.CompletedAt = &now
	storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnStoreTimeout)
	defer cancel()
	if err := store.Complete(storeCtx, &turn); err != nil {
		return instance.InteractiveTurn{}, fmt.Errorf("conversation: record completed turn: %w", err)
	}
	return turn, nil
}

// failTurn publishes only a durably stored failure; a permanent storage outage
// leaves the pending row recoverable at restart, without inventing an outcome.
func (h *conversationHandler) failTurn(ctx context.Context, store instance.InteractiveTurnRepository, turn instance.InteractiveTurn, target turnTarget, cause error, publish bool) (instance.InteractiveTurn, error) {
	code, message := ClassifyTurnFailure(cause)
	now := time.Now().UTC().Truncate(time.Second)
	turn.Status = instance.TurnFailed
	turn.ErrorCode = code
	turn.ErrorMessage = message
	turn.CompletedAt = &now
	if code == turnCodeInternal || code == turnCodeUpstream {
		slog.Error("interactive turn failed", "instanceID", turn.InstanceID, "turnID", turn.ID, "code", code)
	}
	storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnStoreTimeout)
	defer cancel()
	if err := store.Fail(storeCtx, turn.ID, code, message, now); err != nil {
		return instance.InteractiveTurn{}, fmt.Errorf("conversation: record failed turn: %w", err)
	}
	if publish {
		data := map[string]any{"message": message, "code": code, "turnId": turn.ID.String()}
		// Carry the accepted turn identity, as the synchronous stream's error
		// frame does, so a client can match the failure to its turn.
		var turnErr *InteractiveTurnError
		if errors.As(cause, &turnErr) {
			id := turnErr.TurnIdentity()
			data["instanceId"], data["nodeId"] = id.RunID.String(), id.NodeID
			data["invocationId"], data["requestId"] = id.InvocationID.String(), id.RequestID.String()
			data["turnIndex"], data["generation"] = id.TurnIndex, id.Generation
		}
		conversationEvents(h.eventBus, target.nodeExec.LLMConversation, target.nodeID).Publish(turn.InstanceID, Event{
			Type:      EventTypeInteractiveError,
			Timestamp: time.Now(),
			Data:      data,
		})
	}
	return turn, nil
}
