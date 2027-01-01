// Command testprune gathers the evidence for removing Go tests. See package
// testprune for the commands and exit codes.
package main

import (
	"os"

	"github.com/arbitron/arbitron/internal/testprune"
)

func main() {
	os.Exit(testprune.Run(os.Args[1:], os.Stdout, os.Stderr))
}
