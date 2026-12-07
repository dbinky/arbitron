package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityFixtures_GroupObserverRejectsNoOp(t *testing.T) {
	pinParityWorldEnv(t)
	c := parityFixtureNamed(t, "workflow_group_upsert/success")
	w := bootParityWorld(t)
	in := c.Build(t, w)
	require.NotEmpty(t, parityMutationProblems(t, c, in, w), "existing group presence is not evidence that the requested graph was saved")
	in, cp := runParityCase(t, c, w, bootParityWorld(t))
	require.False(t, cp.MCPError)
	require.Empty(t, parityMutationProblems(t, c, in, w))
}

func TestParityFixtures_CopyObserverRejectsWrongDefinition(t *testing.T) {
	pinParityWorldEnv(t)
	c := parityFixtureNamed(t, "workflow_copy/success")
	w := bootParityWorld(t)
	in, cp := runParityCase(t, c, w, bootParityWorld(t))
	require.False(t, cp.MCPError)
	path := filepath.Join(w.ds.cfg.Workspace.Path, "users", localDefaultUser.String(), in.Args["newName"].(string), "workflow.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(data, &doc))
	doc["description"] = "wrong copied definition"
	data, err = json.MarshalIndent(doc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
	require.NotEmpty(t, parityMutationProblems(t, c, in, w), "a destination name alone does not prove the source definition was copied")
}
