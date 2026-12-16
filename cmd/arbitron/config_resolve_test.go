package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolved is the JSON `arbitron config resolve` prints.
type resolved struct {
	Config string `json:"config"`
	Server struct {
		Host string `json:"host"`
		Port int    `json:"port"`
		TLS  bool   `json:"tls"`
	} `json:"server"`
	Database struct {
		Path string `json:"path"`
	} `json:"database"`
	Workspace struct {
		Path string `json:"path"`
	} `json:"workspace"`
	Queue struct {
		HoldFlagPath string `json:"holdflagpath"`
	} `json:"queue"`
	Auth struct {
		Mode string `json:"mode"`
	} `json:"auth"`
	Layout struct {
		Browser string `json:"browser"`
	} `json:"layout"`
}

// clearArbitronEnv unsets every ARBITRON_* variable for the test, so the
// developer's environment cannot leak into what the loader resolves.
func clearArbitronEnv(t *testing.T) {
	t.Helper()
	// A clean working directory holding the default ./workspaces, so no
	// test depends on what other tests left in the package directory.
	cwd := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(cwd, "workspaces"), 0o700))
	t.Chdir(cwd)
	for _, kv := range os.Environ() {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				name := kv[:i]
				if len(name) >= 9 && name[:9] == "ARBITRON_" {
					t.Setenv(name, "")
					require.NoError(t, os.Unsetenv(name))
				}
				break
			}
		}
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

// runResolve runs `arbitron config resolve` through the root command.
func runResolve(t *testing.T, args ...string) (resolved, string, error) {
	r, out, _, err := runResolveErr(t, args...)
	return r, out, err
}

func runResolveErr(t *testing.T, args ...string) (resolved, string, string, error) {
	t.Helper()
	root := newRootCmd()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"config", "resolve"}, args...))
	err := root.Execute()
	var r resolved
	if err == nil {
		require.NoError(t, json.Unmarshal(out.Bytes(), &r), "output: %s", out.String())
	}
	return r, out.String(), errOut.String(), err
}

// blockConfigFor is blockConfig with an existing workspace directory.
func blockConfigFor(t *testing.T) string {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	testWorkspace = ws
	return strings.Replace(blockConfig, "/srv/arb/ws", ws, 1)
}

// testWorkspace is the workspace the last blockConfigFor made.
var testWorkspace string

const blockConfig = `server:
  host: "127.0.0.1"
  port: 9191
database:
  path: "/srv/arb/data/arbitron.db"
workspace:
  path: "/srv/arb/ws"
queue:
  holdflagpath: "/srv/arb/maintenance"
`

func TestConfigResolve_PrintsTheEffectiveSettings(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, blockConfigFor(t))
	r, _, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.Equal(t, p, r.Config)
	assert.Equal(t, "127.0.0.1", r.Server.Host)
	assert.Equal(t, 9191, r.Server.Port)
	assert.False(t, r.Server.TLS)
	assert.Equal(t, "/srv/arb/data/arbitron.db", r.Database.Path)
	assert.Equal(t, testWorkspace, r.Workspace.Path)
	assert.Equal(t, "/srv/arb/maintenance", r.Queue.HoldFlagPath)
	assert.Equal(t, "local", r.Auth.Mode)
}

// The environment wins over the file, exactly as `serve` reads it; a
// lowercase prefix is not the server's prefix and is ignored.
func TestConfigResolve_EnvironmentOverridesAsTheServerReadsIt(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, blockConfigFor(t))
	t.Setenv("ARBITRON_SERVER_PORT", "7070")
	t.Setenv("ARBITRON_QUEUE_HOLDFLAGPATH", "")
	t.Setenv("arbitron_server_host", "localhost")
	r, _, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.Equal(t, 7070, r.Server.Port)
	assert.Equal(t, "127.0.0.1", r.Server.Host)
	assert.Equal(t, "", r.Queue.HoldFlagPath, "an empty override disables the hold, as serve sees it")
}

func TestConfigResolve_FlowStyleCommentsAndDefaults(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, "server: {host: 127.0.0.1, port: 9191}\n")
	r, _, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.Equal(t, 9191, r.Server.Port)

	p = writeConfig(t, "server:\n  host: 127.0.0.1\n  # port: 9999\n")
	r, _, err = runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.Equal(t, 8080, r.Server.Port, "a commented port leaves the default")
}

func TestConfigResolve_TLSIsTheEnabledFlag(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, "server:\n  tls:\n    enabled: false\n    certfile: /x.pem\n    keyfile: /x.key\n")
	r, _, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.False(t, r.Server.TLS)

	dir := t.TempDir()
	cert, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	require.NoError(t, os.WriteFile(cert, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(key, []byte("x"), 0o600))
	p = writeConfig(t, "auth:\n  mode: local\nserver:\n  host: 127.0.0.1\n  tls:\n    enabled: true\n    certfile: "+cert+"\n    keyfile: "+key+"\n")
	r, _, err = runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.True(t, r.Server.TLS)
}

// The config path is chosen as serve chooses it: --config, else
// ARBITRON_CONFIG.
func TestConfigResolve_ConfigPathPrecedence(t *testing.T) {
	clearArbitronEnv(t)
	a := writeConfig(t, "server:\n  port: 1111\n")
	b := writeConfig(t, "server:\n  port: 2222\n")
	t.Setenv("ARBITRON_CONFIG", a)
	r, _, err := runResolve(t)
	require.NoError(t, err)
	assert.Equal(t, 1111, r.Server.Port)
	assert.Equal(t, a, r.Config)
	r, _, err = runResolve(t, "--config", b)
	require.NoError(t, err)
	assert.Equal(t, 2222, r.Server.Port)
}

// resolve reports only what exists: a missing config is refused (serve
// would create one; predicting that is not resolve's job), and nothing is
// created. A dangling link in its directory is missing too.
func TestConfigResolve_MissingConfigIsRefusedAndNothingCreated(t *testing.T) {
	clearArbitronEnv(t)
	base := t.TempDir()
	p := filepath.Join(base, "sub", "config.yaml")
	_, _, err := runResolve(t, "--config", p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
	_, statErr := os.Stat(filepath.Dir(p))
	assert.True(t, os.IsNotExist(statErr), "resolve must not create the config or its directory")

	require.NoError(t, os.Symlink(filepath.Join(base, "gone"), filepath.Join(base, "link")))
	_, _, err = runResolve(t, "--config", filepath.Join(base, "link", "config.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

// The path read is the path cleaned as the loader cleans it.
func TestConfigResolve_ReadsTheCleanedPath(t *testing.T) {
	clearArbitronEnv(t)
	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "b", "sub"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(base, "a"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(base, "b", "sub"), filepath.Join(base, "a", "link")))
	require.NoError(t, os.WriteFile(filepath.Join(base, "a", "config.yaml"), []byte("server:\n  port: 9191\n"), 0o600))
	arg := filepath.Join(base, "a") + "/link/../config.yaml"
	// As written, the path names b/config.yaml, which does not exist: refused.
	_, _, err := runResolve(t, "--config", arg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
	// With both files present, the loader reads the cleaned a/config.yaml.
	require.NoError(t, os.WriteFile(filepath.Join(base, "b", "config.yaml"), []byte("server:\n  port: 7777\n"), 0o600))
	r, _, err := runResolve(t, "--config", arg)
	require.NoError(t, err)
	assert.Equal(t, 9191, r.Server.Port)
	assert.Equal(t, filepath.Join(base, "a", "config.yaml"), r.Config)
}

func TestConfigResolve_ReportsAnExistingConfig(t *testing.T) {
	clearArbitronEnv(t)
	r, _, err := runResolve(t, "--config", writeConfig(t, blockConfigFor(t)))
	require.NoError(t, err)
	assert.Equal(t, 9191, r.Server.Port)
}

// The workspace is reported as serve uses it: absolute, symlinks resolved.
// It must exist as a directory (resolve creates nothing and predicts
// nothing).
func TestConfigResolve_WorkspaceIsCanonicalAndMustExist(t *testing.T) {
	clearArbitronEnv(t)
	base := t.TempDir()
	real := filepath.Join(base, "real")
	require.NoError(t, os.MkdirAll(filepath.Join(real, "ws"), 0o700))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(real, link))
	realResolved, err := filepath.EvalSymlinks(real)
	require.NoError(t, err)

	r, _, err := runResolve(t, "--config", writeConfig(t, "workspace:\n  path: "+filepath.Join(link, "ws")+"\n"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(realResolved, "ws"), r.Workspace.Path)

	require.NoError(t, os.Mkdir(filepath.Join(real, "workspaces"), 0o700))
	t.Chdir(link)
	r, _, err = runResolve(t, "--config", writeConfig(t, "server:\n  port: 1\n"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(realResolved, "workspaces"), r.Workspace.Path, "the default ./workspaces, from the working directory")

	for name, path := range map[string]string{"missing": filepath.Join(real, "nope"), "a file": filepath.Join(real, "f")} {
		require.NoError(t, os.WriteFile(filepath.Join(real, "f"), []byte("x"), 0o600))
		_, _, err = runResolve(t, "--config", writeConfig(t, "workspace:\n  path: "+path+"\n"))
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "not an existing directory", name)
	}
	_, statErr := os.Stat(filepath.Join(real, "nope"))
	assert.True(t, os.IsNotExist(statErr), "resolve must not create the workspace")

	_, _, err = runResolve(t, "--config", writeConfig(t, "workspace:\n  path: \"\"\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workspace.path is empty")
}

// A server's own arguments replay: serve's flag and any trailing arguments
// serve ignores.
func TestConfigResolve_AcceptsServesArguments(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, blockConfigFor(t))
	r, _, err := runResolve(t, "--mcp-stdio", "--config", p, "extra")
	require.NoError(t, err)
	assert.Equal(t, 9191, r.Server.Port)
}

// A config the loader rejects is reported without the loader's message,
// which can quote config values.
func TestConfigResolve_ALoadErrorQuotesNoValue(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, "llm: {apikey: !!int do-not-print-me}\n")
	_, out, errOut, err := runResolveErr(t, "--config", p)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "do-not-print-me")
	assert.NotContains(t, out, "do-not-print-me")
	assert.NotContains(t, errOut, "do-not-print-me")
	assert.Contains(t, err.Error(), p)
}

// Port 0 asks the kernel for a port: the endpoint cannot be known.
func TestConfigResolve_PortZeroIsIndeterminate(t *testing.T) {
	clearArbitronEnv(t)
	_, _, err := runResolve(t, "--config", writeConfig(t, "server:\n  port: 0\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "indeterminate")
}

// An address serve cannot listen on is refused, not reported.
func TestConfigResolve_RefusesAnAddressServeCannotListenOn(t *testing.T) {
	clearArbitronEnv(t)
	for _, body := range []string{"server:\n  port: 65536\n", "server:\n  port: -1\n", "server:\n  host: \"::1\"\n"} {
		_, _, err := runResolve(t, "--config", writeConfig(t, body))
		require.Error(t, err, body)
		assert.Contains(t, err.Error(), "cannot listen", body)
	}
	r, _, err := runResolve(t, "--config", writeConfig(t, "server:\n  host: \"[::1]\"\n  port: 65535\n"))
	require.NoError(t, err)
	assert.Equal(t, 65535, r.Server.Port)
}

// Org mode resolves from the file alone: no issuer request, no database,
// log or workspace created.
func TestConfigResolve_OrgModeTouchesNothing(t *testing.T) {
	clearArbitronEnv(t)
	var hits int32
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer issuer.Close()
	dir := t.TempDir()
	ws := t.TempDir()
	p := writeConfig(t, "auth:\n  mode: org\n  oidc:\n    issuerurl: "+issuer.URL+"\n    clientid: c\n    clientsecret: s\n    redirecturl: http://localhost/cb\n"+
		"database:\n  path: "+filepath.Join(dir, "db", "a.db")+"\nworkspace:\n  path: "+ws+"\nlogging:\n  file: "+filepath.Join(dir, "log", "a.log")+"\n")
	r, _, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.Equal(t, "org", r.Auth.Mode)
	assert.Equal(t, int32(0), atomic.LoadInt32(&hits))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "resolve must create no database or log")
	wsEntries, err := os.ReadDir(ws)
	require.NoError(t, err)
	assert.Empty(t, wsEntries, "resolve must write nothing in the workspace")
}

func TestConfigResolve_InvalidConfigFails(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, "server:\n  port: [1]\n")
	_, _, err := runResolve(t, "--config", p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be loaded")
}

// Only the listed fields are printed: never a secret the config holds.
func TestConfigResolve_PrintsNoOtherSettings(t *testing.T) {
	clearArbitronEnv(t)
	p := writeConfig(t, blockConfigFor(t)+"llm:\n  apikey: zq9\n")
	t.Setenv("ANTHROPIC_API_KEY", "zq6")
	t.Setenv("ARBITRON_NOTIFICATIONS_TEAMS_WEBHOOKURL", "https://hook.example.com/do-not-print-either")
	_, out, err := runResolve(t, "--config", p)
	require.NoError(t, err)
	assert.NotContains(t, out, "zq9")
	assert.NotContains(t, out, "zq6")
	assert.NotContains(t, out, "do-not-print-either")
	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(out), &top))
	keys := make([]string, 0, len(top))
	for k := range top {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"config", "server", "database", "workspace", "queue", "auth", "layout"}, keys)
	// The nested objects hold exactly their listed fields (names only are
	// compared, so a failure prints no value).
	want := map[string][]string{"server": {"host", "port", "tls"}, "database": {"path"}, "workspace": {"path"}, "queue": {"holdflagpath"}, "auth": {"mode"}, "layout": {"browser"}}
	for k, fields := range want {
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(top[k], &obj), k)
		got := make([]string, 0, len(obj))
		for f := range obj {
			got = append(got, f)
		}
		assert.ElementsMatch(t, fields, got, k)
	}
}

// Keys that differ only in case leave serve's decoder choosing between them
// by map order, so resolve refuses rather than report one.
func TestConfigResolve_RefusesKeysThatDifferOnlyInCase(t *testing.T) {
	clearArbitronEnv(t)
	_, _, err := runResolve(t, "--config", writeConfig(t, "queue:\n  holdFlagPath: /srv/arb/hold\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "differ only in case")
}

// A SQLite connection string does not name the backing file directly.
func TestConfigResolve_RefusesADatabaseConnectionString(t *testing.T) {
	clearArbitronEnv(t)
	for _, db := range []string{"prod.db?_time_format=sqlite", "file:prod.db"} {
		_, _, err := runResolve(t, "--config", writeConfig(t, "database:\n  path: \""+db+"\"\n"))
		require.Error(t, err, db)
		assert.Contains(t, err.Error(), "connection string", db)
	}
}

// The config path as written must exist, not only its cleaned spelling:
// serve checks the literal argument.
func TestConfigResolve_TheWrittenConfigPathMustExist(t *testing.T) {
	clearArbitronEnv(t)
	base := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(base, "config.yaml"), []byte("server:\n  port: 1\n"), 0o600))
	_, _, err := runResolve(t, "--config", base+"/missing/../config.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

// JSON would replace bytes that are not UTF-8, naming another file.
func TestConfigResolve_RefusesAPathJSONCannotCarry(t *testing.T) {
	clearArbitronEnv(t)
	t.Setenv("ARBITRON_QUEUE_HOLDFLAGPATH", "/srv/arb/a\xffb")
	_, _, err := runResolve(t, "--config", writeConfig(t, blockConfigFor(t)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid UTF-8")
}

// An unusable host is named, not quoted.
func TestConfigResolve_AnUnusableHostIsNotQuoted(t *testing.T) {
	clearArbitronEnv(t)
	_, _, errOut, err := runResolveErr(t, "--config", writeConfig(t, "server:\n  host: \"https://user:zq5@example.org\"\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.host")
	assert.NotContains(t, err.Error(), "zq5")
	assert.NotContains(t, errOut, "zq5")
}

// A host that is not a host name or an IP address is refused without being
// quoted, even when no colon makes SplitHostPort fail.
func TestConfigResolve_RefusesAHostThatIsNotAHostName(t *testing.T) {
	clearArbitronEnv(t)
	_, out, errOut, err := runResolveErr(t, "--config", writeConfig(t, strings.Replace(blockConfigFor(t), `"127.0.0.1"`, `"localhost/path?token=zq5"`, 1)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.host")
	for _, s := range []string{err.Error(), out, errOut} {
		assert.NotContains(t, s, "zq5")
	}
	// Brackets hold only an IP address.
	_, _, err = runResolve(t, "--config", writeConfig(t, strings.Replace(blockConfigFor(t), `"127.0.0.1"`, `"[zq2]"`, 1)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.host")
	// An empty label is not a DNS host name.
	_, _, err = runResolve(t, "--config", writeConfig(t, strings.Replace(blockConfigFor(t), `"127.0.0.1"`, `"a..example"`, 1)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.host")
	// A host name with an underscore is not a DNS host name.
	_, _, err = runResolve(t, "--config", writeConfig(t, strings.Replace(blockConfigFor(t), `"127.0.0.1"`, `"a_b.example"`, 1)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.host")
}

// A refused workspace is named, not quoted.
func TestConfigResolve_AMissingWorkspaceIsNotQuoted(t *testing.T) {
	clearArbitronEnv(t)
	_, out, errOut, err := runResolveErr(t, "--config", writeConfig(t, "workspace:\n  path: \"https://user:zq4@example.org/x\"\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workspace.path")
	for _, s := range []string{err.Error(), out, errOut} {
		assert.NotContains(t, s, "zq4")
	}
}

// ":memory:" names no file: SQLite opens an in-memory database.
func TestConfigResolve_RefusesAnInMemoryDatabase(t *testing.T) {
	clearArbitronEnv(t)
	require.NoError(t, os.WriteFile(":memory:", nil, 0o600)) // even when such a file exists
	_, _, err := runResolve(t, "--config", writeConfig(t, strings.Replace(blockConfigFor(t), `"/srv/arb/data/arbitron.db"`, `":memory:"`, 1)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "in-memory")
}

// The cleaned spelling must be a regular file too, not only the path as
// written.
func TestConfigResolve_TheCleanedConfigPathMustBeAFile(t *testing.T) {
	clearArbitronEnv(t)
	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "b", "sub"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "a", "config.yaml"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(base, "b", "sub"), filepath.Join(base, "a", "link")))
	require.NoError(t, os.WriteFile(filepath.Join(base, "b", "config.yaml"), []byte("server:\n  port: 1\n"), 0o600))
	_, _, err := runResolve(t, "--config", filepath.Join(base, "a")+"/link/../config.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(base, "a", "config.yaml")+" does not exist as a file")
}

// The env conflict is reported as such, naming no variable.
func TestConfigResolve_ReportsAnEnvValueThatIsAlsoAParent(t *testing.T) {
	clearArbitronEnv(t)
	t.Setenv("ARBITRON_QUEUE_GLOBALCAP", "20")
	t.Setenv("ARBITRON_QUEUE_GLOBALCAP_HOLDFLAGPATH", "/srv/zq3")
	_, out, errOut, err := runResolveErr(t, "--config", writeConfig(t, blockConfigFor(t)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "both a value and a parent")
	for _, s := range []string{err.Error(), out, errOut} {
		assert.NotContains(t, s, "zq3")
	}
}

// fakeBrowser writes an executable named name in a new directory and
// returns its path.
func fakeBrowser(t *testing.T, name string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700))
	return p
}

// layout.browser is the browser serve's layout renderer would start: the
// configured layout.browserpath when it names one (decision 0074).
func TestConfigResolve_ReportsTheConfiguredLayoutBrowser(t *testing.T) {
	clearArbitronEnv(t)
	b := fakeBrowser(t, "my-chrome")
	t.Setenv("PATH", t.TempDir())
	r, _, err := runResolve(t, "--config", writeConfig(t, blockConfigFor(t)+"layout:\n  browserpath: \""+b+"\"\n"))
	require.NoError(t, err)
	assert.Equal(t, b, r.Layout.Browser)
}

// Without layout.browserpath it is the one serve detects on its own PATH.
func TestConfigResolve_ReportsTheDetectedLayoutBrowser(t *testing.T) {
	clearArbitronEnv(t)
	b := fakeBrowser(t, "chromium")
	t.Setenv("PATH", filepath.Dir(b))
	r, _, err := runResolve(t, "--config", writeConfig(t, blockConfigFor(t)))
	require.NoError(t, err)
	assert.Equal(t, b, r.Layout.Browser)
}

// No browser to start is reported as empty, not refused: serve starts
// without one (its arrangement jobs fail, retryably).
func TestConfigResolve_NoLayoutBrowserIsEmpty(t *testing.T) {
	clearArbitronEnv(t)
	// A configured browser that does not exist is unusable, with no fallback
	// search, whatever the host has installed.
	t.Setenv("ARBITRON_LAYOUT_BROWSERPATH", filepath.Join(t.TempDir(), "no-such-browser"))
	r, out, err := runResolve(t, "--config", writeConfig(t, blockConfigFor(t)))
	require.NoError(t, err)
	assert.Empty(t, r.Layout.Browser)
	assert.Contains(t, out, `"layout":{"browser":""}`)
}
