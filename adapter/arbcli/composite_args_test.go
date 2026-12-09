package arbcli

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCommandArgs_ReadsOwnFlagsAndSkipsGlobals(t *testing.T) {
	spec := flagSpec{Values: []string{"timeout", "file"}, Bools: []string{"subtree"}}

	a, err := parseCommandArgs([]string{"--server", "http://h.invalid:1", "instance", "watch", "abc", "--subtree", "--timeout=5s", "--table"},
		[]string{"instance", "watch"}, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{"abc"}, a.Positionals)
	assert.Equal(t, "5s", a.Values["timeout"])
	assert.True(t, a.Bools["subtree"])
	assert.Equal(t, "http://h.invalid:1", a.Global["server"], "a global value flag's value is never a positional")

	a, err = parseCommandArgs([]string{"interactive", "send", "id-1", "--file", "-", "--ca-cert", "ca.pem", "--", "--literal"},
		[]string{"interactive", "send"}, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{"id-1", "--literal"}, a.Positionals, "-- ends flag parsing")
	assert.Equal(t, "-", a.Values["file"])
	assert.Equal(t, "ca.pem", a.Global["ca-cert"])

	a, err = parseCommandArgs([]string{"instance", "watch", "x", "--subtree=false"}, []string{"instance", "watch"}, spec)
	require.NoError(t, err)
	assert.False(t, a.Bools["subtree"])
	_, set := a.Values["timeout"]
	assert.False(t, set, "an omitted value flag is absent, not empty")
}

func TestParseCommandArgs_UsageErrors(t *testing.T) {
	spec := flagSpec{Values: []string{"timeout"}, Bools: []string{"subtree"}}
	for _, argv := range [][]string{
		{"instance", "watch", "x", "--timeout"},
		{"instance", "watch", "x", "--subtree=maybe"},
	} {
		_, err := parseCommandArgs(argv, []string{"instance", "watch"}, spec)
		var ce *CLIError
		require.True(t, errors.As(err, &ce), "argv %q", argv)
		assert.Equal(t, "USAGE", ce.Code)
		assert.Equal(t, ExitUsage, ce.Exit)
	}
}
