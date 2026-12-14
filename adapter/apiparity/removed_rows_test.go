package apiparity_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

var removedSubscribeTools = []string{"instance_subscribe", "instance_unsubscribe", "system_subscribe", "system_unsubscribe"}

// The historical list is the checker's rule source; deleting the active rows
// must not delete it.
func TestRemovedToolsHaveNoActiveRows(t *testing.T) {
	got := append([]string(nil), apiparity.RemovedTools()...)
	sort.Strings(got)
	require.Equal(t, removedSubscribeTools, got, "RemovedTools() is frozen: exactly the four subscribe tools")
	for _, tool := range removedSubscribeTools {
		_, ok := apiparity.Lookup(tool)
		require.False(t, ok, "%s must have no active parity row after phase 5", tool)
	}
	for _, row := range apiparity.Rows() {
		require.NotContains(t, strings.ToLower(row.Exempt), "removed in phase 5", "temporary row left behind: %s", row.Tool)
	}
}
