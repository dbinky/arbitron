package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloneWorkflow_EngineNumbersRemainFloat64(t *testing.T) {
	wf := &Workflow{
		Name:   "numbers",
		Inputs: []InputField{{Name: "round", Type: "number", Default: float64(12)}},
		Nodes: []Node{{ID: "increment", Type: NodeTypeTransform, Config: NodeConfig{
			Inputs:     map[string]any{"nested": map[string]any{"threshold": float64(2.5)}},
			Operations: []Operation{{Variable: "round", Operation: "increment", Value: float64(1)}},
			Conditions: []Condition{{Field: "round", Operator: "gte", Value: float64(3)}},
		}}},
	}
	cloned, err := cloneWorkflow(wf)
	require.NoError(t, err)
	require.Len(t, cloned.Inputs, 1)
	require.Len(t, cloned.Nodes, 1)
	cfg := cloned.Nodes[0].Config
	require.Len(t, cfg.Operations, 1)
	require.Len(t, cfg.Conditions, 1)
	assert.Equal(t, float64(12), cloned.Inputs[0].Default)
	assert.Equal(t, float64(2.5), cfg.Inputs["nested"].(map[string]any)["threshold"])
	assert.Equal(t, float64(1), cfg.Operations[0].Value)
	assert.Equal(t, float64(3), cfg.Conditions[0].Value)
	cfg.Inputs["nested"].(map[string]any)["threshold"] = float64(99)
	assert.Equal(t, float64(2.5), wf.Nodes[0].Config.Inputs["nested"].(map[string]any)["threshold"], "copy must remain isolated")
}
