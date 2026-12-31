package testprune

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixtureSource = `package p

func Sign(n int) string {
	if n > 0 {
		return "positive"
	}
	if n < 0 {
		return "negative"
	}
	return "zero"
}
`

// A and B both cover the positive branch and C covers the negative one. The
// zero branch is covered only by an example and a fuzz seed.
const fixtureTests = `package p

import (
	"fmt"
	"testing"
)

func TestA(t *testing.T) { Sign(1) }
func TestB(t *testing.T) { Sign(2) }
func TestC(t *testing.T) { Sign(-1) }

func ExampleSign() {
	fmt.Println(Sign(0))
	// Output: zero
}
`

const fixtureFuzz = `package p

import "testing"

func FuzzSign(f *testing.F) {
	f.Add(0)
	f.Fuzz(func(t *testing.T, n int) { Sign(n) })
}
`

const (
	positiveBlock = "example.com/fix/p/p.go:4.11,6.3"
	negativeBlock = "example.com/fix/p/p.go:7.11,9.3"
	zeroBlock     = "example.com/fix/p/p.go:10.2,10.15"
)

// module writes a throwaway module holding files and makes it the current
// directory.
func module(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.com/fix\n\ngo 1.25\n"
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	t.Chdir(dir)
	// Keeps the developer's flags out, and lets the build cache reuse a fixture
	// from one temporary directory to the next.
	t.Setenv("GOFLAGS", "-trimpath")
}

func run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func batch(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "batch")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

// assertError checks the exit 2 contract: one line on stderr, no output.
func assertError(t *testing.T, code int, stdout, stderr, want string) {
	t.Helper()
	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, want)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), "stderr is not one line: %q", stderr)
}

type checkReport struct {
	Removed    []string `json:"removed"`
	LostBlocks []string `json:"lost_blocks"`
}

func TestRun_RefusesABatchThatLosesCoverage(t *testing.T) {
	module(t, map[string]string{"p/p.go": fixtureSource, "p/p_test.go": fixtureTests, "p/fuzz_test.go": fixtureFuzz})

	for _, tc := range []struct {
		name  string
		batch string
		code  int
		want  checkReport
	}{
		{"one of two tests on a branch", "TestA\n", 0, checkReport{[]string{"TestA"}, []string{}}},
		{"both tests on a branch", "TestA\n\nTestB\n", 1, checkReport{[]string{"TestA", "TestB"}, []string{positiveBlock}}},
		{"the only test on a branch", "TestC\n", 1, checkReport{[]string{"TestC"}, []string{negativeBlock}}},
		// -skip must reach examples and fuzz seeds, or removing them looks safe.
		{"the example and the fuzz seed on a branch", "ExampleSign\nFuzzSign\n", 1,
			checkReport{[]string{"ExampleSign", "FuzzSign"}, []string{zeroBlock}}},
		{"an empty batch", "\n", 0, checkReport{[]string{}, []string{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel() // Run only reads the fixture.
			code, stdout, stderr := run("check", "-pkg", "./p", "-remove", batch(t, tc.batch))
			require.Equal(t, tc.code, code, "stderr: %s", stderr)
			var got checkReport
			require.NoError(t, json.Unmarshal([]byte(stdout), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRun_CheckRefusesWhatItCannotJudge(t *testing.T) {
	module(t, map[string]string{
		"p/p.go":      fixtureSource,
		"p/p_test.go": fixtureTests,
		"red/r.go":    "package red\n\nfunc One() int { return 1 }\n",
		"red/r_test.go": `package red

import "testing"

func TestGreen(t *testing.T) { One() }
func TestRed(t *testing.T)   { t.Fatal("boom") }
`,
		// TestNeeds passes only when TestSets ran first.
		"order/o.go": "package order\n\nvar ready bool\n\nfunc Set() { ready = true }\n",
		"order/o_test.go": `package order

import "testing"

func TestSets(t *testing.T) { Set() }
func TestNeeds(t *testing.T) {
	if !ready {
		t.Fatal("not ready")
	}
}
`,
		// A package with tests and no statements of its own.
		"bare/bare_test.go": `package bare

import "testing"

func TestElsewhere(t *testing.T) {}
func TestOther(t *testing.T)     {}
`,
		// Tests that skip here prove nothing about what they cover elsewhere.
		"skips/s.go": "package skips\n\nfunc One() int { return 1 }\n",
		"skips/s_test.go": `package skips

import "testing"

func TestKeeps(t *testing.T) { One() }
func TestSkips(t *testing.T) { t.Skip("no database") }
func TestSub(t *testing.T) {
	One()
	t.Run("db", func(t *testing.T) { t.Skip("no database") })
}
`,
		// TestMain keeps TestFiltered from ever running.
		"filtered/f.go": "package filtered\n\nfunc One() int { return 1 }\n",
		"filtered/f_test.go": `package filtered

import (
	"flag"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	flag.Parse()
	flag.Set("test.run", "TestKeeps")
	os.Exit(m.Run())
}

func TestKeeps(t *testing.T)    { One() }
func TestFiltered(t *testing.T) { One() }
`,
	})

	for _, tc := range []struct {
		name  string
		pkg   string
		batch string
		extra []string
		want  string
	}{
		{"a name that is not a test", "./p", "TestA\nTestNope\n", nil, "TestNope"},
		{"a duplicate name", "./p", "TestA\nTestA\n", nil, "twice"},
		{"tests that fail before removal", "./red", "TestGreen\n", nil, "boom"},
		{"tests that fail after removal", "./order", "TestSets\n", nil, "not ready"},
		{"a run that times out", "./p", "TestA\n", []string{"-run-timeout", "1ns"}, "timed out"},
		{"coverage that proves nothing", "./bare", "TestElsewhere\n", nil, "covered no blocks"},
		{"a package pattern", "./...", "TestA\n", nil, "not a directory"},
		{"a test that skips", "./skips", "TestSkips\n", nil, "TestSkips skipped"},
		{"a skipped subtest", "./skips", "TestSub\n", nil, "TestSub/db skipped"},
		{"a test that never runs", "./filtered", "TestFiltered\n", nil, "TestFiltered did not pass"},
		{"every test in the package", "./p", "TestA\nTestB\nTestC\nExampleSign\n", nil, "every test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"check", "-pkg", tc.pkg, "-remove", batch(t, tc.batch)}, tc.extra...)
			code, stdout, stderr := run(args...)
			assertError(t, code, stdout, stderr, tc.want)
		})
	}
}

func TestRun_Overlap(t *testing.T) {
	module(t, map[string]string{
		"p/p.go":             fixtureSource,
		"p/testdata/one.txt": "1",
		"p/p_test.go": `package p

import (
	"os"
	"testing"
)

func TestB(t *testing.T) { Sign(2) }
func TestA(t *testing.T) {
	if _, err := os.ReadFile("testdata/one.txt"); err != nil {
		t.Fatal(err)
	}
	Sign(1)
}
func TestC(t *testing.T)     { Sign(-1) }
func TestBoth(t *testing.T)  { Sign(1); Sign(-1) }
func TestZero(t *testing.T)  { Sign(0) }
func TestFails(t *testing.T) { Sign(0); t.Fatal("boom") }
func TestSkips(t *testing.T) { Sign(0); t.Skip("no database") }
func TestSubSkips(t *testing.T) {
	Sign(0)
	t.Run("db", func(t *testing.T) { t.Skip("no database") })
}
`,
		// The external test package may reuse a name; both run under it.
		"p/x_test.go": "package p_test\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
	})

	code, stdout, stderr := run("overlap", "-pkg", "./p")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	assert.JSONEq(t, `{
		"tests": ["TestA", "TestB", "TestBoth", "TestC", "TestSkips", "TestSubSkips", "TestZero"],
		"greedy_keep": ["TestBoth", "TestZero"],
		"unique": ["TestZero"],
		"same_footprint": [["TestA", "TestB"]],
		"failed_alone": ["TestFails"],
		"skipped": ["TestSkips", "TestSubSkips"]
	}`, stdout)
}

// The hanging test has a fixture of its own, so no test that must pass runs
// under its short allowance.
func TestRun_OverlapCutsOffAHangingTest(t *testing.T) {
	module(t, map[string]string{
		"p/p.go": fixtureSource,
		"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n" +
			"func TestHangs(t *testing.T) { time.Sleep(time.Hour) }\n",
	})

	code, stdout, stderr := run("overlap", "-pkg", "./p", "-test-timeout", "1s")

	require.Equal(t, 0, code, "stderr: %s", stderr)
	assert.JSONEq(t, `{"tests": [], "greedy_keep": [], "unique": [], "same_footprint": [],
		"failed_alone": ["TestHangs"], "skipped": []}`, stdout)
}

func TestRun_RefusesGOFLAGSThatCouldHideTests(t *testing.T) {
	module(t, map[string]string{"p/p.go": fixtureSource, "p/p_test.go": fixtureTests})
	remove := batch(t, "TestA\n")
	check := []string{"check", "-pkg", "./p", "-remove", remove}

	for _, tc := range []struct {
		name    string
		goflags string
		args    []string
		refused string
	}{
		{"a run filter", "-run=TestC", check, "-run=TestC"},
		{"short mode", "-short", check, "-short"},
		{"short mode in overlap", "-short", []string{"overlap", "-pkg", "./p"}, "-short"},
		{"flags that cannot change which tests run", "-mod=mod -trimpath -buildvcs=false -tags=extra", check, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tc.goflags)
			code, stdout, stderr := run(tc.args...)
			if tc.refused == "" {
				assert.Equal(t, 0, code, "stderr: %s", stderr)
				return
			}
			assertError(t, code, stdout, stderr, "GOFLAGS has "+tc.refused)
		})
	}
}

// report writes a gremlins JSON report holding one file's mutations, given as
// "line column type status" with underscores for the spaces in a status.
func report(t *testing.T, mutations ...string) string {
	t.Helper()
	var entries []string
	for _, m := range mutations {
		f := strings.Fields(m)
		entries = append(entries, `{"line":`+f[0]+`,"column":`+f[1]+`,"type":"`+f[2]+
			`","status":"`+strings.ReplaceAll(f[3], "_", " ")+`"}`)
	}
	return batch(t, `{"go_module":"example.com/fix","files":[{"file_name":"a.go","mutations":[`+
		strings.Join(entries, ",")+`]}]}`)
}

func TestRun_Faults(t *testing.T) {
	const mutant = "a.go:4:7 ARITHMETIC_BASE"
	at := func(status string) []string { return []string{"4 7 ARITHMETIC_BASE " + status} }

	for _, tc := range []struct {
		name             string
		before, after    []string
		code             int
		lost, incomplete []string
	}{
		{"killed then killed", at("KILLED"), at("KILLED"), 0, nil, nil},
		{"killed then lived", at("KILLED"), at("LIVED"), 1, []string{mutant}, nil},
		{"killed then timed out", at("KILLED"), at("TIMED_OUT"), 1, nil, []string{mutant}},
		{"killed then uncovered", at("KILLED"), at("NOT_COVERED"), 1, nil, []string{mutant}},
		{"killed then not viable", at("KILLED"), at("NOT_VIABLE"), 1, nil, []string{mutant}},
		{"killed then skipped", at("KILLED"), at("SKIPPED"), 1, nil, []string{mutant}},
		{"killed then missing", at("KILLED"), nil, 1, nil, []string{mutant}},
		{"another mutator is another mutant", at("KILLED"), []string{"4 7 INVERT_NEGATIVES KILLED"}, 1, nil, []string{mutant}},
		{"lived before", at("LIVED"), nil, 0, nil, nil},
		// A timeout is a catch too, as harden's score.sh counts it.
		{"timed out then timed out", at("TIMED_OUT"), at("TIMED_OUT"), 0, nil, nil},
		{"timed out then killed", at("TIMED_OUT"), at("KILLED"), 0, nil, nil},
		{"timed out then lived", at("TIMED_OUT"), at("LIVED"), 1, []string{mutant}, nil},
		{"timed out then missing", at("TIMED_OUT"), nil, 1, nil, []string{mutant}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run("faults", "-before", report(t, tc.before...), "-after", report(t, tc.after...))
			require.Equal(t, tc.code, code, "stderr: %s", stderr)
			want, err := json.Marshal(map[string][]string{
				"lost":       append([]string{}, tc.lost...),
				"incomplete": append([]string{}, tc.incomplete...),
			})
			require.NoError(t, err)
			assert.JSONEq(t, string(want), stdout)
		})
	}
}

func TestRun_RefusesBadInput(t *testing.T) {
	good := report(t, "4 7 ARITHMETIC_BASE KILLED")
	faults := func(before, after string) []string { return []string{"faults", "-before", before, "-after", after} }

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "usage"},
		{"an unknown command", []string{"prune"}, "usage"},
		{"an unknown flag", []string{"check", "-nope"}, "-nope"},
		{"a missing flag", []string{"check", "-pkg", "."}, "-remove"},
		{"a stray argument", append(faults(good, good), "extra"), "extra"},
		{"an unreadable report", faults(good, "absent.json"), "absent.json"},
		{"a report that is not JSON", faults(good, batch(t, "nope")), "invalid"},
		{"JSON that is not a report", faults(good, batch(t, "{}")), "files"},
		{"a before report with no mutants", faults(report(t), good), "no mutant that ran"},
		{"a before report where nothing ran", faults(report(t, "1 1 X SKIPPED", "2 1 X NOT_COVERED", "3 1 X NOT_VIABLE"), good),
			"no mutant that ran"},
		{"one report as both sides", faults(good, good), "same file"},
		{"an unknown status", faults(good, report(t, "4 7 ARITHMETIC_BASE RUNNABLE")), "RUNNABLE"},
		{"a duplicate mutant", faults(report(t, "4 7 X KILLED", "4 7 X LIVED"), good), "twice"},
		{"a mutant without a position", faults(good, batch(t,
			`{"files":[{"file_name":"a.go","mutations":[{"type":"X","status":"KILLED"}]}]}`)), "line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := run(tc.args...)
			assertError(t, code, stdout, stderr, tc.want)
		})
	}
}
