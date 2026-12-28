// Command arbgen writes the bundled ARB-* sample workflows and samples/_lib/arb
// from the orchestrator export and scripts/arb/lib.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arbitron/arbitron/internal/arbgen"
)

type options struct {
	samplesDir string
	exportDir  string
	libDir     string
	tablePath  string
}

func run(opts options) error {
	table, err := arbgen.LoadTable(opts.tablePath)
	if err != nil {
		return err
	}
	files, err := arbgen.Generate(opts.exportDir, opts.libDir, table)
	if err != nil {
		return err
	}

	rootReal, err := resolveRealPath(opts.samplesDir)
	if err != nil {
		return fmt.Errorf("resolving samples directory %s: %w", opts.samplesDir, err)
	}

	targets := append([]string(nil), table.Workflows...)
	targets = append(targets, filepath.Join("_lib", "arb"))
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	// Validate every destination before removing or writing anything, so an
	// escaping symlink leaves all existing files untouched.
	targetPaths := make([]string, 0, len(targets))
	for _, target := range targets {
		targetPath := filepath.Join(opts.samplesDir, target)
		resolved, err := containedDest(rootReal, targetPath)
		if err != nil {
			return fmt.Errorf("destination %s: %w", target, err)
		}
		if resolved != filepath.Join(rootReal, target) {
			return fmt.Errorf("destination %s: path traverses a symlink outside its generated subtree", target)
		}
		targetPaths = append(targetPaths, targetPath)
	}
	for _, rel := range rels {
		dest := filepath.Join(opts.samplesDir, filepath.FromSlash(rel))
		resolved, err := containedDest(rootReal, dest)
		if err != nil {
			return fmt.Errorf("destination %s: %w", rel, err)
		}
		if resolved != filepath.Join(rootReal, filepath.FromSlash(rel)) {
			return fmt.Errorf("destination %s: path traverses a symlink outside its generated subtree", rel)
		}
	}

	for i, target := range targets {
		if err := os.RemoveAll(targetPaths[i]); err != nil {
			return fmt.Errorf("removing %s: %w", target, err)
		}
	}

	for _, rel := range rels {
		dest := filepath.Join(opts.samplesDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", filepath.Dir(dest), err)
		}
		if err := os.WriteFile(dest, files[rel], 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
	}
	return nil
}

// resolveRealPath returns p with its longest existing prefix resolved through
// symlinks and the not-yet-existing remainder appended lexically.
func resolveRealPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := abs
	var suffix []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("no existing ancestor for %s", p)
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// containedDest resolves dest and fails if it escapes rootReal.
func containedDest(rootReal, dest string) (string, error) {
	resolved, err := resolveRealPath(dest)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(rootReal, resolved)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%s escapes %s", dest, rootReal)
	}
	return resolved, nil
}

func main() {
	var opts options
	flag.StringVar(&opts.samplesDir, "samples", "samples", "samples directory to write")
	flag.StringVar(&opts.exportDir, "export", "docs/state/orchestrator/arbitron-export", "live workflow export directory")
	flag.StringVar(&opts.libDir, "lib", "scripts/arb/lib", "live @lib/arb source directory")
	flag.StringVar(&opts.tablePath, "table", "internal/arbgen/table.json", "alias-to-role table")
	flag.Parse()
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "arbgen:", err)
		os.Exit(1)
	}
}
