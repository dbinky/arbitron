package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func parityReadObserver(t *testing.T, c parityCase, w *parityWorld) func() []string {
	t.Helper()
	var tables []string
	switch strings.Split(c.Tool, "_")[0] {
	case "connection":
		tables = []string{"connections", "connection_revision_floor"}
	case "profile", "provider":
		tables = []string{"profiles", "profile_revision_floor", "connections"}
	case "instance", "trace", "variables", "interactive":
		tables = []string{"instances", "node_executions", "variable_snapshots", "instance_interventions", "interactive_turns"}
	case "notification":
		tables = []string{"notifications"}
	case "schedule":
		tables = []string{"schedules"}
	case "token":
		tables = []string{"api_tokens"}
	case "user":
		tables = []string{"users"}
	case "system":
		tables = []string{"system_settings"}
	case "model":
		tables = []string{"model_identity_policy", "model_refresh_reports", "model_catalog_models", "model_usability_evidence"}
	case "workflow":
		tables = []string{"workflow_identity", "published_workflows", "audit_events"}
	default:
		t.Fatalf("missing read-only sink contract for %s", c.Name)
	}
	if c.Tool == "workflow_get" || c.Tool == "instance_get" {
		tables = append(tables, "layout_revisions", "layout_results")
	}
	snapshot := func() []byte {
		data := parityTableSnapshot(t, w, tables)
		if strings.HasPrefix(c.Tool, "workflow_") {
			var files bytes.Buffer
			require.NoError(t, filepath.WalkDir(w.ds.cfg.Workspace.Path, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() {
					// flock rendezvous files are synchronization infrastructure,
					// not loaded workflow/library content or an operation's sink.
					if path == filepath.Join(w.ds.cfg.Workspace.Path, ".arbitron-locks") {
						return filepath.SkipDir
					}
					return nil
				}
				content, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(w.ds.cfg.Workspace.Path, path)
				if err != nil {
					return err
				}
				fmt.Fprintf(&files, "%s:%x\n", rel, content)
				return nil
			}))
			data = append(data, files.Bytes()...)
		}
		return data
	}
	before := snapshot()
	return func() []string {
		after := snapshot()
		if !bytes.Equal(before, after) {
			return []string{c.Name + ": read-only request changed its durable sink"}
		}
		return nil
	}
}
