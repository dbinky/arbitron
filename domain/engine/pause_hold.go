package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// ErrPauseHoldReplaced reports that a keyed resume no longer matches the run's
// current pause: the run is not paused, carries a different (or no) hold key,
// or was cascade-paused and must be resumed through its ancestor. It wraps
// instance.ErrNotPaused so the existing not-paused conflict mapping applies.
var ErrPauseHoldReplaced = fmt.Errorf("pause hold was replaced: %w", instance.ErrNotPaused)

// PauseHoldStore is the durable keyed-pause port the engine uses for the named
// keyed pause/resume and the keyed cascade. *sqlite.InstanceRepo satisfies it.
type PauseHoldStore interface {
	// PauseHeld conditionally moves a running or waiting named run to paused,
	// writes key, and clears stale cascade marker and saved prior state.
	PauseHeld(ctx context.Context, id uuid.UUID, key string) error
	// ClearPauseHold clears a paused row's key and cascade marker/prior state,
	// leaving state and updated_at alone. It reports whether a key was cleared.
	ClearPauseHold(ctx context.Context, id uuid.UUID) (bool, error)
	// RestorePausedHeld conditionally restores a paused row when it still
	// carries key. The named form (by == nil) requires no cascade marker; the
	// descendant form requires by's marker and consumes both marker fields.
	RestorePausedHeld(ctx context.Context, id uuid.UUID, key string, by *uuid.UUID, restore instance.PauseRestore) error
	// PauseHoldOf reads the run's nullable key.
	PauseHoldOf(ctx context.Context, id uuid.UUID) (*string, error)
	// MarkCascadePausedHeld conditionally pauses an eligible descendant with
	// key and by's cascade marker/saved prior state.
	MarkCascadePausedHeld(ctx context.Context, id, by uuid.UUID, key string) (bool, error)
	// CascadePauseFromHeld reads a paused descendant's saved prior state when
	// its key and ancestor marker match, leaving the row intact.
	CascadePauseFromHeld(ctx context.Context, id, by uuid.UUID, key string) (instance.State, bool, error)
}

// SetPauseHoldStore wires the durable keyed-pause storage. Nil is rejected;
// an engine without a store simply has not had one installed and rejects keyed
// calls without mutation while plain pause/resume keep working.
func (e *Engine) SetPauseHoldStore(store PauseHoldStore) {
	if store == nil {
		panic("engine: SetPauseHoldStore requires a non-nil PauseHoldStore")
	}
	e.pauseHold = store
}

// terminalCallbackDeferral carries child-terminal callbacks collected while
// Pause/Resume/PauseHold/ResumeHold hold interventionMu. They are drained after
// the lock is released so a group terminal handler may re-enter the engine.
type terminalCallbackDeferral struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

type terminalCallbackDeferralKey struct{}

func withTerminalDeferrals(ctx context.Context) (context.Context, *terminalCallbackDeferral) {
	d := &terminalCallbackDeferral{}
	return context.WithValue(ctx, terminalCallbackDeferralKey{}, d), d
}

func (d *terminalCallbackDeferral) add(id uuid.UUID) {
	d.mu.Lock()
	d.ids = append(d.ids, id)
	d.mu.Unlock()
}

func (d *terminalCallbackDeferral) drain(e *Engine) {
	if d == nil {
		return
	}
	d.mu.Lock()
	ids := append([]uuid.UUID(nil), d.ids...)
	d.mu.Unlock()
	for _, id := range ids {
		e.OnChildTerminal(context.Background(), id)
	}
}

// notifyChildTerminal appends id to the operation's deferral list when the
// context carries one; otherwise it notifies immediately through the existing
// detached background context.
func (e *Engine) notifyChildTerminal(ctx context.Context, id uuid.UUID) {
	if ctx != nil {
		if d, ok := ctx.Value(terminalCallbackDeferralKey{}).(*terminalCallbackDeferral); ok && d != nil {
			d.add(id)
			return
		}
	}
	e.OnChildTerminal(context.Background(), id)
}

// PauseHold pauses a named running or waiting run under key and cascades that
// key to every descendant it newly pauses. An already-paused run, including a
// cascade-paused one, is refused with instance.ErrNotRunning.
func (e *Engine) PauseHold(ctx context.Context, instanceID uuid.UUID, key string) error {
	e.interventionMu.Lock()
	ctx, callbacks := withTerminalDeferrals(ctx)
	err := e.pauseHoldLocked(ctx, instanceID, key)
	e.interventionMu.Unlock()
	callbacks.drain(e)
	return err
}

func (e *Engine) pauseHoldLocked(ctx context.Context, instanceID uuid.UUID, key string) error {
	inst, err := e.authorizeIntervention(ctx, instanceID)
	if err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("pausing instance %s with a hold: pause hold key is empty", instanceID)
	}
	if e.pauseHold == nil {
		return fmt.Errorf("pausing instance %s with a hold: pause hold store is not configured: %w", instanceID, instance.ErrNotRunning)
	}
	if err := e.pauseHold.PauseHeld(ctx, instanceID, key); err != nil {
		return err
	}
	e.eventBus.Publish(instanceID, Event{
		Type:      "instance.paused",
		Timestamp: time.Now(),
	})
	if inst.State == instance.StateRunning {
		e.queueManager.NotifyCapacityFreed(context.Background())
	}
	e.recordIntervention(ctx, inst, instance.ActionPause, nil)
	e.cascadePause(context.WithoutCancel(ctx), instanceID, instanceID, key, map[uuid.UUID]bool{instanceID: true})
	return nil
}

// ResumeHold resumes a named pause only while the run still carries key and
// has no cascade marker. The restoring write rechecks the key; a zero-row
// write maps to ErrPauseHoldReplaced while the row is still paused and to
// instance.ErrNotPaused after the run has left paused.
func (e *Engine) ResumeHold(ctx context.Context, instanceID uuid.UUID, key string) error {
	e.interventionMu.Lock()
	ctx, callbacks := withTerminalDeferrals(ctx)
	err := e.resumeHoldLocked(ctx, instanceID, key)
	e.interventionMu.Unlock()
	callbacks.drain(e)
	return err
}

func (e *Engine) resumeHoldLocked(ctx context.Context, instanceID uuid.UUID, key string) error {
	inst, err := e.authorizeIntervention(ctx, instanceID)
	if err != nil {
		return err
	}
	if inst.State != instance.StatePaused {
		return fmt.Errorf("instance %s is not paused (state: %s): %w", instanceID, inst.State, instance.ErrNotPaused)
	}
	if e.pauseHold == nil {
		return fmt.Errorf("instance %s: pause hold store is not configured: %w", instanceID, ErrPauseHoldReplaced)
	}
	held, err := e.pauseHold.PauseHoldOf(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("reading pause hold of %s: %w", instanceID, err)
	}
	if key == "" || held == nil || *held != key {
		return fmt.Errorf("instance %s: %w", instanceID, ErrPauseHoldReplaced)
	}
	by, err := e.spawnLinks.CascadePausedBy(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("reading cascade pause of %s: %w", instanceID, err)
	}
	if by != nil {
		return fmt.Errorf("instance %s is held by its ancestor's cascade: %w", instanceID, ErrPauseHoldReplaced)
	}

	write := func(ctx context.Context, restore instance.PauseRestore) error {
		return e.pauseHold.RestorePausedHeld(ctx, instanceID, key, nil, restore)
	}
	if err := e.restoreFromPauseWith(ctx, inst, "", write); err != nil {
		if errors.Is(err, instance.ErrNotPaused) {
			current, gerr := e.instances.Get(ctx, instanceID)
			if gerr != nil {
				return gerr
			}
			if current != nil && current.State == instance.StatePaused {
				return fmt.Errorf("instance %s: %w", instanceID, ErrPauseHoldReplaced)
			}
			return fmt.Errorf("instance %s: %w", instanceID, instance.ErrNotPaused)
		}
		return err
	}
	e.recordIntervention(ctx, inst, instance.ActionResume, nil)
	e.cascadeResume(context.WithoutCancel(ctx), instanceID, instanceID, key, map[uuid.UUID]bool{instanceID: true})
	return nil
}
