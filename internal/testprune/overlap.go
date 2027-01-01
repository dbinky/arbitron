package testprune

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// parallelTests caps the tests overlap runs at once.
const parallelTests = 3

type overlapResult struct {
	Tests         []string   `json:"tests"`
	GreedyKeep    []string   `json:"greedy_keep"`
	Unique        []string   `json:"unique"`
	SameFootprint [][]string `json:"same_footprint"`
	FailedAlone   []string   `json:"failed_alone"`
	Skipped       []string   `json:"skipped"`
}

// overlap runs every top-level test alone and compares what each one covers.
func overlap(ctx context.Context, pkg string, testTimeout, runTimeout time.Duration) (*overlapResult, error) {
	dir, err := packageDir(pkg)
	if err != nil {
		return nil, err
	}
	if err := safeGOFLAGS(ctx, runTimeout); err != nil {
		return nil, err
	}
	// Resolved once, so building the tool never counts against a test.
	test2json, err := command(ctx, runTimeout, "", "go", "tool", "-n", "test2json")
	if err != nil {
		return nil, err
	}
	test2json = strings.TrimSpace(test2json)
	tmp, err := os.MkdirTemp("", "testprune-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	binary := filepath.Join(tmp, "pkg.test")
	if _, err := command(ctx, runTimeout, "", "go", "test", "-c", "-cover", "-o", binary, dir); err != nil {
		return nil, err
	}
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("%s has no tests", pkg)
	}
	// The binary runs in the package directory, as under go test.
	listing, err := command(ctx, runTimeout, dir, binary, "-test.list=.")
	if err != nil {
		return nil, err
	}
	names := testNames(listing)

	footprints := make([]blocks, len(names))
	failures := make([]error, len(names))
	skips := make([]bool, len(names))
	slots := make(chan struct{}, parallelTests)
	var wg sync.WaitGroup
	for i, name := range names {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			profile := filepath.Join(tmp, fmt.Sprintf("%d.out", i))
			output, err := command(ctx, testTimeout, dir, test2json, binary,
				"-test.v=test2json", "-test.run="+exactly(name), "-test.count=1", "-test.paniconexit0",
				"-test.timeout="+testTimeout.String(), "-test.coverprofile="+profile)
			passed, skipped := outcomes(output)
			_, skips[i] = skipped[name]
			if err == nil && !skips[i] && !passed[name] {
				err = fmt.Errorf("%s did not run", name)
			}
			if failures[i] = err; err == nil {
				footprints[i], failures[i] = covered(profile)
			}
		})
	}
	wg.Wait()
	// An interrupted run would report every unfinished test as failed.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	footprint := map[string]blocks{}
	var compared []string
	result := &overlapResult{Tests: []string{}, FailedAlone: []string{}, Skipped: []string{}}
	for i, name := range names {
		if failures[i] != nil {
			result.FailedAlone = append(result.FailedAlone, name)
			continue
		}
		result.Tests = append(result.Tests, name)
		if skips[i] {
			result.Skipped = append(result.Skipped, name)
			continue
		}
		compared = append(compared, name)
		footprint[name] = footprints[i]
	}
	result.GreedyKeep = greedyKeep(compared, footprint)
	result.Unique = unique(compared, footprint)
	result.SameFootprint = sameFootprint(compared, footprint)
	return result, nil
}

// greedyKeep picks, until every block is covered, the test adding the most
// uncovered blocks; the first name wins a tie.
func greedyKeep(names []string, footprints map[string]blocks) []string {
	keep, have := []string{}, blocks{}
	for {
		best, gain := "", 0
		for _, name := range names {
			added := 0
			for block := range footprints[name] {
				if !have[block] {
					added++
				}
			}
			if added > gain {
				best, gain = name, added
			}
		}
		if best == "" {
			slices.Sort(keep)
			return keep
		}
		keep = append(keep, best)
		maps.Copy(have, footprints[best])
	}
}

// unique lists the tests that cover a block no other test covers.
func unique(names []string, footprints map[string]blocks) []string {
	covering := map[string]int{}
	for _, name := range names {
		for block := range footprints[name] {
			covering[block]++
		}
	}
	out := []string{}
	for _, name := range names {
		for block := range footprints[name] {
			if covering[block] == 1 {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// sameFootprint groups the tests whose coverage is identical.
func sameFootprint(names []string, footprints map[string]blocks) [][]string {
	groups := map[string][]string{}
	var order []string
	for _, name := range names {
		key := strings.Join(slices.Sorted(maps.Keys(footprints[name])), "\n")
		if len(groups[key]) == 0 {
			order = append(order, key)
		}
		groups[key] = append(groups[key], name)
	}
	out := [][]string{}
	for _, key := range order {
		if len(groups[key]) > 1 {
			out = append(out, groups[key])
		}
	}
	return out
}
