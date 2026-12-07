package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
)

// Synthetic secrets only.
const (
	providerTestKey     = "sk-test-SYNTHETIC-0001"
	providerTestCredURL = "https://user:SYNTHETIC-PW@example.invalid/x"
)

// secretChain wraps sentinel the way a store, probe or transport failure does:
// the chain text carries both synthetic secrets.
func secretChain(sentinel error) error {
	return fmt.Errorf("dial %s with %s: %w", providerTestCredURL, providerTestKey, sentinel)
}

// captureDefaultLog routes slog.Default into a buffer for the test's lifetime.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// providerToolErrorDetail strictly decodes the coded tool-error envelope.
func providerToolErrorDetail(t *testing.T, res *gomcp.CallToolResult) ToolErrorDetail {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError, "expected a tool error")
	text := resultText(t, res)
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var body ToolErrorBody
	require.NoError(t, dec.Decode(&body), "not the coded envelope: %s", text)
	return body.Error
}

// requireProviderToolError asserts the REST code for err, no secret in the
// message, the sanitized text for 5xx and want for client errors. An empty
// want is only legal for a 5xx.
func requireProviderToolError(t *testing.T, res *gomcp.CallToolResult, err error, want string) ToolErrorDetail {
	t.Helper()
	got := providerToolErrorDetail(t, res)
	class := apimap.Classify(err)
	assert.Equal(t, class.Code, got.Code, "MCP code must equal the REST code for %v", err)
	assert.NotContains(t, got.Message, providerTestKey)
	assert.NotContains(t, got.Message, "SYNTHETIC-PW")
	if class.Status >= 500 {
		assert.Equal(t, sanitizedInternalMessage, got.Message, "5xx text is sanitized like REST")
		return got
	}
	require.NotEmpty(t, want, "an empty want is only legal for a 5xx (got %d)", class.Status)
	assert.Contains(t, got.Message, want)
	return got
}

// Precondition (passes before and after the change): every sentinel whose
// message the tools spell out is a client error, so its static text reaches
// the caller on both surfaces.
func TestProviderClientSentinelsClassifyBelow500(t *testing.T) {
	for _, err := range []error{
		provider.ErrForbidden, provider.ErrUnauthenticated,
		provider.ErrConnectionExists, provider.ErrConnectionNotFound, provider.ErrConnectionInUse,
		provider.ErrAzureAPIVersionRequired, provider.ErrBedrockCredentialsRequired, provider.ErrBedrockInvalidRegion,
		provider.ErrInvalidBaseURL, provider.ErrLunaRouteKeyPrefix, provider.ErrLunaRouteKeyRequired,
		provider.ErrLunaRouteDestinationKeyRequired, provider.ErrLunaRouteEndpoint,
		provider.ErrConnectionChangedConcurrently, provider.ErrLunaRouteStoredCredential,
		provider.ErrProfileExists, provider.ErrProfileNotFound, provider.ErrUnknownProfile, provider.ErrAdvanceConflict,
		provider.ErrAxisNotApplicable, provider.ErrUnknownBackend, provider.ErrInvalidSelection,
		provider.ErrInvalidEffort, provider.ErrInvalidContextWindow, provider.ErrNoEligibleCandidate,
		provider.ErrSpecificVersionUnavailable, provider.ErrExecutionRevisionStale,
		modelcatalog.ErrRefreshBusy, identity.ErrForbidden, identity.ErrUnauthenticated,
		modelidentity.ErrInvalid, modelidentity.ErrConflict, apimap.ErrInvalidWindow,
	} {
		assert.Less(t, apimap.Classify(err).Status, 500, "%v", err)
	}
}

func TestConnErrorResult_CodedLikeREST(t *testing.T) {
	logs := captureDefaultLog(t)
	for _, tc := range []struct {
		sentinel error
		want     string
	}{
		{provider.ErrForbidden, "forbidden: admin only"},
		{provider.ErrUnauthenticated, "authentication required"},
		{provider.ErrConnectionExists, `connection "c" already exists`},
		{provider.ErrConnectionNotFound, `connection "c" not found`},
		{provider.ErrAzureAPIVersionRequired, `connection "c": azure connections require an api-version in extras`},
		{provider.ErrBedrockCredentialsRequired, `connection "c": bedrock connections require region and access-key-id in extras`},
		{provider.ErrBedrockInvalidRegion, `connection "c": bedrock region is not a well-formed AWS region`},
		{provider.ErrInvalidBaseURL, `connection "c": base_url must be an https URL`},
		{provider.ErrLunaRouteKeyPrefix, `LunaRoute keys start with "lr_"`},
		{provider.ErrLunaRouteKeyRequired, "supply a LunaRoute lr_ api_key"},
		{provider.ErrLunaRouteDestinationKeyRequired, "requires a new api_key for the destination provider"},
		{provider.ErrLunaRouteEndpoint, provider.LunaRouteHostedRoot},
		{provider.ErrConnectionChangedConcurrently, `connection "c" changed concurrently`},
		{provider.ErrMasterKeyMissing, ""},
		{errors.New("connection store exploded"), ""},
	} {
		t.Run(tc.sentinel.Error(), func(t *testing.T) {
			err := secretChain(tc.sentinel)
			requireProviderToolError(t, connErrorResult("create", "c", err), err, tc.want)
		})
	}
	assert.NotContains(t, logs.String(), providerTestKey, "the connection tools never log an error chain")
	assert.NotContains(t, logs.String(), "SYNTHETIC-PW")
}

func TestConnErrorResult_InUseNamesProfiles(t *testing.T) {
	err := fmt.Errorf("%w: referenced by profiles [alpha beta]", provider.ErrConnectionInUse)
	got := providerToolErrorDetail(t, connErrorResult("delete", "c", err))
	assert.Equal(t, ToolErrorDetail{Code: apimap.Classify(err).Code, Message: err.Error()}, got, "REST echoes the in-use text; so does MCP")
}

func TestDiscoveryErrorResult_CodedLikeREST(t *testing.T) {
	logs := captureDefaultLog(t)
	gateway := provider.ClassifyLunaRoute(provider.LunaRouteOutcome{Operation: provider.LunaRouteListModels, Status: 401, Body: "echo " + providerTestKey, Secrets: []string{providerTestKey}})
	require.Equal(t, "UPSTREAM_ERROR", apimap.Classify(gateway).Code)
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"forbidden", secretChain(provider.ErrForbidden), "forbidden: admin only"},
		{"unauthenticated", secretChain(provider.ErrUnauthenticated), "authentication required"},
		{"not found", secretChain(provider.ErrConnectionNotFound), `connection "lr" not found`},
		{"gateway failure", gateway, ""},
		{"stored credential", secretChain(provider.ErrLunaRouteStoredCredential), `connection "lr": ` + provider.ErrLunaRouteStoredCredential.Error()},
		{"endpoint", secretChain(provider.ErrLunaRouteEndpoint), `connection "lr": ` + provider.ErrLunaRouteEndpoint.Error()},
		{"ports missing", secretChain(provider.ErrSelectionPortsMissing), ""},
		{"unknown", secretChain(errors.New("probe exploded")), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireProviderToolError(t, discoveryErrorResult("lr", tc.err), tc.err, tc.want)
		})
	}
	assert.NotContains(t, logs.String(), providerTestKey)
	assert.NotContains(t, logs.String(), "SYNTHETIC-PW")
}

func TestProfileErrorResult_CodedLikeREST(t *testing.T) {
	logs := captureDefaultLog(t)
	refusal := &provider.LunaRouteRefusal{Reason: provider.ErrLunaRouteBackendUnsupported, Model: "glm-5.3", Backend: "codex", Detail: "LunaRoute on codex not yet supported in this release"}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{provider.ErrForbidden, "forbidden: admin only"},
		{provider.ErrUnauthenticated, "authentication required"},
		{refusal, refusal.Error()},
		{provider.ErrAxisNotApplicable, "requested axis is not applicable"},
		{provider.ErrProfileExists, "profile already exists"},
		{provider.ErrProfileNotFound, "profile not found"},
		{provider.ErrUnknownProfile, "profile not found"},
		{provider.ErrAdvanceConflict, "profile changed concurrently"},
		{modelcatalog.ErrRefreshBusy, "model catalog refresh in progress"},
		{provider.ErrExecutionRevisionStale, "execution configuration changed"},
		{provider.ErrNoEligibleCandidate, "no eligible model candidate"},
		{provider.ErrSpecificVersionUnavailable, "no specific model version available"},
		{provider.ErrUnknownBackend, "unknown backend"},
		{provider.ErrInvalidSelection, "invalid profile selection"},
		{provider.ErrInvalidEffort, "invalid effort"},
		{provider.ErrInvalidContextWindow, "invalid context window"},
		{provider.ErrExecutionRevisionUnavailable, ""},
		{modelcatalog.ErrInventoryIncomplete, ""},
		{provider.ErrSelectionPortsMissing, ""},
		{provider.ErrProfileMutationUnavailable, ""},
		{provider.ErrReadOnlyStore, ""},
		{errors.New("profile store exploded"), ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			err := secretChain(tc.err)
			requireProviderToolError(t, profileErrorResult(err), err, tc.want)
		})
	}
	assert.NotContains(t, logs.String(), providerTestKey)
	assert.NotContains(t, logs.String(), "SYNTHETIC-PW")
}

func TestModelCatalogError_CodedLikeREST(t *testing.T) {
	logs := captureDefaultLog(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{identity.ErrUnauthenticated, "authentication required"},
		{identity.ErrForbidden, "admin only"},
		{modelcatalog.ErrRefreshBusy, "model catalog refresh already in progress"},
		{modelcatalog.ErrRefreshClosed, ""},
		{errors.New("catalog fetch failed"), ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			err := secretChain(tc.err)
			requireProviderToolError(t, modelCatalogError(err), err, tc.want)
		})
	}
	// Cancellation keeps whatever code REST gives it; its text is static either way.
	canceled := secretChain(context.Canceled)
	want := "model catalog request cancelled"
	if apimap.Classify(canceled).Status >= 500 {
		want = ""
	}
	requireProviderToolError(t, modelCatalogError(canceled), canceled, want)
	assert.NotContains(t, logs.String(), providerTestKey)
	assert.NotContains(t, logs.String(), "SYNTHETIC-PW")
}

func TestModelIdentityPolicyError_CodedLikeREST(t *testing.T) {
	logs := captureDefaultLog(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{identity.ErrUnauthenticated, "authentication required"},
		{identity.ErrForbidden, "admin only"},
		{modelidentity.ErrConflict, "identity policy revision conflict: re-read the policy and retry"},
		{modelidentity.ErrNoMutationGate, ""},
		{errors.New("policy store exploded"), ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			err := secretChain(tc.err)
			requireProviderToolError(t, modelIdentityPolicyError(err), err, tc.want)
		})
	}
	// Validation text is built from the submitted rules only; REST echoes it.
	invalid := fmt.Errorf("%w: rules[0].pattern %q does not compile", modelidentity.ErrInvalid, "claude-(")
	got := providerToolErrorDetail(t, modelIdentityPolicyError(invalid))
	assert.Equal(t, ToolErrorDetail{Code: apimap.Classify(invalid).Code, Message: invalid.Error()}, got)
	assert.NotContains(t, logs.String(), providerTestKey)
}
