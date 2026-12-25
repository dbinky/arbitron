package workflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeReadiness struct {
	out   map[string]workflow.ProfileReadiness
	err   error
	asked []string
}

func (f *fakeReadiness) ProfileReadiness(_ context.Context, aliases []string) (map[string]workflow.ProfileReadiness, error) {
	f.asked = aliases
	return f.out, f.err
}

func TestValidateWithProfileReadiness_ReaderFault(t *testing.T) {
	boom := errors.New("down")
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(),
		callNodeWorkflow(workflow.NodeTypeLLMCall, "a"), nil, &fakeReadiness{err: boom})
	require.ErrorIs(t, err, boom)
	assert.Nil(t, errs)
}

// A missing connection is the one action to report, even if the family is also
// unresolved.
func TestValidateWithProfileReadiness_MissingConnectionTakesPrecedence(t *testing.T) {
	reader := &fakeReadiness{out: map[string]workflow.ProfileReadiness{
		"a": {Kind: "chat", MissingConnection: "gone", UnresolvedFamily: "anthropic"},
	}}
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(),
		callNodeWorkflow(workflow.NodeTypeLLMCall, "a"), nil, reader)
	require.NoError(t, err)
	require.Len(t, errs, 1)
	assert.Equal(t, "UNKNOWN_CONNECTION", errs[0].Code)
}

func TestValidateWithProfileReadiness_EmptyAliasIsNeverLookedUp(t *testing.T) {
	reader := &fakeReadiness{out: map[string]workflow.ProfileReadiness{"": {MissingConnection: "gone"}}}
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(), minimalValidWorkflow(), nil, reader)
	require.NoError(t, err)
	assert.Empty(t, reader.asked)
	assert.Empty(t, errs)
}
