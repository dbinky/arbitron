// Package testprune gathers the evidence for removing Go tests: what each test
// covers, what coverage a batch of removals would lose, and which planted faults
// (gremlins mutants) the smaller suite no longer catches. A wrong "safe" answer
// is the worst outcome, so anything it cannot judge is an error.
//
// check sees only the coverage of the package it is given. A test that is the
// only cover of code in another package looks safe to remove.
package testprune

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Exit codes, shared by every command.
const (
	exitSafe    = 0
	exitRefused = 1
	exitError   = 2 // bad input, or a run that could not finish
)

const usage = "usage: testprune overlap -pkg <dir> | check -pkg <dir> -remove <file> | faults -before <json> -after <json>"

// Run executes one testprune command in the current directory's module and
// returns its exit code. The report goes to stdout; an error is one line on
// stderr.
func Run(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	report, code, err := dispatch(ctx, args)
	if err == nil {
		err = json.NewEncoder(stdout).Encode(report)
	}
	if err != nil {
		fmt.Fprintln(stderr, "testprune:", oneLine(err.Error()))
		return exitError
	}
	return code
}

func dispatch(ctx context.Context, args []string) (any, int, error) {
	if len(args) == 0 {
		return nil, 0, errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	switch args[0] {
	case "overlap":
		pkg := flags.String("pkg", "", "package directory")
		testTimeout := flags.Duration("test-timeout", 2*time.Minute, "allowance for one test alone")
		runTimeout := flags.Duration("run-timeout", time.Hour, "allowance for building and listing the package")
		if err := parse(flags, args[1:], "pkg"); err != nil {
			return nil, 0, err
		}
		report, err := overlap(ctx, *pkg, *testTimeout, *runTimeout)
		return report, exitSafe, err
	case "check":
		pkg := flags.String("pkg", "", "package directory")
		remove := flags.String("remove", "", "file of test names, one per line")
		runTimeout := flags.Duration("run-timeout", time.Hour, "allowance for one whole-package run")
		if err := parse(flags, args[1:], "pkg", "remove"); err != nil {
			return nil, 0, err
		}
		report, err := check(ctx, *pkg, *remove, *runTimeout)
		if err != nil {
			return nil, 0, err
		}
		return report, verdict(len(report.LostBlocks)), nil
	case "faults":
		before := flags.String("before", "", "gremlins report of the old suite")
		after := flags.String("after", "", "gremlins report of the pruned suite")
		if err := parse(flags, args[1:], "before", "after"); err != nil {
			return nil, 0, err
		}
		report, err := faults(*before, *after)
		if err != nil {
			return nil, 0, err
		}
		return report, verdict(len(report.Lost) + len(report.Incomplete)), nil
	}
	return nil, 0, errors.New(usage)
}

func parse(flags *flag.FlagSet, args []string, required ...string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	for _, name := range required {
		if flags.Lookup(name).Value.String() == "" {
			return fmt.Errorf("-%s is required", name)
		}
	}
	return nil
}

func verdict(losses int) int {
	if losses > 0 {
		return exitRefused
	}
	return exitSafe
}

// oneLine joins the non-blank lines of a message. A long one loses its middle:
// the start names the step that failed and the end says why.
func oneLine(message string) string {
	var lines []string
	for _, line := range strings.FieldsFunc(message, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	joined := strings.Join(lines, " | ")
	const limit = 600
	if len(joined) > limit {
		joined = joined[:limit/4] + " ... " + joined[len(joined)-limit:]
	}
	return strings.ToValidUTF8(joined, "")
}
