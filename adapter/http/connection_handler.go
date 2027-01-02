package http

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
)

// ConnectionHandler serves /api/v1/connections. Every operation calls the
// same admin-gated service method as the matching MCP connection_* tool;
// authorization lives in those services. Responses are built by apimap
// (URL credentials redacted) and never carry key material.
type ConnectionHandler struct {
	conns     *provider.ConnectionService
	discovery *provider.ModelDiscoveryService
}

// NewConnectionHandler wires the handler. A nil discovery makes
// GET /connections/{name}/models answer 503 UNAVAILABLE.
func NewConnectionHandler(conns *provider.ConnectionService, discovery *provider.ModelDiscoveryService) *ConnectionHandler {
	return &ConnectionHandler{conns: conns, discovery: discovery}
}

func connBadRequest(w http.ResponseWriter, message string) {
	WriteError(w, http.StatusBadRequest, "BAD_REQUEST", message)
}

// connectionErrorMessage mirrors the MCP connErrorResult texts
// (adapter/mcp/tools_connection.go). It never echoes a store error chain,
// which can carry URLs; ErrConnectionInUse names only profile aliases.
func connectionErrorMessage(name string, err error) string {
	switch {
	case errors.Is(err, provider.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, provider.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, provider.ErrConnectionExists):
		return fmt.Sprintf("connection %q already exists", name)
	case errors.Is(err, provider.ErrConnectionNotFound):
		return fmt.Sprintf("connection %q not found", name)
	case errors.Is(err, provider.ErrConnectionInUse):
		return err.Error()
	case errors.Is(err, provider.ErrAzureAPIVersionRequired):
		return fmt.Sprintf("connection %q: azure connections require an api-version in extras", name)
	case errors.Is(err, provider.ErrBedrockCredentialsRequired):
		return fmt.Sprintf("connection %q: bedrock connections require region and access-key-id in extras", name)
	case errors.Is(err, provider.ErrBedrockInvalidRegion):
		return fmt.Sprintf("connection %q: bedrock region is not a well-formed AWS region", name)
	case errors.Is(err, provider.ErrLunaRouteKeyPrefix):
		return fmt.Sprintf(`connection %q: LunaRoute keys start with "lr_"; keys from other providers are rejected, never forwarded through LunaRoute`, name)
	case errors.Is(err, provider.ErrLunaRouteKeyRequired):
		return fmt.Sprintf("connection %q: supply a LunaRoute lr_ apiKey (required on create and when switching an existing connection to lunaroute)", name)
	case errors.Is(err, provider.ErrLunaRouteDestinationKeyRequired):
		return fmt.Sprintf("connection %q: switching away from LunaRoute requires a new apiKey for the destination provider", name)
	case errors.Is(err, provider.ErrLunaRouteEndpoint):
		return fmt.Sprintf("connection %q: LunaRoute connections must use the hosted endpoint https://gw.lunaroute.com; leave baseUrl empty or set it to that root", name)
	case errors.Is(err, provider.ErrInvalidBaseURL):
		return fmt.Sprintf("connection %q: baseUrl must be an https URL on a public host", name)
	case errors.Is(err, provider.ErrRedactedValue):
		return fmt.Sprintf("connection %q: a value is the REDACTED placeholder from a read; resubmit the real value or omit the field", name)
	case errors.Is(err, provider.ErrConnectionChangedConcurrently):
		return fmt.Sprintf("connection %q changed concurrently; re-read it and retry", name)
	default:
		return "connection request failed"
	}
}

// discoveryErrorMessage mirrors the MCP discoveryErrorResult texts
// (adapter/mcp/tools_connection_models.go).
func discoveryErrorMessage(name string, err error) string {
	var failure *provider.LunaRouteFailure
	switch {
	case errors.Is(err, provider.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, provider.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, provider.ErrConnectionNotFound):
		return fmt.Sprintf("connection %q not found", name)
	case errors.As(err, &failure):
		return fmt.Sprintf("connection %q: %s", name, failure.Error())
	case errors.Is(err, provider.ErrLunaRouteStoredCredential):
		return fmt.Sprintf("connection %q: %s", name, provider.ErrLunaRouteStoredCredential.Error())
	case errors.Is(err, provider.ErrLunaRouteEndpoint):
		return fmt.Sprintf("connection %q: %s", name, provider.ErrLunaRouteEndpoint.Error())
	case errors.Is(err, provider.ErrSelectionPortsMissing):
		return "model discovery is not configured; contact the administrator"
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return "runner inventory not ready"
	default:
		return "model listing failed"
	}
}

// List handles GET /connections[?limit=&offset=].
func (h *ConnectionHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	conns, err := h.conns.List(r.Context())
	if err != nil {
		writeClassifiedError(w, err, connectionErrorMessage("", err))
		return
	}
	conns = apimap.ApplyWindow(conns, win)
	WriteJSON(w, http.StatusOK, apimap.Connections(conns))
}

// Get handles GET /connections/{name}.
func (h *ConnectionHandler) Get(w http.ResponseWriter, r *http.Request) {
	name := urlParam(r, "name")
	conn, err := h.conns.Get(r.Context(), name)
	if err != nil {
		writeClassifiedError(w, err, connectionErrorMessage(name, err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.Connection(conn))
}

// Create handles POST /connections with
// {"name","provider","baseUrl","apiKey","extras"}.
func (h *ConnectionHandler) Create(w http.ResponseWriter, r *http.Request) {
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return
	}
	if !requireKnownFields(w, fields, "name", "provider", "baseUrl", "apiKey", "extras") {
		return
	}
	name, _, err := stringField(fields, "name")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	if name == "" {
		connBadRequest(w, "name is required")
		return
	}
	providerID, _, err := stringField(fields, "provider")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	baseURL, _, err := stringField(fields, "baseUrl")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	apiKey, _, err := stringField(fields, "apiKey")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	if apiKey == "" {
		connBadRequest(w, "apiKey is required")
		return
	}
	extras, _, err := stringMapField(fields, "extras")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}

	conn := provider.Connection{Name: name, Provider: providerID, BaseURL: baseURL, Extras: extras}
	// apiKey is consumed only by Create (sealed by the store); it is never
	// placed in the response or logged.
	if err := h.conns.Create(r.Context(), conn, apiKey); err != nil {
		writeClassifiedError(w, err, connectionErrorMessage(name, err))
		return
	}
	slog.Info("connection created", slog.String("connection", name), slog.String("provider", providerID))
	// LunaRoute rows are normalized at write; echo what was stored, like MCP.
	if provider.IsLunaRoute(providerID) {
		if stored, gerr := h.conns.Get(r.Context(), name); gerr == nil {
			conn = stored
		}
	}
	WriteJSON(w, http.StatusCreated, apidto.ConnectionMutation{Status: "created", Connection: apimap.Connection(conn)})
}

// Update handles PUT /connections/{name} with
// {"provider","baseUrl","apiKey","extras"}. Absent extras preserve the stored
// map (null clears it to {}); an absent or empty apiKey preserves the key.
func (h *ConnectionHandler) Update(w http.ResponseWriter, r *http.Request) {
	name := urlParam(r, "name")
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return
	}
	if !requireKnownFields(w, fields, "provider", "baseUrl", "apiKey", "extras") {
		return
	}
	providerID, _, err := stringField(fields, "provider")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	baseURL, _, err := stringField(fields, "baseUrl")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	apiKey, _, err := stringField(fields, "apiKey")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	extras, extrasPresent, err := stringMapField(fields, "extras")
	if err != nil {
		connBadRequest(w, err.Error())
		return
	}
	var extrasPtr *map[string]string
	if extrasPresent {
		if extras == nil {
			extras = map[string]string{}
		}
		extrasPtr = &extras
	}
	var keyPtr *string
	if apiKey != "" {
		keyPtr = &apiKey
	}

	conn := provider.Connection{Name: name, Provider: providerID, BaseURL: baseURL}
	if err := h.conns.UpdatePatch(r.Context(), conn, extrasPtr, keyPtr); err != nil {
		writeClassifiedError(w, err, connectionErrorMessage(name, err))
		return
	}
	slog.Info("connection updated", slog.String("connection", name), slog.Bool("key_rotated", keyPtr != nil))
	stored, err := h.conns.Get(r.Context(), name)
	if err != nil {
		writeClassifiedError(w, err, connectionErrorMessage(name, err))
		return
	}
	WriteJSON(w, http.StatusOK, apidto.ConnectionMutation{Status: "updated", Connection: apimap.Connection(stored)})
}

// Delete handles DELETE /connections/{name}.
func (h *ConnectionHandler) Delete(w http.ResponseWriter, r *http.Request) {
	name := urlParam(r, "name")
	if err := h.conns.Delete(r.Context(), name); err != nil {
		writeClassifiedError(w, err, connectionErrorMessage(name, err))
		return
	}
	slog.Info("connection deleted", slog.String("connection", name))
	WriteJSON(w, http.StatusOK, apidto.ConnectionDeleteResult{Status: "deleted", Connection: name})
}

// Models handles GET /connections/{name}/models[?limit=&offset=]; the window
// applies to the discovered models.
func (h *ConnectionHandler) Models(w http.ResponseWriter, r *http.Request) {
	if h.discovery == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "model discovery not available")
		return
	}
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	name := urlParam(r, "name")
	view, err := h.discovery.Discover(r.Context(), name)
	if err != nil {
		// Store/probe errors can carry foreign credentials: log the name only.
		slog.Warn("connection models failed", slog.String("connection", name))
		writeClassifiedError(w, err, discoveryErrorMessage(name, err))
		return
	}
	view.Models = apimap.ApplyWindow(view.Models, win)
	WriteJSON(w, http.StatusOK, apimap.DiscoveryView(view))
}
