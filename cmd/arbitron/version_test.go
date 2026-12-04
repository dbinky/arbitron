package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Happy path: the "version" subcommand is registered on the root command,
// parallel to "serve", "mcp", and "connection".
func TestRootCommand_HasVersionSubcommand(t *testing.T) {
	versionCmd, _, err := newRootCmd().Find([]string{"version"})
	require.NoError(t, err)
	assert.Equal(t, "version", versionCmd.Name())
}

// Error path: version command has RunE wired (not accidentally left nil).
func TestVersionCommand_HasRunE(t *testing.T) {
	cmd := newVersionCmd()
	assert.NotNil(t, cmd.RunE, "version command must have a RunE handler wired")
}

// Happy path: the version command writes the ldflags-stamped version to its
// configured output stream. With the package vars at their unstamped defaults it
// prints "dev" plus the commit and date lines.
func TestVersionCommand_PrintsStampedVars(t *testing.T) {
	cmd := newVersionCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{})

	require.NoError(t, cmd.Execute())

	got := out.String()
	assert.Contains(t, got, version, "output must contain the stamped version var")
	assert.Contains(t, got, commit, "output must contain the stamped commit var")
	assert.Contains(t, got, date, "output must contain the stamped date var")
	assert.NotEmpty(t, strings.TrimSpace(got), "version output must be non-empty")
}

// Default (unstamped) build: the package vars carry their dev sentinels so a
// `go run`/`go test` binary reports a sane, non-empty version rather than an
// empty string.
func TestVersionVars_DefaultToDevSentinels(t *testing.T) {
	assert.Equal(t, "dev", version, "unstamped version must default to dev")
	assert.Equal(t, "none", commit, "unstamped commit must default to none")
	assert.Equal(t, "unknown", date, "unstamped date must default to unknown")
}

// Wiring: the root command's cobra Version field is set so `--version` works,
// and the value tracks the stamped version var. Cobra auto-registers the
// `--version` flag (and prints via the version template) only once the command
// is executed, so we exercise it through Execute and assert the output.
func TestRootCommand_VersionFieldSet(t *testing.T) {
	root := newRootCmd()
	assert.Equal(t, version, root.Version, "root.Version must track the stamped version var")

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	require.NoError(t, root.Execute())
	assert.Contains(t, out.String(), version, "--version must print the stamped version")
}

// Output stream: the command must honor a redirected output stream (writes to
// cmd.OutOrStdout()), so the installer scripts can capture it deterministically.
func TestVersionCommand_HonorsOutputStream(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version"})

	require.NoError(t, root.Execute())
	assert.Contains(t, out.String(), version)
}

// Format contract: the output of versionString() must follow the exact pattern
// "arbitron VERSION (commit COMMIT, built DATE)" so that upgrade scripts can
// extract the version field with a consistent grep/sed without knowing the
// exact sentinel values.
func TestVersionString_Format(t *testing.T) {
	got := versionString()
	// Pattern: starts with "arbitron ", then a non-space token (the version),
	// then " (commit ", then a non-space token (the commit hash),
	// then ", built ", then a non-space token (the date), then ")".
	assert.Regexp(t, `^arbitron \S+ \(commit \S+, built \S+\)$`, strings.TrimSpace(got),
		"versionString format must be stable for upgrade script parsing")
}

// Parity: the version subcommand and --version flag must produce identical
// output because both surfaces use the same versionString() call via
// SetVersionTemplate.
func TestVersionCommand_And_FlagProduceSameOutput(t *testing.T) {
	root1 := newRootCmd()
	var out1 bytes.Buffer
	root1.SetOut(&out1)
	root1.SetArgs([]string{"version"})
	require.NoError(t, root1.Execute())

	root2 := newRootCmd()
	var out2 bytes.Buffer
	root2.SetOut(&out2)
	root2.SetArgs([]string{"--version"})
	require.NoError(t, root2.Execute())

	assert.Equal(t, strings.TrimSpace(out1.String()), strings.TrimSpace(out2.String()),
		"'version' subcommand and '--version' flag must print identical text")
}

// Ldflags simulation: stamp the package vars with realistic values (mirroring
// what the Makefile -ldflags injection would produce) and verify versionString
// still matches the format contract. This catches any regression where a
// stamped value (e.g. a semver with dots or a git hash with hex chars) would
// break the format regexp.
func TestVersionString_WithStampedValues(t *testing.T) {
	orig := version
	origC := commit
	origD := date
	t.Cleanup(func() { version = orig; commit = origC; date = origD })

	version = "1.2.3"
	commit = "abc1234"
	date = "2026-06-05T00:00:00Z"

	got := versionString()
	assert.Equal(t, "arbitron 1.2.3 (commit abc1234, built 2026-06-05T00:00:00Z)", got)
}

// Compile-time guard: newVersionCmd returns a *cobra.Command.
var _ = func() *cobra.Command { return newVersionCmd() }

// Build metadata as a value: currentVersionInfo() must report the same
// ldflags-stamped values as versionString(), and encode to JSON with exactly
// the keys `version`, `commit` and `date`.
func TestCurrentVersionInfo(t *testing.T) {
	origV, origC, origD := version, commit, date
	t.Cleanup(func() { version, commit, date = origV, origC, origD })

	version = "1.2.3"
	commit = "abc1234"
	date = "2026-06-05T00:00:00Z"

	info := currentVersionInfo()
	assert.Equal(t, version, info.Version, "Version must track the stamped version var")
	assert.Equal(t, commit, info.Commit, "Commit must track the stamped commit var")
	assert.Equal(t, date, info.Date, "Date must track the stamped date var")

	raw, err := json.Marshal(info)
	require.NoError(t, err)

	var decoded map[string]string
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, map[string]string{
		"version": "1.2.3",
		"commit":  "abc1234",
		"date":    "2026-06-05T00:00:00Z",
	}, decoded, "JSON encoding must carry exactly the version, commit and date keys")
}

// Root wiring: `version --json` through the real command tree prints one JSON
// object carrying the ldflags-stamped build metadata followed by a newline,
// while plain `version` keeps printing the human-readable line.
func TestVersionJSON_Root(t *testing.T) {
	origV, origC, origD := version, commit, date
	t.Cleanup(func() { version, commit, date = origV, origC, origD })

	version = "1.2.3"
	commit = "abc1234"
	date = "2026-06-05T00:00:00Z"

	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json"})
	require.NoError(t, root.Execute())

	got := out.String()
	require.True(t, strings.HasSuffix(got, "\n"), "version --json output must end with a newline")

	dec := json.NewDecoder(strings.NewReader(got))
	var info versionInfo
	require.NoError(t, dec.Decode(&info), "version --json output must decode as one JSON object")
	assert.Equal(t, version, info.Version, "JSON version must equal the stamped version var")
	assert.Equal(t, commit, info.Commit, "JSON commit must equal the stamped commit var")
	assert.Equal(t, date, info.Date, "JSON date must equal the stamped date var")

	var extra json.RawMessage
	assert.ErrorIs(t, dec.Decode(&extra), io.EOF, "version --json must print exactly one JSON object")

	plainRoot := newRootCmd()
	var plainOut bytes.Buffer
	plainRoot.SetOut(&plainOut)
	plainRoot.SetArgs([]string{"version"})
	require.NoError(t, plainRoot.Execute())
	assert.Equal(t, versionString()+"\n", plainOut.String(),
		"plain version output must still be versionString() plus a newline")
}

// errWriter is an output stream whose writes always fail. It stands in for a
// closed pipe or a full disk so a test can tell whether a command reports the
// write failure or exits as if the metadata had been printed.
type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

// Scope contract: the flag belongs to the `version` subcommand only. The root
// command must not own or inherit a --json flag, so `arbitron --json` is an
// unknown-flag error rather than a silent request for JSON metadata.
func TestVersionJSON_FlagBelongsToVersionSubcommandOnly(t *testing.T) {
	root := newRootCmd()
	assert.Nil(t, root.Flags().Lookup("json"), "root must not define --json itself")
	assert.Nil(t, root.PersistentFlags().Lookup("json"),
		"--json must not be a persistent flag inherited by serve/mcp/connection")
	assert.NotNil(t, newVersionCmd().Flags().Lookup("json"), "version must define --json")

	badRoot := newRootCmd()
	var out bytes.Buffer
	badRoot.SetOut(&out)
	badRoot.SetErr(io.Discard)
	badRoot.SetArgs([]string{"--json"})
	err := badRoot.Execute()
	require.Error(t, err, "the root command must reject --json")
	assert.Contains(t, err.Error(), "unknown flag", "root must report --json as an unknown flag")
	assert.NotContains(t, out.String(), `"version"`, "root must not print build metadata JSON")
}

// Edge: an explicit `--json=false` must keep the human-readable line, exactly
// as an unset flag does. A bool flag's default must not change the plain path.
func TestVersionJSON_ExplicitFalseKeepsPlainOutput(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json=false"})

	require.NoError(t, root.Execute())
	assert.Equal(t, versionString()+"\n", out.String(),
		"--json=false must print exactly the plain version line")
	assert.NotContains(t, out.String(), "{", "--json=false must not emit JSON")
}

// Bad input: a non-boolean flag value must fail loudly and print nothing. A
// script that typos `--json=yes` must not receive a half-written object.
func TestVersionJSON_RejectsInvalidFlagValue(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"version", "--json=maybe"})

	err := root.Execute()
	require.Error(t, err, "a non-boolean --json value must be rejected")
	assert.Contains(t, err.Error(), "--json", "the error must name the offending flag")
	assert.NotContains(t, out.String(), `"version"`, "a rejected flag value must print no metadata")
	assert.NotContains(t, out.String(), "{", "a rejected flag value must not start a JSON object")
}

// Failing dependency: when the output stream rejects the write, `version
// --json` must surface the error rather than exit successfully with truncated
// or missing JSON.
func TestVersionJSON_WriteFailureIsReported(t *testing.T) {
	sentinel := errors.New("output stream is closed")

	root := newRootCmd()
	root.SetOut(errWriter{err: sentinel})
	root.SetErr(io.Discard)
	root.SetArgs([]string{"version", "--json"})

	err := root.Execute()
	require.Error(t, err, "version --json must report a failing output stream")
	assert.ErrorIs(t, err, sentinel, "the original write error must reach the caller")
}

// Edge: ldflags-stamped values are arbitrary strings. Quotes, backslashes,
// newlines, angle brackets and non-ASCII must be escaped so the output stays a
// single line of valid JSON that decodes back to the exact stamped values.
func TestVersionJSON_EscapesSpecialCharactersInValues(t *testing.T) {
	origV, origC, origD := version, commit, date
	t.Cleanup(func() { version, commit, date = origV, origC, origD })

	version = `1.2.3-"quoted"\build`
	commit = "abc<&>123"
	date = "2026-06-05\ttab ünïcode \nsecond line"

	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json"})
	require.NoError(t, root.Execute())

	got := out.String()
	assert.Equal(t, 1, strings.Count(got, "\n"),
		"escaped values must not introduce extra output lines")

	var decoded map[string]string
	require.NoError(t, json.Unmarshal([]byte(got), &decoded),
		"version --json output must stay valid JSON for any stamped value")
	assert.Equal(t, map[string]string{
		"version": version,
		"commit":  commit,
		"date":    date,
	}, decoded, "JSON must decode back to the exact ldflags-stamped values")
}

// Limit: the JSON form is one compact object on one line, so a line-oriented
// consumer (grep/sed/jq per line) never sees a second record.
func TestVersionJSON_IsCompactSingleLine(t *testing.T) {
	origV, origC, origD := version, commit, date
	t.Cleanup(func() { version, commit, date = origV, origC, origD })

	version = "1.2.3"
	commit = "abc1234"
	date = "2026-06-05T00:00:00Z"

	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json"})
	require.NoError(t, root.Execute())

	got := out.String()
	assert.True(t, strings.HasPrefix(got, `{"version":"1.2.3"`),
		"output must start with the opening brace and the version key, not pretty-printed JSON")
	assert.Equal(t, 1, strings.Count(got, "\n"), "output must be a single line")
	assert.NotContains(t, got, ": ", "output must not be pretty-printed with spaces after keys")
	assert.NotContains(t, got, ",\n", "output must not be multi-line JSON")
}

// Edge: repeating the flag must not multiply the output; the command reports
// one object per invocation.
func TestVersionJSON_RepeatedFlagPrintsOneObject(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json", "--json=true"})
	require.NoError(t, root.Execute())

	dec := json.NewDecoder(strings.NewReader(out.String()))
	var info versionInfo
	require.NoError(t, dec.Decode(&info), "repeated --json must still print one decodable object")
	var extra json.RawMessage
	assert.ErrorIs(t, dec.Decode(&extra), io.EOF, "repeated --json must not print a second object")
}
