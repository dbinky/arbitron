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
	killed   = "KILLED"
	lived    = "LIVED"
	timedOut = "TIMED OUT"
)

var knownStatuses = []string{killed, lived, timedOut, "NOT COVERED", "NOT VIABLE", "SKIPPED"}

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
// shown to catch. A timeout counts as a catch, as it does in harden's score.
func faults(beforePath, afterPath string) (*faultsResult, error) {
	before, err := readReport(beforePath)
	if err != nil {
		return nil, err
	}
	if len(before) == 0 {
		return nil, fmt.Errorf("%s holds no mutants, so it cannot show a removal is safe", beforePath)
	}
	after, err := readReport(afterPath)
	if err != nil {
		return nil, err
	}
	result := &faultsResult{Lost: []string{}, Incomplete: []string{}}
	for m, was := range before {
		if was != killed && was != timedOut {
			continue
		}
		switch now := after[m]; {
		case now == killed || now == was:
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

// readReport maps each mutant of a gremlins JSON report to its status.
func readReport(path string) (map[mutant]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var report struct {
		Files []struct {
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
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if report.Files == nil {
		return nil, errors.New(path + " is not a gremlins report: no files list")
	}
	mutants := map[mutant]string{}
	for _, file := range report.Files {
		for _, found := range file.Mutations {
			m := mutant{file.Name, found.Line, found.Column, found.Type}
			if m.file == "" || m.mutator == "" || m.line < 1 || m.column < 1 {
				return nil, fmt.Errorf("%s: a mutant lacks its file, line, column or type: %s", path, m)
			}
			if !slices.Contains(knownStatuses, found.Status) {
				return nil, fmt.Errorf("%s: unknown status %q for %s", path, found.Status, m)
			}
			if _, ok := mutants[m]; ok {
				return nil, fmt.Errorf("%s: %s appears twice", path, m)
			}
			mutants[m] = found.Status
		}
	}
	return mutants, nil
}
