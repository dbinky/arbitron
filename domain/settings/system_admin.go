package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/arbitron/arbitron/domain/config"
)

// QueueConfigurator is the queue manager seam: it receives the new caps and
// can be asked to admit queued runs. *queue.Manager satisfies it.
type QueueConfigurator interface {
	UpdateConfig(globalCap, perUserCap int)
	Evaluate(ctx context.Context) error
}

// QueueSettingsStore owns the runtime-mutable caps on the shared *Config.
// *config.QueueCapsStore satisfies it.
type QueueSettingsStore interface {
	Swap(globalCap, perUserCap *int) (before, after config.QueueConfig)
	ReadLocked(fn func())
}

// QueueConfigResult is the caps in effect after an update.
type QueueConfigResult struct {
	GlobalCap, PerUserCap int
}

// TeamsUpdate is a partial Teams settings update; nil leaves a field unchanged.
type TeamsUpdate struct {
	WebhookURL *string
	Enabled    *bool
}

var (
	// ErrQueueUnavailable reports that no queue manager or caps store is wired.
	ErrQueueUnavailable = errors.New("queue manager not available")
	// ErrTeamsUnavailable reports that no Teams settings store is wired.
	ErrTeamsUnavailable = errors.New("teams settings not available")
)

// SystemAdmin is the shared, admin-gated service for the runtime queue caps
// and the Teams alert webhook. REST uses it now; MCP switches in phase 5.
type SystemAdmin struct {
	// Serialize the entire swap + manager propagation, not only the config write.
	mu    sync.Mutex
	teams *config.SettingsStore
	queue QueueConfigurator
	caps  QueueSettingsStore
}

// NewSystemAdmin wires the service. Any dependency may be nil; the operations
// needing it then report ErrTeamsUnavailable / ErrQueueUnavailable.
func NewSystemAdmin(teams *config.SettingsStore, queue QueueConfigurator, queueSettings QueueSettingsStore) *SystemAdmin {
	return &SystemAdmin{teams: teams, queue: queue, caps: queueSettings}
}

// Authorize applies the service's admin gate without mutating anything, so a
// transport can refuse before parsing a body (REST's 401/403-before-400 order).
func (a *SystemAdmin) Authorize(ctx context.Context) error {
	return requireAdmin(ctx)
}

// ReadConfigLocked runs fn under the caps lock so a config read never observes
// a half-applied cap update.
func (a *SystemAdmin) ReadConfigLocked(fn func()) {
	if a.caps == nil {
		fn()
		return
	}
	a.caps.ReadLocked(fn)
}

// UpdateQueueConfig sets both caps (MCP's full update).
func (a *SystemAdmin) UpdateQueueConfig(ctx context.Context, globalCap, perUserCap int) (QueueConfigResult, error) {
	return a.PatchQueueConfig(ctx, &globalCap, &perUserCap)
}

// PatchQueueConfig applies a partial cap update (REST's PUT body) atomically.
// When a cap was raised it starts an asynchronous queue evaluation on a
// background context; an evaluation failure is logged, not returned.
func (a *SystemAdmin) PatchQueueConfig(ctx context.Context, globalCap, perUserCap *int) (QueueConfigResult, error) {
	before, after, err := a.applyQueueConfig(ctx, globalCap, perUserCap)
	if err != nil {
		return QueueConfigResult{}, err
	}

	if capRaised(before, after) {
		queue := a.queue
		go func() {
			if err := queue.Evaluate(context.Background()); err != nil {
				slog.Error("queue config update: evaluation failed", "error", err)
			}
		}()
	}
	return QueueConfigResult{GlobalCap: after.GlobalCap, PerUserCap: after.PerUserCap}, nil
}

// ApplyQueueConfigLegacy performs only the authorized synchronized mutation.
// The legacy MCP caller still owns synchronous evaluation and its error response.
func (a *SystemAdmin) ApplyQueueConfigLegacy(ctx context.Context, globalCap, perUserCap int) (QueueConfigResult, error) {
	_, after, err := a.applyQueueConfig(ctx, &globalCap, &perUserCap)
	if err != nil {
		return QueueConfigResult{}, err
	}
	return QueueConfigResult{GlobalCap: after.GlobalCap, PerUserCap: after.PerUserCap}, nil
}

// MinQueueCap and MaxQueueCap bound every queue cap written through the API
// (G-26, owner decision 2026-12-09): both caps accept exactly 1..256 on every
// transport. 0 ("unlimited") is no longer accepted as a write. A stored or
// configured value outside the range (config.yaml 0 = unlimited) is not
// re-validated: reads and the queue manager keep honouring it.
const (
	MinQueueCap = 1
	MaxQueueCap = 256
)

// QueueCapProblem is the single checked range for a queue cap, MinQueueCap
// through MaxQueueCap. It returns the refusal message, or "" when n is
// accepted. REST, MCP (string and number) and the service all apply it.
func QueueCapProblem(name string, n int64) string {
	if n < MinQueueCap || n > MaxQueueCap {
		return fmt.Sprintf("%s must be between %d and %d", name, MinQueueCap, MaxQueueCap)
	}
	return ""
}

func (a *SystemAdmin) applyQueueConfig(ctx context.Context, globalCap, perUserCap *int) (before, after config.QueueConfig, err error) {
	if err = requireAdmin(ctx); err != nil {
		return
	}
	if globalCap != nil {
		if problem := QueueCapProblem("globalCap", int64(*globalCap)); problem != "" {
			err = fmt.Errorf("%w: %s", ErrInvalid, problem)
			return
		}
	}
	if perUserCap != nil {
		if problem := QueueCapProblem("perUserCap", int64(*perUserCap)); problem != "" {
			err = fmt.Errorf("%w: %s", ErrInvalid, problem)
			return
		}
	}
	if a.queue == nil || a.caps == nil {
		err = ErrQueueUnavailable
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	before, after = a.caps.Swap(globalCap, perUserCap)
	a.queue.UpdateConfig(after.GlobalCap, after.PerUserCap)
	return
}

// capRaised reports whether an update can free a queue slot: a cap grew, or a
// limited cap became 0 (unlimited). The API no longer writes 0, but a stored
// 0 from config.yaml still means unlimited, so the rule stays total.
func capRaised(before, after config.QueueConfig) bool {
	return (after.GlobalCap == 0 && before.GlobalCap > 0) ||
		after.GlobalCap > before.GlobalCap ||
		(after.PerUserCap == 0 && before.PerUserCap > 0) ||
		after.PerUserCap > before.PerUserCap
}

// UpdateTeamsConfig applies a partial Teams update through the synchronized
// SettingsStore the notifier reads. A non-empty webhook URL must pass
// config.ValidateTeamsWebhookURL; a rejected update changes nothing.
func (a *SystemAdmin) UpdateTeamsConfig(ctx context.Context, upd TeamsUpdate) (config.TeamsSettings, error) {
	if err := requireAdmin(ctx); err != nil {
		return config.TeamsSettings{}, err
	}
	if upd.WebhookURL != nil {
		if err := config.ValidateTeamsWebhookURL(*upd.WebhookURL); err != nil {
			return config.TeamsSettings{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	if a.teams == nil {
		return config.TeamsSettings{}, ErrTeamsUnavailable
	}
	return a.teams.SetTeams(upd.WebhookURL, upd.Enabled), nil
}
