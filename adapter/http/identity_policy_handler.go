package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelidentity"
)

// IdentityPolicyHandler serves GET/PUT /model-identity-policy. The admin gate
// and the mutation gate live in modelidentity.PolicyService.
type IdentityPolicyHandler struct {
	svc *modelidentity.PolicyService
}

// NewIdentityPolicyHandler builds the handler over the shared policy service.
func NewIdentityPolicyHandler(svc *modelidentity.PolicyService) *IdentityPolicyHandler {
	return &IdentityPolicyHandler{svc: svc}
}

// Get handles GET /model-identity-policy.
func (h *IdentityPolicyHandler) Get(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.Get(r.Context())
	if err != nil {
		writeClassifiedError(w, err, identityPolicyErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.IdentityPolicy(p))
}

// Update handles PUT /model-identity-policy {"expectedRevision", "rules"}.
func (h *IdentityPolicyHandler) Update(w http.ResponseWriter, r *http.Request) {
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return
	}
	for key := range fields {
		if key != "expectedRevision" && key != "rules" {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "unknown identity policy field")
			return
		}
	}
	expected, err := parsePolicyRevision(fields["expectedRevision"])
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	rules, err := parsePolicyRulesBody(fields["rules"])
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	p, err := h.svc.Update(r.Context(), expected, rules)
	if err != nil {
		writeClassifiedError(w, err, identityPolicyErrorMessage(err))
		return
	}
	WriteJSON(w, http.StatusOK, apimap.IdentityPolicy(p))
}

// parsePolicyRevision mirrors adapter/mcp/tools_model_identity_policy.go:parseRevision.
func parsePolicyRevision(raw json.RawMessage) (int64, error) {
	invalid := errors.New("expectedRevision must be a positive integer")
	var v any
	if raw == nil || json.Unmarshal(raw, &v) != nil {
		return 0, invalid
	}
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < 1 || f >= math.MaxInt64 {
		return 0, invalid
	}
	return int64(f), nil
}

// parsePolicyRulesBody mirrors adapter/mcp/tools_model_identity_policy.go:parsePolicyRules
// with the camelCase key versionGroups.
func parsePolicyRulesBody(raw json.RawMessage) ([]modelidentity.PatternRule, error) {
	var v any
	if raw == nil || json.Unmarshal(raw, &v) != nil {
		return nil, errors.New("rules must be an array")
	}
	list, ok := v.([]any)
	if !ok {
		return nil, errors.New("rules must be an array")
	}
	rules := make([]modelidentity.PatternRule, 0, len(list))
	for i, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("rules[%d] must be an object", i)
		}
		var rule modelidentity.PatternRule
		for key, val := range obj {
			switch key {
			case "providers":
				vals, ok := val.([]any)
				if !ok {
					return nil, fmt.Errorf("rules[%d].providers must be an array of strings", i)
				}
				for _, item := range vals {
					s, ok := item.(string)
					if !ok {
						return nil, fmt.Errorf("rules[%d].providers must be an array of strings", i)
					}
					rule.Providers = append(rule.Providers, s)
				}
			case "tier":
				s, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("rules[%d].tier must be a string", i)
				}
				rule.Tier = s
			case "pattern":
				s, ok := val.(string)
				if !ok {
					return nil, fmt.Errorf("rules[%d].pattern must be a string", i)
				}
				rule.Pattern = s
			case "versionGroups":
				vals, ok := val.([]any)
				if !ok {
					return nil, fmt.Errorf("rules[%d].versionGroups must be an array of integers", i)
				}
				for _, item := range vals {
					f, ok := item.(float64)
					if !ok || f != math.Trunc(f) || math.Abs(f) > math.MaxInt32 {
						return nil, fmt.Errorf("rules[%d].versionGroups must be an array of integers", i)
					}
					rule.VersionGroups = append(rule.VersionGroups, int(f))
				}
			default:
				return nil, fmt.Errorf("rules[%d] has unknown field %q", i, key)
			}
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// identityPolicyErrorMessage mirrors adapter/mcp/tools_model_identity_policy.go:modelIdentityPolicyError.
// ErrInvalid's text is built only from the request's rules.
func identityPolicyErrorMessage(err error) string {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, identity.ErrForbidden):
		return "admin only"
	case errors.Is(err, modelidentity.ErrInvalid):
		return err.Error()
	case errors.Is(err, modelidentity.ErrConflict):
		return "identity policy revision conflict: re-read the policy and retry"
	default:
		return "identity policy unavailable"
	}
}
