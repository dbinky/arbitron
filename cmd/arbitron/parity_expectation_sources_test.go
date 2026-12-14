package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityExpectedChanges_CitesExistingProducers(t *testing.T) {
	paths := regexp.MustCompile(`(?:adapter|domain)/[a-zA-Z0-9_/]+\.go`)
	for _, c := range parityCases() {
		for _, difference := range c.Expected.Differences {
			sources := paths.FindAllString(difference.Source, -1)
			require.GreaterOrEqual(t, len(sources), 2, "%s: cite both existing serializers", c.Name)
			for _, source := range sources {
				_, err := os.Stat(filepath.Join("../..", source))
				require.NoError(t, err, "%s: source-backed expectation for %+v", c.Name, difference.Rule)
			}
		}
	}
}
