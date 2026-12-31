package testprune

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// command runs name in dir and returns its stdout. The whole process group dies
// with the timeout, so no test binary outlives its run.
func command(ctx context.Context, timeout time.Duration, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second

	err := cmd.Run()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("%s timed out after %s", filepath.Base(name), timeout)
	case err != nil:
		return "", fmt.Errorf("%s: %w: %s\n%s", filepath.Base(name), err, stderr.String(), stdout.String())
	}
	return stdout.String(), nil
}

// packageDir turns -pkg into an argument the go command reads as a directory,
// refusing patterns and import paths.
func packageDir(pkg string) (string, error) {
	if info, err := os.Stat(pkg); err != nil || !info.IsDir() {
		return "", fmt.Errorf("-pkg %s is not a directory", pkg)
	}
	return filepath.Abs(pkg)
}

var topLevelTest = regexp.MustCompile(`^(Test|Fuzz|Example)[\p{L}\p{N}_]*$`)

// testNames picks the tests, fuzz targets and examples out of -list output,
// leaving benchmarks and the go command's own lines behind.
func testNames(listing string) []string {
	var names []string
	for line := range strings.Lines(listing) {
		if line = strings.TrimSpace(line); topLevelTest.MatchString(line) {
			names = append(names, line)
		}
	}
	slices.Sort(names)
	// Internal and external test packages may share a name, which -run and
	// -skip cannot tell apart.
	return slices.Compact(names)
}

// exactly is the anchored expression matching these test names and no others.
func exactly(names ...string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

// blocks holds the coverage blocks a run executed, each written
// file:startLine.startCol,endLine.endCol.
type blocks map[string]bool

// covered reads a coverage profile. A missing or malformed one is an error.
func covered(profile string) (blocks, error) {
	data, err := os.ReadFile(profile)
	if err != nil {
		return nil, fmt.Errorf("the run gave no coverage profile: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if !strings.HasPrefix(lines[0], "mode: ") {
		return nil, errors.New("the run gave no coverage profile")
	}
	got := blocks{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line) // block, statements, count
		if len(fields) != 3 {
			return nil, fmt.Errorf("malformed coverage line %q", line)
		}
		count, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("malformed coverage line %q", line)
		}
		if count > 0 {
			got[fields[0]] = true
		}
	}
	return got, nil
}
