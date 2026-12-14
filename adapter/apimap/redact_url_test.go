package apimap_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
)

func TestRedactURLCredentials(t *testing.T) {
	cases := map[string]string{
		"":                               "",
		"https://api.example.invalid/v1": "https://api.example.invalid/v1",
		"https://user:SYNTHETIC-PW@example.invalid/x":                              "https://example.invalid/x",
		"https://user@example.invalid/x":                                           "https://example.invalid/x",
		"https://example.invalid/x?token=sk-test-SYNTHETIC-0001&region=eu":         "https://example.invalid/x?token=REDACTED&region=eu",
		"https://example.invalid/x?api_key=a&API-KEY=b&apiVersion=2024":            "https://example.invalid/x?api_key=REDACTED&API-KEY=REDACTED&apiVersion=2024",
		"https://example.invalid/x?X-Amz-Signature=abc&sig=def":                    "https://example.invalid/x?X-Amz-Signature=REDACTED&sig=REDACTED",
		"https://example.invalid/x?client_secret=s&access%5Ftoken=t":               "https://example.invalid/x?client_secret=REDACTED&access%5Ftoken=REDACTED",
		"https://example.invalid/x?token":                                          "https://example.invalid/x?token=REDACTED",
		"https://user:SYNTHETIC-PW@example.invalid/x?token=sk-test-SYNTHETIC-0001": "https://example.invalid/x?token=REDACTED",
		"https://example.invalid/x#access_token=sk-test-SYNTHETIC-0001":            "https://example.invalid/x#REDACTED",
		"https://example.invalid/x#section-2":                                      "https://example.invalid/x#section-2",
		"https://example.invalid/%zz":                                              "REDACTED",
		"user:SYNTHETIC-PW@example.invalid/x":                                      "REDACTED",
	}
	for in, want := range cases {
		got := apimap.RedactURLCredentials(in)
		assert.Equal(t, want, got, in)
		assert.Equal(t, got, apimap.RedactURLCredentials(got), "idempotent: %s", in)
		assert.NotContains(t, got, "SYNTHETIC-PW", in)
		assert.NotContains(t, got, "sk-test-SYNTHETIC-0001", in)
	}
}

func TestRedactURLCredentials_UnchangedInputIsReturnedVerbatim(t *testing.T) {
	// A URL with nothing to redact keeps its exact spelling (no re-encoding).
	raw := "https://api.example.invalid/v1/a%2Fb?b=2&a=1&model=x"
	assert.Equal(t, raw, apimap.RedactURLCredentials(raw))
}
