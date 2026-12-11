package sqlite

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ownerLockReady waits for the helper process to announce itself by writing
// its ready file, and fails the test if it never appears.
func ownerLockWaitReady(t *testing.T, readyPath string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatalf("stat ready file %q: %v", readyPath, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for ready file %q", readyPath)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ownerLockWaitGone polls until the pid no longer exists, so the test does
// not leave the helper's child running past its own assertions.
func ownerLockWaitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d still alive after timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAcquireOwner(t *testing.T) {
	tmp := t.TempDir()
	db := filepath.Join(tmp, "app.db")
	lockPath := db + ".owner.lock"

	// First acquire succeeds; the lock file is exactly the literal
	// <dbPath>.owner.lock, mode 0600, holding the current pid.
	lock1, err := AcquireOwner(db)
	if err != nil {
		t.Fatalf("first AcquireOwner(%q): %v", db, err)
	}
	gotLockPath, err := OwnerLockPath(db)
	if err != nil {
		t.Fatalf("OwnerLockPath(%q): %v", db, err)
	}
	if gotLockPath != lockPath {
		t.Fatalf("OwnerLockPath(%q) = %q, want %q", db, gotLockPath, lockPath)
	}
	fi, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file mode = %o, want 0600", fi.Mode().Perm())
	}
	contents, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	if want := strconv.Itoa(os.Getpid()) + "\n"; string(contents) != want {
		t.Fatalf("lock file contents = %q, want %q", contents, want)
	}

	// A second acquire fails with ErrDatabaseInUse, naming the lock path
	// and the holder's pid.
	_, err = AcquireOwner(db)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("second AcquireOwner error = %v, want ErrDatabaseInUse", err)
	}
	if !strings.Contains(err.Error(), lockPath) {
		t.Fatalf("refusal %q does not name lock path %q", err, lockPath)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("refusal %q does not name pid %d", err, os.Getpid())
	}

	// After Release the file still exists, and a new acquire succeeds on
	// the very same file (os.SameFile before and after).
	before, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("stat lock file before release: %v", err)
	}
	if err := lock1.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file removed by Release: %v", err)
	}
	lock2, err := AcquireOwner(db)
	if err != nil {
		t.Fatalf("re-acquire after Release: %v", err)
	}
	after, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("stat lock file after re-acquire: %v", err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("re-acquire did not reuse the same lock file")
	}

	// Release is idempotent and nil-safe.
	if err := lock2.Release(); err != nil {
		t.Fatalf("first Release of second lock: %v", err)
	}
	if err := lock2.Release(); err != nil {
		t.Fatalf("second Release of second lock: %v", err)
	}
	var nilLock *OwnerLock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("Release on nil *OwnerLock: %v", err)
	}

	// ":memory:" and "" are no-op locks: every acquire succeeds and Release
	// does nothing.
	for _, memPath := range []string{":memory:", ""} {
		mem1, err := AcquireOwner(memPath)
		if err != nil {
			t.Fatalf("first AcquireOwner(%q): %v", memPath, err)
		}
		mem2, err := AcquireOwner(memPath)
		if err != nil {
			t.Fatalf("second AcquireOwner(%q): %v", memPath, err)
		}
		if err := mem1.Release(); err != nil {
			t.Fatalf("Release of %q no-op lock: %v", memPath, err)
		}
		if err := mem2.Release(); err != nil {
			t.Fatalf("Release of second %q no-op lock: %v", memPath, err)
		}
	}

	// Two databases in one directory are held at once.
	dbOther := filepath.Join(tmp, "other.db")
	lockA, err := AcquireOwner(db)
	if err != nil {
		t.Fatalf("AcquireOwner(%q): %v", db, err)
	}
	lockB, err := AcquireOwner(dbOther)
	if err != nil {
		t.Fatalf("AcquireOwner(%q) while holding %q: %v", dbOther, db, err)
	}
	if err := lockB.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := lockA.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// A path through a symlinked directory contends with the real one.
	realDir := filepath.Join(tmp, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(realDir, filepath.Join(tmp, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	dbViaLink := filepath.Join(tmp, "link", "x.db")
	lockReal, err := AcquireOwner(filepath.Join(realDir, "x.db"))
	if err != nil {
		t.Fatalf("AcquireOwner via real dir: %v", err)
	}
	if _, err := AcquireOwner(dbViaLink); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner(%q) while real path held: %v, want ErrDatabaseInUse", dbViaLink, err)
	}
	if err := lockReal.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// "./x.db" after t.Chdir contends with its absolute spelling.
	chdirTmp := t.TempDir()
	t.Chdir(chdirTmp)
	lockRel, err := AcquireOwner("./x.db")
	if err != nil {
		t.Fatalf("AcquireOwner(./x.db): %v", err)
	}
	_, err = AcquireOwner(filepath.Join(chdirTmp, "x.db"))
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner(%q) while ./x.db held: %v, want ErrDatabaseInUse", filepath.Join(chdirTmp, "x.db"), err)
	}
	if err := lockRel.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// Eight goroutines acquiring at once: one success, seven refusals.
	dbRace := filepath.Join(tmp, "race.db")
	var wg sync.WaitGroup
	var mu sync.Mutex
	var acquired, refused int
	var winner *OwnerLock
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := AcquireOwner(dbRace)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				acquired++
				winner = l
			case errors.Is(err, ErrDatabaseInUse):
				refused++
			default:
				t.Errorf("AcquireOwner(%q): unexpected error %v", dbRace, err)
			}
		}()
	}
	wg.Wait()
	if acquired != 1 || refused != 7 {
		t.Fatalf("got %d acquired, %d refused; want 1 acquired, 7 refused", acquired, refused)
	}
	if err := winner.Release(); err != nil {
		t.Fatalf("Release of winner: %v", err)
	}
}

func TestResolveDatabasePath(t *testing.T) {
	tmp := t.TempDir()

	// "./x.db" after t.Chdir gives the absolute path.
	t.Chdir(tmp)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	got, err := ResolveDatabasePath("./x.db")
	if err != nil {
		t.Fatalf("ResolveDatabasePath(./x.db): %v", err)
	}
	if want := filepath.Join(cwd, "x.db"); got != want {
		t.Fatalf("ResolveDatabasePath(./x.db) = %q, want %q", got, want)
	}

	// A symlinked directory: <tmp>/link -> <tmp>/real/v1, so
	// <tmp>/link/../app.db resolves to <tmp>/real/app.db, and acquiring
	// that spelling contends with <tmp>/real/app.db.
	if err := os.MkdirAll(filepath.Join(tmp, "real", "v1"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(filepath.Join(tmp, "real", "v1"), filepath.Join(tmp, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	viaLink := tmp + "/link/../app.db"
	got, err = ResolveDatabasePath(viaLink)
	if err != nil {
		t.Fatalf("ResolveDatabasePath(%q): %v", viaLink, err)
	}
	wantReal := filepath.Join(tmp, "real", "app.db")
	if got != wantReal {
		t.Fatalf("ResolveDatabasePath(%q) = %q, want %q", viaLink, got, wantReal)
	}
	lockReal, err := AcquireOwner(wantReal)
	if err != nil {
		t.Fatalf("AcquireOwner(%q): %v", wantReal, err)
	}
	if _, err := AcquireOwner(viaLink); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner(%q) while %q held: %v, want ErrDatabaseInUse", viaLink, wantReal, err)
	}
	if err := lockReal.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// A missing parent is an error.
	if _, err := ResolveDatabasePath(filepath.Join(tmp, "nodir", "x.db")); err == nil {
		t.Fatal("ResolveDatabasePath with missing parent: want error, got nil")
	}

	// ":memory:" and "" come back verbatim.
	for _, verbatim := range []string{":memory:", ""} {
		got, err := ResolveDatabasePath(verbatim)
		if err != nil {
			t.Fatalf("ResolveDatabasePath(%q): %v", verbatim, err)
		}
		if got != verbatim {
			t.Fatalf("ResolveDatabasePath(%q) = %q, want verbatim", verbatim, got)
		}
	}

	// A database path that is a symlink to <tmp>/real.db gives
	// <tmp>/real.db, and acquiring it contends with <tmp>/real.db.
	if err := os.WriteFile(filepath.Join(tmp, "real.db"), nil, 0o600); err != nil {
		t.Fatalf("write real.db: %v", err)
	}
	if err := os.Symlink(filepath.Join(tmp, "real.db"), filepath.Join(tmp, "alias.db")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	got, err = ResolveDatabasePath(filepath.Join(tmp, "alias.db"))
	if err != nil {
		t.Fatalf("ResolveDatabasePath(alias.db): %v", err)
	}
	if want := filepath.Join(tmp, "real.db"); got != want {
		t.Fatalf("ResolveDatabasePath(alias.db) = %q, want %q", got, want)
	}
	lockRealDb, err := AcquireOwner(filepath.Join(tmp, "real.db"))
	if err != nil {
		t.Fatalf("AcquireOwner(real.db): %v", err)
	}
	if _, err := AcquireOwner(filepath.Join(tmp, "alias.db")); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner(alias.db) while real.db held: %v, want ErrDatabaseInUse", err)
	}
	if err := lockRealDb.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// A dangling <tmp>/dangling.db pointing at <tmp>/new.db gives
	// <tmp>/new.db, and the lock names that file too.
	if err := os.Symlink(filepath.Join(tmp, "new.db"), filepath.Join(tmp, "dangling.db")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	got, err = ResolveDatabasePath(filepath.Join(tmp, "dangling.db"))
	if err != nil {
		t.Fatalf("ResolveDatabasePath(dangling.db): %v", err)
	}
	if want := filepath.Join(tmp, "new.db"); got != want {
		t.Fatalf("ResolveDatabasePath(dangling.db) = %q, want %q", got, want)
	}
	lockDangling, err := AcquireOwner(filepath.Join(tmp, "dangling.db"))
	if err != nil {
		t.Fatalf("AcquireOwner(dangling.db): %v", err)
	}
	danglingLockPath, err := OwnerLockPath(filepath.Join(tmp, "dangling.db"))
	if err != nil {
		t.Fatalf("OwnerLockPath(dangling.db): %v", err)
	}
	wantDanglingLock := filepath.Join(tmp, "new.db.owner.lock")
	if danglingLockPath != wantDanglingLock {
		t.Fatalf("OwnerLockPath(dangling.db) = %q, want %q", danglingLockPath, wantDanglingLock)
	}
	if _, err := os.Stat(wantDanglingLock); err != nil {
		t.Fatalf("lock file for dangling link target: %v", err)
	}
	if err := lockDangling.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// A link loop is an error.
	if err := os.Symlink(filepath.Join(tmp, "loopb.db"), filepath.Join(tmp, "loopa.db")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(tmp, "loopa.db"), filepath.Join(tmp, "loopb.db")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := ResolveDatabasePath(filepath.Join(tmp, "loopa.db")); err == nil {
		t.Fatal("ResolveDatabasePath of a link loop: want error, got nil")
	}

	// Refusals: an error that is not ErrDatabaseInUse, and no lock file
	// created.
	refusals := []struct {
		name   string
		dbPath string
		noLock string
	}{
		{"file: prefix", "file:" + filepath.Join(tmp, "f.db"), filepath.Join(tmp, "f.db") + ".owner.lock"},
		{"? in path", filepath.Join(tmp, "q.db") + "?mode=ro", filepath.Join(tmp, "q.db") + ".owner.lock"},
		{"second hard link", filepath.Join(tmp, "hl.db"), filepath.Join(tmp, "hl.db") + ".owner.lock"},
		{"missing directory", filepath.Join(tmp, "nodir", "x.db"), filepath.Join(tmp, "nodir", "x.db") + ".owner.lock"},
	}
	if err := os.WriteFile(filepath.Join(tmp, "hl.db"), nil, 0o600); err != nil {
		t.Fatalf("write hl.db: %v", err)
	}
	if err := os.Link(filepath.Join(tmp, "hl.db"), filepath.Join(tmp, "hl2.db")); err != nil {
		t.Fatalf("hard link: %v", err)
	}
	for _, tc := range refusals {
		_, err := ResolveDatabasePath(tc.dbPath)
		if err == nil {
			t.Fatalf("%s: ResolveDatabasePath: want error, got nil", tc.name)
		}
		if errors.Is(err, ErrDatabaseInUse) {
			t.Fatalf("%s: ResolveDatabasePath error %v must not be ErrDatabaseInUse", tc.name, err)
		}
		_, err = AcquireOwner(tc.dbPath)
		if err == nil {
			t.Fatalf("%s: AcquireOwner: want error, got nil", tc.name)
		}
		if errors.Is(err, ErrDatabaseInUse) {
			t.Fatalf("%s: AcquireOwner error %v must not be ErrDatabaseInUse", tc.name, err)
		}
		if _, err := os.Stat(tc.noLock); !os.IsNotExist(err) {
			t.Fatalf("%s: lock file %q must not be created (stat err = %v)", tc.name, tc.noLock, err)
		}
	}

	// A lock file that is a symlink to a file is refused, and the file it
	// points to is untouched.
	victim := filepath.Join(tmp, "victim.txt")
	if err := os.WriteFile(victim, []byte("original bytes"), 0o600); err != nil {
		t.Fatalf("write victim: %v", err)
	}
	dbSl := filepath.Join(tmp, "sl.db")
	if err := os.Symlink(victim, dbSl+".owner.lock"); err != nil {
		t.Fatalf("symlink lock: %v", err)
	}
	_, err = AcquireOwner(dbSl)
	if err == nil {
		t.Fatal("AcquireOwner with symlinked lock file: want error, got nil")
	}
	if errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("symlinked lock file refusal %v must not be ErrDatabaseInUse", err)
	}
	victimBytes, err := os.ReadFile(victim)
	if err != nil {
		t.Fatalf("read victim: %v", err)
	}
	if string(victimBytes) != "original bytes" {
		t.Fatalf("symlinked lock file wrote through: victim now %q", victimBytes)
	}
}

// TestOwnerLockHelperProcess is the in-process half of the cross-process
// test below: when the test binary is re-executed with
// ARBITRON_OWNER_LOCK_HELPER_MODE set, it plays the helper role. In a normal
// run of the suite the mode variable is empty and it does nothing.
func TestOwnerLockHelperProcess(t *testing.T) {
	mode := os.Getenv("ARBITRON_OWNER_LOCK_HELPER_MODE")
	if mode == "" {
		return
	}
	dbPath := os.Getenv("ARBITRON_OWNER_LOCK_HELPER_DB")
	readyPath := os.Getenv("ARBITRON_OWNER_LOCK_HELPER_READY")
	switch mode {
	case "hold":
		lock, err := AcquireOwner(dbPath)
		if err != nil {
			t.Fatalf("helper acquire: %v", err)
		}
		defer lock.Release()
		if err := os.WriteFile(readyPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			t.Fatalf("helper ready file: %v", err)
		}
		// Block until the parent closes our stdin.
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatalf("helper stdin: %v", err)
		}
	case "orphan":
		// Acquire and never Release: this process exits holding the
		// lock, which must end with it and not pass to the child below.
		_, err := AcquireOwner(dbPath)
		if err != nil {
			t.Fatalf("helper acquire: %v", err)
		}
		child := exec.Command("sleep", "30")
		if err := child.Start(); err != nil {
			t.Fatalf("helper starting sleep child: %v", err)
		}
		if err := os.WriteFile(readyPath, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			t.Fatalf("helper ready file: %v", err)
		}
		// Exit without Release: the lock ends with this process, and the
		// child (started after the acquire) must not inherit it.
		return
	case "raw":
		lockPath := dbPath + ".owner.lock"
		f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatalf("helper opening lock file: %v", err)
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("helper flock: %v", err)
		}
		if err := os.WriteFile(readyPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			t.Fatalf("helper ready file: %v", err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatalf("helper stdin: %v", err)
		}
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
}

func TestAcquireOwner_CrossProcess(t *testing.T) {
	if os.Getenv("ARBITRON_OWNER_LOCK_HELPER_MODE") != "" {
		return
	}
	tmp := t.TempDir()

	startHelper := func(dbPath, readyPath, mode string) (*exec.Cmd, io.WriteCloser) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=TestOwnerLockHelperProcess")
		cmd.Env = append(os.Environ(),
			"ARBITRON_OWNER_LOCK_HELPER_MODE="+mode,
			"ARBITRON_OWNER_LOCK_HELPER_DB="+dbPath,
			"ARBITRON_OWNER_LOCK_HELPER_READY="+readyPath,
		)
		cmd.Stdout = nil
		cmd.Stderr = nil
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatalf("stdin pipe for helper: %v", err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("starting helper: %v", err)
		}
		return cmd, stdin
	}

	// Mode hold: the helper acquires and blocks until its stdin closes;
	// the parent is refused with the helper's pid while it lives, and
	// acquires after it exits.
	dbHold := filepath.Join(tmp, "hold.db")
	readyHold := filepath.Join(tmp, "hold.ready")
	cmdHold, stdinHold := startHelper(dbHold, readyHold, "hold")
	defer stdinHold.Close()
	helperPid := cmdHold.Process.Pid
	ownerLockWaitReady(t, readyHold)
	_, err := AcquireOwner(dbHold)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("acquire while helper holds: %v, want ErrDatabaseInUse", err)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(helperPid)) {
		t.Fatalf("refusal %q does not name helper pid %d", err, helperPid)
	}
	if err := stdinHold.Close(); err != nil {
		t.Fatalf("closing helper stdin: %v", err)
	}
	if err := cmdHold.Wait(); err != nil {
		t.Fatalf("waiting for helper: %v", err)
	}
	lock, err := AcquireOwner(dbHold)
	if err != nil {
		t.Fatalf("acquire after helper exit: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release after helper exit: %v", err)
	}

	// Mode orphan: the helper acquires, starts sleep 30 as its own child,
	// writes the child's pid and exits without Release. The child is
	// alive, yet the parent acquires: the lock ends with its owner.
	dbOrphan := filepath.Join(tmp, "orphan.db")
	readyOrphan := filepath.Join(tmp, "orphan.ready")
	cmdOrphan, _ := startHelper(dbOrphan, readyOrphan, "orphan")
	ownerLockWaitReady(t, readyOrphan)
	if err := cmdOrphan.Wait(); err != nil {
		t.Fatalf("waiting for orphan helper: %v", err)
	}
	childPidBytes, err := os.ReadFile(readyOrphan)
	if err != nil {
		t.Fatalf("reading orphan ready file: %v", err)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(string(childPidBytes)))
	if err != nil {
		t.Fatalf("parsing child pid %q: %v", childPidBytes, err)
	}
	t.Cleanup(func() {
		syscall.Kill(childPid, syscall.SIGKILL)
		ownerLockWaitGone(t, childPid)
	})
	if err := syscall.Kill(childPid, 0); err != nil {
		t.Fatalf("orphan child %d should still be alive: %v", childPid, err)
	}
	lock, err = AcquireOwner(dbOrphan)
	if err != nil {
		t.Fatalf("acquire while orphan child alive: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release while orphan child alive: %v", err)
	}

	// Mode raw: the helper holds flock(2) itself on the literal lock path,
	// as flock(1) would; the parent is refused, and acquires after the
	// helper exits.
	dbRaw := filepath.Join(tmp, "raw.db")
	readyRaw := filepath.Join(tmp, "raw.ready")
	cmdRaw, stdinRaw := startHelper(dbRaw, readyRaw, "raw")
	ownerLockWaitReady(t, readyRaw)
	_, err = AcquireOwner(dbRaw)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("acquire while raw flock held: %v, want ErrDatabaseInUse", err)
	}
	if err := stdinRaw.Close(); err != nil {
		t.Fatalf("closing raw helper stdin: %v", err)
	}
	if err := cmdRaw.Wait(); err != nil {
		t.Fatalf("waiting for raw helper: %v", err)
	}
	lock, err = AcquireOwner(dbRaw)
	if err != nil {
		t.Fatalf("acquire after raw helper exit: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release after raw helper exit: %v", err)
	}
}

// ownerLockDirNames returns the sorted entry names of a directory, so a
// test can prove that a refusal created nothing on disk.
func ownerLockDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %q: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// TestResolveDatabasePath_BadNames covers spellings that do not name a
// database file at all: a trailing slash, a base of "." or "..", a bare
// "/", a parent directory that is itself a dangling symlink, and the
// connection-string forms in a relative spelling. Every one is refused by
// ResolveDatabasePath, AcquireOwner and OwnerLockPath with an error that is
// not ErrDatabaseInUse, and nothing appears on disk.
func TestResolveDatabasePath_BadNames(t *testing.T) {
	tmp := t.TempDir()
	if err := os.Symlink(filepath.Join(tmp, "missing"), filepath.Join(tmp, "dlink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	refused := []struct {
		name   string
		dbPath string
	}{
		{"trailing slash", filepath.Join(tmp, "x.db") + "/"},
		{"dot base", tmp + "/."},
		{"dotdot base", tmp + "/.."},
		{"bare root", "/"},
		{"dangling parent symlink", filepath.Join(tmp, "dlink", "x.db")},
		{"relative file: prefix", "file:rel.db"},
		{"relative with ?", "rel.db?v=1"},
	}
	before := ownerLockDirNames(t, tmp)
	for _, tc := range refused {
		if _, err := ResolveDatabasePath(tc.dbPath); err == nil {
			t.Fatalf("%s: ResolveDatabasePath(%q): want error, got nil", tc.name, tc.dbPath)
		} else if errors.Is(err, ErrDatabaseInUse) {
			t.Fatalf("%s: ResolveDatabasePath(%q) error %v must not be ErrDatabaseInUse", tc.name, tc.dbPath, err)
		}
		if _, err := AcquireOwner(tc.dbPath); err == nil {
			t.Fatalf("%s: AcquireOwner(%q): want error, got nil", tc.name, tc.dbPath)
		} else if errors.Is(err, ErrDatabaseInUse) {
			t.Fatalf("%s: AcquireOwner(%q) error %v must not be ErrDatabaseInUse", tc.name, tc.dbPath, err)
		}
		if _, err := OwnerLockPath(tc.dbPath); err == nil {
			t.Fatalf("%s: OwnerLockPath(%q): want error, got nil", tc.name, tc.dbPath)
		}
	}
	after := ownerLockDirNames(t, tmp)
	if !slices.Equal(before, after) {
		t.Fatalf("a refusal created something in %q: before %v, after %v", tmp, before, after)
	}

	// A bare relative name (no slash, no dot) still resolves through the
	// working directory to the absolute spelling.
	t.Chdir(tmp)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	got, err := ResolveDatabasePath("x.db")
	if err != nil {
		t.Fatalf("ResolveDatabasePath(x.db): %v", err)
	}
	if want := filepath.Join(cwd, "x.db"); got != want {
		t.Fatalf("ResolveDatabasePath(x.db) = %q, want %q", got, want)
	}
}

// TestResolveDatabasePath_SymlinkChainDepth pins the limit of final-component
// symlink following: a chain of exactly maxSymlinkDepth links resolves to
// the file it names (and locks it under that file), one link more is an
// error, not a hang and not ErrDatabaseInUse.
func TestResolveDatabasePath_SymlinkChainDepth(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target.db")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}

	// makeChain returns the path of the first link of a chain of n
	// final-component symlinks ending at the target file.
	makeChain := func(n int) string {
		t.Helper()
		prev := target
		for i := 1; i <= n; i++ {
			link := filepath.Join(tmp, "chain"+strconv.Itoa(n)+"_"+strconv.Itoa(i)+".db")
			if err := os.Symlink(prev, link); err != nil {
				t.Fatalf("symlink %q: %v", link, err)
			}
			prev = link
		}
		return prev
	}

	// Exactly maxSymlinkDepth links: resolves to the target, and the lock
	// names the target, so the real spelling contends with it.
	okChain := makeChain(maxSymlinkDepth)
	got, err := ResolveDatabasePath(okChain)
	if err != nil {
		t.Fatalf("ResolveDatabasePath of a %d-link chain: %v", maxSymlinkDepth, err)
	}
	if got != target {
		t.Fatalf("ResolveDatabasePath of a %d-link chain = %q, want %q", maxSymlinkDepth, got, target)
	}
	lock, err := AcquireOwner(okChain)
	if err != nil {
		t.Fatalf("AcquireOwner of a %d-link chain: %v", maxSymlinkDepth, err)
	}
	if _, err := os.Stat(target + ".owner.lock"); err != nil {
		t.Fatalf("lock file of the chain must sit next to the target: %v", err)
	}
	if _, err := AcquireOwner(target); !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner(%q) while the chain spelling is held: %v, want ErrDatabaseInUse", target, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// One link more than the limit: an error that says why, and no lock
	// anywhere.
	longChain := makeChain(maxSymlinkDepth + 1)
	if _, err := ResolveDatabasePath(longChain); err == nil {
		t.Fatalf("ResolveDatabasePath of a %d-link chain: want error, got nil", maxSymlinkDepth+1)
	} else if errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("ResolveDatabasePath of a %d-link chain error %v must not be ErrDatabaseInUse", maxSymlinkDepth+1, err)
	} else if !strings.Contains(err.Error(), "symbolic links") {
		t.Fatalf("ResolveDatabasePath of a %d-link chain error %q should say why", maxSymlinkDepth+1, err)
	}
	if _, err := AcquireOwner(longChain); err == nil || errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("AcquireOwner of a %d-link chain: want a non-ErrDatabaseInUse error, got %v", maxSymlinkDepth+1, err)
	}
}

// TestAcquireOwner_LockFileShape covers what AcquireOwner does with a lock
// file that is not a plain fresh one: stale garbage contents are rewritten
// with the holder's pid, a lock file with a second hard link is refused
// without writing anything, and a lock file that is a directory is refused.
func TestAcquireOwner_LockFileShape(t *testing.T) {
	tmp := t.TempDir()

	// A stale lock file holding garbage is truncated and rewritten.
	dbStale := filepath.Join(tmp, "stale.db")
	lockStale := dbStale + ".owner.lock"
	if err := os.WriteFile(lockStale, []byte("31337 stale garbage from an old holder\n"), 0o600); err != nil {
		t.Fatalf("write stale lock file: %v", err)
	}
	lock, err := AcquireOwner(dbStale)
	if err != nil {
		t.Fatalf("AcquireOwner over a stale lock file: %v", err)
	}
	got, err := os.ReadFile(lockStale)
	if err != nil {
		t.Fatalf("read rewritten lock file: %v", err)
	}
	if want := strconv.Itoa(os.Getpid()) + "\n"; string(got) != want {
		t.Fatalf("stale lock file contents = %q, want %q", got, want)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// A lock file with a second hard link is refused, and nothing is
	// written to it.
	dbLinked := filepath.Join(tmp, "hardlink.db")
	lockLinked := dbLinked + ".owner.lock"
	if err := os.WriteFile(lockLinked, []byte("holder\n"), 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	if err := os.Link(lockLinked, lockLinked+".2"); err != nil {
		t.Fatalf("hard link: %v", err)
	}
	_, err = AcquireOwner(dbLinked)
	if err == nil {
		t.Fatal("AcquireOwner with a hard-linked lock file: want error, got nil")
	}
	if errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("hard-linked lock file refusal %v must not be ErrDatabaseInUse", err)
	}
	got, err = os.ReadFile(lockLinked)
	if err != nil {
		t.Fatalf("read refused lock file: %v", err)
	}
	if string(got) != "holder\n" {
		t.Fatalf("refused acquire wrote to the lock file: contents now %q", got)
	}

	// A lock file that is a directory is refused.
	dbDir := filepath.Join(tmp, "dirlock.db")
	if err := os.Mkdir(dbDir+".owner.lock", 0o700); err != nil {
		t.Fatalf("mkdir lock file: %v", err)
	}
	_, err = AcquireOwner(dbDir)
	if err == nil {
		t.Fatal("AcquireOwner with a directory lock file: want error, got nil")
	}
	if errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("directory lock file refusal %v must not be ErrDatabaseInUse", err)
	}
}

// TestAcquireOwner_RefusalNamesHolderPid covers the best-effort holder pid
// in the refusal message: an empty or malformed lock file is reported as an
// unknown pid, a readable pid is named, and once the raw hold drops the
// acquire succeeds and rewrites the file.
func TestAcquireOwner_RefusalNamesHolderPid(t *testing.T) {
	tmp := t.TempDir()
	db := filepath.Join(tmp, "pid.db")
	lockPath := db + ".owner.lock"

	// Hold the lock with a raw flock on our own descriptor, the way
	// flock(1) would, so AcquireOwner's refusal must read the holder from
	// the file.
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) })

	// An empty lock file: the refusal reports an unknown pid.
	_, err = AcquireOwner(db)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("acquire while a raw flock holds the file: %v, want ErrDatabaseInUse", err)
	}
	if !strings.Contains(err.Error(), "pid unknown") {
		t.Fatalf("refusal %q should report an unknown pid", err)
	}

	// Garbage contents are also reported as an unknown pid.
	if _, err := f.WriteString("not-a-pid"); err != nil {
		t.Fatalf("write garbage: %v", err)
	}
	_, err = AcquireOwner(db)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("acquire with garbage in the lock file: %v, want ErrDatabaseInUse", err)
	}
	if !strings.Contains(err.Error(), "pid unknown") {
		t.Fatalf("refusal %q should report an unknown pid for garbage contents", err)
	}

	// A readable pid is named in the refusal.
	if err := f.Truncate(0); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}
	if _, err := f.WriteString("4242\n"); err != nil {
		t.Fatalf("write pid: %v", err)
	}
	_, err = AcquireOwner(db)
	if !errors.Is(err, ErrDatabaseInUse) {
		t.Fatalf("acquire with a readable pid in the lock file: %v, want ErrDatabaseInUse", err)
	}
	if !strings.Contains(err.Error(), "4242") {
		t.Fatalf("refusal %q should name the holder's pid 4242", err)
	}

	// Once the raw hold drops, acquire succeeds and rewrites the file with
	// the new holder's pid.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatalf("unlock raw flock: %v", err)
	}
	lock, err := AcquireOwner(db)
	if err != nil {
		t.Fatalf("acquire after the raw hold drops: %v", err)
	}
	got, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	if want := strconv.Itoa(os.Getpid()) + "\n"; string(got) != want {
		t.Fatalf("lock file contents = %q, want %q", got, want)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
}
