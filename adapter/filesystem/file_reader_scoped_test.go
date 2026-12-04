package filesystem_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/filesystem"
	"github.com/arbitron/arbitron/domain/workflow"
)

var _ workflow.ScopedFileReader = (*filesystem.FileReaderAdapter)(nil)

func setupScopedReaderTestdata(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
	write("users/"+frOwner.String()+"/dup/prompt.md", "private prompt")
	write("shared/dup/prompt.md", "shared prompt")
	write("users/"+frOwner.String()+"/only-private/a.md", "a")
	return root
}

func TestReadScopedFile_PrivateAndSharedAreExact(t *testing.T) {
	r := filesystem.NewFileReader(setupScopedReaderTestdata(t))

	got, err := r.ReadScopedFile(workflow.Private(frOwner), "dup", "prompt.md")
	require.NoError(t, err)
	assert.Equal(t, "private prompt", string(got))

	got, err = r.ReadScopedFile(workflow.Shared(), "dup", "prompt.md")
	require.NoError(t, err)
	assert.Equal(t, "shared prompt", string(got))
}

func TestReadScopedFile_NoFallbackAcrossScopes(t *testing.T) {
	r := filesystem.NewFileReader(setupScopedReaderTestdata(t))
	_, err := r.ReadScopedFile(workflow.Shared(), "only-private", "a.md")
	require.ErrorIs(t, err, workflow.ErrFileNotFound)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestReadScopedFile_RejectsEscapes(t *testing.T) {
	r := filesystem.NewFileReader(setupScopedReaderTestdata(t))
	for _, rel := range []string{"../only-private/a.md", "../../../etc/passwd"} {
		_, err := r.ReadScopedFile(workflow.Private(frOwner), "dup", rel)
		require.ErrorIs(t, err, workflow.ErrInvalidFilePath, rel)
	}
}

func TestReadScopedFile_RejectsReservedNamesAndLibraryPaths(t *testing.T) {
	r := filesystem.NewFileReader(setupScopedReaderTestdata(t))

	_, err := r.ReadScopedFile(workflow.Shared(), "_lib", "x.md")
	require.ErrorIs(t, err, workflow.ErrInvalidName)

	_, err = r.ReadScopedFile(workflow.Shared(), "dup", "@lib/x.md")
	require.ErrorIs(t, err, workflow.ErrInvalidFilePath)
}

func TestReadScopedFile_PrivateScopeRequiresOwner(t *testing.T) {
	r := filesystem.NewFileReader(setupScopedReaderTestdata(t))
	_, err := r.ReadScopedFile(workflow.Private(uuid.Nil), "dup", "prompt.md")
	require.ErrorIs(t, err, workflow.ErrInvalidName)
}
