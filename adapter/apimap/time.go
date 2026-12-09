package apimap

import "time"

// apiTime is the RFC 3339 format every REST timestamp uses
// (adapter/http.APITimeFormat).
const apiTime = time.RFC3339

// apiTimeMillis is the millisecond format notifications use
// (adapter/http.APITimeFormatMillis).
const apiTimeMillis = "2006-01-02T15:04:05.000Z07:00"

// timePtr formats an optional time; nil stays nil (omitted by omitempty).
func timePtr(t *time.Time, layout string) *string {
	if t == nil {
		return nil
	}
	s := t.Format(layout)
	return &s
}
