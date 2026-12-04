package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
)

// ProfileHandler serves /profiles and /providers/capabilities. Authorization
// lives in provider.ProfileService: reads need any identity, writes an admin.
type ProfileHandler struct {
	svc *provider.ProfileService
}

// NewProfileHandler builds the handler over the shared profile service.
func NewProfileHandler(svc *provider.ProfileService) *ProfileHandler {
	return &ProfileHandler{svc: svc}
}

var profileCreateFields = []string{"alias", "kind", "selectionMode", "followTarget", "connectionRef", "model", "backend", "allowedTools", "contextWindow", "effort"}

var profileUpdateFields = []string{"kind", "selectionMode", "followTarget", "revision", "connectionRef", "model", "backend", "allowedTools", "contextWindow", "effort"}

// List handles GET /profiles[?limit&offset].
func (h *ProfileHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	list, err := h.svc.List(r.Context())
	if err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	out := apimap.ApplyWindow(apimap.Profiles(list), win)
	if out == nil {
		out = []apidto.Profile{}
	}
	WriteJSON(w, http.StatusOK, out)
}

// Get handles GET /profiles/{alias}.
func (h *ProfileHandler) Get(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.Get(r.Context(), urlParam(r, "alias"))
	if err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.Profile(p))
}

// Create handles POST /profiles (admin; the service enforces it).
func (h *ProfileHandler) Create(w http.ResponseWriter, r *http.Request) {
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return
	}
	if !requireKnownFields(w, fields, profileCreateFields...) {
		return
	}
	p, err := profileFromBody(fields)
	if err != nil {
		writeProfileBodyError(w, err)
		return
	}
	stored, eff, err := h.svc.Create(r.Context(), p)
	if err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusCreated, apimap.ProfileMutation("created", stored, eff))
}

// Update handles PUT /profiles/{alias} as a merge (admin; the service enforces it).
func (h *ProfileHandler) Update(w http.ResponseWriter, r *http.Request) {
	alias := urlParam(r, "alias")
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return
	}
	if !requireKnownFields(w, fields, profileUpdateFields...) {
		return
	}
	patch, err := patchFromBody(fields)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	stored, eff, err := h.svc.UpdatePatch(r.Context(), alias, patch)
	if err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.ProfileMutation("updated", stored, eff))
}

// Delete handles DELETE /profiles/{alias} (admin; the service enforces it).
func (h *ProfileHandler) Delete(w http.ResponseWriter, r *http.Request) {
	alias := urlParam(r, "alias")
	if err := h.svc.Delete(r.Context(), alias); err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apidto.ProfileDeleteResult{Status: "deleted", Alias: alias})
}

// Capabilities handles GET /providers/capabilities.
func (h *ProfileHandler) Capabilities(w http.ResponseWriter, r *http.Request) {
	rules, err := h.svc.Capabilities(r.Context())
	if err != nil {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.CapabilityRules(rules))
}

// writeProfileBodyError sends axis parse failures through the classifier (with
// the MCP guidance text) and every other body-shape error as a 400.
func writeProfileBodyError(w http.ResponseWriter, err error) {
	if errors.Is(err, provider.ErrInvalidContextWindow) || errors.Is(err, provider.ErrInvalidEffort) {
		writeClassifiedError(w, err, profileErrorMessage(err))
		return
	}
	WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
}

// profileFromBody mirrors adapter/mcp/tools_profile.go:profileFromArgs with
// camelCase keys. Axis strings are parsed here; "" normalizes to the default.
func profileFromBody(fields map[string]json.RawMessage) (provider.Profile, error) {
	str := func(key string) (string, error) {
		v, _, err := stringField(fields, key)
		return v, err
	}
	alias, err := str("alias")
	if err != nil {
		return provider.Profile{}, err
	}
	if alias == "" {
		return provider.Profile{}, errors.New("alias is required")
	}
	kind, err := str("kind")
	if err != nil {
		return provider.Profile{}, err
	}
	if kind == "" {
		return provider.Profile{}, errors.New("kind is required")
	}
	allowed, _, err := stringSliceField(fields, "allowedTools")
	if err != nil {
		return provider.Profile{}, err
	}
	cwStr, err := str("contextWindow")
	if err != nil {
		return provider.Profile{}, err
	}
	cw, err := provider.ParseContextWindow(cwStr)
	if err != nil {
		return provider.Profile{}, err
	}
	effStr, err := str("effort")
	if err != nil {
		return provider.Profile{}, err
	}
	eff, err := provider.ParseEffort(effStr)
	if err != nil {
		return provider.Profile{}, err
	}
	connRef, err := str("connectionRef")
	if err != nil {
		return provider.Profile{}, err
	}
	model, err := str("model")
	if err != nil {
		return provider.Profile{}, err
	}
	backend, err := str("backend")
	if err != nil {
		return provider.Profile{}, err
	}
	mode, err := str("selectionMode")
	if err != nil {
		return provider.Profile{}, err
	}
	target, _, err := followTargetField(fields)
	if err != nil {
		return provider.Profile{}, err
	}
	return provider.Profile{
		Alias:         alias,
		SelectionMode: provider.SelectionMode(mode),
		FollowTarget:  target,
		Kind:          provider.ProfileKind(kind),
		ConnectionRef: connRef,
		Model:         model,
		Backend:       backend,
		AllowedTools:  allowed,
		ContextWindow: cw,
		Effort:        eff,
	}, nil
}

// patchFromBody mirrors adapter/mcp/tools_profile.go:patchFromArgs: an absent
// key leaves the stored value, a present key (even "") replaces it, a null
// followTarget clears it, a null allowedTools becomes [] and a null revision is
// treated as absent.
func patchFromBody(fields map[string]json.RawMessage) (provider.ProfilePatch, error) {
	var patch provider.ProfilePatch
	strPtr := func(key string) (*string, error) {
		v, present, err := stringField(fields, key)
		if err != nil || !present {
			return nil, err
		}
		return &v, nil
	}
	var err error
	if patch.SelectionMode, err = strPtr("selectionMode"); err != nil {
		return provider.ProfilePatch{}, err
	}
	target, present, err := followTargetField(fields)
	if err != nil {
		return provider.ProfilePatch{}, err
	}
	if present {
		patch.FollowTarget = &target
	}
	if raw, ok := fields["revision"]; ok && !profileJSONNull(raw) {
		rev, _, err := int64Field(fields, "revision")
		if err != nil || rev < 1 {
			return provider.ProfilePatch{}, errors.New("revision must be a positive integer")
		}
		patch.ExpectedRevision = &rev
	}
	if patch.Kind, err = strPtr("kind"); err != nil {
		return provider.ProfilePatch{}, err
	}
	if patch.ConnectionRef, err = strPtr("connectionRef"); err != nil {
		return provider.ProfilePatch{}, err
	}
	if patch.Model, err = strPtr("model"); err != nil {
		return provider.ProfilePatch{}, err
	}
	if patch.Backend, err = strPtr("backend"); err != nil {
		return provider.ProfilePatch{}, err
	}
	if _, ok := fields["allowedTools"]; ok {
		tools, _, err := stringSliceField(fields, "allowedTools")
		if err != nil {
			return provider.ProfilePatch{}, err
		}
		if tools == nil {
			tools = []string{}
		}
		patch.AllowedTools = &tools
	}
	if patch.ContextWindow, err = strPtr("contextWindow"); err != nil {
		return provider.ProfilePatch{}, err
	}
	if patch.Effort, err = strPtr("effort"); err != nil {
		return provider.ProfilePatch{}, err
	}
	return patch, nil
}

// followTargetField decodes followTarget: absent → (nil,false); null →
// (nil,true); an object of string provider/tier → the target.
func followTargetField(fields map[string]json.RawMessage) (*provider.FollowTarget, bool, error) {
	obj, present, err := objectField(fields, "followTarget")
	if err != nil {
		return nil, present, errors.New("followTarget must be an object with provider and tier")
	}
	if !present || obj == nil {
		return nil, present, nil
	}
	target := &provider.FollowTarget{}
	for _, key := range []string{"provider", "tier"} {
		v, _, err := stringField(obj, key)
		if err != nil {
			return nil, true, fmt.Errorf("followTarget.%s must be a string", key)
		}
		if key == "provider" {
			target.Provider = v
		} else {
			target.Tier = v
		}
	}
	return target, true, nil
}

func profileJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// profileErrorMessage returns the static MCP profileErrorResult text
// (adapter/mcp/tools_profile.go). Never the error chain: recognised sentinels can
// be wrapped by inventory, discovery or persistence diagnostics.
func profileErrorMessage(err error) string {
	var lunaRefusal *provider.LunaRouteRefusal
	switch {
	case errors.Is(err, identity.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, identity.ErrUnauthenticated):
		return "authentication required"
	case errors.As(err, &lunaRefusal):
		return lunaRefusal.Error()
	case errors.Is(err, provider.ErrAxisNotApplicable):
		return "requested axis is not applicable; check provider_capabilities for the backend/model"
	case errors.Is(err, provider.ErrProfileExists):
		return "profile already exists"
	case errors.Is(err, provider.ErrProfileNotFound), errors.Is(err, provider.ErrUnknownProfile):
		return "profile not found"
	case errors.Is(err, provider.ErrAdvanceConflict):
		return "profile changed concurrently: re-read it (GET /profiles/{alias}) and retry"
	case errors.Is(err, modelcatalog.ErrRefreshBusy):
		return "model catalog refresh in progress; retry later"
	case errors.Is(err, provider.ErrExecutionRevisionStale):
		return "execution configuration changed while the profile was being prepared; retry"
	case errors.Is(err, provider.ErrExecutionRevisionUnavailable):
		return "execution configuration could not be verified; retry later (see server logs)"
	case errors.Is(err, modelcatalog.ErrInventoryIncomplete):
		return "execution-path inventory is incomplete; retry later (see server logs)"
	case errors.Is(err, provider.ErrSelectionPortsMissing):
		return "model selection ports not configured; contact the administrator"
	case errors.Is(err, provider.ErrNoEligibleCandidate):
		return "no eligible model candidate for the follow target; refresh the catalog or choose a confirmed fixed model version"
	case errors.Is(err, provider.ErrSpecificVersionUnavailable):
		return "no specific model version available; set the profile to a fixed model version supported on its routes"
	case errors.Is(err, provider.ErrUnknownBackend):
		return "unknown backend; check provider_capabilities for supported backends"
	case errors.Is(err, provider.ErrInvalidSelection):
		return "invalid profile selection: a pinned profile cannot have a follow target; following requires provider and tier, a confirmed fixed model and compatible routes"
	case errors.Is(err, provider.ErrInvalidEffort):
		return "invalid effort; check provider_capabilities for supported effort levels"
	case errors.Is(err, provider.ErrInvalidContextWindow):
		return "invalid context window; check provider_capabilities for supported context tiers"
	default:
		return "profile operation failed; re-read the profile before retrying or contact the administrator"
	}
}
