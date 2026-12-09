package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/arbitron/arbitron/adapter/buildinfo"
)

// versionString renders the human-readable version line embedded in the binary.
// The metadata lives in adapter/buildinfo (stamped with -ldflags
// "-X github.com/arbitron/arbitron/adapter/buildinfo.Version=…" and its
// siblings; see the Makefile DIST_LDFLAGS and .github/workflows/build.yml). It
// is the single source of truth shared by the `version` subcommand and the
// root `--version` template so both surfaces print identical text.
func versionString() string {
	return buildinfo.Line("arbitron")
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
	return &cobra.Command{
		Use:   "version",
		Short: "Print the arbitron version, commit, and build date",
		Long:  "Print the build metadata (version, git commit, build date) stamped into this binary.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), versionString())
			return nil
		},
	}
}
