package schedule_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- run-now service fixtures ---

type runNowRepo struct {
	m                 map[uuid.UUID]*schedule.Schedule
	setLastFiredCalls int
}

func newRunNowRepo(ss ...*schedule.Schedule) *runNowRepo {
	r := &runNowRepo{m: map[uuid.UUID]*schedule.Schedule{}}
	for _, s := range ss {
		r.m[s.ID] = s
	}
	return r
}

func (r *runNowRepo) Create(context.Context, *schedule.Schedule) error { return nil }
func (r *runNowRepo) Get(_ context.Context, id uuid.UUID) (*schedule.Schedule, error) {
	s, ok := r.m[id]
	if !ok {
		return nil, schedule.ErrNotFound
	}
	cp := *s
	return &cp, nil
}
func (r *runNowRepo) List(context.Context, schedule.ListFilters) ([]schedule.Schedule, error) {
	return nil, nil
}
func (r *runNowRepo) ListEnabled(context.Context) ([]schedule.Schedule, error) { return nil, nil }
func (r *runNowRepo) Update(context.Context, *schedule.Schedule) error         { return nil }
func (r *runNowRepo) Delete(context.Context, uuid.UUID) error                  { return nil }
func (r *runNowRepo) SetLastFired(_ context.Context, _ uuid.UUID, _ time.Time) error {
	r.setLastFiredCalls++
	return nil
}

// allowCanTriggerRN is the can-trigger gate stub (RunNow does NOT call it, but
// NewService requires a non-nil CanTrigger).
type allowCanTriggerRN struct{}

func (allowCanTriggerRN) CanTrigger(context.Context, identity.Identity, string) (bool, error) {
	return true, nil
}

// stubFirer records its Fire call and returns canned results.
type stubFirer struct {
	calls       int
	gotSchedule schedule.Schedule
	gotSkip     bool
	retInstance uuid.UUID
	retFired    bool
	retErr      error
}

func (f *stubFirer) Fire(_ context.Context, s schedule.Schedule, skipWhenBusy bool) (uuid.UUID, bool, error) {
	f.calls++
	f.gotSchedule = s
	f.gotSkip = skipWhenBusy
	return f.retInstance, f.retFired, f.retErr
}

func ownerIdent(uid uuid.UUID) identity.Identity {
	return identity.Identity{UserID: uid, Username: "owner", Role: identity.RoleUser}
}

func adminIdent() identity.Identity {
	return identity.Identity{UserID: uuid.New(), Username: "admin", Role: identity.RoleAdmin}
}

// ctxAs is declared in service_test.go (same schedule_test package) and reused here.

func enabledSchedule(creator uuid.UUID) *schedule.Schedule {
	return &schedule.Schedule{
		ID:           uuid.New(),
		WorkflowName: "wf",
		CreatorID:    creator,
		Department:   "eng",
		Enabled:      true,
		Variables:    map[string]any{"k": "v"},
	}
}

// Happy path: owner runs their schedule with Force => firer called with the
// loaded schedule and skipWhenBusy=false; result mirrors the firer.
func TestService_RunNow_HappyPath(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	wantInst := uuid.New()
	firer := &stubFirer{retInstance: wantInst, retFired: true}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	res, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{Force: true})

	require.NoError(t, err)
	assert.Equal(t, wantInst, res.InstanceID)
	assert.True(t, res.Fired)
	require.Equal(t, 1, firer.calls)
	assert.Equal(t, s.ID, firer.gotSchedule.ID)
	assert.Equal(t, "wf", firer.gotSchedule.WorkflowName)
	// Spec: run-now reuses the schedule's variables and department.
	assert.Equal(t, map[string]any{"k": "v"}, firer.gotSchedule.Variables, "variables must be reused from the schedule")
	assert.Equal(t, "eng", firer.gotSchedule.Department, "department must be reused from the schedule")
	assert.False(t, firer.gotSkip, "Force=true must pass skipWhenBusy=false to the firer")
}

// Coalesce semantics: the default (Force=false) passes skipWhenBusy=true to the
// firer.
func TestService_RunNow_ForceControlsSkipWhenBusy(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{retInstance: uuid.New(), retFired: true}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{Force: false})

	require.NoError(t, err)
	assert.True(t, firer.gotSkip, "default (Force=false) must coalesce: skipWhenBusy=true")
}

// Collision/skipped: firer reports fired=false (busy) => RunNow returns
// Fired=false, nil instance, no error. Uses the coalesce default.
func TestService_RunNow_Skipped(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{retInstance: uuid.Nil, retFired: false}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	res, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})

	require.NoError(t, err)
	assert.False(t, res.Fired)
	assert.Equal(t, uuid.Nil, res.InstanceID)
}

// Authorization: admin may run another user's schedule.
func TestService_RunNow_AdminRunsOthersSchedule(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{retInstance: uuid.New(), retFired: true}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	res, err := svc.RunNow(ctxAs(adminIdent()), s.ID, schedule.RunNowInput{})

	require.NoError(t, err)
	assert.True(t, res.Fired)
	assert.Equal(t, 1, firer.calls)
}

// Authorization: a non-owner non-admin is forbidden; the firer is NOT called.
func TestService_RunNow_NonOwnerForbidden(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{retInstance: uuid.New(), retFired: true}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	stranger := ownerIdent(uuid.New()) // different UserID, RoleUser
	_, err := svc.RunNow(ctxAs(stranger), s.ID, schedule.RunNowInput{})

	require.ErrorIs(t, err, schedule.ErrForbidden)
	assert.Equal(t, 0, firer.calls)
}

// Authorization: no request identity => forbidden (never leaks existence).
func TestService_RunNow_NoIdentityForbidden(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(context.Background(), s.ID, schedule.RunNowInput{})

	require.ErrorIs(t, err, schedule.ErrForbidden)
	assert.Equal(t, 0, firer.calls)
}

// Not found: unknown id => ErrNotFound (authz check loads via repo.Get).
func TestService_RunNow_NotFound(t *testing.T) {
	firer := &stubFirer{}
	svc := schedule.NewService(newRunNowRepo(), allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(ctxAs(adminIdent()), uuid.New(), schedule.RunNowInput{})

	require.ErrorIs(t, err, schedule.ErrNotFound)
	assert.Equal(t, 0, firer.calls)
}

// Firer unwired => ErrRunNowUnavailable. Authorization is still enforced first:
// here the owner is authorized, so we reach the nil-firer guard.
func TestService_RunNow_FirerUnwired(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}) // no WithFirer

	_, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})

	require.ErrorIs(t, err, schedule.ErrRunNowUnavailable)
}

// Firer error (e.g. creator unresolved) is surfaced unchanged.
func TestService_RunNow_FirerError(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	firer := &stubFirer{retErr: schedule.ErrCreatorUnresolved}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})

	require.ErrorIs(t, err, schedule.ErrCreatorUnresolved)
}

// G-31: a workflow missing at fire time is a client-visible not-found. The
// trigger's wrapped chain (which may name internal stages) is replaced by a
// fixed message naming only the schedule's own workflow.
func TestService_RunNow_MissingWorkflowIsNotFound(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	inner := fmt.Errorf("schedule: triggering run-now: loading %q: %w", "/srv/internal/path", workflow.ErrNotFound)
	firer := &stubFirer{retErr: inner}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})

	require.ErrorIs(t, err, workflow.ErrNotFound)
	assert.Equal(t, fmt.Sprintf("workflow not found: %q", s.WorkflowName), err.Error())
}

// HasFirer reports wiring state for adapter gating.
func TestService_HasFirer(t *testing.T) {
	wired := schedule.NewService(newRunNowRepo(), allowCanTriggerRN{}, schedule.WithFirer(&stubFirer{}))
	unwired := schedule.NewService(newRunNowRepo(), allowCanTriggerRN{})
	assert.True(t, wired.HasFirer())
	assert.False(t, unwired.HasFirer())
}

// Design criterion: run-now NEVER advances the cron position. SetLastFired must
// not be called on the repo — it is the Evaluator's exclusive responsibility.
func TestService_RunNow_NeverAdvancesCronPosition(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	repo := newRunNowRepo(s)
	firer := &stubFirer{retInstance: uuid.New(), retFired: true}
	svc := schedule.NewService(repo, allowCanTriggerRN{}, schedule.WithFirer(firer))

	_, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})
	require.NoError(t, err)
	assert.Equal(t, 0, repo.setLastFiredCalls, "RunNow must never call SetLastFired (cron position is Evaluator-only)")
}

// Edge: run-now on a disabled schedule still fires immediately. "Disabled" means
// the cron loop does not pick it up; it does not block a manual on-demand fire.
func TestService_RunNow_DisabledSchedule_StillFires(t *testing.T) {
	owner := uuid.New()
	s := enabledSchedule(owner)
	s.Enabled = false
	wantInst := uuid.New()
	firer := &stubFirer{retInstance: wantInst, retFired: true}
	svc := schedule.NewService(newRunNowRepo(s), allowCanTriggerRN{}, schedule.WithFirer(firer))

	res, err := svc.RunNow(ctxAs(ownerIdent(owner)), s.ID, schedule.RunNowInput{})

	require.NoError(t, err, "run-now must fire even when the schedule is disabled")
	assert.True(t, res.Fired)
	assert.Equal(t, wantInst, res.InstanceID)
	assert.Equal(t, 1, firer.calls)
}
