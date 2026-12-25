package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// sampleWorkflowNames lists samples/<name> directories that hold a manifest.
func sampleWorkflowNames(t *testing.T, samplesDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(samplesDir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), "_") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(samplesDir, e.Name(), "workflow.json")); err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	require.NotEmpty(t, names)
	return names
}

// sampleProfilesYAML declares every alias the samples' PROFILES.md tables list
// (header row beginning "| alias |"), with its kind, so boot seeding validates
// the samples the way an operator server with those profiles would.
func sampleProfilesYAML(t *testing.T, samplesDir string) string {
	t.Helper()
	kinds := map[string]string{}
	for _, name := range sampleWorkflowNames(t, samplesDir) {
		raw, err := os.ReadFile(filepath.Join(samplesDir, name, "PROFILES.md"))
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		lines := strings.Split(string(raw), "\n")
		for i := 0; i < len(lines); i++ {
			if !strings.HasPrefix(lines[i], "| alias |") {
				continue
			}
			header := splitRow(lines[i])
			aliasCol, kindCol := indexOf(header, "alias"), indexOf(header, "kind")
			require.True(t, aliasCol >= 0 && kindCol >= 0, "%s PROFILES.md table lacks alias/kind columns", name)
			for j := i + 2; j < len(lines) && strings.HasPrefix(lines[j], "|"); j++ {
				cells := splitRow(lines[j])
				if len(cells) <= kindCol || cells[aliasCol] == "" {
					continue
				}
				alias, kind := cells[aliasCol], cells[kindCol]
				if prev, ok := kinds[alias]; ok && prev != kind {
					t.Fatalf("alias %q listed as %q and %q across samples", alias, prev, kind)
				}
				kinds[alias] = kind
			}
		}
	}
	aliases := make([]string, 0, len(kinds))
	for a := range kinds {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	var b strings.Builder
	b.WriteString("profiles:\n")
	b.WriteString("  - alias: \"default-chat\"\n    kind: \"chat\"\n    model: \"claude-sonnet-4-5\"\n")
	b.WriteString("  - alias: \"default-agent\"\n    kind: \"agent\"\n    model: \"claude-sonnet-4-5\"\n")
	for _, a := range aliases {
		if a == "default-chat" || a == "default-agent" {
			continue
		}
		fmt.Fprintf(&b, "  - alias: %q\n    kind: %q\n    model: \"claude-sonnet-4-5\"\n", a, kinds[a])
	}
	return b.String()
}

func splitRow(line string) []string {
	cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func indexOf(cells []string, want string) int {
	for i, c := range cells {
		if c == want {
			return i
		}
	}
	return -1
}

// bootSamplesFixtureServer boots the real composition root with boot-time
// sample seeding from the repository's samples/ tree and serves the
// production router (local-mode auth → local admin).
func bootSamplesFixtureServer(t *testing.T) (string, string) {
	t.Helper()
	samplesDir, err := filepath.Abs(filepath.Join("..", "..", "samples"))
	require.NoError(t, err)
	return bootSamplesFixtureSource(t, samplesDir)
}

func bootSamplesFixtureSource(t *testing.T, sourceDir string) (string, string) {
	t.Helper()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	logPath := filepath.Join(root, "arbitron.log")
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: true\n  sourcedir: " + yamlQuote(sourceDir) + "\n" +
		"logging:\n  level: \"warn\"\n  file: " + yamlQuote(logPath) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		sampleProfilesYAML(t, filepath.Join("..", "..", "samples"))
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)
	var caller struct {
		UserID   string `json:"userId"`
		AuthMode string `json:"authMode"`
		IsAdmin  bool   `json:"isAdmin"`
	}
	getJSON(t, srv.URL+"/api/v1/me", &caller)
	require.Equal(t, localDefaultUser.String(), caller.UserID)
	require.Equal(t, "local", caller.AuthMode)
	require.True(t, caller.IsAdmin, "complete local scope requires the real local-admin middleware identity")
	return srv.URL, logPath
}

func getJSON(t *testing.T, target string, out any) {
	t.Helper()
	resp, err := http.Get(target)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s: %s", target, body)
	require.NoError(t, json.Unmarshal(body, out), "GET %s: %s", target, body)
}

func TestCheckRefsFixture_RepairedSamplesAreClean(t *testing.T) {
	baseURL, logPath := bootSamplesFixtureServer(t)
	samplesDir, err := filepath.Abs(filepath.Join("..", "..", "samples"))
	require.NoError(t, err)

	// Coverage: every bundled sample is loaded, so a clean result is not vacuous.
	var listed []struct {
		Name string `json:"name"`
	}
	getJSON(t, baseURL+"/api/v1/workflows", &listed)
	have := map[string]bool{}
	for _, w := range listed {
		have[w.Name] = true
	}
	for _, name := range sampleWorkflowNames(t, samplesDir) {
		if !have[name] {
			logText, _ := os.ReadFile(logPath)
			t.Fatalf("sample %q was not seeded; server log:\n%s", name, logText)
		}
	}

	// Both @lib scopes: the shared library is seeded from samples/_lib; copy every
	// shared file into the private library through the real REST routes.
	var listing apidto.LibraryListing
	getJSON(t, baseURL+"/api/v1/workflows/@lib/files", &listing)
	require.NotEmpty(t, listing.Shared, "samples/_lib was not seeded into the shared library")
	for _, rel := range listing.Shared {
		var fc apidto.FileContent
		getJSON(t, baseURL+"/api/v1/workflows/@lib/files/"+libPathEscape(rel)+"?scope=shared&result=json", &fc)
		putLibFile(t, baseURL, rel, "private", []byte(fc.Content))
	}

	// Under tool-scoped matching, workflow input variables are not obsolete MCP
	// fields: the repaired samples must be clean without any dispositions.
	stdout, stderr, code := runArb(t, baseURL, "", map[string]string{}, "workflow", "check-refs")
	require.Equal(t, arbcli.ExitOK, code, "stderr: %s", stderr)
	require.Empty(t, stdout)
	report := requireCheckRefsReport(t, stderr)
	require.True(t, sampleScanCoversSource(t, samplesDir, report), "scan must cover every seeded workflow identity/file and both library scopes")
	require.Equal(t, len(listing.Shared), report.Library.Private)
	require.Equal(t, len(listing.Shared), report.Library.Shared)
	require.Zero(t, report.Findings)
	require.Zero(t, report.Dispositioned)
}

// sampleScanCoversSource compares the sink's actual complete-scope report with
// the source trees passed to the real boot seeder, not merely its workflow list.
func sampleScanCoversSource(t *testing.T, samplesDir string, report sampleScanReport) bool {
	t.Helper()
	source := filesystem.NewSampleSource(samplesDir)
	want := map[string]int{}
	files := 0
	for _, name := range sampleWorkflowNames(t, samplesDir) {
		_, supporting, err := source.Read(context.Background(), name)
		require.NoError(t, err)
		want[name+"|shared"] = len(supporting) + 1
		files += len(supporting) + 1
	}
	library, err := source.ReadLibrary(context.Background())
	require.NoError(t, err)
	got := map[string]int{}
	for _, w := range report.Workflows {
		key := w.Name + "|" + w.Scope
		if _, duplicate := got[key]; duplicate {
			return false
		}
		got[key] = w.Files
	}
	return report.Complete && reflect.DeepEqual(want, got) && len(library) > 0 && report.Library.Private == len(library) && report.Library.Shared == len(library) && report.FilesScanned == files+2*len(library)
}

func TestCheckRefsFixture_FailedSeedCannotAttestCleanSamples(t *testing.T) {
	// A source path that is a regular file makes the real seeder's ReadDir fail.
	// Boot intentionally tolerates that service error; sample coverage must not.
	source := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(source, []byte("synthetic seed failure"), 0o600))
	baseURL, logPath := bootSamplesFixtureSource(t, source)
	log, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.Contains(t, string(log), "sample workflow seeding failed")
	out, stderr, code := runArb(t, baseURL, "", nil, "workflow", "check-refs")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Empty(t, out)
	var envelope struct {
		CheckRefs sampleScanReport `json:"checkRefs"`
	}
	require.NoError(t, json.Unmarshal([]byte(stderr), &envelope))
	require.True(t, envelope.CheckRefs.Complete)
	require.Zero(t, envelope.CheckRefs.FilesScanned)
	require.False(t, sampleScanCoversSource(t, filepath.Join("..", "..", "samples"), envelope.CheckRefs), "empty server is not evidence of repaired samples")
}

// reviewedSampleDigests are the task's independently reviewed source evidence.
// ARB_UPDATE_DISPOSITIONS never computes or updates these digests.
var reviewedSampleDigests = map[string]string{
	"_lib/notify-teams.sh":                            "0944f37b43fd208de76c2731a6183876117b74ece0f415d70afc7a989cec527b",
	"design/workflow.json":                            "f49e203e62dcb954fd313ac3afe9b95b3d31b24e7573250e3afd2e2716a7e76e",
	"feature-pipeline/workflow.json":                  "125286ab104f99c71fec1034f93651cb783c9f0d6e0fcdf0d008b7e0ef9c93de",
	"harden/workflow.json":                            "69a05a5a2910491738e1dc21d8ac04eb22caabd9ad445d432a01c618a2689410", // re-reviewed 2026-12-09: main (#97) changed only two timeoutSeconds values
	"ideate/workflow.json":                            "024ce63985924aea59d8b9505191fcc672406c134207353575139fbd7af710f9",
	"implement/workflow.json":                         "2d719234c660592d94c3c802be27d83ab534722ec87d847bebd2f4373cb1ba82",
	"legacy-feature-pipeline/scripts/notify-teams.sh": "0944f37b43fd208de76c2731a6183876117b74ece0f415d70afc7a989cec527b",
	"legacy-feature-pipeline/workflow.json":           "2ba4ee21b02bc662ce32513a50a7d55b93173af526c32e12d22e57b22fb0c9c7",
	"plan/workflow.json":                              "50582593e1482519335aedd9b07cbca09b9505efb3d572075c8846a84091a772",
	"pr-review/scripts/notify-teams.sh":               "be425fdd1b999a3cf67dbe71b18a48d9fb00cb46e5a5ec2fc92c39944e7a9210",
	"pr-review/workflow.json":                         "5422bf51ce1896c7ad9f2ac2bbdb58e52d4a607fb5f092a40d68637fb3a6b404",
	"ralph-loop/workflow.json":                        "24e1b5ea037459a7a7912856d78d3a7d9cfd07173a1acc04f263094355006dff",
	"spec/workflow.json":                              "1e317afad3145a3763f4b13c2996c2bbfbbdb733dc6347ddb5014a2e37f4e0f8",
}

// proofReadJSON fails closed without turning an expected failed read into a
// fatal test error. Callers still assert acceptance of real, reviewed content.
func proofReadJSON(target string, out any) bool {
	resp, err := http.Get(target)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	return dec.Decode(out) == nil && dec.Decode(new(any)) == io.EOF
}

func isReviewedSampleInputCandidate(t *testing.T, baseURL string, f checkRefsFinding) bool {
	t.Helper()
	if f.Kind != "obsolete_field" || f.Confidence != "candidate" || f.Tool != "system_settings_update" || f.Token != "teams_webhook_url" {
		return false
	}
	root, query := f.Workflow, "workflowScope=shared"
	if f.Workflow == "@lib" {
		if f.Scope != "private" && f.Scope != "shared" {
			return false
		}
		root, query = "_lib", "scope="+f.Scope
	} else if f.Scope != "shared" {
		return false
	}
	// Check the uncleaned path against the frozen allowlist, before any filesystem
	// access: aliases, traversal and unknown paths cannot acquire reviewed status.
	digest, ok := reviewedSampleDigests[root+"/"+f.File]
	if !ok {
		return false
	}
	source, err := os.ReadFile(filepath.Join("..", "..", "samples", root, f.File))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(source)) != digest {
		return false
	}
	var fc apidto.FileContent
	if !proofReadJSON(baseURL+"/api/v1/workflows/"+f.Workflow+"/files/"+libPathEscape(f.File)+"?result=json&"+query, &fc) || fc.Workflow != f.Workflow || fc.Path != f.File || fc.Scope != f.Scope {
		return false
	}
	if f.File != "workflow.json" {
		return bytes.Equal(source, []byte(fc.Content))
	}

	// Decode source metadata independently; authored payload comparisons below
	// use the raw JSON object, preserving every config/input field and value.
	var authored workflow.Workflow
	dec := json.NewDecoder(bytes.NewReader(source))
	dec.UseNumber()
	if dec.Decode(&authored) != nil {
		return false
	}
	var want, live, saved map[string]any
	decode := func(raw []byte, out any) bool {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
	}
	if !decode(source, &want) || !decode([]byte(fc.Content), &live) || !proofReadJSON(baseURL+"/api/v1/workflows/"+f.Workflow+"?result=json&workflowScope=shared", &saved) {
		return false
	}
	// The canonical read is independently bound to the authorized saved revision.
	id, err := uuid.Parse(fmt.Sprint(live["id"]))
	if err != nil || id.Version() != 4 || id == authored.ID || live["id"] != saved["id"] {
		return false
	}
	p, ok := live["presentation"].(map[string]any)
	if !ok || !reflect.DeepEqual(p, saved["presentation"]) {
		return false
	}
	revision, err := uuid.Parse(fmt.Sprint(p["revision"]))
	if err != nil || revision.Version() != 7 {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(p["savedAt"]))
	if err != nil || at.IsZero() || at.After(time.Now().UTC()) {
		return false
	}
	arrangement, ok := saved["arrangement"].(map[string]any)
	if !ok || arrangement["savedRevision"] != revision.String() {
		return false
	}
	retained := workflow.RetainedLayout{Source: workflow.RetainedNone}
	for _, n := range authored.Nodes {
		if n.Position != nil {
			if retained.Positions == nil {
				retained.Positions = map[string]workflow.NodePosition{}
			}
			retained.Positions[n.ID] = *n.Position
		}
	}
	if len(retained.Positions) > 0 {
		retained.Source = workflow.RetainedFromManifest
	}
	retainedBytes, err := json.Marshal(retained)
	if err != nil {
		return false
	}
	var expectedRetained any
	if !decode(retainedBytes, &expectedRetained) {
		return false
	}
	expectedPresentation := map[string]any{
		"revision": revision.String(), "savedAt": p["savedAt"], "reason": "seed",
		"scope": "shared", "ownerId": uuid.Nil.String(), "name": f.Workflow,
		"retained": expectedRetained,
	}
	if !reflect.DeepEqual(expectedPresentation, p) {
		return false
	}
	// Workflow's required error policy serializes as an empty object when the
	// authored document omits it. Do not normalize any prompt/config/input key.
	if _, present := want["defaultErrorBehavior"]; !present {
		want["defaultErrorBehavior"] = map[string]any{}
	}
	// Mask only verified generated identity/presentation, never authored fields.
	for _, obj := range []map[string]any{want, live, saved} {
		delete(obj, "id")
		delete(obj, "presentation")
	}
	delete(saved, "arrangement")
	// NodeConfig.Args is an optional command argument list (omitempty). An
	// authored empty list means no arguments, also the meaning of its absence
	// after save. Restore that exact source value, never erase config fields or
	// coerce null/nonempty lists. All other authored fields compare unchanged.
	wantNodes, ok := want["nodes"].([]any)
	if !ok {
		return false
	}
	for _, obj := range []map[string]any{live, saved} {
		nodes, ok := obj["nodes"].([]any)
		if !ok || len(nodes) != len(wantNodes) {
			return false
		}
		for i, node := range wantNodes {
			wn, ok := node.(map[string]any)
			if !ok {
				return false
			}
			ln, ok := nodes[i].(map[string]any)
			if !ok {
				return false
			}
			wc, _ := wn["config"].(map[string]any)
			lc, _ := ln["config"].(map[string]any)
			if args, empty := wc["args"].([]any); empty && len(args) == 0 && lc != nil {
				if _, present := lc["args"]; !present {
					lc["args"] = []any{}
				}
			}
		}
	}
	return reflect.DeepEqual(want, live) && reflect.DeepEqual(want, saved)
}

func TestSampleDispositionProofRejectsChangedOrUnknownContent(t *testing.T) {
	baseURL, _ := bootSamplesFixtureServer(t)
	candidate := checkRefsFinding{Kind: "obsolete_field", Workflow: "@lib", Scope: "shared", File: "notify-teams.sh", Tool: "system_settings_update", Token: "teams_webhook_url", Confidence: "candidate"}
	require.True(t, isReviewedSampleInputCandidate(t, baseURL, candidate), "reviewed library input must be accepted")
	manifest := candidate
	manifest.Workflow, manifest.File = "design", "workflow.json"
	require.True(t, isReviewedSampleInputCandidate(t, baseURL, manifest), "stamped manifest must retain reviewed authored meaning")
	// Every reviewed source context must survive the real save/seed path.
	for path := range reviewedSampleDigests {
		root, file, _ := strings.Cut(path, "/")
		f := candidate
		f.Workflow, f.File = root, file
		if root == "_lib" {
			f.Workflow = "@lib"
		}
		require.True(t, isReviewedSampleInputCandidate(t, baseURL, f), path)
	}
	for _, change := range []struct {
		name   string
		mutate func(*checkRefsFinding)
	}{
		{"unknown path", func(f *checkRefsFinding) { f.File = "unreviewed.sh" }},
		{"wrong scope", func(f *checkRefsFinding) { f.Scope = "effective" }},
		{"changed token", func(f *checkRefsFinding) { f.Token = "teamsWebhookUrl" }},
		{"confirmed", func(f *checkRefsFinding) { f.Confidence = "confirmed" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			f := candidate
			change.mutate(&f)
			require.False(t, isReviewedSampleInputCandidate(t, baseURL, f))
		})
	}
	privateManifest := manifest
	privateManifest.Scope = "private"
	require.False(t, isReviewedSampleInputCandidate(t, baseURL, privateManifest))
	libSource, err := os.ReadFile(filepath.Join("..", "..", "samples", "_lib", candidate.File))
	require.NoError(t, err)
	putLibFile(t, baseURL, candidate.File, "private", libSource)
	privateLibrary := candidate
	privateLibrary.Scope = "private"
	require.True(t, isReviewedSampleInputCandidate(t, baseURL, privateLibrary))

	// Preserve real generated metadata while changing an authored input in BOTH
	// live reads. A metadata-only check or broad payload mask would accept this.
	t.Run("same metadata different input consumer", func(t *testing.T) {
		var hits atomic.Int32
		altered := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			resp, err := http.Get(baseURL + r.URL.RequestURI())
			if err != nil {
				t.Error(err)
				http.Error(w, "read failed", http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			var obj map[string]any
			dec := json.NewDecoder(resp.Body)
			dec.UseNumber()
			if err := dec.Decode(&obj); err != nil {
				t.Error(err)
				http.Error(w, "decode failed", http.StatusBadGateway)
				return
			}
			manifestBody := obj
			var fc apidto.FileContent
			isFile := strings.HasSuffix(r.URL.Path, "/files/workflow.json")
			if isFile {
				encoded, err := json.Marshal(obj)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(encoded, &fc))
				manifestBody = nil
				dec := json.NewDecoder(strings.NewReader(fc.Content))
				dec.UseNumber()
				require.NoError(t, dec.Decode(&manifestBody))
			}
			hits.Add(1)
			inputs := manifestBody["inputs"].([]any)
			for _, input := range inputs {
				field := input.(map[string]any)
				if field["name"] == "teams_webhook_url" {
					field["description"] = "Pass teams_webhook_url to system_settings_update."
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if isFile {
				raw, err := json.Marshal(manifestBody)
				require.NoError(t, err)
				fc.Content = string(raw)
				require.NoError(t, json.NewEncoder(w).Encode(fc))
			} else {
				require.NoError(t, json.NewEncoder(w).Encode(manifestBody))
			}
		}))
		t.Cleanup(altered.Close)
		require.False(t, isReviewedSampleInputCandidate(t, altered.URL, manifest))
		require.Equal(t, int32(2), hits.Load())
	})

	// Same token, same reviewed path, different consumer: regeneration must not
	// bless the new MCP use just because a token-level disposition would match.
	putLibFile(t, baseURL, candidate.File, "shared", []byte("Call system_settings_update with teams_webhook_url.\n"))
	require.False(t, isReviewedSampleInputCandidate(t, baseURL, candidate))
	var saved map[string]any
	getJSON(t, baseURL+"/api/v1/workflows/design?workflowScope=shared", &saved)
	saved["description"] = "Call system_settings_update with teams_webhook_url."
	body, err := json.Marshal(saved)
	require.NoError(t, err)
	_, stderr, code := runArb(t, baseURL, string(body), nil, "workflow", "update", "design", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.False(t, isReviewedSampleInputCandidate(t, baseURL, manifest))

	var reads atomic.Int32
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		require.Equal(t, "/api/v1/workflows/@lib/files/notify-teams.sh", r.URL.Path)
		require.Equal(t, "shared", r.URL.Query().Get("scope"))
		require.Equal(t, "json", r.URL.Query().Get("result"))
		http.Error(w, "synthetic read failure", http.StatusInternalServerError)
	}))
	t.Cleanup(failed.Close)
	require.False(t, isReviewedSampleInputCandidate(t, failed.URL, candidate))
	require.Equal(t, int32(1), reads.Load(), "proof must actually read the exact authorized content")
}

// bundledJudgePair names a node that certifies, aligns or critiques another's
// work; the two must resolve to different model families.
type bundledJudgePair struct{ sample, judge, doer string }

var bundledJudgePairs = []bundledJudgePair{
	{"design", "align-designs", "brainstorm-design"},
	{"harden", "tamper-judge", "strengthen"},
	{"harden", "judge-equivalent", "strengthen"},
	{"implement", "tamper-judge", "impl-task"},
	{"legacy-feature-pipeline", "align-designs", "brainstorm-design"},
	{"legacy-feature-pipeline", "align-plans", "produce-plans"},
	{"legacy-feature-pipeline", "align-plans", "resolve-deps"},
	{"legacy-feature-pipeline", "critique-seed", "seed-ralph"},
	{"legacy-feature-pipeline", "assess-single-1", "refine-single-1"},
	{"legacy-feature-pipeline", "assess-single-2", "refine-single-2"},
	{"legacy-feature-pipeline", "assess-paired", "refine-paired"},
	{"plan", "align-plans", "produce-plans"},
	{"plan", "align-plans-2", "resolve-deps"},
	{"plan", "align-plans-3", "resolve-deps-2"},
	{"pr-review", "10x-r1", "architect-r1"},
	{"pr-review", "architect-r2", "10x-r1"},
	{"pr-review", "10x-r2", "architect-r2"},
	{"pr-review", "security-2", "security"},
	{"pr-review", "verify-fix", "senior-engineer"},
	{"ralph-loop", "critique-seed", "seed-ralph"},
	{"ralph-loop", "critique-replan", "seed-ralph"},
	{"ralph-loop", "assess-single-1", "refine-single-1"},
	{"ralph-loop", "assess-single-2", "refine-single-2"},
	{"ralph-loop", "assess-paired", "refine-paired"},
	{"ralph-loop", "tamper-judge-codex", "refine-single-1"},
	{"ralph-loop", "tamper-judge-codex", "refine-paired"},
	{"ralph-loop", "tamper-judge-opus", "refine-single-2"},
}

// A fresh install with healthy Anthropic and Codex accounts, and no profile of
// its own, publishes the bundled stage samples and validates each of them.
func TestBundledStageSamplesValidateAfterBoot(t *testing.T) {
	samplesDir, err := filepath.Abs(filepath.Join("..", "..", "samples"))
	require.NoError(t, err)
	configPath := keyFreeConfigRoot(t)
	t.Setenv("ARBITRON_SAMPLES_SEED", "true")
	t.Setenv("ARBITRON_SAMPLES_SOURCEDIR", samplesDir)
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, (&shippedCatalog{}).deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	waitInitialPass(t, ds)
	for _, p := range provider.BundledDefaults() {
		waitSeedSettled(t, ds, p.Alias)
	}
	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)

	var listed []struct {
		Name string `json:"name"`
	}
	getJSON(t, srv.URL+"/api/v1/workflows", &listed)
	have := map[string]bool{}
	for _, w := range listed {
		have[w.Name] = true
	}
	var names []string
	for _, name := range sampleWorkflowNames(t, samplesDir) {
		if !strings.HasPrefix(name, "ARB-") {
			names = append(names, name)
		}
	}
	for _, name := range names {
		require.True(t, have[name], "sample %q was not published by boot seeding", name)
	}

	for _, name := range names {
		t.Run("validate/"+name, func(t *testing.T) {
			resp, err := http.Post(srv.URL+"/api/v1/workflows/"+name+"/validate", "application/json", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
			var result struct {
				Valid bool `json:"valid"`
			}
			require.NoError(t, json.Unmarshal(body, &result))
			require.True(t, result.Valid, "findings: %s", body)
		})
	}

	source := filesystem.NewSampleSource(samplesDir)
	for _, pair := range bundledJudgePairs {
		t.Run("family/"+pair.sample+"/"+pair.judge+"/"+pair.doer, func(t *testing.T) {
			wf, _, err := source.Read(ctx, pair.sample)
			require.NoError(t, err)
			family := func(id string) modelidentity.Family {
				for _, n := range wf.Nodes {
					if n.ID != id {
						continue
					}
					binding, err := ds.profileResolver.Resolve(ctx, n.Config.ModelProfile)
					require.NoError(t, err, "node %s profile %q", id, n.Config.ModelProfile)
					got := modelidentity.ClassifyFamily("", binding.Model)
					require.NotEqual(t, modelidentity.FamilyUnresolved, got, "node %s model %q", id, binding.Model)
					return got
				}
				t.Fatalf("%s has no node %q", pair.sample, id)
				return ""
			}
			require.NotEqual(t, family(pair.doer), family(pair.judge))
		})
	}
}
