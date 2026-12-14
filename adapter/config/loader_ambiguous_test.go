package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
)

func TestLoad_RefusesInputsDecodedInMapOrder(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		env       map[string]string
		wantError string
		forbidden []string
	}{
		{
			name:      "a parent beside its other spelling",
			body:      "queue:\n  holdflagpath: /srv/arb/hold\nQUEUE: {}\n",
			wantError: "differ only in case",
		},
		{
			name:      "a long s folding to s",
			body:      "server:\n  hoſt: example.org\n",
			wantError: "differ only in case",
		},
		{
			name:      "nested keys that fold together",
			body:      "llm:\n  apikey:\n    sk-zq7: null\n    SK-ZQ7: null\n",
			wantError: "differ only in case",
			forbidden: []string{"zq7", "ZQ7"},
		},
		{
			name: "an environment value that is also a parent",
			body: "server:\n  port: 1\n",
			env: map[string]string{
				"ARBITRON_QUEUE_GLOBALCAP":              "20",
				"ARBITRON_QUEUE_GLOBALCAP_HOLDFLAGPATH": "/srv/zq8",
			},
			wantError: "both a value and a parent",
			forbidden: []string{"zq8", "GLOBALCAP"},
		},
		{
			name: "an unambiguous config still loads",
			body: "server:\n  port: 1\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY", "")
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg, err := adapterconfig.Load(path)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal("Load refused an unambiguous config")
				}
				if cfg == nil || cfg.Server.Port != 1 {
					t.Fatal("Load did not decode the configured server port")
				}
				return
			}
			if err == nil {
				t.Fatal("Load accepted ambiguous input")
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("Load did not report %q", tc.wantError)
			}
			for _, forbidden := range tc.forbidden {
				if strings.Contains(err.Error(), forbidden) {
					t.Error("the refusal quotes a key, variable or value")
				}
			}
		})
	}
}
