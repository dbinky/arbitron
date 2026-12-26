// Command arbgen writes the bundled ARB-* sample workflows and samples/_lib/arb
// from the orchestrator export and scripts/arb/lib.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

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

	targets := append([]string(nil), table.Workflows...)
	targets = append(targets, filepath.Join("_lib", "arb"))
	for _, target := range targets {
		if err := os.RemoveAll(filepath.Join(opts.samplesDir, target)); err != nil {
			return fmt.Errorf("removing %s: %w", target, err)
		}
	}

	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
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
