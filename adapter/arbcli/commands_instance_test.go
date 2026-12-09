package arbcli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

func TestInstanceCommandsRegistered(t *testing.T) {
	requireArbTableCommands(t, []arbTableWant{
		{"instance list", "instance_list", nil},
		{"instance get", "instance_get", []string{"id"}},
		{"instance trigger", "instance_trigger", []string{"workflowName"}},
		{"instance pause", "instance_pause", []string{"id"}},
		{"instance resume", "instance_resume", []string{"id"}},
		{"instance cancel", "instance_cancel", []string{"id"}},
		{"instance retry", "instance_retry", []string{"id"}},
		{"instance rerun", "instance_rerun", []string{"id"}},
		{"instance set-priority", "instance_set_priority", []string{"id"}},
		{"instance layout retry", "instance_layout_retry", []string{"id"}},
		{"trace get", "trace_get", []string{"id"}},
		{"trace get-node", "trace_get_node", []string{"instanceId", "nodeId"}},
		{"trace interventions", "trace_interventions", []string{"id"}},
		{"variables get", "variables_get", []string{"id"}},
		{"variables history", "variables_history", []string{"id"}},
		{"interactive history", "interactive_get_history", []string{"instanceId"}},
		{"interactive end", "interactive_end_session", []string{"instanceId"}},
		{"interactive abandon", "interactive_abandon_session", []string{"instanceId"}},
	})
}

func TestTriggerAndRetryUseTypedInputs(t *testing.T) {
	for _, path := range []string{"instance trigger", "instance retry"} {
		c := arbTableCommand(t, path)
		var inputs []arbcli.Arg
		for _, a := range c.Args {
			if a.Name == "variables" {
				inputs = append(inputs, a)
			}
		}
		require.Len(t, inputs, 1, path)
		require.Equal(t, arbcli.SourceInputs, inputs[0].Source, path)
		require.Equal(t, arbcli.ConvJSONString, inputs[0].Conversion, path)
		require.Equal(t, arbcli.DestBody, inputs[0].Dest, path)
		require.Equal(t, "variables", inputs[0].DestName, path)
	}
	require.Equal(t, "instanceId", arbTableCommand(t, "instance trigger").QuietField)
	require.Equal(t, "instanceId", arbTableCommand(t, "instance rerun").QuietField)
}
