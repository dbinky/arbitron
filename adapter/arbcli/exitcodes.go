// Package arbcli implements the arb command line: the declarative command
// table, generic runner, input conventions, output, error envelope,
// exit codes, server selection and version handshake.
package arbcli

// Exit codes are arb's scripting contract (spec "Output and scripting").
const (
	ExitOK          = 0
	ExitError       = 1
	ExitUsage       = 2
	ExitNotFound    = 3
	ExitAuth        = 4
	ExitRejected    = 5
	ExitUnavailable = 6
	ExitRunFailed   = 7
	ExitTimeout     = 8
	ExitInterrupted = 130
)

// ExitForStatus maps HTTP status classes to arb's scripting exit codes.
func ExitForStatus(status int) int {
	switch {
	case status >= 200 && status <= 299:
		return ExitOK
	case status == 404:
		return ExitNotFound
	case status == 401 || status == 403:
		return ExitAuth
	case status >= 400 && status <= 499:
		return ExitRejected
	case status >= 500 && status <= 599:
		return ExitUnavailable
	default:
		return ExitError
	}
}
