package testprune

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type checkResult struct {
	Removed    []string `json:"removed"`
	LostBlocks []string `json:"lost_blocks"`
}

// check compares the package's coverage with and without the batch, which is
// judged as a whole: two tests may each be redundant only while the other stays.
// Each run has a clone of its own, so nothing a removed test leaves behind can
// help the tests that stay.
func check(ctx context.Context, pkg, removeFile string, runTimeout time.Duration) (*checkResult, error) {
	dir, err := packageDir(pkg)
	if err != nil {
		return nil, err
	}
	batch, err := readBatch(removeFile)
	if err != nil {
		return nil, err
	}
	if err := safeGOFLAGS(ctx, runTimeout); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "testprune-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	clones, err := newSandbox(ctx, dir, tmp, runTimeout)
	if err != nil {
		return nil, err
	}
	profile := filepath.Join(tmp, "cover.out")
	run := func(extra ...string) (blocks, string, error) {
		args := append([]string{"test", "-json", "-count=1", "-timeout=" + runTimeout.String(), "-coverprofile=" + profile}, extra...)
		output, err := clones.run(ctx, "go", append(args, ".")...)
		if err != nil {
			return nil, "", err
		}
		got, err := covered(profile)
		return got, output, errors.Join(err, os.Remove(profile))
	}

	full, output, err := run()
	if err != nil {
		return nil, fmt.Errorf("the package run before removal: %w", err)
	}
	result := &checkResult{Removed: batch, LostBlocks: []string{}}
	if len(batch) == 0 {
		return result, nil
	}
	if err := allPassed(batch, output); err != nil {
		return nil, err
	}
	ran := started(output)
	// Package initialisation alone covers blocks, so coverage cannot judge this.
	if len(ran) == len(batch) {
		return nil, fmt.Errorf("the batch removes every test in %s", pkg)
	}
	if len(full) == 0 {
		return nil, errors.New("the package run covered no blocks, so coverage cannot show a removal is safe")
	}
	reduced, output, err := run("-skip=" + exactly(batch...))
	if err != nil {
		return nil, fmt.Errorf("the package run without the batch: %w", err)
	}
	if err := onlyWithout(batch, ran, started(output)); err != nil {
		return nil, err
	}
	for block := range full {
		if !reduced[block] {
			result.LostBlocks = append(result.LostBlocks, block)
		}
	}
	slices.Sort(result.LostBlocks)
	return result, nil
}

// allPassed requires every test of the batch to have run to the end, subtests
// included.
func allPassed(batch []string, output string) error {
	passed, skipped := outcomes(output)
	for _, name := range batch {
		if what, ok := skipped[name]; ok {
			return fmt.Errorf("%s skipped, so its coverage here proves nothing", what)
		}
		if !passed[name] {
			return fmt.Errorf("%s did not pass in the package run, so its coverage is unknown", name)
		}
	}
	return nil
}

// onlyWithout requires the second run to have run the tests of the first, less
// the batch. A TestMain can change what -skip leaves out.
func onlyWithout(batch []string, before, after map[string]bool) error {
	for _, name := range batch {
		if after[name] {
			return fmt.Errorf("%s still ran without the batch", name)
		}
		delete(before, name)
	}
	var differ []string
	for name := range before {
		if !after[name] {
			differ = append(differ, name)
		}
	}
	for name := range after {
		if !before[name] {
			differ = append(differ, name)
		}
	}
	if len(differ) > 0 {
		slices.Sort(differ)
		return fmt.Errorf("kept tests ran in only one of the two runs: %s", strings.Join(differ, ", "))
	}
	return nil
}

// readBatch reads one test name per line, ignoring blank lines.
func readBatch(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	names, seen := []string{}, map[string]bool{}
	for line := range strings.Lines(string(data)) {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if seen[name] {
			return nil, fmt.Errorf("%s is listed twice in %s", name, path)
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, nil
}
