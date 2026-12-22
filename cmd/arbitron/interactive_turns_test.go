package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingTurns records the lifecycle calls the composition root makes, in
// order, into a shared log.
type recordingTurns struct {
	mu        sync.Mutex
	log       *[]string
	lifetime  context.Context
	waitedFor time.Duration
}

func (r *recordingTurns) note(s string) { r.mu.Lock(); *r.log = append(*r.log, s); r.mu.Unlock() }
func (r *recordingTurns) AcceptMessage(context.Context, uuid.UUID, string) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("unused")
}
func (r *recordingTurns) TurnResult(context.Context, uuid.UUID, uuid.UUID) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("unused")
}
func (r *recordingTurns) History(context.Context, uuid.UUID) (engine.InteractiveHistory, error) {
	return engine.InteractiveHistory{}, errors.New("unused")
}
func (r *recordingTurns) SendMessageSync(context.Context, uuid.UUID, string) (instance.InteractiveTurn, error) {
	return instance.InteractiveTurn{}, errors.New("unused")
}
func (r *recordingTurns) SetLifetimeContext(ctx context.Context) {
	r.lifetime = ctx
	r.note("lifetime")
}
func (r *recordingTurns) WaitDetachedTurns(d time.Duration) bool {
	r.waitedFor = d
	r.note("wait")
	return true
}

type recordingTurnRepo struct {
	instance.InteractiveTurnRepository
	log            *[]string
	failCode       string
	failMessage    string
	cutoff         time.Time
	failPendingErr error
}

func (r *recordingTurnRepo) FailPending(_ context.Context, code, message string, _ time.Time) (int, error) {
	*r.log = append(*r.log, "failPending")
	r.failCode, r.failMessage = code, message
	return 2, r.failPendingErr
}

func (r *recordingTurnRepo) DeleteFinishedBefore(_ context.Context, cutoff time.Time) (int, error) {
	*r.log = append(*r.log, "prune")
	r.cutoff = cutoff
	return 1, nil
}

func TestStartInteractiveTurns_InterruptsPrunesThenInstallsLifetime(t *testing.T) {
	var log []string
	repo := &recordingTurnRepo{log: &log}
	turns := &recordingTurns{log: &log}
	ds := &domainStack{turnRepo: repo, interactiveTurns: turns}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	before := time.Now()
	require.NoError(t, ds.startInteractiveTurns(ctx))
	assert.Equal(t, []string{"failPending", "prune", "lifetime"}, log)
	assert.Equal(t, "TURN_INTERRUPTED", repo.failCode)
	assert.Equal(t, "An error occurred processing your request", repo.failMessage)
	assert.WithinDuration(t, before.Add(-7*24*time.Hour), repo.cutoff, 5*time.Second)
	assert.Equal(t, ctx, turns.lifetime, "the lifecycle context itself is installed")
}

func TestStartInteractiveTurns_RecoveryFailureInstallsNoLifetime(t *testing.T) {
	t.Parallel()
	var log []string
	repo := &recordingTurnRepo{log: &log, failPendingErr: errors.New("disk I/O error")}
	turns := &recordingTurns{log: &log}
	ds := &domainStack{turnRepo: repo, interactiveTurns: turns}
	err := ds.startInteractiveTurns(context.Background())
	require.ErrorContains(t, err, "disk I/O error")
	assert.Nil(t, turns.lifetime)
}

func TestStartInteractiveTurns_RequiresWiring(t *testing.T) {
	t.Parallel()
	assert.Error(t, (&domainStack{}).startInteractiveTurns(context.Background()))
}

func TestDomainStackClose_JoinsDetachedTurnsAfterCancel(t *testing.T) {
	t.Parallel()
	var log []string
	turns := &recordingTurns{log: &log}
	eng := engine.NewEngine(nil, nil, nil, nil, nil, nil, nil, nil, nil, "")
	ds := &domainStack{eng: eng, interactiveTurns: turns, lifecycleCancel: func() { log = append(log, "cancel") }}
	ds.Close(context.Background())
	assert.Equal(t, []string{"cancel", "wait"}, log, "detached turns are joined after the lifetime is cancelled")
	assert.Equal(t, interactiveTurnShutdownTimeout, turns.waitedFor)
}

// The promised literals: week-old finished turns are pruned and shutdown joins
// running turns for at most 10 s. Comparing a constant with itself pins neither.
func TestInteractiveTurnConstantsArePromisedValues(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 7*24*time.Hour, interactiveTurnRetention)
	assert.Equal(t, 10*time.Second, interactiveTurnShutdownTimeout)
}
