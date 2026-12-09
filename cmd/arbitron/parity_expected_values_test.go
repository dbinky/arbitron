package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityExpectedChanges_RejectsApprovedPathWithWrongValue(t *testing.T) {
	for _, tc := range []struct{ tool, label, mcp, rest, bad string }{
		{"instance_set_priority", "success", `{"status":"updated","id":"run","priority":"high"}`, `{"status":"priority_updated"}`, `{"status":"WRONG"}`},
		{"notification_mark_read", "success", `{"status":"all marked read"}`, `{"status":"ok"}`, `{"status":"WRONG"}`},
		{"connection_get", "redacted-credentials", `{"name":"fx-cred","provider":"openrouter","base_url":"https://user:SYNTHETIC-PW@example.invalid/x"}`, `{"name":"fx-cred","provider":"openrouter","baseUrl":"https://example.invalid/x"}`, `{"name":"fx-cred","provider":"openrouter","baseUrl":"https://wrong.invalid/x"}`},
		{"model_catalog_refresh", "offline", `{"changes":null}`, `{"changes":[]}`, `{"changes":[{"lost":"content"}]}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			c := parityFixtureNamed(t, tc.tool+"/"+tc.label)
			cp := parityCapture{RESTStatus: 200, MCPText: tc.mcp, RESTBody: []byte(tc.rest)}
			require.Empty(t, validateParityExpected(c, caseInput{}, cp))
			cp.RESTBody = []byte(tc.bad)
			require.NotEmpty(t, validateParityExpected(c, caseInput{}, cp), "an approved changed-value path cannot excuse an arbitrary value")
		})
	}
}
