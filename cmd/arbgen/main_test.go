package main

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/internal/arbgen"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		copyFile(t, path, target)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func mutateSamplesCopy(t *testing.T, samples string) []byte {
	t.Helper()
	if err := os.Remove(filepath.Join(samples, "ARB-fix", "workflow.json")); err != nil {
		t.Fatal(err)
	}
	gatesPath := filepath.Join(samples, "_lib", "arb", "gates.sh")
	gates, err := os.ReadFile(gatesPath)
	if err != nil {
		t.Fatal(err)
	}
	firstLine := strings.SplitN(string(gates), "\n", 2)[0] + "\n"
	if err := os.WriteFile(gatesPath, []byte(firstLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(samples, "ARB-fix", "stale.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(samples, "_lib", "arb", "stale.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(samples, "ralph-loop", "PROFILES.md")
	other, err := os.ReadFile(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	other = append(other, []byte("\nchanged by test\n")...)
	if err := os.WriteFile(otherPath, other, 0o644); err != nil {
		t.Fatal(err)
	}
	return other
}

func assertGeneratedAndCleaned(t *testing.T, samples, exportDir, libDir, tablePath string) {
	t.Helper()
	table, err := arbgen.LoadTable(tablePath)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := arbgen.Generate(exportDir, libDir, table)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range expected {
		got, err := os.ReadFile(filepath.Join(samples, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("generated file %s missing: %v", rel, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("generated file %s differs from Generate output", rel)
		}
	}
	for _, stale := range []string{
		filepath.Join(samples, "ARB-fix", "stale.txt"),
		filepath.Join(samples, "_lib", "arb", "stale.txt"),
	} {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Errorf("stale file %s was not removed (err=%v)", stale, err)
		}
	}
}

func TestRunWritesGeneratedAndRemovesStale(t *testing.T) {
	root := repoRoot(t)
	temp := t.TempDir()
	samples := filepath.Join(temp, "samples")
	copyTree(t, filepath.Join(root, "samples"), samples)
	changed := mutateSamplesCopy(t, samples)

	exportDir := filepath.Join(root, "docs", "state", "orchestrator", "arbitron-export")
	libDir := filepath.Join(root, "scripts", "arb", "lib")
	tablePath := filepath.Join(root, "internal", "arbgen", "table.json")
	if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err != nil {
		t.Fatalf("run: %v", err)
	}
	assertGeneratedAndCleaned(t, samples, exportDir, libDir, tablePath)

	other, err := os.ReadFile(filepath.Join(samples, "ralph-loop", "PROFILES.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(other, changed) {
		t.Error("another sample's changed file was modified by the generator")
	}
}

func TestMakeArbSamples(t *testing.T) {
	root := repoRoot(t)
	temp := t.TempDir()
	for _, rel := range []string{"Makefile", "go.mod", "go.sum"} {
		copyFile(t, filepath.Join(root, rel), filepath.Join(temp, rel))
	}
	for _, rel := range []string{
		filepath.Join("cmd", "arbgen"),
		filepath.Join("internal", "arbgen"),
		filepath.Join("docs", "state", "orchestrator", "arbitron-export"),
		filepath.Join("scripts", "arb", "lib"),
		"samples",
	} {
		copyTree(t, filepath.Join(root, rel), filepath.Join(temp, rel))
	}
	samples := filepath.Join(temp, "samples")
	changed := mutateSamplesCopy(t, samples)

	cmd := exec.Command("make", "arb-samples")
	cmd.Dir = temp
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make arb-samples: %v\n%s", err, out)
	}
	exportDir := filepath.Join(temp, "docs", "state", "orchestrator", "arbitron-export")
	libDir := filepath.Join(temp, "scripts", "arb", "lib")
	tablePath := filepath.Join(temp, "internal", "arbgen", "table.json")
	assertGeneratedAndCleaned(t, samples, exportDir, libDir, tablePath)
	other, err := os.ReadFile(filepath.Join(samples, "ralph-loop", "PROFILES.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(other, changed) {
		t.Error("another sample's changed file was modified by make arb-samples")
	}
}
