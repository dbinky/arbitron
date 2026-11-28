package runner

import (
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testResolutionResource() engine.ResolutionResource {
	id := engine.GroupResolutionIdentity{GroupRunID: uuid.New(), MergeIndex: 1, Attempt: 2, TaskKey: "b", Open: true}
	rid := engine.ResolutionResourceID(id)
	return engine.ResolutionResource{ID: rid, Identity: id, SourceDir: "/srv/.group-backing/s-gather-1",
		WorkDir: "/opt/arbitron/workspaces/.runner-resources/resolutions/" + rid.String()}
}

func TestResourceDescriptor_ResolutionDescriptorOmitsSourceDir(t *testing.T) {
	res := testResolutionResource()
	d := ResolutionDescriptor(res)
	require.NoError(t, d.Validate())
	assert.Equal(t, ResourceDescriptor{ID: res.ID, Kind: ResourceKindResolution, WorkDir: res.WorkDir}, *d)
}

func TestResourceDescriptor_ValidateRejectsIncomplete(t *testing.T) {
	var nilD *ResourceDescriptor
	require.ErrorIs(t, nilD.Validate(), ErrMissingResourceDescriptor)
	for name, d := range map[string]ResourceDescriptor{
		"nil id":       {Kind: ResourceKindResolution, WorkDir: "/r/x"},
		"unknown kind": {ID: uuid.New(), Kind: "parent", WorkDir: "/r/x"},
		"relative dir": {ID: uuid.New(), Kind: ResourceKindResolution, WorkDir: "r/x"},
		"bad fence":    {ID: uuid.New(), Kind: ResourceKindResolution, WorkDir: "/r/x", Fence: engine.ResourceFenceRef{Key: "k"}},
	} {
		t.Run(name, func(t *testing.T) {
			dd := d
			require.ErrorIs(t, dd.Validate(), ErrMissingResourceDescriptor)
		})
	}
}

func TestWorkspaceResourceID_PrefersDescriptorButNeverChangesRunID(t *testing.T) {
	run := uuid.New()
	er := ExecRequirements{RunID: run}
	assert.Equal(t, run, WorkspaceResourceID(er, StepJob{}))
	res := testResolutionResource()
	assert.Equal(t, res.ID, WorkspaceResourceID(er, StepJob{Resource: ResolutionDescriptor(res)}))
	assert.Equal(t, run, er.RunID)
}
