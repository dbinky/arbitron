package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
)

// fakeHoldReporter stands in for engine.HoldReporter through the RouterDeps
// seam, so a case can script a report, a refusal or a failure.
type fakeHoldReporter struct {
	report engine.HoldReport
	err    error
	calls  int
}

func (f *fakeHoldReporter) Report(context.Context) (engine.HoldReport, error) {
	f.calls++
	return f.report, f.err
}

func holdRouter(t *testing.T, reporter adapthttp.HoldReportService) http.Handler {
	t.Helper()
	return adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{Config: &config.Config{}, HoldReporter: reporter})
}

func getHold(t *testing.T, router http.Handler, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/hold", nil).WithContext(ctx))
	return w
}

func jsonKeys(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), "body: %s", w.Body.String())
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestSystemHandler_GetHold pins GET /api/v1/system/hold: the exact wire shape,
// the [] never null lists, RFC 3339 or null for the clock, and every refusal —
// the route's admin gate AND the service's own authz, which is mapped with
// errors.Is so it holds even if the route gate were removed.
func TestSystemHandler_GetHold(t *testing.T) {
	since := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	last := time.Date(2026, 12, 5, 11, 55, 0, 0, time.UTC)
	walkerID, turnID := uuid.New(), uuid.New()

	t.Run("an admin reads the report", func(t *testing.T) {
		reporter := &fakeHoldReporter{report: engine.HoldReport{
			Held:               true,
			Configured:         true,
			Walkers:            []engine.WalkerInfo{{InstanceID: walkerID, NodeID: "A", NodeType: "script", Since: since}},
			Turns:              []uuid.UUID{turnID},
			LastInstanceUpdate: last,
			QuietSeconds:       12,
			Quiet:              false,
		}}
		w := getHold(t, holdRouter(t, reporter), adminContext())

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, 1, reporter.calls)
		assert.Equal(t, []string{
			"configured", "held", "last_instance_update", "quiet", "quiet_seconds", "turns", "walkers",
		}, jsonKeys(t, w))

		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, true, body["held"])
		assert.Equal(t, true, body["configured"])
		assert.Equal(t, float64(12), body["quiet_seconds"])
		assert.Equal(t, false, body["quiet"])
		assert.Equal(t, last.Format(time.RFC3339), body["last_instance_update"])
		require.Len(t, body["walkers"], 1)
		walker := body["walkers"].([]any)[0].(map[string]any)
		assert.Equal(t, walkerID.String(), walker["instance_id"])
		assert.Equal(t, "A", walker["node_id"])
		assert.Equal(t, "script", walker["node_type"])
		assert.Equal(t, since.Format(time.RFC3339), walker["since"])
		assert.Equal(t, []any{turnID.String()}, body["turns"])
	})

	t.Run("empty samples are [] and a zero clock is null", func(t *testing.T) {
		reporter := &fakeHoldReporter{report: engine.HoldReport{Held: false, Configured: true}}
		w := getHold(t, holdRouter(t, reporter), adminContext())

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"walkers":[]`)
		assert.Contains(t, w.Body.String(), `"turns":[]`)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, []any{}, body["walkers"], "walkers is [] never null")
		assert.Equal(t, []any{}, body["turns"], "turns is [] never null")
		assert.Nil(t, body["last_instance_update"], "an empty table has no update")
	})

	t.Run("a non-admin is refused by the route and the service is never called", func(t *testing.T) {
		reporter := &fakeHoldReporter{report: engine.HoldReport{}}
		w := getHold(t, holdRouter(t, reporter), identity.WithIdentity(context.Background(),
			identity.Identity{UserID: uuid.New(), Role: identity.RoleUser}))

		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Zero(t, reporter.calls, "a forbidden caller never reaches the service")
	})

	t.Run("no identity is refused by the route", func(t *testing.T) {
		reporter := &fakeHoldReporter{report: engine.HoldReport{}}
		w := getHold(t, holdRouter(t, reporter), context.Background())

		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Zero(t, reporter.calls)
	})

	// The service is the authorization boundary: its sentinels map to the same
	// refusals even when the route gate has already admitted the caller.
	for _, tc := range []struct {
		name string
		err  error
		want int
		code string
	}{
		{"the service reports unauthenticated", identity.ErrUnauthenticated, http.StatusUnauthorized, "UNAUTHENTICATED"},
		{"the service reports forbidden", fmt.Errorf("hold report: %w", identity.ErrForbidden), http.StatusForbidden, "FORBIDDEN"},
		{"any other report error is a server error", errors.New("clock unavailable"), http.StatusInternalServerError, "INTERNAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reporter := &fakeHoldReporter{err: tc.err}
			w := getHold(t, holdRouter(t, reporter), adminContext())

			assert.Equal(t, tc.want, w.Code)
			var resp adapthttp.ErrorResponse
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Equal(t, tc.code, resp.Code)
		})
	}

	t.Run("an unwired reporter is unavailable, not a bogus report", func(t *testing.T) {
		w := getHold(t, holdRouter(t, nil), adminContext())

		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		var resp adapthttp.ErrorResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		assert.Equal(t, "UNAVAILABLE", resp.Code)
	})
}
