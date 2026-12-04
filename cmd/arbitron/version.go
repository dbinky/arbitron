package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

// Build-time version metadata. These are overridden at build time with
// -ldflags "-X main.version=… -X main.commit=… -X main.date=…" (see the
// Makefile dist/release targets and the release workflow). When unstamped (a
// plain `go build`/`go run`/`go test`) they carry dev sentinels so the binary
// always reports a sane, non-empty version.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// versionString renders the human-readable version line embedded in the binary.
// It is the single source of truth shared by the `version` subcommand and the
// root `--version` template so both surfaces print identical text.
func versionString() string {
	return fmt.Sprintf("arbitron %s (commit %s, built %s)", version, commit, date)
}

// versionInfo is the machine-readable form of the build metadata embedded in
// the binary. It is the value behind `arbitron version --json`; its JSON keys
// are the contract that scripts rely on.
type versionInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
}

// currentVersionInfo snapshots the ldflags-stamped package vars into a
// versionInfo value.
func currentVersionInfo() versionInfo {
	return versionInfo{Version: version, Commit: commit, Date: date}
}

// newVersionCmd builds the `version` subcommand. It prints the ldflags-stamped
// build metadata (version, commit, build date) to the command's output stream.
//
// NOTE: the installers do NOT currently shell out to this subcommand to compare
// the installed version against the resolved upgrade target — the upgrade paths
// resolve the target tag independently and swap unconditionally. This is a plain
// build-metadata reporter; it intentionally advertises no upgrade-comparison
// guarantee. (If a future change wires installed-vs-resolved comparison, mind
// the v-prefix normalization on both sides and tolerate a missing binary on a
// fresh install — see the dist_naming.bats extraction-pattern tests.)
func newVersionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the arbitron version, commit, and build date",
		Long:  "Print the build metadata (version, git commit, build date) stamped into this binary.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(currentVersionInfo())
			}
			fmt.Fprintln(cmd.OutOrStdout(), versionString())
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "Print the build metadata as a single JSON object")
	return cmd
}
