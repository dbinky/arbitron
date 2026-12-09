package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/arbitron/arbitron/adapter/restclient"
)

// Error codes arb detects itself. Server-detected errors carry the REST code.
const (
	CodeUsage              = "USAGE"
	CodeUnreachable        = "UNREACHABLE"
	CodeIncompatibleServer = "INCOMPATIBLE_SERVER"
	CodeInternal           = "INTERNAL"
	CodeTimeout            = "TIMEOUT"
	CodeRunFailed          = "RUN_FAILED"
	CodeInterrupted        = "INTERRUPTED"
	CodeFindings           = "FINDINGS"
)

const localModeHint = "arb supports local-mode servers; ARB_TOKEN is a convenience, not full authenticated-deployment support"

// CLIError is written to stderr as a JSON envelope; Exit is the process code.
// Status is the HTTP status that caused the error, or 0 without a response.
type CLIError struct {
	Code, Message string
	Status, Exit  int
}

func (e *CLIError) Error() string { return e.Code + ": " + e.Message }

// NewUsageError reports invalid command usage (exit 2, no request sent).
func NewUsageError(format string, args ...any) *CLIError {
	return &CLIError{Code: CodeUsage, Message: fmt.Sprintf(format, args...), Exit: ExitUsage}
}

// NewInternalError reports an unexpected failure (exit 1).
func NewInternalError(format string, args ...any) *CLIError {
	return &CLIError{Code: CodeInternal, Message: fmt.Sprintf(format, args...), Exit: ExitError}
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// writeErrorEnvelope writes e as one JSON line without HTML escaping.
func writeErrorEnvelope(w io.Writer, e *CLIError) error {
	if e == nil {
		e = NewInternalError("an error was reported without a cause")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(errorEnvelope{Error: errorBody{Code: e.Code, Message: e.Message, Status: e.Status}}); err != nil {
		return err
	}
	return writeOutput(w, buf.Bytes())
}

// errorFromResponse preserves the flat REST envelope when present. Otherwise
// it uses a safe fallback, never echoing malformed response bytes.
func errorFromResponse(resp *restclient.Response, server string) *CLIError {
	code, message := "", ""
	if resp.Envelope != nil {
		code, message = resp.Envelope.Code, resp.Envelope.Error
	}
	if code == "" {
		code = fallbackCode(resp.Status)
	}
	if message == "" {
		message = fmt.Sprintf("server returned HTTP %d %s without a JSON error body", resp.Status, http.StatusText(resp.Status))
	}
	exit := ExitForStatus(resp.Status)
	switch exit {
	case ExitAuth:
		message += " (" + localModeHint + ")"
	case ExitUnavailable:
		message += " (server " + server + ")"
	}
	return &CLIError{Code: code, Message: message, Status: resp.Status, Exit: exit}
}

func fallbackCode(status int) string {
	switch status {
	case 400:
		return "BAD_REQUEST"
	case 401:
		return "UNAUTHORIZED"
	case 403:
		return "FORBIDDEN"
	case 404:
		return "NOT_FOUND"
	case 409:
		return "CONFLICT"
	case 422:
		return "UNPROCESSABLE_ENTITY"
	case 429:
		return "TOO_MANY_REQUESTS"
	case 500:
		return "INTERNAL_ERROR"
	case 502:
		return "BAD_GATEWAY"
	case 503:
		return "UNAVAILABLE"
	case 504:
		return "GATEWAY_TIMEOUT"
	}
	return fmt.Sprintf("HTTP_%d", status)
}

// asCLIError classifies wrapped CLI and transport errors, cancellation, and
// unexpected failures. A missing cause is itself an internal failure.
func asCLIError(err error) *CLIError {
	if err == nil {
		return NewInternalError("an error was reported without a cause")
	}
	var ce *CLIError
	if errors.As(err, &ce) {
		if ce == nil {
			return NewInternalError("an error was reported without a cause")
		}
		return ce
	}
	var ue *restclient.UnreachableError
	if errors.As(err, &ue) {
		return &CLIError{Code: CodeUnreachable, Message: ue.Error(), Exit: ExitUnavailable}
	}
	if errors.Is(err, context.Canceled) {
		return &CLIError{Code: CodeInterrupted, Message: "interrupted", Exit: ExitInterrupted}
	}
	return NewInternalError("%s", err.Error())
}
