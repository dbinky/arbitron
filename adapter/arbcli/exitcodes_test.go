package arbcli

import "testing"

func TestExitCodeValuesAreTheContract(t *testing.T) {
	got := []int{ExitOK, ExitError, ExitUsage, ExitNotFound, ExitAuth, ExitRejected, ExitUnavailable, ExitRunFailed, ExitTimeout, ExitInterrupted}
	want := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 130}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("exit constant %d = %d, want %d", i, got[i], want[i])
		}
	}
}

func TestExitForStatus(t *testing.T) {
	cases := map[int]int{
		200: ExitOK, 201: ExitOK, 202: ExitOK, 204: ExitOK, 299: ExitOK,
		404: ExitNotFound,
		401: ExitAuth, 403: ExitAuth,
		400: ExitRejected, 405: ExitRejected, 409: ExitRejected, 418: ExitRejected, 422: ExitRejected, 429: ExitRejected, 499: ExitRejected,
		500: ExitUnavailable, 501: ExitUnavailable, 502: ExitUnavailable, 503: ExitUnavailable, 504: ExitUnavailable, 599: ExitUnavailable,
		0: ExitError, 100: ExitError, 199: ExitError, 300: ExitError, 302: ExitError, 304: ExitError, 399: ExitError, 600: ExitError,
	}
	for status, want := range cases {
		if got := ExitForStatus(status); got != want {
			t.Errorf("ExitForStatus(%d) = %d, want %d", status, got, want)
		}
	}
}
