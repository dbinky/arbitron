package arbcli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The compatibility inventory was frozen before the phase-2 MCP producers
// converged on the REST shapes (paired:4). These old consumers rely on result
// shapes the merge-base serializers produced and the converged tools no longer
// return; check-refs must flag each one through the production rules, never
// report it clean.
//
//   - workflow_audit marshalled domain/audit.Event (no JSON tags: ID,
//     OccurredAt, ActorID, Action, Target, Detail as a JSON string); it now
//     returns apidto.AuditEvent (camelCase, detail as a JSON value).
//   - workflow_write_file echoed {"status","name","path"} (plus "scope" for
//     @lib); it now returns {"status":"written"}.
//   - interactive_end_session returned the bare output map; it now returns
//     {"output": {...}}.
func TestLoadCheckRules_FlagsOldConsumersOfConvergedProducers(t *testing.T) {
	rules, err := loadCheckRules()
	require.NoError(t, err)
	cases := []struct {
		name, content, tool, kind, token string
	}{
		{"audit actor", "call mcp__arbitron__workflow_audit and read each event's ActorID", "workflow_audit", findingObsoleteField, "ActorID"},
		{"audit time", "workflow_audit then sort by OccurredAt", "workflow_audit", findingObsoleteField, "OccurredAt"},
		{"audit id", "workflow_audit returns ID per event", "workflow_audit", findingObsoleteField, "ID"},
		{"audit action", "workflow_audit: filter on Action", "workflow_audit", findingObsoleteField, "Action"},
		{"audit target", "workflow_audit: group by Target", "workflow_audit", findingObsoleteField, "Target"},
		{"audit detail", "workflow_audit: json-decode Detail", "workflow_audit", findingObsoleteField, "Detail"},
		{"audit detail value", "workflow_audit", "workflow_audit", findingChangedResponse, "workflow_audit"},
		{"write path", "after workflow_write_file, read path from its result", "workflow_write_file", findingObsoleteField, "path"},
		{"write name", "workflow_write_file result\n.name", "workflow_write_file", findingObsoleteField, "name"},
		{"write lib scope", "workflow_write_file to @lib, then check scope", "workflow_write_file", findingObsoleteField, "scope"},
		{"end session envelope", "mcp__arbitron__interactive_end_session returns the node output map", "interactive_end_session", findingChangedResponse, "interactive_end_session"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hit bool
			for _, f := range scanContent(crSrc, c.content, rules) {
				hit = hit || (f.Kind == c.kind && f.Tool == c.tool && f.Token == c.token)
			}
			assert.True(t, hit, "an old %s consumer must not scan clean: want %s %q", c.tool, c.kind, c.token)
		})
	}
}
