package filesystem_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/arbitron/arbitron/adapter/filesystem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkflowRepo_Load_EngineNumbersAreFloat64(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(scopeRootFor(t, base, testScope()), "numbers")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(`{
		"name":"numbers",
		"inputs":[{"name":"round","type":"number","default":12}],
		"nodes":[{"id":"increment","type":"transform","config":{
			"inputs":{"nested":{"threshold":2.5}},
			"operations":[{"variable":"round","operation":"increment","value":1}],
			"conditions":[{"field":"round","operator":"gte","value":3}]
		}}]
	}`), 0o644))

	wf, err := filesystem.NewWorkflowRepo(base).Load(context.Background(), testScope(), "numbers")
	require.NoError(t, err)
	require.Len(t, wf.Inputs, 1)
	require.Len(t, wf.Nodes, 1)
	cfg := wf.Nodes[0].Config
	require.Len(t, cfg.Operations, 1)
	require.Len(t, cfg.Conditions, 1)
	assert.Equal(t, float64(12), wf.Inputs[0].Default)
	assert.Equal(t, float64(2.5), cfg.Inputs["nested"].(map[string]any)["threshold"])
	assert.Equal(t, float64(1), cfg.Operations[0].Value)
	assert.Equal(t, float64(3), cfg.Conditions[0].Value)
}
