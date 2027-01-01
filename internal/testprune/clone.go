package testprune

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// sandbox runs commands on a package in fresh clones of its repository's HEAD.
type sandbox struct {
	root, head string // the repository and its commit
	pkg        string // the package directory, relative to root
	dir        string // holds the current run's clone, HOME and TMPDIR
	env        []string
	timeout    time.Duration // for each command
}

// newSandbox prepares runs of the package in pkgDir, using dir for their files.
// It refuses uncommitted changes, which the clones would silently leave out.
func newSandbox(ctx context.Context, pkgDir, dir string, timeout time.Duration) (*sandbox, error) {
	s := &sandbox{dir: filepath.Join(dir, "run"), env: os.Environ(), timeout: timeout}
	// The GIT variables would point git elsewhere, the XDG ones would replace HOME.
	s.env = slices.DeleteFunc(s.env, func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
			"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"}, name)
	})
	// Read before HOME changes, so that the clones build with the caller's caches
	// and with a GOFLAGS set by `go env -w`.
	for _, name := range []string{"GOCACHE", "GOMODCACHE", "GOPATH", "GOFLAGS"} {
		value, err := command(ctx, timeout, "", "go", "env", name)
		if err != nil {
			return nil, err
		}
		s.env = append(s.env, name+"="+strings.TrimSpace(value))
	}

	changes, err := s.git(ctx, pkgDir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return nil, err
	}
	if changes != "" {
		return nil, errors.New("tracked files have uncommitted changes")
	}
	for value, arg := range map[*string]string{&s.root: "--show-toplevel", &s.pkg: "--show-prefix", &s.head: "HEAD"} {
		if *value, err = s.git(ctx, pkgDir, "rev-parse", arg); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *sandbox) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := commandEnv(ctx, s.timeout, dir, s.env, "git", args...)
	return strings.TrimSuffix(out, "\n"), err
}

// run runs name in the package directory of a new clone, with a new HOME and
// TMPDIR. They replace the last run's, so both runs see the same paths.
func (s *sandbox) run(ctx context.Context, name string, args ...string) (string, error) {
	if err := os.RemoveAll(s.dir); err != nil {
		return "", err
	}
	clone, home, temp := filepath.Join(s.dir, "clone"), filepath.Join(s.dir, "home"), filepath.Join(s.dir, "tmp")
	for _, dir := range []string{home, temp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	for _, step := range [][]string{
		{"clone", "-q", "--no-hardlinks", "--no-checkout", s.root, clone},
		{"-C", clone, "checkout", "-q", "--detach", s.head},
		// A test that pushes must not reach the caller's repository.
		{"-C", clone, "remote", "remove", "origin"},
	} {
		if _, err := s.git(ctx, "", step...); err != nil {
			return "", err
		}
	}
	env := append(slices.Clip(s.env), "HOME="+home, "TMPDIR="+temp)
	return commandEnv(ctx, s.timeout, filepath.Join(clone, s.pkg), env, name, args...)
}
