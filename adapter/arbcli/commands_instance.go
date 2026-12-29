package arbcli

// instanceCommands returns the command-table entries for runs, traces,
// variables, interventions, interactive send/history/end/abandon and instance
// layout retry. Bindings come from apiparity.Lookup(Tool).
func instanceCommands() []Command {
	return []Command{
		{
			Path:  []string{"instance", "list"},
			Tool:  "instance_list",
			Short: "List workflow instances with optional filters",
			Args: []Arg{
				{Name: "state", Type: "string", Description: "Filter by state (queued, running, waiting, completed, failed, cancelled, paused)", Source: SourceFlag, Flag: "state", Dest: DestQuery, DestName: "state"},
				{Name: "workflowName", Type: "string", Description: "Filter by workflow name", Source: SourceFlag, Flag: "workflow-name", Dest: DestQuery, DestName: "workflowName"},
				{Name: "parent", Type: "string", Description: `Spawn-hierarchy filter: omit for all runs, "roots" for top-level runs, or an instance UUID for its children`, Source: SourceFlag, Flag: "parent", Dest: DestQuery, DestName: "parent"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
				{Name: "includeDismissed", Type: TypeBoolean, Description: "Include runs you dismissed", Source: SourceFlag, Flag: "include-dismissed", Dest: DestQuery, DestName: "includeDismissed"},
			},
		},
		{
			Path:  []string{"instance", "get"},
			Tool:  "instance_get",
			Short: "Get workflow instance details",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:       []string{"instance", "trigger"},
			Tool:       "instance_trigger",
			Short:      "Trigger a workflow run; --quiet prints only the instance id",
			QuietField: "instanceId",
			Args: []Arg{
				{Name: "workflowName", Type: "string", Required: true, Description: "Name of the workflow to trigger", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "variables", Type: TypeObject, Description: "Run inputs: --input key=value (string, repeatable, wins per key) and --inputs-json <json>|@file|- (typed)", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
				{Name: "priority", Type: "string", Description: "Priority: high, normal, or low", Source: SourceFlag, Flag: "priority", Dest: DestBody, DestName: "priority"},
				{Name: "department", Type: "string", Description: "Stamp the run under one of your departments", Source: SourceFlag, Flag: "department", Dest: DestBody, DestName: "department"},
			},
		},
		{
			Path:  []string{"instance", "pause"},
			Tool:  "instance_pause",
			Short: "Pause a running workflow instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "hold", Type: "string", Description: "Optional hold key carried by this pause; resume with the same key", Source: SourceFlag, Flag: "hold", Dest: DestQuery, DestName: "hold"},
			},
		},
		{
			Path:  []string{"instance", "resume"},
			Tool:  "instance_resume",
			Short: "Resume a paused workflow instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "hold", Type: "string", Description: "Optional hold key; when supplied, resume only if the current pause carries this key (omit to lift any pause)", Source: SourceFlag, Flag: "hold", Dest: DestQuery, DestName: "hold"},
			},
		},
		{
			Path:  []string{"instance", "cancel"},
			Tool:  "instance_cancel",
			Short: "Cancel a workflow instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"instance", "retry"},
			Tool:  "instance_retry",
			Short: "Retry a failed workflow instance, optionally editing variables",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "variables", Type: TypeObject, Description: "Variable edits: --input key=value (string, repeatable, wins per key) and --inputs-json <json>|@file|- (typed)", Source: SourceInputs, Dest: DestBody, DestName: "variables", Conversion: ConvJSONString},
			},
		},
		{
			Path:       []string{"instance", "rerun"},
			Tool:       "instance_rerun",
			QuietField: "instanceId",
			Short:      "Rerun a finished workflow instance with its original inputs",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"instance", "set-priority"},
			Tool:  "instance_set_priority",
			Short: "Change a workflow instance's queue priority",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "priority", Type: "string", Required: true, Description: "Priority: high, normal, or low", Source: SourceFlag, Flag: "priority", Dest: DestBody, DestName: "priority"},
			},
		},
		{
			Path:  []string{"instance", "layout", "retry"},
			Tool:  "instance_layout_retry",
			Short: "Retry automatic arrangement for the historical revision an instance ran from",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "expectedRevision", Type: "string", Required: true, Description: "The saved revision in the instance's workflow snapshot (workflowSnapshot.presentation.revision)", Source: SourceFlag, Flag: "expected-revision", Dest: DestBody, DestName: "expectedRevision"},
			},
		},
		{
			Path:  []string{"trace", "get"},
			Tool:  "trace_get",
			Short: "Get the execution trace (all node executions) of an instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"trace", "get-node"},
			Tool:  "trace_get_node",
			Short: "Get the execution record of one node of an instance",
			Args: []Arg{
				{Name: "instanceId", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "nodeId", Type: "string", Required: true, Description: "Node ID within the workflow", Source: SourcePositional, Dest: DestPath, DestName: "nodeId"},
			},
		},
		{
			Path:  []string{"trace", "interventions"},
			Tool:  "trace_interventions",
			Short: "List the human interventions recorded for an instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"variables", "get"},
			Tool:  "variables_get",
			Short: "Get the current variables of an instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"variables", "history"},
			Tool:  "variables_history",
			Short: "Get the variable snapshot history of an instance",
			Args: []Arg{
				{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		interactiveSendCommand(),
		{
			Path:  []string{"interactive", "history"},
			Tool:  "interactive_get_history",
			Short: "Print the conversation of an interactive step",
			Args: []Arg{
				{Name: "instanceId", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"interactive", "end"},
			Tool:  "interactive_end_session",
			Short: "End the interactive session of an instance and continue the run",
			Args: []Arg{
				{Name: "instanceId", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
		{
			Path:  []string{"interactive", "abandon"},
			Tool:  "interactive_abandon_session",
			Short: "Abandon a gather conflict-resolution session of a parent waiting at a parallel_group node",
			Args: []Arg{
				{Name: "instanceId", Type: "string", Required: true, Description: "Instance UUID of the parent waiting at the parallel_group node", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			},
		},
	}
}
