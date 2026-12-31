package testprune

import (
	"bytes"
	"context"
	"encoding/json"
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
	return commandEnv(ctx, timeout, dir, nil, name, args...)
}

// commandEnv is command with an environment; nil means the caller's.
func commandEnv(ctx context.Context, timeout time.Duration, dir string, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second

	err := cmd.Run()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("%s timed out after %s", filepath.Base(name), timeout)
	case err != nil:
		return "", fmt.Errorf("%s: %w: %s\n%s", filepath.Base(name), err, stderr.String(), readable(stdout.String()))
	}
	return stdout.String(), nil
}

// event is one line of test2json output.
type event struct{ Action, Test, Output string }

// events decodes test2json output, keeping any other line as plain output.
func events(stream string) []event {
	var out []event
	for line := range strings.Lines(stream) {
		var e event
		if json.Unmarshal([]byte(line), &e) != nil || e.Action == "" {
			e = event{Action: "output", Output: line}
		}
		out = append(out, e)
	}
	return out
}

// readable is the text a run printed, whether or not it was sent as events.
func readable(stream string) string {
	var out strings.Builder
	for _, e := range events(stream) {
		out.WriteString(e.Output)
	}
	return out.String()
}

// outcomes returns the tests that passed, and those that skipped themselves or a
// subtest, mapped to what skipped. A skip passes while covering nothing that it
// would cover elsewhere, so it is evidence of nothing.
func outcomes(stream string) (passed map[string]bool, skipped map[string]string) {
	passed, skipped = map[string]bool{}, map[string]string{}
	for _, e := range events(stream) {
		top, _, _ := strings.Cut(e.Test, "/")
		switch {
		case e.Action == "skip" && e.Test != "":
			skipped[top] = e.Test
		case e.Action == "pass":
			passed[e.Test] = true
		}
	}
	return passed, skipped
}

// started returns the top-level tests that ran.
func started(stream string) map[string]bool {
	ran := map[string]bool{}
	for _, e := range events(stream) {
		if e.Action == "run" && !strings.Contains(e.Test, "/") {
			ran[e.Test] = true
		}
	}
	return ran
}

// safeGOFLAGS refuses a GOFLAGS, from the environment or `go env -w`, that could
// change which tests run or whether they run. The list is the one in
// scripts/ops/go-test-rerun.sh.
func safeGOFLAGS(ctx context.Context, timeout time.Duration) error {
	flags, err := command(ctx, timeout, "", "go", "env", "GOFLAGS")
	if err != nil {
		return err
	}
	for _, f := range strings.Fields(flags) {
		if f != "-trimpath" && !strings.HasPrefix(f, "-mod=") &&
			!strings.HasPrefix(f, "-buildvcs=") && !strings.HasPrefix(f, "-tags=") {
			return fmt.Errorf("GOFLAGS has %s (allowed: -mod= -buildvcs= -trimpath -tags=)", f)
		}
	}
	return nil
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
