package main

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An in-memory stack keeps its runner stores in a temporary directory, outside
// the working directory, and Close removes it.
func TestInMemoryRunnerStoresLiveInATempDirRemovedOnClose(t *testing.T) {
	t.Setenv("ARBITRON_MASTER_KEY", "")
	t.Chdir(t.TempDir())
	ds, err := initDomainWithModelStateSecret(context.Background(), modelStateConfig(t, ":memory:"), bytes.Repeat([]byte{0x3a}, 32))
	require.NoError(t, err)
	dir := ds.memoryRunnerDir
	require.NotEmpty(t, dir)
	require.DirExists(t, dir)
	ds.Close(context.Background())
	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "Close removes the in-memory runner stores")
}
