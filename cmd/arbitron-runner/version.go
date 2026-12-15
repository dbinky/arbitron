package main

import (
	"fmt"

	"github.com/arbitron/arbitron/adapter/buildinfo"
	"github.com/spf13/cobra"
)

// Build metadata comes from the shared build-info package, which the Makefile
// dist target stamps for every binary (DIST_LDFLAGS); the server derives the
// runner versions it accepts from the same package.
func versionString() string {
	return buildinfo.Line("arbitron-runner")
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the arbitron-runner version, commit, and build date",
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), versionString())
			return nil
		},
	}
}
