package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
)

// The production admin face must satisfy the REST port.
var _ adapthttp.ModelCatalogAdmin = (*modelcatalog.AdminService)(nil)

// restCatalogAdmin honours the caller identity exactly like
// modelcatalog.AdminService (admin only, unauthenticated first) and counts cycles.
type restCatalogAdmin struct {
	mu         sync.Mutex
	view       modelcatalog.PublicCatalogView
	report     modelcatalog.PublicRefreshReport
	refreshErr error
	refreshes  int
}

func restCatalogGate(ctx context.Context) error {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return identity.ErrUnauthenticated
	}
	if !id.IsAdmin() {
		return identity.ErrForbidden
	}
	return nil
}

func (f *restCatalogAdmin) List(ctx context.Context) (modelcatalog.PublicCatalogView, error) {
	if err := restCatalogGate(ctx); err != nil {
		return modelcatalog.PublicCatalogView{}, err
	}
	return f.view, nil
}

func (f *restCatalogAdmin) RefreshNow(ctx context.Context) (modelcatalog.PublicRefreshReport, error) {
	if err := restCatalogGate(ctx); err != nil {
		return modelcatalog.PublicRefreshReport{}, err
	}
	f.mu.Lock()
	f.refreshes++
	f.mu.Unlock()
	if f.refreshErr != nil {
		return modelcatalog.PublicRefreshReport{}, f.refreshErr
	}
	return f.report, nil
}

func (f *restCatalogAdmin) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func newRestCatalogAdmin() *restCatalogAdmin {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	entry := func(id string) modelcatalog.PublicCatalogEntry {
		return modelcatalog.PublicCatalogEntry{CanonicalID: id, Provider: "openrouter", NativeID: id, Tier: "flash",
			Usability: modelcatalog.UsabilityConfirmed, Paths: []modelcatalog.PublicPath{{PathKey: "p", ConfigRevision: "c", State: "confirmed", CheckedAt: at}}}
	}
	return &restCatalogAdmin{
		view: modelcatalog.PublicCatalogView{
			Entries:          []modelcatalog.PublicCatalogEntry{entry("c1"), entry("c2"), entry("c3")},
			UnmatchedTargets: []provider.FollowTarget{{Provider: "anthropic", Tier: "opus"}},
			Reports:          []modelcatalog.PublicRefreshReport{{ID: "r1", At: at}},
		},
		report: modelcatalog.PublicRefreshReport{ID: "r9", At: at},
	}
}

func catalogMux(admin adapthttp.ModelCatalogAdmin) chi.Router {
	h := adapthttp.NewModelCatalogHandler(admin)
	r := chi.NewRouter()
	r.Get("/model-catalog", h.List)
	r.Post("/model-catalog/refresh", h.Refresh)
	return r
}

func TestModelCatalogHandler_ListAdmin(t *testing.T) {
	admin := newRestCatalogAdmin()
	rec := restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodGet, "/model-catalog", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[apidto.CatalogView](t, rec)
	require.Len(t, got.Entries, 3)
	assert.Equal(t, "2026-06-01T10:00:00Z", got.Entries[0].Paths[0].CheckedAt)
	assert.Equal(t, []apidto.FollowTarget{{Provider: "anthropic", Tier: "opus"}}, got.UnmatchedTargets)
	require.Len(t, got.Reports, 1)
	assert.Equal(t, "r1", got.Reports[0].ID)
}

func TestModelCatalogHandler_ListWindow(t *testing.T) {
	admin := newRestCatalogAdmin()
	rec := restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodGet, "/model-catalog?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[apidto.CatalogView](t, rec)
	require.Len(t, got.Entries, 1)
	assert.Equal(t, "c2", got.Entries[0].CanonicalID)
	assert.Len(t, got.Reports, 1, "the window slices entries only")
	assert.Equal(t, []apidto.FollowTarget{{Provider: "anthropic", Tier: "opus"}}, got.UnmatchedTargets, "the window never slices unmatched targets")

	rec = restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodGet, "/model-catalog?offset=x", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestModelCatalogHandler_RegularUserForbidden(t *testing.T) {
	admin := newRestCatalogAdmin()
	h := restAs(catalogMux(admin), restUser)
	rec := restDo(t, h, http.MethodGet, "/model-catalog", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))
	assert.Equal(t, "admin only", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	rec = restDo(t, h, http.MethodPost, "/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Zero(t, admin.refreshCount(), "no cycle may run for a non-admin")
}

func TestModelCatalogHandler_Unauthenticated(t *testing.T) {
	rec := restDo(t, catalogMux(newRestCatalogAdmin()), http.MethodGet, "/model-catalog", nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "UNAUTHENTICATED", restErrCode(t, rec))
}

func TestModelCatalogHandler_RefreshAdmin(t *testing.T) {
	admin := newRestCatalogAdmin()
	h := restAs(catalogMux(admin), restAdmin)
	rec := restDo(t, h, http.MethodPost, "/model-catalog/refresh", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[apidto.RefreshReport](t, rec)
	assert.Equal(t, "r9", got.ID)
	assert.Equal(t, "2026-06-01T10:00:00Z", got.At)
	assert.NotNil(t, got.Changes)
	rec = restDo(t, h, http.MethodPost, "/model-catalog/refresh", []byte(`{}`))
	require.Equal(t, http.StatusOK, rec.Code, "an empty object carries no arguments")
	assert.Equal(t, 2, admin.refreshCount())
}

func TestModelCatalogHandler_RefreshRejectsArguments(t *testing.T) {
	admin := newRestCatalogAdmin()
	h := restAs(catalogMux(admin), restAdmin)
	rec := restDo(t, h, http.MethodPost, "/model-catalog/refresh", []byte(`{"force":true}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "model catalog refresh takes no arguments", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	rec = restDo(t, h, http.MethodPost, "/model-catalog/refresh?force=1", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "model catalog refresh takes no arguments", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	for _, body := range []string{`[1]`, `null`, `true`, `1`, `"argument"`, `{`, `{} {}`, `{} trailing`} {
		t.Run(body, func(t *testing.T) {
			rec := restDo(t, h, http.MethodPost, "/model-catalog/refresh", []byte(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
			assert.Equal(t, "model catalog refresh takes no arguments", restJSON[adapthttp.ErrorResponse](t, rec).Error)
		})
	}
	rec = restDo(t, h, http.MethodPost, "/model-catalog/refresh?", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "model catalog refresh takes no arguments", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	assert.Zero(t, admin.refreshCount())
}

func TestModelCatalogHandler_RefreshBusyIsConflict(t *testing.T) {
	admin := newRestCatalogAdmin()
	admin.refreshErr = fmt.Errorf("cycle: %w", modelcatalog.ErrRefreshBusy)
	rec := restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodPost, "/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "CONFLICT", restErrCode(t, rec))
	assert.Equal(t, "model catalog refresh already in progress; retry later", restJSON[adapthttp.ErrorResponse](t, rec).Error)
}

func TestModelCatalogHandler_RefreshClosedIsUnavailable(t *testing.T) {
	admin := newRestCatalogAdmin()
	admin.refreshErr = modelcatalog.ErrRefreshClosed
	rec := restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodPost, "/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "UNAVAILABLE", restErrCode(t, rec))
}

func TestModelCatalogHandler_UnexpectedErrorHidesChain(t *testing.T) {
	admin := newRestCatalogAdmin()
	admin.refreshErr = errors.New("GET https://catalog.example.test/api.json?token=URLSECRET: 500")
	rec := restDo(t, restAs(catalogMux(admin), restAdmin), http.MethodPost, "/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "INTERNAL_ERROR", restErrCode(t, rec))
	assert.NotContains(t, rec.Body.String(), "URLSECRET")
	assert.NotContains(t, rec.Body.String(), "catalog.example.test")
}
