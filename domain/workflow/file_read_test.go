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
			owner := uuid.New()
			repo := newFakeRepo()
			repo.bucket(workflow.Private(owner))["wf"] = wf("wf")
			repo.bucket(workflow.Shared())["wf"] = wf("wf")
			svc := workflow.NewWorkflowService(repo, nil)
			reader := &failingScopedReader{privateErr: cause}
			svc.SetScopedFileReader(reader)
			data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
			require.ErrorIs(t, err, cause)
			assert.Nil(t, data)
			assert.False(t, reader.sharedRead)
		})
	}
}

func TestReadFile_VisibilityLookupFailureNeverReadsShared(t *testing.T) {
	pubs := newFakePublishers()
	pubs.pubLookupErr = errors.New("publication store unavailable")
	repo := newFakeRepo()
	repo.bucket(workflow.Shared())["wf"] = wf("wf")
	svc := workflow.NewWorkflowService(repo, pubs)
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

// manifestRepo adds the production repository's settled manifest read to the
// in-memory fake: a scope with no workflow answers ErrNotFound.
type manifestRepo struct{ *fakeRepo }

func (r manifestRepo) LoadManifest(ctx context.Context, s workflow.Scope, name string) ([]byte, error) {
	if _, err := r.fakeRepo.Load(ctx, s, name); err != nil {
		return nil, err
	}
	return []byte("{}"), nil
}

func privateFileKey(owner uuid.UUID) string { return "private:" + owner.String() + "/wf/prompt.md" }

// repoVariants runs a case against both existence paths: the plain Exists
// fallback and the settled manifest read used by the production repository.
func repoVariants(t *testing.T, fn func(t *testing.T, repo *fakeRepo, wrap func(*fakeRepo) workflow.Repository)) {
	t.Helper()
	t.Run("exists", func(t *testing.T) {
		fn(t, newFakeRepo(), func(r *fakeRepo) workflow.Repository { return r })
	})
	t.Run("manifest", func(t *testing.T) {
		fn(t, newFakeRepo(), func(r *fakeRepo) workflow.Repository { return manifestRepo{r} })
	})
}

// A real private workflow's empty file is a hit: it must not fall through to
// the shared copy.
func TestReadFile_PrivateEmptyFileWins(t *testing.T) {
	repoVariants(t, func(t *testing.T, repo *fakeRepo, wrap func(*fakeRepo) workflow.Repository) {
		owner := uuid.New()
		repo.bucket(workflow.Private(owner))["wf"] = wf("wf")
		repo.bucket(workflow.Shared())["wf"] = wf("wf")
		svc := workflow.NewWorkflowService(wrap(repo), nil)
		reader := &exactReader{files: map[string]string{
			privateFileKey(owner): "",
			"shared/wf/prompt.md": "shared bytes",
		}}
		svc.SetScopedFileReader(reader)
		data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Equal(t, []string{privateFileKey(owner)}, reader.calls)
	})
}

// A leftover private directory holding the file but no workflow must not be
// served; the authoritative repository says there is no workflow there.
func TestReadFile_MissingManifestScopeIsSkipped(t *testing.T) {
	repoVariants(t, func(t *testing.T, repo *fakeRepo, wrap func(*fakeRepo) workflow.Repository) {
		owner := uuid.New()
		repo.bucket(workflow.Shared())["wf"] = wf("wf")
		svc := workflow.NewWorkflowService(wrap(repo), nil)
		reader := &exactReader{files: map[string]string{
			privateFileKey(owner): "leftover private bytes",
			"shared/wf/prompt.md": "shared bytes",
		}}
		svc.SetScopedFileReader(reader)
		data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
		require.NoError(t, err)
		assert.Equal(t, "shared bytes", string(data))
		assert.Equal(t, []string{"shared/wf/prompt.md"}, reader.calls, "the manifest-less scope is never read")
	})
}

// Where no scope holds the workflow, leftover files at either scope are not
// readable and the result agrees with ReadFileExact.
func TestReadFile_NoWorkflowAnywhereReadsNothing(t *testing.T) {
	repoVariants(t, func(t *testing.T, repo *fakeRepo, wrap func(*fakeRepo) workflow.Repository) {
		owner := uuid.New()
		svc := workflow.NewWorkflowService(wrap(repo), nil)
		reader := &exactReader{files: map[string]string{
			privateFileKey(owner): "leftover private bytes",
			"shared/wf/prompt.md": "leftover shared bytes",
		}}
		svc.SetScopedFileReader(reader)
		data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
		require.ErrorIs(t, err, workflow.ErrFileNotFound)
		assert.Nil(t, data)
		assert.Empty(t, reader.calls)
		for _, scope := range []workflow.Scope{workflow.Private(owner), workflow.Shared()} {
			_, exactErr := svc.ReadFileExact(ctxWith(owner, false), scope, "wf", "prompt.md")
			require.ErrorIs(t, exactErr, workflow.ErrNotFound, "exact read refuses the same scope")
		}
	})
}

// An existing private workflow without the requested file falls through to the
// shared workflow's copy.
func TestReadFile_MissingFileFallsBackToShared(t *testing.T) {
	repoVariants(t, func(t *testing.T, repo *fakeRepo, wrap func(*fakeRepo) workflow.Repository) {
		owner := uuid.New()
		repo.bucket(workflow.Private(owner))["wf"] = wf("wf")
		repo.bucket(workflow.Shared())["wf"] = wf("wf")
		svc := workflow.NewWorkflowService(wrap(repo), nil)
		reader := &exactReader{files: map[string]string{"shared/wf/prompt.md": "shared bytes"}}
		svc.SetScopedFileReader(reader)
		data, err := svc.ReadFile(ctxWith(owner, false), "wf", "prompt.md")
		require.NoError(t, err)
		assert.Equal(t, "shared bytes", string(data))
		assert.Equal(t, []string{privateFileKey(owner), "shared/wf/prompt.md"}, reader.calls)

		_, err = svc.ReadFile(ctxWith(owner, false), "wf", "absent.md")
		require.ErrorIs(t, err, workflow.ErrFileNotFound)
	})
}

// Skipping a scope with no workflow does not skip authorization: a hidden
// shared workflow stays hidden even when the private scope has none.
func TestReadFile_MissingManifestSkipKeepsSharedAuthorization(t *testing.T) {
	repo := newFakeRepo()
	repo.bucket(workflow.Shared())["wf"] = wf("wf")
	pubs := newFakePublishers()
	pubs.pub["wf"] = workflow.Publication{Publisher: uuid.New(), Visibility: workflow.VisibilityDepartment, Department: "eng"}
	svc := workflow.NewWorkflowService(repo, pubs)
	reader := &exactReader{files: map[string]string{"shared/wf/prompt.md": "shared bytes"}}
	svc.SetScopedFileReader(reader)
	data, err := svc.ReadFile(ctxWithDepts(uuid.New(), false, "sales"), "wf", "prompt.md")
	require.ErrorIs(t, err, workflow.ErrNotFound)
	assert.Nil(t, data)
	assert.Empty(t, reader.calls)
}
