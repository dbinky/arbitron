package provider

import (
	"context"
	"errors"
	"strings"

	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// ErrSecondModelFamilyRequired refuses a start of an ARB- workflow on an
// install whose runnable profiles span exactly one model family (0086).
var ErrSecondModelFamilyRequired = errors.New("needs a judge from a second family; add a connection for one")

// ModelFamilyReader reports the distinct model vendors the live profiles can
// run on. Unresolved identities are never listed.
type ModelFamilyReader interface {
	RunnableModelFamilies(ctx context.Context) ([]modelidentity.Family, error)
}

// arbWorkflowPrefix names the workflows that need two model families.
const arbWorkflowPrefix = "ARB-"

type arbFamilySnapshotter struct {
	next     ModelSnapshotter
	families ModelFamilyReader
}

// NewARBFamilySnapshotter refuses to pin models for an ARB- workflow while
// exactly one model family is runnable, and otherwise delegates to next. It
// runs under the caller's execution read lease, as next does.
func NewARBFamilySnapshotter(next ModelSnapshotter, families ModelFamilyReader) ModelSnapshotter {
	if next == nil || families == nil {
		panic("provider: NewARBFamilySnapshotter requires a snapshotter and a family reader")
	}
	return &arbFamilySnapshotter{next: next, families: families}
}

func (s *arbFamilySnapshotter) SnapshotModels(ctx context.Context, aliases []string, wf *workflow.Workflow) (ModelPinSnapshot, error) {
	if wf != nil && strings.HasPrefix(wf.ResolvedName(), arbWorkflowPrefix) {
		families, err := s.families.RunnableModelFamilies(ctx)
		if err != nil {
			return ModelPinSnapshot{}, err
		}
		if len(families) == 1 {
			return ModelPinSnapshot{}, ErrSecondModelFamilyRequired
		}
	}
	return s.next.SnapshotModels(ctx, aliases, wf)
}
