package main

import (
	"bytes"
	"encoding/json"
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

func writeTextFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeMinimalFixture(t *testing.T, temp string) (exportDir, libDir, tablePath string) {
	t.Helper()
	exportDir = filepath.Join(temp, "export")
	libDir = filepath.Join(temp, "lib")
	tablePath = filepath.Join(temp, "table.json")
	writeTextFile(t, filepath.Join(exportDir, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "init", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh"}}
  ],
  "edges": []
}`)
	writeTextFile(t, filepath.Join(libDir, "a.sh"), "a\n")
	tbl := arbgen.Table{
		Workflows:    []string{"WF"},
		Roles:        map[string]string{},
		RoleFamilies: map[string]arbgen.RoleFamily{},
		Literals:     map[string][]arbgen.LiteralEntry{"WF": nil},
		Routes:       map[string][]arbgen.RouteEntry{"WF": nil},
		Descriptions: map[string]arbgen.DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]arbgen.LabelEntry{"WF": nil},
	}
	raw, err := json.MarshalIndent(tbl, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTextFile(t, tablePath, string(raw)+"\n")
	return exportDir, libDir, tablePath
}

func TestRunRejectsBrokenSamplesSymlinkAndRegularFile(t *testing.T) {
	t.Run("broken samples symlink", func(t *testing.T) {
		temp := t.TempDir()
		exportDir, libDir, tablePath := writeMinimalFixture(t, temp)
		samples := filepath.Join(temp, "samples")
		missing := filepath.Join(temp, "missing-samples")
		if err := os.Symlink(missing, samples); err != nil {
			t.Fatal(err)
		}
		if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err == nil {
			t.Fatal("run succeeded with a broken samples symlink, want an error")
		}
		if info, err := os.Lstat(samples); err != nil {
			t.Errorf("broken samples symlink was removed: %v", err)
		} else if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("samples is no longer a symlink: mode %v", info.Mode())
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Errorf("run created the broken symlink target (stat err=%v)", err)
		}
	})

	t.Run("samples path is a regular file", func(t *testing.T) {
		temp := t.TempDir()
		exportDir, libDir, tablePath := writeMinimalFixture(t, temp)
		samples := filepath.Join(temp, "samples")
		writeTextFile(t, samples, "not a directory\n")
		if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err == nil {
			t.Fatal("run succeeded with a regular file as samplesDir, want an error")
		}
		got, err := os.ReadFile(samples)
		if err != nil {
			t.Fatalf("samples file was removed or changed: %v", err)
		}
		if string(got) != "not a directory\n" {
			t.Errorf("samples file = %q, want untouched", got)
		}
	})
}

func TestRunRejectsGeneratedFileSymlink(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, temp, samples string) (linkTarget, wantTarget string)
	}{
		{
			name: "generated file symlink escapes samples",
			setup: func(t *testing.T, temp, samples string) (string, string) {
				outside := filepath.Join(temp, "outside-workflow.json")
				writeTextFile(t, outside, "outside\n")
				link := filepath.Join(samples, "WF", "workflow.json")
				if err := os.Symlink(outside, link); err != nil {
					t.Fatal(err)
				}
				return outside, "outside\n"
			},
		},
		{
			name: "generated file symlink points into another sample",
			setup: func(t *testing.T, temp, samples string) (string, string) {
				other := filepath.Join(samples, "other", "keep.txt")
				writeTextFile(t, other, "keep\n")
				link := filepath.Join(samples, "WF", "workflow.json")
				if err := os.Symlink(other, link); err != nil {
					t.Fatal(err)
				}
				return other, "keep\n"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			exportDir, libDir, tablePath := writeMinimalFixture(t, temp)
			samples := filepath.Join(temp, "samples")
			writeTextFile(t, filepath.Join(samples, "WF", "keep.txt"), "keep\n")
			link := filepath.Join(samples, "WF", "workflow.json")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			target, wantTarget := tc.setup(t, temp, samples)
			if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err == nil {
				t.Fatal("run succeeded with an escaping generated-file symlink, want an error")
			}
			gotTarget, err := os.ReadFile(target)
			if err != nil {
				t.Errorf("symlink target was removed or changed: %v", err)
			} else if string(gotTarget) != wantTarget {
				t.Errorf("symlink target = %q, want %q", gotTarget, wantTarget)
			}
			if info, err := os.Lstat(link); err != nil {
				t.Errorf("generated-file symlink was removed: %v", err)
			} else if info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("workflow.json is no longer the original symlink: mode %v", info.Mode())
			}
			gotKeep, err := os.ReadFile(filepath.Join(samples, "WF", "keep.txt"))
			if err != nil {
				t.Errorf("existing workflow file was removed: %v", err)
			} else if string(gotKeep) != "keep\n" {
				t.Errorf("existing workflow file = %q, want untouched", gotKeep)
			}
			if _, err := os.Stat(filepath.Join(samples, "WF", "PROFILES.md")); !os.IsNotExist(err) {
				t.Errorf("run wrote PROFILES.md despite rejecting destination (stat err=%v)", err)
			}
		})
	}
}

func TestRunFailureLeavesSamplesUntouched(t *testing.T) {
	root := repoRoot(t)
	cases := []struct {
		name string
		opts func(t *testing.T, samples string) options
	}{
		{
			"missing table",
			func(t *testing.T, samples string) options {
				return options{
					samplesDir: samples,
					exportDir:  filepath.Join(root, "docs", "state", "orchestrator", "arbitron-export"),
					libDir:     filepath.Join(root, "scripts", "arb", "lib"),
					tablePath:  filepath.Join(t.TempDir(), "missing.json"),
				}
			},
		},
		{
			"missing export",
			func(t *testing.T, samples string) options {
				return options{
					samplesDir: samples,
					exportDir:  filepath.Join(t.TempDir(), "missing-export"),
					libDir:     filepath.Join(root, "scripts", "arb", "lib"),
					tablePath:  filepath.Join(root, "internal", "arbgen", "table.json"),
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			samples := filepath.Join(t.TempDir(), "samples")
			sentinels := map[string]string{
				filepath.Join(samples, "ARB-fix", "workflow.json"): "{}\n",
				filepath.Join(samples, "_lib", "arb", "keep.txt"):  "keep\n",
				filepath.Join(samples, "other", "keep.txt"):        "other\n",
			}
			for path, body := range sentinels {
				writeTextFile(t, path, body)
			}
			if err := run(tc.opts(t, samples)); err == nil {
				t.Fatal("run succeeded, want an error")
			}
			for path, want := range sentinels {
				got, err := os.ReadFile(path)
				if err != nil {
					t.Errorf("%s was removed or changed on failed run: %v", path, err)
					continue
				}
				if string(got) != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
		})
	}
}

func TestRunMinimalFixtureCleansNestedStaleFilesAndCreatesMissingDir(t *testing.T) {
	temp := t.TempDir()
	exportDir := filepath.Join(temp, "export")
	libDir := filepath.Join(temp, "lib")
	tablePath := filepath.Join(temp, "table.json")
	writeTextFile(t, filepath.Join(exportDir, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "init", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh"}}
  ],
  "edges": []
}`)
	writeTextFile(t, filepath.Join(libDir, "a.sh"), "a\n")
	tbl := arbgen.Table{
		Workflows:    []string{"WF"},
		Roles:        map[string]string{},
		RoleFamilies: map[string]arbgen.RoleFamily{},
		Literals:     map[string][]arbgen.LiteralEntry{"WF": nil},
		Routes:       map[string][]arbgen.RouteEntry{"WF": nil},
		Descriptions: map[string]arbgen.DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
		Labels:       map[string][]arbgen.LabelEntry{"WF": nil},
	}
	raw, err := json.MarshalIndent(tbl, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTextFile(t, tablePath, string(raw)+"\n")

	expected, err := arbgen.Generate(exportDir, libDir, tbl)
	if err != nil {
		t.Fatal(err)
	}

	samples := filepath.Join(temp, "samples")
	staleWorkflow := filepath.Join(samples, "WF", "nested", "stale.txt")
	staleLib := filepath.Join(samples, "_lib", "arb", "nested", "stale.txt")
	other := filepath.Join(samples, "other", "keep.txt")
	writeTextFile(t, staleWorkflow, "stale\n")
	writeTextFile(t, staleLib, "stale\n")
	writeTextFile(t, other, "other\n")

	if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err != nil {
		t.Fatalf("run: %v", err)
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
	for _, stale := range []string{staleWorkflow, staleLib} {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Errorf("nested stale file %s was not removed (err=%v)", stale, err)
		}
	}
	gotOther, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotOther) != "other\n" {
		t.Errorf("other sample file = %q, want untouched", gotOther)
	}

	fresh := filepath.Join(temp, "fresh", "samples")
	if err := run(options{samplesDir: fresh, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err != nil {
		t.Fatalf("run into missing samples directory: %v", err)
	}
	for rel, want := range expected {
		got, err := os.ReadFile(filepath.Join(fresh, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("fresh generated file %s missing: %v", rel, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("fresh generated file %s differs from Generate output", rel)
		}
	}
}

func TestRunRejectsEscapingDestinationSymlink(t *testing.T) {
	writeMinimalRunFixture := func(t *testing.T, temp string) (exportDir, libDir, tablePath string) {
		t.Helper()
		exportDir = filepath.Join(temp, "export")
		libDir = filepath.Join(temp, "lib")
		tablePath = filepath.Join(temp, "table.json")
		writeTextFile(t, filepath.Join(exportDir, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "init", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh"}}
  ],
  "edges": []
}`)
		writeTextFile(t, filepath.Join(libDir, "a.sh"), "a\n")
		tbl := arbgen.Table{
			Workflows:    []string{"WF"},
			Roles:        map[string]string{},
			RoleFamilies: map[string]arbgen.RoleFamily{},
			Literals:     map[string][]arbgen.LiteralEntry{"WF": nil},
			Routes:       map[string][]arbgen.RouteEntry{"WF": nil},
			Descriptions: map[string]arbgen.DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
			Labels:       map[string][]arbgen.LabelEntry{"WF": nil},
		}
		raw, err := json.MarshalIndent(tbl, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeTextFile(t, tablePath, string(raw)+"\n")
		return exportDir, libDir, tablePath
	}

	cases := []struct {
		name  string
		setup func(t *testing.T, temp, samples string) (outsideKeep string, sentinelWorkflow string)
	}{
		{
			"lib parent symlink escapes",
			func(t *testing.T, temp, samples string) (string, string) {
				outsideLib := filepath.Join(temp, "outside-lib")
				outsideKeep := filepath.Join(outsideLib, "arb", "keep.txt")
				writeTextFile(t, outsideKeep, "outside\n")
				if err := os.Symlink(outsideLib, filepath.Join(samples, "_lib")); err != nil {
					t.Fatal(err)
				}
				return outsideKeep, filepath.Join(samples, "WF", "workflow.json")
			},
		},
		{
			"lib arb target symlink escapes",
			func(t *testing.T, temp, samples string) (string, string) {
				outsideArb := filepath.Join(temp, "outside-arb")
				outsideKeep := filepath.Join(outsideArb, "keep.txt")
				writeTextFile(t, outsideKeep, "outside\n")
				if err := os.MkdirAll(filepath.Join(samples, "_lib"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outsideArb, filepath.Join(samples, "_lib", "arb")); err != nil {
					t.Fatal(err)
				}
				return outsideKeep, filepath.Join(samples, "WF", "workflow.json")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			exportDir, libDir, tablePath := writeMinimalRunFixture(t, temp)
			samples := filepath.Join(temp, "samples")
			sentinelWorkflow := filepath.Join(samples, "WF", "workflow.json")
			writeTextFile(t, sentinelWorkflow, "keep workflow\n")
			outsideKeep, _ := tc.setup(t, temp, samples)
			if _, err := os.Stat(sentinelWorkflow); err != nil {
				t.Fatal(err)
			}
			if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err == nil {
				t.Fatal("run succeeded with an escaping destination symlink, want an error")
			}
			for path, want := range map[string]string{
				outsideKeep:      "outside\n",
				sentinelWorkflow: "keep workflow\n",
			} {
				got, err := os.ReadFile(path)
				if err != nil {
					t.Errorf("%s was removed or changed on rejected run: %v", path, err)
					continue
				}
				if string(got) != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
		})
	}
}

func TestRunRejectsDestinationSymlinkIntoUnrelatedSample(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, samples string)
	}{
		{
			"_lib points to another sample",
			func(t *testing.T, samples string) {
				if err := os.Symlink(filepath.Join(samples, "ralph-loop"), filepath.Join(samples, "_lib")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			"_lib/arb points to another sample",
			func(t *testing.T, samples string) {
				if err := os.MkdirAll(filepath.Join(samples, "_lib"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(samples, "ralph-loop", "arb"), filepath.Join(samples, "_lib", "arb")); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			exportDir := filepath.Join(temp, "export")
			libDir := filepath.Join(temp, "lib")
			tablePath := filepath.Join(temp, "table.json")
			writeTextFile(t, filepath.Join(exportDir, "WF", "workflow.json"), `{
  "name": "WF",
  "description": "live description",
  "nodes": [
    {"id": "init", "type": "script", "config": {"scriptFile": "@lib/arb/a.sh"}}
  ],
  "edges": []
}`)
			writeTextFile(t, filepath.Join(libDir, "a.sh"), "a\n")
			tbl := arbgen.Table{
				Workflows:    []string{"WF"},
				Roles:        map[string]string{},
				RoleFamilies: map[string]arbgen.RoleFamily{},
				Literals:     map[string][]arbgen.LiteralEntry{"WF": nil},
				Routes:       map[string][]arbgen.RouteEntry{"WF": nil},
				Descriptions: map[string]arbgen.DescriptionEntry{"WF": {Live: "live description", Bundled: "bundled description"}},
				Labels:       map[string][]arbgen.LabelEntry{"WF": nil},
			}
			raw, err := json.MarshalIndent(tbl, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			writeTextFile(t, tablePath, string(raw)+"\n")

			samples := filepath.Join(temp, "samples")
			unrelated := filepath.Join(samples, "ralph-loop", "arb", "keep.txt")
			writeTextFile(t, unrelated, "keep\n")
			writeTextFile(t, filepath.Join(samples, "WF", "workflow.json"), "keep workflow\n")
			tc.setup(t, samples)

			if err := run(options{samplesDir: samples, exportDir: exportDir, libDir: libDir, tablePath: tablePath}); err == nil {
				t.Fatal("run succeeded with a destination symlink into another sample, want an error")
			}
			got, err := os.ReadFile(unrelated)
			if err != nil {
				t.Fatalf("unrelated sample file was removed or changed: %v", err)
			}
			if string(got) != "keep\n" {
				t.Errorf("unrelated sample file = %q, want untouched", got)
			}
			if _, err := os.Stat(filepath.Join(samples, "ralph-loop", "arb", "a.sh")); !os.IsNotExist(err) {
				t.Errorf("generator wrote into unrelated sample (stat err=%v)", err)
			}
		})
	}
}
