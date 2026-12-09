package http_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/eventbus"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

type ilrLister struct {
	got  []instance.ListFilters
	rows []instance.EnrichedInstanceSummary
	err  error
}

func (l *ilrLister) ListEnriched(_ context.Context, f instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
	l.got = append(l.got, f)
	return l.rows, l.err
}

type ilrDismissals struct {
	instance.DismissalRepository
	byUser map[uuid.UUID]map[uuid.UUID]bool
	err    error
}

func (d *ilrDismissals) DismissedIDs(_ context.Context, userID uuid.UUID) (map[uuid.UUID]bool, error) {
	if d.err != nil {
		return nil, d.err
	}
	if s := d.byUser[userID]; s != nil {
		return s, nil
	}
	return map[uuid.UUID]bool{}, nil
}

type ilrUsers struct {
	instance.UserRepository
	id  uuid.UUID
	err error
}

func (u ilrUsers) GetDefaultUser(context.Context) (uuid.UUID, error) { return u.id, u.err }

// ilrRouter wires RouterDeps.InstanceList; the legacy Service list must not be used.
func ilrRouter(t *testing.T, q *engine.InstanceListQuery) http.Handler {
	t.Helper()
	return adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Service: &routerMockService{listWithFiltersFn: func(context.Context, instance.ListFilters) ([]instance.InstanceSummary, error) {
			t.Error("GET /instances bypassed RouterDeps.InstanceList")
			return nil, nil
		}},
		Workflows:    newMockWorkflowRepo(),
		Instances:    newMockInstanceRepo(),
		NodeExecs:    newMockNodeExecRepo(),
		Snapshots:    newMockSnapshotRepo(),
		EventBus:     eventbus.NewNoOp(),
		Config:       &config.Config{},
		InstanceList: q,
	})
}

func ilrRow(id uuid.UUID) instance.EnrichedInstanceSummary {
	return instance.EnrichedInstanceSummary{InstanceSummary: instance.InstanceSummary{ID: id, WorkflowName: "wf", State: instance.StateCompleted}}
}

func TestInstanceListRoute_UsesInjectedQuery(t *testing.T) {
	acting := uuid.New()
	kept, dismissed := uuid.New(), uuid.New()
	lister := &ilrLister{rows: []instance.EnrichedInstanceSummary{ilrRow(kept), ilrRow(dismissed)}}
	q := engine.NewInstanceListQuery(lister, &ilrDismissals{byUser: map[uuid.UUID]map[uuid.UUID]bool{acting: {dismissed: true}}}, ilrUsers{id: acting})
	router := restAs(ilrRouter(t, q), restAdmin)

	rec := restDo(t, router, http.MethodGet, "/api/v1/instances?limit=1000&offset=2&state=completed", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rows := restJSON[[]map[string]any](t, rec)
	require.Len(t, rows, 1)
	assert.Equal(t, kept.String(), rows[0]["id"])
	assert.Equal(t, false, rows[0]["dismissed"])
	require.Len(t, lister.got, 1)
	assert.Equal(t, 500, lister.got[0].Limit, "limit clamps to the shared window")
	assert.Equal(t, 2, lister.got[0].Offset)
	require.NotNil(t, lister.got[0].State)
	assert.Equal(t, instance.StateCompleted, *lister.got[0].State)

	rec = restDo(t, router, http.MethodGet, "/api/v1/instances?includeDismissed=true&limit=junk", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rows = restJSON[[]map[string]any](t, rec)
	require.Len(t, rows, 2)
	assert.Equal(t, true, rows[1]["dismissed"])
	assert.Equal(t, 500, lister.got[1].Limit, "junk limit means the shared window")
}

func TestInstanceListRoute_ErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		q        *engine.InstanceListQuery
		wantCode int
		wantBody string
	}{
		{"not found is an empty list", engine.NewInstanceListQuery(&ilrLister{err: instance.ErrNotFound}, nil, nil), http.StatusOK, "[]"},
		{"list failure", engine.NewInstanceListQuery(&ilrLister{err: errors.New("synthetic")}, nil, nil), http.StatusInternalServerError, "failed to list instances"},
		{"user failure", engine.NewInstanceListQuery(&ilrLister{}, &ilrDismissals{}, ilrUsers{err: errors.New("synthetic")}), http.StatusInternalServerError, "failed to resolve user"},
		{"dismissal failure", engine.NewInstanceListQuery(&ilrLister{}, &ilrDismissals{err: errors.New("synthetic")}, ilrUsers{id: uuid.New()}), http.StatusInternalServerError, "failed to load dismissals"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := restDo(t, restAs(ilrRouter(t, tc.q), restUser), http.MethodGet, "/api/v1/instances", nil)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			if tc.wantCode >= http.StatusInternalServerError {
				// WriteError has always sanitized 5xx details on the wire.
				assert.Equal(t, adapthttp.ErrorResponse{Error: "internal server error", Code: "INTERNAL_ERROR"}, restJSON[adapthttp.ErrorResponse](t, rec))
				assert.NotContains(t, rec.Body.String(), "synthetic")
			} else {
				assert.Contains(t, rec.Body.String(), tc.wantBody)
			}
		})
	}
}
