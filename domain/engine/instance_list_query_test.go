package engine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// ilqLister records every filter it receives and returns rows/err.
type ilqLister struct {
	got  []instance.ListFilters
	rows []instance.EnrichedInstanceSummary
	err  error
}

func (l *ilqLister) ListEnriched(_ context.Context, f instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
	l.got = append(l.got, f)
	return l.rows, l.err
}

// ilqDismissals honours the userID argument: each user has their own set.
type ilqDismissals struct {
	instance.DismissalRepository
	byUser map[uuid.UUID]map[uuid.UUID]bool
	asked  []uuid.UUID
	err    error
}

func (d *ilqDismissals) DismissedIDs(_ context.Context, userID uuid.UUID) (map[uuid.UUID]bool, error) {
	d.asked = append(d.asked, userID)
	if d.err != nil {
		return nil, d.err
	}
	set := d.byUser[userID]
	if set == nil {
		set = map[uuid.UUID]bool{}
	}
	return set, nil
}

// ilqUsers answers GetDefaultUser only (today's DefaultUserResolver rule).
type ilqUsers struct {
	instance.UserRepository
	id  uuid.UUID
	err error
}

func (u ilqUsers) GetDefaultUser(context.Context) (uuid.UUID, error) { return u.id, u.err }

func row(id uuid.UUID) instance.EnrichedInstanceSummary {
	return instance.EnrichedInstanceSummary{InstanceSummary: instance.InstanceSummary{ID: id, WorkflowName: "wf", State: instance.StateCompleted}}
}

func TestInstanceListQuery_WindowDefaultsAndClamp(t *testing.T) {
	cases := []struct {
		name              string
		limit, offset     int
		wantLim, wantOffs int
	}{
		{"zero means the shared window", 0, 0, 500, 0},
		{"negative means the shared window", -3, 0, 500, 0},
		{"explicit limit passes through", 7, 3, 7, 3},
		{"limit clamps to the window", 1000, 0, 500, 0},
		{"negative offset is ignored", 10, -1, 10, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &ilqLister{}
			q := engine.NewInstanceListQuery(l, nil, nil)
			_, err := q.List(context.Background(), engine.InstanceListRequest{Limit: tc.limit, Offset: tc.offset})
			require.NoError(t, err)
			require.Len(t, l.got, 1)
			assert.Equal(t, tc.wantLim, l.got[0].Limit)
			assert.Equal(t, tc.wantOffs, l.got[0].Offset)
		})
	}
	assert.Equal(t, 500, engine.InstanceListWindowLimit)
}

func TestInstanceListQuery_PassesNarrowingFilters(t *testing.T) {
	l := &ilqLister{}
	q := engine.NewInstanceListQuery(l, nil, nil)
	st := instance.StateRunning
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	wn := "wf"
	parent := uuid.New()
	_, err := q.List(context.Background(), engine.InstanceListRequest{
		State: &st, Since: &since, WorkflowName: &wn,
		ParentScope: instance.ParentScopeRoots, ParentInstanceID: &parent,
		ActiveDescendantAncestors: true, Limit: 5, Offset: 1,
	})
	require.NoError(t, err)
	f := l.got[0]
	assert.Equal(t, &st, f.State)
	assert.Equal(t, &since, f.Since)
	assert.Equal(t, &wn, f.WorkflowName)
	assert.Equal(t, instance.ParentScopeRoots, f.ParentScope)
	assert.Equal(t, &parent, f.ParentInstanceID)
	assert.True(t, f.ActiveDescendantAncestors)
}

func TestInstanceListQuery_NeverSetsServiceOwnedFilters(t *testing.T) {
	l := &ilqLister{}
	q := engine.NewInstanceListQuery(l, nil, nil)
	_, err := q.List(context.Background(), engine.InstanceListRequest{IncludeDismissed: true, Limit: 1000})
	require.NoError(t, err)
	f := l.got[0]
	assert.Nil(t, f.OwnerID)
	assert.Nil(t, f.Departments)
	assert.False(t, f.IncludePublic)
	assert.False(t, f.Unconstrained, "visibility is set by ListEnriched from the identity, never by the query")
}

func TestInstanceListQuery_FiltersDismissedForActingUser(t *testing.T) {
	acting, other := uuid.New(), uuid.New()
	kept, dismissed, dismissedByOther := uuid.New(), uuid.New(), uuid.New()
	l := &ilqLister{rows: []instance.EnrichedInstanceSummary{row(kept), row(dismissed), row(dismissedByOther)}}
	dis := &ilqDismissals{byUser: map[uuid.UUID]map[uuid.UUID]bool{
		acting: {dismissed: true},
		other:  {dismissedByOther: true},
	}}
	q := engine.NewInstanceListQuery(l, dis, ilqUsers{id: acting})

	page, err := q.List(context.Background(), engine.InstanceListRequest{})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, kept, page.Items[0].Summary.ID)
	assert.False(t, page.Items[0].Dismissed)
	assert.Equal(t, dismissedByOther, page.Items[1].Summary.ID, "another user's dismissal does not hide the row")
	assert.Equal(t, []uuid.UUID{acting}, dis.asked)

	page, err = q.List(context.Background(), engine.InstanceListRequest{IncludeDismissed: true})
	require.NoError(t, err)
	require.Len(t, page.Items, 3)
	assert.True(t, page.Items[1].Dismissed)
	assert.False(t, page.Items[2].Dismissed)
}

func TestInstanceListQuery_ActingUserClosure(t *testing.T) {
	acting := uuid.New()
	id := uuid.New()
	l := &ilqLister{rows: []instance.EnrichedInstanceSummary{row(id)}}
	dis := &ilqDismissals{byUser: map[uuid.UUID]map[uuid.UUID]bool{acting: {id: true}}}
	q := engine.NewInstanceListQueryFor(l, dis, func(context.Context) (uuid.UUID, error) { return acting, nil })
	page, err := q.List(context.Background(), engine.InstanceListRequest{})
	require.NoError(t, err)
	assert.Empty(t, page.Items)
	assert.Equal(t, []uuid.UUID{acting}, dis.asked)
}

func TestInstanceListQuery_DisabledDismissalsListEverything(t *testing.T) {
	id := uuid.New()
	q := engine.NewInstanceListQuery(&ilqLister{rows: []instance.EnrichedInstanceSummary{row(id)}}, nil, nil)
	page, err := q.List(context.Background(), engine.InstanceListRequest{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.False(t, page.Items[0].Dismissed)
}

func TestInstanceListQuery_Errors(t *testing.T) {
	_, err := engine.NewInstanceListQuery(&ilqLister{err: instance.ErrNotFound}, nil, nil).List(context.Background(), engine.InstanceListRequest{})
	require.ErrorIs(t, err, instance.ErrNotFound, "ErrNotFound passes through unchanged (REST answers [])")

	boom := errors.New("synthetic list failure")
	_, err = engine.NewInstanceListQuery(&ilqLister{err: boom}, nil, nil).List(context.Background(), engine.InstanceListRequest{})
	require.ErrorIs(t, err, boom)

	_, err = engine.NewInstanceListQuery(&ilqLister{}, &ilqDismissals{}, ilqUsers{err: errors.New("no user")}).List(context.Background(), engine.InstanceListRequest{})
	require.ErrorIs(t, err, engine.ErrInstanceListActingUser)

	_, err = engine.NewInstanceListQuery(&ilqLister{}, &ilqDismissals{err: errors.New("db down")}, ilqUsers{id: uuid.New()}).List(context.Background(), engine.InstanceListRequest{})
	require.ErrorIs(t, err, engine.ErrInstanceListDismissals)
}
