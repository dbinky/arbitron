package arbcli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// globalValueFlags are the phase-3 persistent flags that take a value
// (README: SelectServer(flagServer, flagCA, …)). Their values are skipped so
// a server URL is never mistaken for a positional.
var globalValueFlags = map[string]bool{"server": true, "ca-cert": true}

// flagSpec names a composite's own flags.
type flagSpec struct {
	Values []string // --name value | --name=value
	Bools  []string // --name | --name=true|false
}

// commandArgs is a composite's parsed invocation.
type commandArgs struct {
	Positionals []string
	Values      map[string]string
	Bools       map[string]bool
	Global      map[string]string
}

// parseCommandArgs reads a composite's positionals and flags from the raw argv
// (Env.Args). RunContext also exposes BuildRequest/FlagValue; this parser
// preserves composite positional-or-file input and the -- separator. Other --flags (phase-3 globals such as
// --table) are skipped; "--" ends flag parsing.
func parseCommandArgs(argv, path []string, spec flagSpec) (commandArgs, error) {
	out := commandArgs{Values: map[string]string{}, Bools: map[string]bool{}, Global: map[string]string{}}
	var words []string
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			words = append(words, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "--") {
			if strings.HasPrefix(tok, "-") && tok != "-" {
				continue // Cobra short flags such as -h
			}
			words = append(words, tok)
			continue
		}
		name, val, hasVal := strings.Cut(tok[2:], "=")
		switch {
		case slices.Contains(spec.Bools, name):
			on := true
			if hasVal {
				parsed, err := strconv.ParseBool(val)
				if err != nil {
					return commandArgs{}, compositeUsage(fmt.Sprintf("--%s takes true or false, got %q", name, val))
				}
				on = parsed
			}
			out.Bools[name] = on
		case slices.Contains(spec.Values, name) || globalValueFlags[name]:
			if !hasVal {
				if i+1 >= len(argv) {
					return commandArgs{}, compositeUsage(fmt.Sprintf("--%s needs a value", name))
				}
				i++
				val = argv[i]
			}
			if slices.Contains(spec.Values, name) {
				out.Values[name] = val
			} else {
				out.Global[name] = val
			}
		}
	}
	start := indexOfPath(words, path)
	if start < 0 {
		return commandArgs{}, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("arguments do not contain the command path %q", strings.Join(path, " ")), Exit: ExitError}
	}
	out.Positionals = append([]string{}, words[start+len(path):]...)
	return out, nil
}

func indexOfPath(words, path []string) int {
	for i := 0; i+len(path) <= len(words); i++ {
		if slices.Equal(words[i:i+len(path)], path) {
			return i
		}
	}
	return -1
}

// compositeUsage is a local usage error: exit 2, sent before any API request.
func compositeUsage(msg string) *CLIError {
	return &CLIError{Code: "USAGE", Message: msg, Exit: ExitUsage}
}

// compositeBinding returns the parity row's JSON binding with the given role
// ("" for single-operation rows, "accept"/"result" for interactive send), so
// composites never duplicate method/path data.
func compositeBinding(tool, role string) (apiparity.Binding, error) {
	if row, ok := apiparity.Lookup(tool); ok {
		for _, b := range row.REST {
			if b.Role == role && (b.Result == apiparity.ResultJSON || b.Result == apiparity.ResultAccepted) {
				return b, nil
			}
		}
	}
	return apiparity.Binding{}, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("parity table has no %q JSON binding for %s", role, tool), Exit: ExitError}
}
