// Package buildinfo is the single home of the build metadata stamped into the
// Arbitron binaries. Release builds override the three variables with
//
//	-ldflags "-X github.com/arbitron/arbitron/adapter/buildinfo.Version=…
//	          -X github.com/arbitron/arbitron/adapter/buildinfo.Commit=…
//	          -X github.com/arbitron/arbitron/adapter/buildinfo.Date=…"
//
// (see Makefile DIST_LDFLAGS and .github/workflows/build.yml). An unstamped
// build (go build / go run / go test) keeps the development sentinels so a
// binary always reports a non-empty version. The package imports only the
// standard library so both the server and the arb CLI may read it.
package buildinfo

import "fmt"

// Build metadata. These MUST stay package-level string variables (not
// constants) or the linker's -X flag cannot set them.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// Line renders the one-line version string shared by every binary:
// "<binary> <Version> (commit <Commit>, built <Date>)".
func Line(binary string) string {
	return fmt.Sprintf("%s %s (commit %s, built %s)", binary, Version, Commit, Date)
}
