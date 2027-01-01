package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
)

func newSVFixtureWithService(t *testing.T, configure func(*ServiceDeps)) *svFixture {
	t.Helper()
	f := newSVFixture(t)
	now := func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) }
	rec := NewEventRecorder(f.events, svBus{}, 1000, now)
	mon := NewHealthMonitor(MonitorDeps{
		Registry: f.reg, Probers: map[CredentialKind]SourceProber{CredAnthropicSubscription: f.prober},
		Confirm: svNoConfirm{}, Alerts: svNoAlerts{}, Events: rec, Notifier: f.notifier, Clock: now, Interval: time.Minute,
	})
	d := ServiceDeps{
		Registry: f.reg, Ledger: f.ledger, Events: f.events, Recorder: rec, Audit: f.audit,
		Visibility: svVisibility{svVisRun: true}, Monitor: mon, Notifier: f.notifier, Clock: now,
		Registration: f.registration,
	}
	configure(&d)
	f.svc = NewService(d)
	return f
}

func TestService_ProbeSourceReadinessBoundary(t *testing.T) {
	ready := false
	f := newSVFixtureWithService(t, func(d *ServiceDeps) {
		d.TransportReady = func() bool { return ready }
	})
	admin := svCtx(identity.RoleAdmin)

	_, err := f.svc.ProbeSource(context.Background(), svAnth)
	assert.ErrorIs(t, err, identity.ErrUnauthenticated, "authentication is checked before readiness")
	_, err = f.svc.ProbeSource(svCtx(identity.RoleUser), svAnth)
	assert.ErrorIs(t, err, identity.ErrForbidden, "authorization is checked before readiness")
	_, err = f.svc.ProbeSource(admin, svAnth)
	assert.ErrorIs(t, err, ErrRunnerInventoryNotReady)
	assert.Empty(t, f.prober.seen, "pre-readiness refusal never probes")
	assert.Empty(t, f.audit.got, "a refused probe records no audit entry")

	ready = true
	h, err := f.svc.ProbeSource(admin, svAnth)
	require.NoError(t, err)
	assert.Equal(t, AuthOK, h.Auth)
	assert.Equal(t, []SourceID{svAnth}, f.prober.seen)
	assert.Equal(t, []string{"runner.source_probe " + string(svAnth)}, f.audit.got)
}

func TestService_DefaultRegistrationReaderIsPending(t *testing.T) {
	f := newSVFixtureWithService(t, func(d *ServiceDeps) { d.Registration = nil })
	wantSince := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	list, err := f.svc.List(svCtx(identity.RoleUser))
	require.NoError(t, err)
	assert.Equal(t, RegistrationStatus{State: RegistrationPending, Since: wantSince}, list.Registration)

	delete(f.reg.runners, BuiltInRunnerID)
	_, err = f.svc.Get(svCtx(identity.RoleUser), BuiltInRunnerID)
	require.ErrorIs(t, err, ErrRunnerNotFound)
	var regErr *RunnerRegistrationError
	require.True(t, errors.As(err, &regErr))
	assert.Equal(t, RegistrationStatus{State: RegistrationPending, Since: wantSince}, regErr.Status)
}
