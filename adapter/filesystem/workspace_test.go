package filesystem

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ engine.WorkspaceInventory = (*WorkspaceManagerAdapter)(nil)

func TestWorkspaceManager(t *testing.T) {
	t.Run("EnsureInstanceDir creates the directory and returns its path", func(t *testing.T) {
		base := t.TempDir()
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)
		id := uuid.New()

		path, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(base, "instances", id.String()), path)

		info, statErr := os.Stat(path)
		require.NoError(t, statErr)
		assert.True(t, info.IsDir())
	})

	t.Run("instance dirs are created mode 0o700 (owner-only)", func(t *testing.T) {
		// SECURITY: PR #8 thread 3291943659. Default 0o755 lets other local
		// users read agent workspace contents (intermediate prompts, dumped
		// secrets, tool outputs). 0o700 makes them owner-only.
		base := t.TempDir()
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)
		id := uuid.New()

		path, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)

		info, statErr := os.Stat(path)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(),
			"per-instance dir must be 0o700")

		// Parent instances/ dir must also be 0o700.
		parentInfo, err := os.Stat(filepath.Join(base, "instances"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), parentInfo.Mode().Perm(),
			"parent instances/ dir must be 0o700")
	})

	t.Run("NewWorkspaceManager resolves basePath to absolute", func(t *testing.T) {
		// SF10 / thread 3291907750: an adapter that touches the filesystem
		// owns its own invariants. Storing the absolute form means later
		// WorkDir-pin checks have a canonical root to compare against.
		base := t.TempDir() // already absolute
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)
		assert.True(t, filepath.IsAbs(wm.BasePath()),
			"BasePath must be absolute after construction")
	})

	t.Run("NewWorkspaceManager rejects empty basePath", func(t *testing.T) {
		_, err := NewWorkspaceManager("")
		require.Error(t, err)
	})

	t.Run("EnsureInstanceDir is idempotent", func(t *testing.T) {
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		id := uuid.New()

		p1, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)
		p2, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)
		assert.Equal(t, p1, p2)
	})

	t.Run("RemoveInstanceDir deletes the directory", func(t *testing.T) {
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		id := uuid.New()
		path, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)

		require.NoError(t, wm.RemoveInstanceDir(id))
		_, statErr := os.Stat(path)
		assert.True(t, os.IsNotExist(statErr))
	})

	t.Run("RemoveInstanceDir removes read-only copies without following symlinks", func(t *testing.T) {
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		id := uuid.New()
		dir, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)
		readonly := filepath.Join(dir, "readonly")
		require.NoError(t, os.Mkdir(readonly, 0o700))
		t.Cleanup(func() { _ = os.Chmod(readonly, 0o700) })
		require.NoError(t, os.WriteFile(filepath.Join(readonly, "kept"), []byte("secret"), 0o600))
		outside := t.TempDir()
		require.NoError(t, os.Chmod(outside, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(outside, "kept"), []byte("outside"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(readonly, "link")))
		require.NoError(t, os.Chmod(readonly, 0o555))

		require.NoError(t, wm.RemoveInstanceDir(id))
		assert.NoDirExists(t, dir)
		info, err := os.Stat(outside)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
		got, err := os.ReadFile(filepath.Join(outside, "kept"))
		require.NoError(t, err)
		assert.Equal(t, "outside", string(got))
	})

	t.Run("RemoveInstanceDir on a missing directory is not an error", func(t *testing.T) {
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		assert.NoError(t, wm.RemoveInstanceDir(uuid.New()))
	})

	t.Run("InstanceDirStats counts bytes and files recursively", func(t *testing.T) {
		// SF9 / PR #8 thread 3291941512: engine uses these stats to emit a
		// retain-on-failure warning showing how much agent-generated data
		// is sitting on disk.
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		id := uuid.New()
		dir, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600))
		require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("world!"), 0o600))

		bytesTotal, files, err := wm.InstanceDirStats(id)
		require.NoError(t, err)
		assert.Equal(t, int64(11), bytesTotal) // 5 + 6
		assert.Equal(t, 2, files)
	})

	t.Run("InstanceDirStats returns zeros for a missing dir", func(t *testing.T) {
		wm, err := NewWorkspaceManager(t.TempDir())
		require.NoError(t, err)
		bytesTotal, files, err := wm.InstanceDirStats(uuid.New())
		require.NoError(t, err)
		assert.Equal(t, int64(0), bytesTotal)
		assert.Equal(t, 0, files)
	})

	// SECURITY (PR #39 Should Fix #3): the interactive codex turn runs codex with
	// --skip-git-repo-check inside the allocated WorkDir, so the worktree-isolation
	// guarantee — that WorkDir is an arbitron-allocated DISPOSABLE directory under
	// the managed base, distinct from any user checkout — must hold at the
	// ALLOCATION layer (a non-empty check is not an isolation check). These assert
	// the structural invariants EnsureInstanceDir provides.
	t.Run("allocated WorkDir is a fresh, empty, arbitron-owned per-instance dir", func(t *testing.T) {
		base := t.TempDir()
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)
		id := uuid.New()

		dir, err := wm.EnsureInstanceDir(id)
		require.NoError(t, err)

		// Isolation invariant 1: the WorkDir lives UNDER the managed base/instances/
		// root — it is never an arbitrary path a caller could point at a user checkout.
		instancesRoot := filepath.Join(base, "instances")
		rel, relErr := filepath.Rel(instancesRoot, dir)
		require.NoError(t, relErr)
		assert.False(t, filepath.IsAbs(rel), "WorkDir must be under base/instances/")
		assert.NotContains(t, rel, "..", "WorkDir must not escape the instances/ root")

		// Isolation invariant 2: the leaf is the instance UUID — a disposable,
		// per-instance name, not a shared or user-chosen directory.
		assert.Equal(t, id.String(), filepath.Base(dir))

		// Isolation invariant 3: a freshly allocated worktree is EMPTY — it carries
		// no pre-existing user files or .git checkout the codex turn could mutate.
		entries, readErr := os.ReadDir(dir)
		require.NoError(t, readErr)
		assert.Empty(t, entries, "a freshly allocated worktree must be empty (no user checkout)")
	})

	t.Run("distinct instances get distinct, non-overlapping worktrees", func(t *testing.T) {
		base := t.TempDir()
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)

		a, err := wm.EnsureInstanceDir(uuid.New())
		require.NoError(t, err)
		b, err := wm.EnsureInstanceDir(uuid.New())
		require.NoError(t, err)

		// Two instances must NEVER share a worktree, and neither may be an ancestor
		// of the other — so the codex writable_roots pin (one instance's WorkDir)
		// cannot reach a sibling instance's tree.
		assert.NotEqual(t, a, b)
		assert.NotEqual(t, a, filepath.Dir(b), "one instance's worktree must not be the parent of another's")
		assert.NotEqual(t, b, filepath.Dir(a), "one instance's worktree must not be the parent of another's")
	})
}

func TestRemoveInstanceDir_ReadOnlyTree(t *testing.T) {
	// Go module caches leave read-only files in read-only directories.
	wm, err := NewWorkspaceManager(t.TempDir())
	require.NoError(t, err)
	id := uuid.New()
	dir, err := wm.EnsureInstanceDir(id)
	require.NoError(t, err)
	locked := filepath.Join(dir, "modcache")
	require.NoError(t, os.Mkdir(locked, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(locked, "go.mod"), []byte("module x\n"), 0o400))
	require.NoError(t, os.Chmod(locked, 0o500))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) // only matters if removal fails

	require.NoError(t, wm.RemoveInstanceDir(id))
	_, statErr := os.Lstat(dir)
	assert.True(t, os.IsNotExist(statErr), "workspace must be gone, got %v", statErr)
}

// A directory another user owns (a rootless container's, say) refuses chmod.
// Without root a test cannot make one, so the refusal is injected.
func TestRemoveTree_ChmodRefused(t *testing.T) {
	refuse := func(refused string) func(string, os.FileMode) error {
		return func(path string, mode os.FileMode) error {
			if path == refused {
				return &fs.PathError{Op: "chmod", Path: path, Err: syscall.EPERM}
			}
			return os.Chmod(path, mode)
		}
	}
	// "b-foreign" sorts between two read-only directories, so the pass must go
	// on past it for the second to be removable.
	setup := func(t *testing.T) (root, foreign string) {
		root = filepath.Join(t.TempDir(), "workspace")
		for _, name := range []string{"a-readonly", "c-readonly"} {
			dir := filepath.Join(root, name)
			require.NoError(t, os.MkdirAll(dir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o400))
			require.NoError(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // only matters if removal fails
		}
		foreign = filepath.Join(root, "b-foreign")
		require.NoError(t, os.Mkdir(foreign, 0o700))
		t.Cleanup(func() { _ = os.Chmod(foreign, 0o700) })
		return root, foreign
	}

	t.Run("an empty unreadable directory does not stop the removal", func(t *testing.T) {
		root, foreign := setup(t)
		require.NoError(t, os.Chmod(foreign, 0))
		require.NoError(t, removeTreeWith(root, refuse(foreign)))
		assert.NoDirExists(t, root)
	})

	t.Run("the root itself refusing does not stop the removal", func(t *testing.T) {
		root, _ := setup(t)
		require.NoError(t, removeTreeWith(root, refuse(root)))
		assert.NoDirExists(t, root)
	})

	t.Run("what cannot be removed is reported and everything else goes", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can remove anything")
		}
		root, foreign := setup(t)
		kept := filepath.Join(foreign, "kept")
		require.NoError(t, os.WriteFile(kept, []byte("x"), 0o600))
		require.NoError(t, os.Chmod(foreign, 0o500))

		err := removeTreeWith(root, refuse(foreign))

		require.ErrorIs(t, err, fs.ErrPermission)
		assert.ErrorContains(t, err, "unlinkat", "the removal's own error")
		assert.ErrorContains(t, err, "chmod "+foreign, "why it could not be removed")
		assert.FileExists(t, kept)
		assert.NoDirExists(t, filepath.Join(root, "a-readonly"))
		assert.NoDirExists(t, filepath.Join(root, "c-readonly"))
	})

	t.Run("a missing tree is not an error", func(t *testing.T) {
		assert.NoError(t, removeTreeWith(filepath.Join(t.TempDir(), "gone"), refuse("")))
	})
}

func TestListInstanceDirs(t *testing.T) {
	newManager := func(t *testing.T) (*WorkspaceManagerAdapter, string) {
		t.Helper()
		base := t.TempDir()
		wm, err := NewWorkspaceManager(base)
		require.NoError(t, err)
		return wm, filepath.Join(base, "instances")
	}

	t.Run("lists run directories with their mod times", func(t *testing.T) {
		wm, _ := newManager(t)
		want := map[uuid.UUID]time.Time{
			uuid.New(): time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
			uuid.New(): time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC),
		}
		for id, mod := range want {
			dir, err := wm.EnsureInstanceDir(id)
			require.NoError(t, err)
			require.NoError(t, os.Chtimes(dir, mod, mod))
		}

		dirs, ignored, err := wm.ListInstanceDirs(context.Background())
		require.NoError(t, err)
		assert.Empty(t, ignored)
		require.Len(t, dirs, len(want))
		for _, d := range dirs {
			mod, ok := want[d.ID]
			require.True(t, ok, "unexpected or repeated id %s", d.ID)
			assert.True(t, mod.Equal(d.ModTime), "id %s: mod time %s, want %s", d.ID, d.ModTime, mod)
			delete(want, d.ID)
		}
	})

	t.Run("ignores everything that is not a canonically named directory", func(t *testing.T) {
		wm, root := newManager(t)
		run := uuid.New()
		_, err := wm.EnsureInstanceDir(run)
		require.NoError(t, err)

		file := uuid.NewString()
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte("x"), 0o600))
		link := uuid.NewString()
		require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, link)))
		upper := strings.ToUpper("abcdef01-2345-6789-abcd-ef0123456789")
		braced := "{" + uuid.NewString() + "}"
		urn := "urn:uuid:" + uuid.NewString()
		bare := strings.ReplaceAll(uuid.NewString(), "-", "")
		for _, name := range []string{"notes", upper, braced, urn, bare} {
			require.NoError(t, os.Mkdir(filepath.Join(root, name), 0o700))
		}

		dirs, ignored, err := wm.ListInstanceDirs(context.Background())
		require.NoError(t, err)
		require.Len(t, dirs, 1)
		assert.Equal(t, run, dirs[0].ID)
		assert.ElementsMatch(t, []string{file, link, "notes", upper, braced, urn, bare}, ignored)
	})

	t.Run("a missing root is empty", func(t *testing.T) {
		wm, _ := newManager(t)
		dirs, ignored, err := wm.ListInstanceDirs(context.Background())
		require.NoError(t, err)
		assert.Empty(t, dirs)
		assert.Empty(t, ignored)
	})

	t.Run("a root that is not a directory is an error", func(t *testing.T) {
		wm, root := newManager(t)
		require.NoError(t, os.WriteFile(root, []byte("x"), 0o600))
		_, _, err := wm.ListInstanceDirs(context.Background())
		require.Error(t, err)
	})

	t.Run("an unreadable root is an error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission bits do not bind root")
		}
		wm, root := newManager(t)
		_, err := wm.EnsureInstanceDir(uuid.New())
		require.NoError(t, err)
		require.NoError(t, os.Chmod(root, 0o000))
		t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

		_, _, err = wm.ListInstanceDirs(context.Background())
		require.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("a cancelled context is honoured", func(t *testing.T) {
		wm, _ := newManager(t)
		_, err := wm.EnsureInstanceDir(uuid.New())
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		dirs, ignored, err := wm.ListInstanceDirs(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, dirs)
		assert.Empty(t, ignored)
	})
}

// infoErrEntry is a directory entry whose Info call fails, as when the entry
// is removed between reading the root and reading its mod time.
type infoErrEntry struct {
	name string
	err  error
}

func (e infoErrEntry) Name() string               { return e.name }
func (e infoErrEntry) IsDir() bool                { return true }
func (e infoErrEntry) Type() fs.FileMode          { return fs.ModeDir }
func (e infoErrEntry) Info() (fs.FileInfo, error) { return nil, e.err }

func TestClassifyInstanceEntries(t *testing.T) {
	t.Run("an entry that disappeared is skipped", func(t *testing.T) {
		gone := infoErrEntry{name: uuid.NewString(), err: &fs.PathError{Op: "lstat", Err: fs.ErrNotExist}}
		dirs, ignored, err := classifyInstanceEntries(context.Background(), []fs.DirEntry{gone})
		require.NoError(t, err)
		assert.Empty(t, dirs)
		assert.Empty(t, ignored)
	})

	t.Run("any other failure to read an entry is an error", func(t *testing.T) {
		bad := infoErrEntry{name: uuid.NewString(), err: fs.ErrPermission}
		_, _, err := classifyInstanceEntries(context.Background(), []fs.DirEntry{bad})
		require.ErrorIs(t, err, fs.ErrPermission)
	})
}
