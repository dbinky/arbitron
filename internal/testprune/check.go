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
	listing, err := command(ctx, runTimeout, "", "go", "test", "-list=.", dir)
	if err != nil {
		return nil, err
	}
	known := testNames(listing)
	for _, name := range batch {
		if !slices.Contains(known, name) {
			return nil, fmt.Errorf("%s is not a test in %s", name, pkg)
		}
	}

	// Package initialisation alone covers blocks, so coverage cannot judge this.
	if len(batch) > 0 && len(batch) == len(known) {
		return nil, fmt.Errorf("the batch removes every test in %s", pkg)
	}

	tmp, err := os.MkdirTemp("", "testprune-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	run := func(profile string, extra ...string) (blocks, string, error) {
		profile = filepath.Join(tmp, profile)
		args := append([]string{"test", "-count=1", "-timeout=" + runTimeout.String(), "-coverprofile=" + profile}, extra...)
		output, err := command(ctx, runTimeout, "", "go", append(args, dir)...)
		if err != nil {
			return nil, "", err
		}
		got, err := covered(profile)
		return got, output, err
	}

	full, output, err := run("full.out", "-json")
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
	if len(full) == 0 {
		return nil, errors.New("the package run covered no blocks, so coverage cannot show a removal is safe")
	}
	reduced, _, err := run("reduced.out", "-skip="+exactly(batch...))
	if err != nil {
		return nil, fmt.Errorf("the package run without the batch: %w", err)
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
