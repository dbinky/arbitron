package pi

import (
	"regexp"
	"strconv"
	"strings"
)

var httpErrorStatus = regexp.MustCompile(`(?:^|[^0-9])([45][0-9]{2})(?:[^0-9]|$)`)

// ErrorClass maps a pi turn failure to a fixed class and an optional HTTP
// status (zero if absent). Both values are safe to report without the message.
func ErrorClass(stopReason, msg string) (class string, status int) {
	if match := httpErrorStatus.FindStringSubmatch(msg); match != nil {
		status, _ = strconv.Atoi(match[1])
	}

	msg = strings.ToLower(msg)
	switch {
	case stopReason == stopReasonAborted:
		return "aborted", status
	case status == 429, strings.Contains(msg, "rate limit"), strings.Contains(msg, "too many requests"):
		return "rate_limit", status
	case strings.Contains(msg, "context length"), strings.Contains(msg, "context window"),
		strings.Contains(msg, "maximum context"), strings.Contains(msg, "too many tokens"),
		strings.Contains(msg, "prompt is too long"):
		return "context_length", status
	case status == 401, status == 403, strings.Contains(msg, "unauthorized"),
		strings.Contains(msg, "invalid api key"), strings.Contains(msg, "forbidden"):
		return "auth", status
	case status == 500, status == 502, status == 503, status == 504,
		strings.Contains(msg, "overloaded"), strings.Contains(msg, "bad gateway"),
		strings.Contains(msg, "service unavailable"), strings.Contains(msg, "upstream"):
		return "upstream", status
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"), strings.Contains(msg, "deadline exceeded"):
		return "timeout", status
	default:
		return "unknown", status
	}
}
