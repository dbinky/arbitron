package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// AdoptedTurn retains the original live turn's output and completion evidence.
// The recovery coordinator, not the conversation handler, decides ownership.
type AdoptedTurn struct {
	Response, SessionID string
	Completions         []StepCompletion
	PreparedBundleRef   string
	Lease               TurnLease
	Identity            InteractiveTurnIdentity
}

// SessionRecoverer resumes accepted operations and moves idle pinned sessions.
type SessionRecoverer interface {
	RecoverSession(ctx context.Context, runID uuid.UUID, nodeID, reason, from string) error
	ResumePendingTurn(ctx context.Context, in TurnIntent, adopted *AdoptedTurn) error
}

var _ SessionRecoverer = (*conversationHandler)(nil)

var (
	ErrAdoptedTurnIncomplete = errors.New("engine: adopted turn lacks its exact completion receipts")
	ErrNotSessionTurnIntent  = errors.New("engine: intent kind is not resumed by the conversation handler")
)

type resumedTurnKey struct{}
type resumedTurn struct {
	intent  TurnIntent
	adopted *AdoptedTurn
}

func resumedTurnFrom(ctx context.Context) (resumedTurn, bool) {
	r, ok := ctx.Value(resumedTurnKey{}).(resumedTurn)
	return r, ok
}

type recoveredLeaseKey struct{}

// ContextWithRecoveredTurnLease hands proof-gated ownership to the normal turn
// path. Its first hold adopts and renews the lease instead of acquiring again.
func ContextWithRecoveredTurnLease(ctx context.Context, l TurnLease) context.Context {
	return context.WithValue(ctx, recoveredLeaseKey{}, l)
}

func recoveredTurnLeaseFrom(ctx context.Context) (TurnLease, bool) {
	l, ok := ctx.Value(recoveredLeaseKey{}).(TurnLease)
	return l, ok && l.Token != uuid.Nil
}

func (h *conversationHandler) resumeOrPersist(ctx context.Context, fresh TurnIntent) (TurnIntent, error) {
	if r, ok := resumedTurnFrom(ctx); ok {
		if r.intent.Kind != fresh.Kind || r.intent.LeaseKey != fresh.LeaseKey || r.intent.RunID != fresh.RunID || r.intent.NodeID != fresh.NodeID {
			return TurnIntent{}, fmt.Errorf("resume intent %s addresses another session operation: %w", r.intent.ID, ErrNotSessionTurnIntent)
		}
		return r.intent, nil
	}
	return fresh, h.persistIntent(ctx, fresh)
}

// RecoverSession moves only a still-waiting session pinned to from, under its
// own lease. It uses the committed accepted policy, never the current profile.
func (h *conversationHandler) RecoverSession(ctx context.Context, runID uuid.UUID, nodeID, reason, from string) error {
	if !AllowedMoveReason(reason) {
		return fmt.Errorf("recover session %s: reason %q: %w", runID, reason, ErrSessionMoveNotAllowed)
	}
	if h.mover == nil {
		return errors.New("conversation: RecoverSession requires SetSessionMover")
	}
	inst, err := h.instances.Get(ctx, runID)
	if errors.Is(err, instance.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recover session %s: %w", runID, err)
	}
	if inst.State != instance.StateWaiting || inst.CurrentNodeID == nil || *inst.CurrentNodeID != nodeID {
		return nil
	}
	ctx = identity.WithIdentity(ctx, identity.Identity{UserID: inst.OwnerID, Role: identity.RoleUser})
	_, _, _, group, err := h.loadAndValidate(ctx, runID)
	if errors.Is(err, instance.ErrNotInteractiveWait) {
		return nil
	}
	if err != nil {
		return err
	}
	// The in-process guard first, as every interactive operation takes it: with
	// no durable lease store it is the only thing keeping a move off a session
	// whose turn is streaming. Recovery is an operator path, so the maintenance
	// hold does not refuse it.
	if err := h.beginTurn(ctx, runID, false); err != nil {
		return err
	}
	defer h.endTurn(runID)
	ctx, hold, err := h.acquireTurn(ctx, runID, group)
	if err != nil {
		return err
	}
	defer hold.Release()
	// State and active resolution identity may have changed before acquisition.
	inst, currentNode, _, group, err := h.loadAndValidate(ctx, runID)
	if errors.Is(err, instance.ErrNotInteractiveWait) || errors.Is(err, instance.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if currentNode != nodeID {
		return nil
	}
	exec, err := h.sessionExecution(ctx, runID, nodeID, group)
	if err != nil {
		return err
	}
	if exec.SessionPinRunner == nil || *exec.SessionPinRunner != from {
		return nil
	}
	accepted, ok := exec.LLMConversation[ConversationKeyAcceptedTurnBinding]
	if !ok || h.bindings == nil {
		return fmt.Errorf("recover session %s: %w: no committed accepted binding or restorer", runID, ErrSessionRestoreFailed)
	}
	var snap AcceptedTurnBinding
	b, err := json.Marshal(accepted)
	if err != nil {
		return fmt.Errorf("recover session %s: accepted binding: %w", runID, err)
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return fmt.Errorf("recover session %s: accepted binding: %w", runID, err)
	}
	binding, err := h.bindings.RestoreTurnBinding(ctx, snap)
	if err != nil {
		return fmt.Errorf("recover session %s: %w", runID, err)
	}
	workDir, _ := inst.Variables[ReservedVarWorkspace].(string)
	var resourceID uuid.UUID
	if group != nil {
		workDir = group.workDir
		if id, ok := GroupResolutionIdentityOf(group.exec.LLMConversation); ok {
			resourceID = ResolutionResourceID(id)
		}
	}
	sid, _ := StepIdentityFromContext(ctx)
	res, err := h.mover.MoveSession(ctx, hold.Lease(), SessionMoveRequest{
		RunID: runID, InvocationID: sid.InvocationID, ExecutionID: exec.ID, NodeID: nodeID,
		TurnIndex: userTurnCount(parseConversation(exec.LLMConversation)), Reason: reason, From: from,
		Binding: binding, WorkDir: workDir, ResourceID: resourceID, RestoreWorkspace: true,
	})
	if err != nil {
		return err
	}
	lease := hold.Lease()
	lease.Generation = res.Generation
	hold.Adopt(lease)
	return nil
}

// ResumePendingTurn reuses the durable operation and its recovered lease. A
// retained remote result supplies the original receipts instead of redispatch.
func (h *conversationHandler) ResumePendingTurn(ctx context.Context, in TurnIntent, adopted *AdoptedTurn) error {
	switch in.Kind {
	case TurnIntentMessage, TurnIntentEnd, TurnIntentAbandon:
	default:
		return fmt.Errorf("resume intent %s (kind %q): %w", in.ID, in.Kind, ErrNotSessionTurnIntent)
	}
	if adopted != nil && len(adopted.Completions) == 0 {
		return fmt.Errorf("resume intent %s: %w", in.ID, ErrAdoptedTurnIncomplete)
	}
	inst, err := h.instances.Get(ctx, in.RunID)
	if err != nil {
		return fmt.Errorf("resume intent %s: %w", in.ID, err)
	}
	ctx = identity.WithIdentity(ctx, identity.Identity{UserID: inst.OwnerID, Role: identity.RoleUser})
	ctx = context.WithValue(ctx, resumedTurnKey{}, resumedTurn{intent: in, adopted: adopted})
	switch in.Kind {
	case TurnIntentMessage:
		return h.HandleMessage(ctx, in.RunID, in.Message)
	case TurnIntentEnd:
		_, err := h.EndSession(ctx, in.RunID)
		return err
	default:
		return h.AbandonSession(ctx, in.RunID)
	}
}
