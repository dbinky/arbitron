package mcp

import (
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfileErrorResult_LunaRouteRefusalVerbatim(t *testing.T) {
	refusal := &provider.LunaRouteRefusal{Reason: provider.ErrLunaRouteBackendUnsupported, Model: "glm-5.3", Backend: "codex", Detail: "LunaRoute on codex not yet supported in this release"}
	err := fmt.Errorf("prepare secret-connection %s: %w", providerTestKey, refusal)
	require.Less(t, apimap.Classify(err).Status, 500)
	got := providerToolErrorDetail(t, profileErrorResult(err))
	assert.Equal(t, ToolErrorDetail{Code: apimap.Classify(err).Code, Message: refusal.Error()}, got)
	assert.NotContains(t, got.Message, providerTestKey)
	assert.NotContains(t, got.Message, "secret-connection")
	spelling := &provider.LunaRouteRefusal{Reason: provider.ErrLunaRouteModelSpelling, Model: "latest", Detail: "use a reviewed fixed LunaRoute id"}
	assert.Equal(t, spelling.Error(), providerToolErrorDetail(t, profileErrorResult(spelling)).Message)
	// Authz still wins even when a typed refusal is present.
	both := fmt.Errorf("%w: %w", provider.ErrForbidden, refusal)
	assert.Equal(t, ToolErrorDetail{Code: apimap.Classify(both).Code, Message: "forbidden: admin only"}, providerToolErrorDetail(t, profileErrorResult(both)))
}
