package sqlite

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ErrDatabaseInUse reports that another arbitron process holds the owner
// lock of the database being opened.
var ErrDatabaseInUse = errors.New("database is in use by another arbitron process")

// maxSymlinkDepth bounds how many final-component symlinks are followed when
// resolving a database path, so a loop is an error instead of a hang.
const maxSymlinkDepth = 40

// OwnerLock is an exclusive hold on a database file, taken with flock(2) on
// its lock file for the whole life of the owning process. The zero value
// (and the value returned for in-memory databases) is a no-op lock.
type OwnerLock struct {
	file *os.File
}

// ResolveDatabasePath returns the one spelling of a database path used for
// the owner lock and for Open: absolute, with every directory symlink
// resolved by the filesystem (each symlink resolved before a following "..",
// as the kernel would open it) and a final symlink followed to the file it
// names. A dangling final symlink resolves to the file Open would create.
// ":memory:" and "" come back verbatim.
//
// Paths that name something other than a plain file are refused: SQLite
// connection-string forms ("file:..." or anything containing "?") and an
// existing database file with more than one hard link.
func ResolveDatabasePath(dbPath string) (string, error) {
	if dbPath == ":memory:" || dbPath == "" {
		return dbPath, nil
	}
	if strings.HasPrefix(dbPath, "file:") {
		return "", fmt.Errorf("refusing database path %q: SQLite connection-string paths are not supported", dbPath)
	}
	if strings.Contains(dbPath, "?") {
		return "", fmt.Errorf("refusing database path %q: \"?\" marks a SQLite connection string, not a file name", dbPath)
	}
	p := dbPath
	if !strings.HasPrefix(p, "/") {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolving working directory: %w", err)
		}
		p = wd + "/" + p
	}
	links := 0
	for {
		idx := strings.LastIndex(p, "/")
		if idx < 0 {
			return "", fmt.Errorf("refusing database path %q: not an absolute path", dbPath)
		}
		base := p[idx+1:]
		if base == "" || base == "." || base == ".." {
			return "", fmt.Errorf("refusing database path %q: it does not name a database file", dbPath)
		}
		parent := p[:idx]
		if parent == "" {
			parent = "/"
		}
		resolvedParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", fmt.Errorf("resolving database directory %q: %w", parent, err)
		}
		p = resolvedParent + "/" + base
		fi, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				// Nothing is there: this names the file Open will create.
				return p, nil
			}
			return "", fmt.Errorf("inspecting database path %q: %w", p, err)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			if fi.Mode().IsRegular() {
				if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
					return "", fmt.Errorf("refusing database path %q (%s): the database file has more than one hard link", dbPath, p)
				}
			}
			return p, nil
		}
		// The final component is a symlink. Follow it: the lock must name
		// the file Open will really use. A relative target resolves
		// against the link's directory.
		links++
		if links > maxSymlinkDepth {
			return "", fmt.Errorf("resolving database path %q: too many levels of symbolic links", dbPath)
		}
		target, err := os.Readlink(p)
		if err != nil {
			return "", fmt.Errorf("reading symlink %q: %w", p, err)
		}
		if !filepath.IsAbs(target) {
			target = resolvedParent + "/" + target
		}
		p = target
	}
}

// OwnerLockPath returns the lock file path of a database:
// <resolved directory>/<base name>.owner.lock, with the same refusals as
// ResolveDatabasePath.
func OwnerLockPath(dbPath string) (string, error) {
	resolved, err := ResolveDatabasePath(dbPath)
	if err != nil {
		return "", err
	}
	return resolved + ".owner.lock", nil
}

// AcquireOwner takes the exclusive owner lock of a database, refusing before
// the database is opened if another process holds it. ":memory:" and ""
// return a no-op lock. The lock ends with its owner: the descriptor is
// close-on-exec, and Release (or the owner's exit) drops it. The lock file
// itself is never removed.
func AcquireOwner(dbPath string) (*OwnerLock, error) {
	if dbPath == ":memory:" || dbPath == "" {
		return &OwnerLock{}, nil
	}
	resolved, err := ResolveDatabasePath(dbPath)
	if err != nil {
		return nil, err
	}
	lockPath := resolved + ".owner.lock"
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening owner lock file %q: %w", lockPath, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("inspecting owner lock file %q: %w", lockPath, err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || !fi.Mode().IsRegular() || st.Nlink != 1 {
		f.Close()
		return nil, fmt.Errorf("refusing owner lock file %q: it must be a regular file with exactly one link", lockPath)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		holder := ownerLockHolderPid(f)
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("database %s is in use by another arbitron process (owner lock %s held by pid %s): %w", resolved, lockPath, holder, ErrDatabaseInUse)
		}
		return nil, fmt.Errorf("locking owner lock file %q: %w", lockPath, err)
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return nil, fmt.Errorf("truncating owner lock file %q: %w", lockPath, err)
	}
	if _, err := f.WriteString(strconv.Itoa(os.Getpid()) + "\n"); err != nil {
		f.Close()
		return nil, fmt.Errorf("writing pid to owner lock file %q: %w", lockPath, err)
	}
	return &OwnerLock{file: f}, nil
}

// ownerLockHolderPid reads the holder's pid from a lock file we could not
// lock, for the refusal message. Best-effort: "unknown" if the file is empty
// or malformed.
func ownerLockHolderPid(f *os.File) string {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "unknown"
	}
	buf := make([]byte, 32)
	n, err := f.Read(buf)
	if err != nil || n == 0 {
		return "unknown"
	}
	pid := strings.TrimSpace(string(buf[:n]))
	if _, err := strconv.Atoi(pid); err != nil {
		return "unknown"
	}
	return pid
}

// Release unlocks and closes the lock's descriptor. It never removes the
// lock file. It is idempotent and safe on a nil receiver.
func (l *OwnerLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return fmt.Errorf("unlocking owner lock file: %w", unlockErr)
	}
	return closeErr
}
