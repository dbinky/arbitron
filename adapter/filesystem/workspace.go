package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// WorkspaceManagerAdapter implements engine.WorkspaceManager by creating
// per-instance directories under basePath/instances/<instanceID>/.
//
// SECURITY: directories are created with mode 0o700 (owner-only). The agent
// running under --dangerously-skip-permissions can drop secrets, tool
// outputs, dumped .env files, etc. into these dirs — they must not be world-
// or group-readable. PR #8 thread 3291943659. basePath is also resolved to
// absolute at construction (PR #8 thread 3291907750) so any downstream pin
// check has a canonical root.
type WorkspaceManagerAdapter struct {
	basePath string
}

// instanceDirMode is the permission applied to both the parent instances/
// directory and each per-instance directory.
const instanceDirMode os.FileMode = 0o700

// NewWorkspaceManager creates a WorkspaceManagerAdapter rooted at basePath.
// basePath must be non-empty; it is resolved to an absolute path.
func NewWorkspaceManager(basePath string) (*WorkspaceManagerAdapter, error) {
	if basePath == "" {
		return nil, fmt.Errorf("filesystem: workspace basePath is required")
	}
	abs, err := filepath.Abs(basePath)
	if err != nil {
		return nil, fmt.Errorf("filesystem: resolve workspace basePath: %w", err)
	}
	return &WorkspaceManagerAdapter{basePath: abs}, nil
}

// BasePath returns the absolute workspace root.
func (w *WorkspaceManagerAdapter) BasePath() string { return w.basePath }

// instanceDir returns the directory path for an instance.
func (w *WorkspaceManagerAdapter) instanceDir(instanceID uuid.UUID) string {
	return filepath.Join(w.basePath, "instances", instanceID.String())
}

// EnsureInstanceDir creates the instance directory if needed and returns it.
// Both the per-instance directory and the parent instances/ directory are
// created (and chmodded) with mode 0o700.
//
// ISOLATION INVARIANT (PR #39 Should Fix #3): the returned path is always a fresh,
// per-instance directory under basePath/instances/<UUID>/ — an arbitron-allocated
// DISPOSABLE worktree, never a user checkout. The interactive codex turn runs with
// --skip-git-repo-check inside this WorkDir and pins its workspace-write
// writable_roots to it, so this layer (not a caller's "non-empty" check) is where
// the worktree-isolation guarantee is established and asserted (see workspace_test.go).
func (w *WorkspaceManagerAdapter) EnsureInstanceDir(instanceID uuid.UUID) (string, error) {
	dir := w.instanceDir(instanceID)
	if err := os.MkdirAll(dir, instanceDirMode); err != nil {
		return "", fmt.Errorf("filesystem: ensure instance dir: %w", err)
	}
	// MkdirAll honours the umask, which can relax the mode below 0o700.
	// Explicitly chmod both the parent instances/ dir and the per-instance
	// dir so the on-disk perms always match the declared invariant.
	parent := filepath.Dir(dir)
	if err := os.Chmod(parent, instanceDirMode); err != nil {
		return "", fmt.Errorf("filesystem: tighten parent perms: %w", err)
	}
	if err := os.Chmod(dir, instanceDirMode); err != nil {
		return "", fmt.Errorf("filesystem: tighten instance perms: %w", err)
	}
	return dir, nil
}

// ExistingInstanceDir returns an existing workspace without creating or
// chmodding anything. Finalization must fail if the task lost its directory,
// rather than record a newly created empty directory as intentional deletions.
func (w *WorkspaceManagerAdapter) ExistingInstanceDir(instanceID uuid.UUID) (string, error) {
	dir := w.instanceDir(instanceID)
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("filesystem: existing instance dir: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("filesystem: existing instance dir: %s is not a directory", dir)
	}
	return dir, nil
}

// RemoveInstanceDir deletes the instance directory; a missing dir is ignored.
func (w *WorkspaceManagerAdapter) RemoveInstanceDir(instanceID uuid.UUID) error {
	if err := removeTree(w.instanceDir(instanceID)); err != nil {
		return fmt.Errorf("filesystem: remove instance dir: %w", err)
	}
	return nil
}

// ListInstanceDirs lists the directories under basePath/instances/ named after
// a run, with their mod times. Only the canonical uuid.String() form counts,
// because that is the only name instanceDir can reach again. Every other entry,
// including files and symlinks with a run id for a name, is returned in ignored.
// A missing instances/ directory is empty.
func (w *WorkspaceManagerAdapter) ListInstanceDirs(ctx context.Context) ([]instance.WorkspaceDir, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("filesystem: list instance dirs: %w", err)
	}
	entries, err := os.ReadDir(filepath.Join(w.basePath, "instances"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("filesystem: list instance dirs: %w", err)
	}
	return classifyInstanceEntries(ctx, entries)
}

// classifyInstanceEntries splits the entries of instances/ into run
// directories and ignored names. An entry removed since it was listed (a run
// finishing normally) is in neither.
func classifyInstanceEntries(ctx context.Context, entries []fs.DirEntry) ([]instance.WorkspaceDir, []string, error) {
	var dirs []instance.WorkspaceDir
	var ignored []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, fmt.Errorf("filesystem: list instance dirs: %w", err)
		}
		name := entry.Name()
		id, err := uuid.Parse(name)
		if err != nil || id.String() != name || !entry.IsDir() {
			ignored = append(ignored, name)
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("filesystem: list instance dirs: %w", err)
		}
		dirs = append(dirs, instance.WorkspaceDir{ID: id, ModTime: info.ModTime()})
	}
	return dirs, ignored, nil
}

// InstanceDirStats walks the instance directory and returns the cumulative
// size and file count. A missing directory returns (0, 0, nil) so callers
// (engine cleanup paths) don't have to handle a special "no workspace" case.
func (w *WorkspaceManagerAdapter) InstanceDirStats(instanceID uuid.UUID) (int64, int, error) {
	dir := w.instanceDir(instanceID)
	var bytes int64
	var files int
	err := filepath.Walk(dir, func(_ string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		bytes += info.Size()
		files++
		return nil
	})
	if err != nil {
		// Root not-existing is fine: nothing to report.
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("filesystem: stat instance dir: %w", err)
	}
	return bytes, files, nil
}
