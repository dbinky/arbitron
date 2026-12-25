package provider_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingSnapshotter struct{ calls int }

func (s *countingSnapshotter) SnapshotModels(context.Context, []string, *workflow.Workflow) (provider.ModelPinSnapshot, error) {
	s.calls++
	return provider.ModelPinSnapshot{}, nil
}

type fixedFamilies struct {
	families []modelidentity.Family
	err      error
}

func (f fixedFamilies) RunnableModelFamilies(context.Context) ([]modelidentity.Family, error) {
	return f.families, f.err
}

func TestARBFamilySnapshotter(t *testing.T) {
	boom := errors.New("store down")
	one := []modelidentity.Family{"anthropic"}
	two := []modelidentity.Family{"anthropic", "deepseek"}
	for _, tc := range []struct {
		name    string
		wf      *workflow.Workflow
		reader  fixedFamilies
		wantErr error
	}{
		{"one family refuses", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: one}, provider.ErrSecondModelFamilyRequired},
		{"no family delegates", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{}, nil},
		{"two families delegate", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: two}, nil},
		{"reader fault is not a refusal", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: one, err: boom}, boom},
		{"prefix is case sensitive", &workflow.Workflow{Name: "arb-x"}, fixedFamilies{err: boom}, nil},
		{"prefix needs the hyphen", &workflow.Workflow{Name: "ARBx"}, fixedFamilies{err: boom}, nil},
		{"prefix must lead", &workflow.Workflow{Name: "my-ARB-x"}, fixedFamilies{err: boom}, nil},
		{"nil workflow", nil, fixedFamilies{err: boom}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := &countingSnapshotter{}
			_, err := provider.NewARBFamilySnapshotter(next, tc.reader).SnapshotModels(context.Background(), nil, tc.wf)
			if tc.wantErr == nil {
				require.NoError(t, err)
				assert.Equal(t, 1, next.calls)
				return
			}
			require.ErrorIs(t, err, tc.wantErr)
			assert.Zero(t, next.calls, "no pins are captured")
		})
	}

	assert.Panics(t, func() { provider.NewARBFamilySnapshotter(nil, fixedFamilies{}) })
	assert.Panics(t, func() { provider.NewARBFamilySnapshotter(&countingSnapshotter{}, nil) })
}
