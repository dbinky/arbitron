package workflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingScopedReader struct {
	privateErr error
	sharedRead bool
}

func (r *failingScopedReader) ReadScopedFile(scope workflow.Scope, _, _ string) ([]byte, error) {
	if scope.Kind == workflow.ScopePrivate {
		return nil, r.privateErr
	}
	r.sharedRead = true
	return []byte("shared bytes"), nil
}

// Falling through on permission, recovery or timeout errors would conceal a
// private-side failure and return different content as a successful read.
func TestReadFile_PrivateFailureNeverFallsThrough(t *testing.T) {
	for _, cause := range []error{errors.New("permission denied"), context.Canceled, context.DeadlineExceeded, workflow.ErrMutationPending} {
		t.Run(cause.Error(), func(t *testing.T) {
			svc := workflow.NewWorkflowService(newFakeRepo(), nil)
			reader := &failingScopedReader{privateErr: cause}
			svc.SetScopedFileReader(reader)
			data, err := svc.ReadFile(ctxWith(uuid.New(), false), "wf", "prompt.md")
			require.ErrorIs(t, err, cause)
			assert.Nil(t, data)
			assert.False(t, reader.sharedRead)
		})
	}
}

func TestReadFile_VisibilityLookupFailureNeverReadsShared(t *testing.T) {
	pubs := newFakePublishers()
	pubs.pubLookupErr = errors.New("publication store unavailable")
	svc := workflow.NewWorkflowService(newFakeRepo(), pubs)
	reader := &failingScopedReader{privateErr: workflow.ErrFileNotFound}
	svc.SetScopedFileReader(reader)
	data, err := svc.ReadFile(ctxWith(uuid.New(), false), "wf", "prompt.md")
	require.ErrorIs(t, err, pubs.pubLookupErr)
	assert.Nil(t, data)
	assert.False(t, reader.sharedRead)
}

func TestReadFile_IdentityAndReaderRequired(t *testing.T) {
	svc := workflow.NewWorkflowService(newFakeRepo(), nil)
	_, err := svc.ReadFile(context.Background(), "wf", "prompt.md")
	require.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = svc.ReadFile(ctxWith(uuid.New(), false), "wf", "prompt.md")
	require.ErrorIs(t, err, workflow.ErrScopedReadUnavailable)
}

func TestReadFile_CanceledRequestDoesNotRead(t *testing.T) {
	svc := workflow.NewWorkflowService(newFakeRepo(), nil)
	reader := &exactReader{files: map[string]string{"shared/wf/prompt.md": "shared bytes"}}
	svc.SetScopedFileReader(reader)
	ctx, cancel := context.WithCancel(ctxWith(uuid.New(), false))
	cancel()
	data, err := svc.ReadFile(ctx, "wf", "prompt.md")
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, data)
	assert.Empty(t, reader.calls)
}

func TestReadFile_PrivateEmptyFileWins(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(newFakeRepo(), nil)
	reader := &exactReader{files: map[string]string{
		"private:" + owner.String() + "/wf/prompt.md": "",
		"shared/wf/prompt.md":                         "shared bytes",
	}}
	svc.SetScopedFileReader(reader)
	data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
	require.NoError(t, err)
	assert.Empty(t, data)
	assert.Equal(t, []string{"private:" + owner.String() + "/wf/prompt.md"}, reader.calls)
}
