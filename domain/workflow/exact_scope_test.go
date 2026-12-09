package workflow_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// exactReader is a ScopedFileReader keyed by (scope, workflow, path); it
// honours the scope argument and records every call.
type exactReader struct {
	files map[string]string
	calls []string
}

func (r *exactReader) ReadScopedFile(scope workflow.Scope, name, rel string) ([]byte, error) {
	key := scopeKey(scope) + "/" + name + "/" + rel
	r.calls = append(r.calls, key)
	content, ok := r.files[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", workflow.ErrFileNotFound, rel)
	}
	return []byte(content), nil
}

func describedWF(name, description string) *workflow.Workflow {
	w := wf(name)
	w.Description = description
	return w
}

// shadowedRepo holds "dup" in owner's private scope and in shared, plus a
// private workflow of another user.
func shadowedRepo(owner, other uuid.UUID) *fakeRepo {
	repo := newFakeRepo()
	repo.bucket(workflow.Private(owner))["dup"] = describedWF("dup", "private copy")
	repo.bucket(workflow.Shared())["dup"] = describedWF("dup", "shared copy")
	repo.bucket(workflow.Private(owner))["only-private"] = describedWF("only-private", "p")
	repo.bucket(workflow.Private(other))["secret"] = describedWF("secret", "theirs")
	return repo
}

func TestLoadExact_ReachesShadowedSharedCopy(t *testing.T) {
	owner, other := uuid.New(), uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, other), nil)
	ctx := ctxWith(owner, false)

	legacy, err := svc.Load(ctx, "dup")
	require.NoError(t, err)
	assert.Equal(t, "private copy", legacy.Description, "Load still resolves private first")

	shared, err := svc.LoadExact(ctx, workflow.Shared(), "dup")
	require.NoError(t, err)
	assert.Equal(t, "shared copy", shared.Description)

	private, err := svc.LoadExact(ctx, workflow.Private(owner), "dup")
	require.NoError(t, err)
	assert.Equal(t, "private copy", private.Description)
}

func TestLoadExact_OtherUsersPrivateIsNotFoundEvenForAdmin(t *testing.T) {
	owner, other := uuid.New(), uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, other), nil)

	for _, ctx := range []context.Context{ctxWith(owner, false), ctxWith(uuid.New(), true)} {
		_, err := svc.LoadExact(ctx, workflow.Private(other), "secret")
		require.ErrorIs(t, err, workflow.ErrNotFound, "no existence oracle, even for admins (DEP-SCAN-SCOPE)")
		_, err = svc.ListFilesExact(ctx, workflow.Private(other), "secret")
		require.ErrorIs(t, err, workflow.ErrNotFound)
	}
}

func TestLoadExact_SharedHonorsPublicationVisibility(t *testing.T) {
	repo := newFakeRepo()
	repo.bucket(workflow.Shared())["dept-wf"] = describedWF("dept-wf", "eng only")
	pubs := newFakePublishers()
	pubs.pub["dept-wf"] = workflow.Publication{Publisher: uuid.New(), Visibility: workflow.VisibilityDepartment, Department: "eng"}
	svc := workflow.NewWorkflowService(repo, pubs)

	_, err := svc.LoadExact(ctxWithDepts(uuid.New(), false, "sales"), workflow.Shared(), "dept-wf")
	require.ErrorIs(t, err, workflow.ErrNotFound, "an outsider cannot see the department workflow")
	_, err = svc.ListFilesExact(ctxWithDepts(uuid.New(), false, "sales"), workflow.Shared(), "dept-wf")
	require.ErrorIs(t, err, workflow.ErrNotFound)

	got, err := svc.LoadExact(ctxWithDepts(uuid.New(), false, "eng"), workflow.Shared(), "dept-wf")
	require.NoError(t, err)
	assert.Equal(t, "eng only", got.Description)

	_, err = svc.LoadExact(ctxWith(uuid.New(), true), workflow.Shared(), "dept-wf")
	require.NoError(t, err, "an admin may read a shared workflow (audited admin override)")
}

func TestLoadExact_RequiresIdentity(t *testing.T) {
	svc := workflow.NewWorkflowService(newFakeRepo(), nil)
	_, err := svc.LoadExact(context.Background(), workflow.Shared(), "dup")
	require.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = svc.ListFilesExact(context.Background(), workflow.Shared(), "dup")
	require.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = svc.ReadFileExact(context.Background(), workflow.Shared(), "dup", "a.md")
	require.ErrorIs(t, err, identity.ErrUnauthenticated)
}

func TestListFilesExact_NoFallback(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, uuid.New()), nil)
	ctx := ctxWith(owner, false)

	files, err := svc.ListFilesExact(ctx, workflow.Shared(), "dup")
	require.NoError(t, err)
	assert.NotNil(t, files)

	_, err = svc.ListFilesExact(ctx, workflow.Shared(), "only-private")
	require.ErrorIs(t, err, workflow.ErrNotFound, "a shared exact listing never falls back to private")
}

func TestReadFileExact_ReadsExactScopeOnly(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, uuid.New()), nil)
	reader := &exactReader{files: map[string]string{
		"shared/dup/prompt.md":                         "shared prompt",
		"private:" + owner.String() + "/dup/prompt.md": "private prompt",
	}}
	svc.SetScopedFileReader(reader)
	ctx := ctxWith(owner, false)

	got, err := svc.ReadFileExact(ctx, workflow.Shared(), "dup", "prompt.md")
	require.NoError(t, err)
	assert.Equal(t, "shared prompt", string(got))

	got, err = svc.ReadFileExact(ctx, workflow.Private(owner), "dup", "prompt.md")
	require.NoError(t, err)
	assert.Equal(t, "private prompt", string(got))

	assert.Equal(t, []string{"shared/dup/prompt.md", "private:" + owner.String() + "/dup/prompt.md"}, reader.calls)
}

func TestReadFileExact_RejectsLibraryPaths(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, uuid.New()), nil)
	reader := &exactReader{}
	svc.SetScopedFileReader(reader)

	for _, rel := range []string{"@lib", "@lib/common.md"} {
		_, err := svc.ReadFileExact(ctxWith(owner, false), workflow.Shared(), "dup", rel)
		require.ErrorIs(t, err, workflow.ErrInvalidFilePath, rel)
	}
	assert.Empty(t, reader.calls, "library paths never reach the scoped reader")
}

func TestReadFileExact_OtherUsersPrivateNotFoundAndNotRead(t *testing.T) {
	owner, other := uuid.New(), uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, other), nil)
	reader := &exactReader{files: map[string]string{"private:" + other.String() + "/secret/a.md": "x"}}
	svc.SetScopedFileReader(reader)

	_, err := svc.ReadFileExact(ctxWith(uuid.New(), true), workflow.Private(other), "secret", "a.md")
	require.ErrorIs(t, err, workflow.ErrNotFound)
	assert.Empty(t, reader.calls)
}

func TestReadFileExact_MissingWorkflowIsNotFound(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, uuid.New()), nil)
	reader := &exactReader{}
	svc.SetScopedFileReader(reader)

	_, err := svc.ReadFileExact(ctxWith(owner, false), workflow.Shared(), "only-private", "a.md")
	require.ErrorIs(t, err, workflow.ErrNotFound)
	assert.Empty(t, reader.calls)
}

func TestReadFileExact_UnavailableWithoutReader(t *testing.T) {
	owner := uuid.New()
	svc := workflow.NewWorkflowService(shadowedRepo(owner, uuid.New()), nil)
	_, err := svc.ReadFileExact(ctxWith(owner, false), workflow.Shared(), "dup", "prompt.md")
	require.ErrorIs(t, err, workflow.ErrScopedReadUnavailable)
}
