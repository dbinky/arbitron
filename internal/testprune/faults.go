package testprune

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
)

// The statuses of a gremlins JSON report, as samples/harden/scripts/mutate-go.sh
// reads them.
const (
	killed     = "KILLED"
	lived      = "LIVED"
	timedOut   = "TIMED OUT"
	notViable  = "NOT VIABLE"
	notCovered = "NOT COVERED"
)

var knownStatuses = []string{killed, lived, timedOut, notCovered, notViable, "SKIPPED"}

type faultsResult struct {
	Lost       []string `json:"lost"`
	Incomplete []string `json:"incomplete"`
}

type mutant struct {
	file         string
	line, column int
	mutator      string
}

func (m mutant) String() string {
	return fmt.Sprintf("%s:%d:%d %s", m.file, m.line, m.column, m.mutator)
}

// faults reports the mutants the old suite caught that the pruned suite is not
// shown to catch. A timeout before counts as a catch, as it does in harden's
// score. A timeout after proves nothing: the machine may just have been slow.
func faults(beforePath, afterPath string) (*faultsResult, error) {
	if sameFile(beforePath, afterPath) {
		return nil, fmt.Errorf("-before and -after are the same file: %s", beforePath)
	}
	module, before, err := readReport(beforePath)
	if err != nil {
		return nil, err
	}
	if !anyRan(before) {
		return nil, fmt.Errorf("%s holds no mutant that ran, so it cannot show a removal is safe", beforePath)
	}
	afterModule, after, err := readReport(afterPath)
	if err != nil {
		return nil, err
	}
	if module != afterModule {
		return nil, fmt.Errorf("the reports are of two modules, %q and %q", module, afterModule)
	}
	result := &faultsResult{Lost: []string{}, Incomplete: []string{}}
	for m, was := range before {
		if was != killed && was != timedOut {
			continue
		}
		switch now := after[m]; {
		case now == killed:
		case now == lived:
			result.Lost = append(result.Lost, m.String())
		default:
			result.Incomplete = append(result.Incomplete, m.String())
		}
	}
	slices.Sort(result.Lost)
	slices.Sort(result.Incomplete)
	return result, nil
}

// sameFile reports whether both paths name one existing file. A missing one is
// left for readReport to report.
func sameFile(a, b string) bool {
	first, errA := os.Stat(a)
	second, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(first, second)
}

// anyRan reports whether the tests were run against at least one mutant.
func anyRan(mutants map[mutant]string) bool {
	for _, status := range mutants {
		if status == killed || status == lived || status == timedOut {
			return true
		}
	}
	return false
}

// readReport returns the module of a gremlins JSON report, and the status of each
// mutant in it.
func readReport(path string) (module string, mutants map[mutant]string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	var report struct {
		Module     string `json:"go_module"`
		Total      *int   `json:"mutants_total"`
		Killed     *int   `json:"mutants_killed"`
		Lived      *int   `json:"mutants_lived"`
		NotViable  *int   `json:"mutants_not_viable"`
		NotCovered *int   `json:"mutants_not_covered"`
		Files      []struct {
			Name      string `json:"file_name"`
			Mutations []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Line   int    `json:"line"`
				Column int    `json:"column"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return "", nil, fmt.Errorf("%s: %w", path, err)
	}
	if report.Files == nil {
		return "", nil, errors.New(path + " is not a gremlins report: no files list")
	}
	mutants = map[mutant]string{}
	count := map[string]int{}
	for _, file := range report.Files {
		if file.Mutations == nil {
			return "", nil, fmt.Errorf("%s: %s has no mutations list", path, file.Name)
		}
		for _, found := range file.Mutations {
			m := mutant{file.Name, found.Line, found.Column, found.Type}
			if m.file == "" || m.mutator == "" || m.line < 1 || m.column < 1 {
				return "", nil, fmt.Errorf("%s: a mutant lacks its file, line, column or type: %s", path, m)
			}
			if !slices.Contains(knownStatuses, found.Status) {
				return "", nil, fmt.Errorf("%s: unknown status %q for %s", path, found.Status, m)
			}
			if _, ok := mutants[m]; ok {
				return "", nil, fmt.Errorf("%s: %s appears twice", path, m)
			}
			mutants[m] = found.Status
			count[found.Status]++
		}
	}
	for _, sum := range []struct {
		name  string
		given *int
		found int
	}{
		// gremlins' total is these three, without timed out, uncovered or skipped.
		{"mutants_total", report.Total, count[killed] + count[lived] + count[notViable]},
		{"mutants_killed", report.Killed, count[killed]},
		{"mutants_lived", report.Lived, count[lived]},
		{"mutants_not_viable", report.NotViable, count[notViable]},
		{"mutants_not_covered", report.NotCovered, count[notCovered]},
	} {
		if sum.given != nil && *sum.given != sum.found {
			return "", nil, fmt.Errorf("%s: %s is %d but the report lists %d", path, sum.name, *sum.given, sum.found)
		}
	}
	return report.Module, mutants, nil
}
