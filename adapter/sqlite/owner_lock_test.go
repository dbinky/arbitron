package sqlite

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
