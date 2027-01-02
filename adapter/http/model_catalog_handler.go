package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/runner"
)

// ModelCatalogAdmin is the admin catalog surface behind /model-catalog. The
// production implementation is modelcatalog.AdminService, which owns the admin
// gate; it is the same instance the MCP model_catalog_* tools use.
type ModelCatalogAdmin interface {
	List(ctx context.Context) (modelcatalog.PublicCatalogView, error)
	RefreshNow(ctx context.Context) (modelcatalog.PublicRefreshReport, error)
}

// ModelCatalogHandler serves GET /model-catalog and POST /model-catalog/refresh.
type ModelCatalogHandler struct {
	admin ModelCatalogAdmin
}

// NewModelCatalogHandler builds the handler over the shared admin face.
func NewModelCatalogHandler(admin ModelCatalogAdmin) *ModelCatalogHandler {
	return &ModelCatalogHandler{admin: admin}
}

const modelCatalogNoArgs = "model catalog refresh takes no arguments"

// List handles GET /model-catalog[?limit&offset]; the window slices entries.
func (h *ModelCatalogHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	view, err := h.admin.List(r.Context())
	if err != nil {
		writeClassifiedError(w, err, modelCatalogErrorMessage(err))
		return
	}
	out := apimap.CatalogView(view)
	out.Entries = apimap.ApplyWindow(out.Entries, win)
	WriteJSON(w, http.StatusOK, out)
}

// Refresh handles POST /model-catalog/refresh. Like the MCP tool it takes no
// arguments: an empty body or {} only, and no query string.
func (h *ModelCatalogHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", modelCatalogNoArgs)
		return
	}
	if r.Body != nil {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAPIBodyBytes))
		var fields map[string]json.RawMessage
		if err != nil || (len(bytes.TrimSpace(data)) > 0 &&
			(json.Unmarshal(data, &fields) != nil || fields == nil || len(fields) > 0)) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", modelCatalogNoArgs)
			return
		}
	}
	report, err := h.admin.RefreshNow(r.Context())
	if err != nil {
		writeClassifiedError(w, err, modelCatalogErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.RefreshReport(report))
}

// modelCatalogErrorMessage mirrors adapter/mcp/tools_model_catalog.go:modelCatalogError.
// Static text only: a fetch or store error can carry the catalog URL and token.
func modelCatalogErrorMessage(err error) string {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, identity.ErrForbidden):
		return "admin only"
	case errors.Is(err, modelcatalog.ErrRefreshBusy):
		return "model catalog refresh already in progress; retry later"
	case errors.Is(err, modelcatalog.ErrRefreshClosed):
		return "model catalog refresh is shutting down"
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return "runner inventory not ready"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "model catalog request cancelled"
	default:
		return "model catalog unavailable; see server logs"
	}
}
