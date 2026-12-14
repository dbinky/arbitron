package arbcli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
)

type arbTableWant struct {
	path        string
	tool        string
	positionals []string
}

func arbTableCommand(t *testing.T, path string) arbcli.Command {
	t.Helper()
	var found []arbcli.Command
	for _, c := range arbcli.CommandTable() {
		if strings.Join(c.Path, " ") == path {
			found = append(found, c)
		}
	}
	require.Len(t, found, 1, "command %q not found exactly once in CommandTable()", path)
	return found[0]
}

func arbTablePositionals(c arbcli.Command) []string {
	var out []string
	for _, a := range c.Args {
		if a.Source == arbcli.SourcePositional {
			out = append(out, a.Name)
		}
	}
	return out
}

func requireArbTableCommands(t *testing.T, want []arbTableWant) {
	t.Helper()
	for _, w := range want {
		c := arbTableCommand(t, w.path)
		require.Equal(t, w.tool, c.Tool, w.path)
		if c.Marker == arbcli.MarkerComposite {
			require.NotNil(t, c.Run, "%s: a composite needs Run", w.path)
		} else {
			require.Equal(t, arbcli.MarkerNone, c.Marker, w.path)
			require.Nil(t, c.Run, w.path)
		}
		require.NotEmpty(t, c.Short, w.path)
		require.Equal(t, w.positionals, arbTablePositionals(c), w.path)
		row, ok := apiparity.Lookup(w.tool)
		require.True(t, ok, "%s: no parity row for %s", w.path, w.tool)
		require.Empty(t, row.Exempt, "%s: row %s is exempt", w.path, w.tool)
		plain := 0
		for _, b := range row.REST {
			if b.Role == "" && (b.Result == apiparity.ResultJSON || b.Result == apiparity.ResultAccepted) {
				plain++
			}
		}
		if c.Marker == arbcli.MarkerNone {
			require.Equal(t, 1, plain, "%s: a generic command needs exactly one Role \"\" JSON binding in row %s", w.path, w.tool)
		} else {
			require.Positive(t, plain, "%s: row %s has no Role \"\" JSON binding", w.path, w.tool)
		}
		for _, a := range c.Args {
			require.NotEqual(t, "api-key", a.Flag, w.path)
			if a.Source == arbcli.SourceFlag {
				require.NotEmpty(t, a.Flag, "%s: flag arg %s has no explicit flag name", w.path, a.Name)
			}
		}
	}
}

func TestWorkflowCommandsRegistered(t *testing.T) {
	requireArbTableCommands(t, []arbTableWant{
		{"workflow list", "workflow_list", nil},
		{"workflow get", "workflow_get", []string{"name"}},
		{"workflow create", "workflow_create", nil},
		{"workflow update", "workflow_update", []string{"name"}},
		{"workflow delete", "workflow_delete", []string{"name"}},
		{"workflow validate", "workflow_validate", []string{"name"}},
		{"workflow files list", "workflow_list_files", []string{"name"}},
		{"workflow files read", "workflow_read_file", []string{"name", "path"}},
		{"workflow files write", "workflow_write_file", []string{"name", "path"}},
		{"workflow files delete", "workflow_delete_file", []string{"name", "path"}},
		{"workflow publish", "workflow_publish", []string{"name"}},
		{"workflow set-visibility", "workflow_set_visibility", []string{"name"}},
		{"workflow copy", "workflow_copy", []string{"name"}},
		{"workflow rename", "workflow_rename", []string{"name"}},
		{"workflow unpublish", "workflow_unpublish", []string{"name"}},
		{"workflow duplicate", "workflow_duplicate", []string{"name"}},
		{"workflow archive", "workflow_archive", []string{"name"}},
		{"workflow unarchive", "workflow_unarchive", []string{"name"}},
		{"workflow transfer-ownership", "workflow_transfer_ownership", []string{"name"}},
		{"workflow audit", "workflow_audit", []string{"name"}},
		{"workflow stats", "workflow_stats", []string{"name"}},
		{"workflow group upsert", "workflow_group_upsert", []string{"name", "group.nodeId"}},
		{"workflow group get", "workflow_group_get", []string{"name", "nodeId"}},
		{"workflow group delete", "workflow_group_delete", []string{"name", "nodeId"}},
		{"workflow layout retry", "workflow_layout_retry", []string{"name"}},
	})
	var composites []string
	for _, c := range arbcli.CommandTable() {
		if c.Marker == arbcli.MarkerComposite {
			composites = append(composites, strings.Join(c.Path, " "))
		}
	}
	require.Equal(t, []string{"workflow group get", "interactive send"}, composites, "group get (optional nodeId) and interactive send (accepted-turn wait) are hand-written composites")
}

func TestWorkflowDocumentsAndContentUseFile(t *testing.T) {
	for _, path := range []string{"workflow create", "workflow update", "workflow files write", "workflow group upsert"} {
		c := arbTableCommand(t, path)
		var fileArgs int
		for _, a := range c.Args {
			if a.Source == arbcli.SourceDocument || a.Source == arbcli.SourceContent {
				require.Equal(t, "file", a.Flag, path)
				fileArgs++
			}
		}
		require.Equal(t, 1, fileArgs, "%s reads exactly one document/content through --file", path)
	}
	for _, path := range []string{"workflow create", "workflow publish", "workflow copy", "workflow duplicate"} {
		require.Equal(t, "name", arbTableCommand(t, path).QuietField, path)
	}
}
