package mcp

import (
	"encoding/json"
	"fmt"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runner"
)

func TestReadinessErrors_StaticUnavailableOnAllProviderSurfaces(t *testing.T) {
	const marker = "dependency-detail-marker"
	for name, err := range map[string]error{
		"direct":  runner.ErrRunnerInventoryNotReady,
		"wrapped": fmt.Errorf("%s: %w", marker, runner.ErrRunnerInventoryNotReady),
	} {
		t.Run(name, func(t *testing.T) {
			results := map[string]*gomcp.CallToolResult{
				"connection": connErrorResult("create", "c", err),
				"discovery":  discoveryErrorResult("c", err),
				"profile":    profileErrorResult(err),
				"catalog":    modelCatalogError(err),
				"runner":     runnerErrorResult(err),
				"provider":   providerToolError(err, "ignored fallback"),
			}
			for surface, res := range results {
				require.NotNil(t, res, surface)
				require.True(t, res.IsError, surface)
				text := resultText(t, res)
				assert.NotContains(t, text, marker, surface)
				assert.NotContains(t, text, "ignored fallback", surface)
				var body map[string]any
				require.NoError(t, json.Unmarshal([]byte(text), &body), "%s: %s", surface, text)
				errObj, ok := body["error"].(map[string]any)
				require.True(t, ok, "%s: %s", surface, text)
				assert.Equal(t, "UNAVAILABLE", errObj["code"], surface)
				assert.Equal(t, "runner inventory not ready", errObj["message"], surface)
			}
		})
	}
}
