package arbcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/restclient"
)

// Env is everything arb takes from its process. cmd/arb fills it; tests
// inject it. Stdout, Stderr, Stdin and Getenv are required; Now and Sleep
// default to the real clock.
type Env struct {
	Args             []string
	Getenv           func(string) string
	Stdin            io.Reader
	Stdout, Stderr   io.Writer
	StdoutIsTerminal bool
	Version          string
	Commit           string
	Date             string
	Transport        http.RoundTripper
	Now              func() time.Time
	Sleep            func(context.Context, time.Duration) error
	Interrupt        <-chan struct{}
}

// RunContext is the per-invocation state every command runs with.
type RunContext struct {
	Env    *Env
	Client *restclient.Client // built lazily by Connect/Handshake/Call
	Server ServerSelection    // zero until Connect
	// Stdout and Stderr filter credentials from every byte (text output:
	// --quiet identifiers and other plain text). JSON that arb serializes goes
	// through JSONOut/JSONErr instead, which redact decoded values and leave
	// JSON syntax, keys, literals and numbers alone. RawOut/RawErr are
	// unfiltered, for static output (help, the command inventory) and for
	// values that were already filtered.
	Stdout, Stderr       io.Writer
	JSONOut, JSONErr     io.Writer
	RawOut, RawErr       io.Writer
	Terminal             bool
	Table                bool
	Quiet                bool
	QuietAbsentWhenFalse string // selected command policy, copied before execution

	serverFlag  string
	caFlag      string
	handshook   bool
	health      apidto.Health
	secrets     []string // diagnostics (Fail) redaction, longest first
	credentials []string // subset also filtered from every output write
	command     Command
	cobra       *cobra.Command
}

// runner is Run's body with its two inputs explicit, so tests can drive the
// real pipeline with a test command table and parity lookup.
type runner struct {
	table  []Command
	lookup func(tool string) (apiparity.Row, bool)
}

// Run executes one arb invocation and returns its exit code.
func Run(ctx context.Context, env Env) int {
	return runner{table: CommandTable(), lookup: apiparity.Lookup}.run(ctx, env)
}

func (r runner) run(ctx context.Context, env Env) int {
	if env.Stderr == nil {
		return ExitError
	}
	if env.Stdout == nil || env.Stdin == nil || env.Getenv == nil {
		_ = writeErrorEnvelope(env.Stderr, NewInternalError("arbcli.Env needs Stdout, Stdin and Getenv"))
		return ExitError
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.Sleep == nil {
		env.Sleep = sleepContext
	}
	rc := &RunContext{Env: &env, Terminal: env.StdoutIsTerminal}
	// Every dynamic byte arb writes is filtered: text through a byte filter,
	// JSON through a value filter, so a registered credential echoed in a
	// success body or a watch frame is redacted without corrupting the JSON.
	// Static help and the command inventory contain no runtime values and
	// bypass the filter (a short credential must not rewrite them).
	rc.Stdout = &redactWriter{rc: rc, w: env.Stdout}
	rc.Stderr = &redactWriter{rc: rc, w: env.Stderr}
	rc.JSONOut = &structuredWriter{rc: rc, w: env.Stdout}
	rc.JSONErr = &structuredWriter{rc: rc, w: env.Stderr}
	rc.RawOut, rc.RawErr = env.Stdout, env.Stderr
	rc.addCredential(env.Getenv(EnvToken))
	rc.addCredential(env.Getenv(EnvAPIKey))
	if err := validateTable(r.table, r.lookup); err != nil {
		return rc.Fail(NewInternalError("invalid command table: %v", err))
	}
	root := r.buildRoot(rc)
	args := env.Args
	if args == nil {
		args = []string{} // cobra falls back to os.Args for nil
	}
	root.SetArgs(args)
	root.SetIn(env.Stdin)
	root.SetOut(rc.RawOut)
	root.SetErr(env.Stderr)
	// Cobra's help callback cannot return a writer error. Render first so
	// help has the same checked, single-write output contract as API output.
	help := root.HelpFunc()
	var helpErr error
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		var buf bytes.Buffer
		out := cmd.OutOrStdout()
		cmd.SetOut(&buf)
		help(cmd, args)
		cmd.SetOut(out)
		helpErr = writeOutput(out, buf.Bytes())
	})
	err := root.ExecuteContext(ctx)
	if helpErr != nil {
		return rc.Fail(helpErr)
	}
	if err == nil {
		if ferr := rc.flushOutput(); ferr != nil {
			return rc.Fail(ferr)
		}
		return ExitOK
	}
	var ce *CLIError
	if errors.As(err, &ce) {
		return rc.Fail(ce)
	}
	return rc.Fail(NewUsageError("%s", err.Error()))
}

func (r runner) buildRoot(rc *RunContext) *cobra.Command {
	root := &cobra.Command{
		Use:           "arb",
		Short:         "Command-line client for the Arbitron REST API",
		Long:          "arb runs every retained Arbitron capability over REST. JSON goes to stdout, one JSON error object to stderr, and the exit code alone tells scripts what happened.",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.ArbitraryArgs,
		RunE:          groupRunE,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return NewUsageError("%s", err.Error()) })
	pf := root.PersistentFlags()
	for _, g := range GlobalFlags() {
		switch g.Name {
		case "server":
			pf.StringVar(&rc.serverFlag, g.Name, "", g.Description)
		case "ca-cert":
			pf.StringVar(&rc.caFlag, g.Name, "", g.Description)
		case "table":
			pf.BoolVar(&rc.Table, g.Name, false, g.Description)
		}
	}
	groups := map[string]*cobra.Command{"": root}
	for _, c := range r.table {
		parent := root
		for i := range c.Path[:len(c.Path)-1] {
			key := strings.Join(c.Path[:i+1], " ")
			g, ok := groups[key]
			if !ok {
				g = &cobra.Command{Use: c.Path[i], Short: "Commands for " + key, Args: cobra.ArbitraryArgs, RunE: groupRunE}
				groups[key] = g
				parent.AddCommand(g)
			}
			parent = g
		}
		parent.AddCommand(r.leaf(rc, c))
	}
	return root
}

// groupRunE prints help for a bare group and rejects unknown verbs.
func groupRunE(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return NewUsageError("unknown command %q for %q", args[0], cmd.CommandPath())
	}
	return cmd.Help()
}

func (r runner) leaf(rc *RunContext, c Command) *cobra.Command {
	cc := &cobra.Command{
		Use:   useLine(c),
		Short: c.Short,
		Long:  longHelp(c),
		Args:  positionalArgs(c),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc.command, rc.cobra = c, cmd
			rc.QuietAbsentWhenFalse = c.QuietAbsentWhenFalse
			if err := r.execute(cmd.Context(), rc, c, args); err != nil {
				return asCLIError(err)
			}
			return nil
		},
	}
	for _, a := range c.Args {
		for _, f := range DerivedFlags(a) {
			desc := f.Description
			if f.Required {
				desc += " (required)"
			}
			switch {
			case f.Type == TypeBoolean:
				cc.Flags().Bool(f.Name, false, desc)
			case f.Repeatable:
				cc.Flags().StringArray(f.Name, nil, desc)
			default:
				cc.Flags().String(f.Name, "", desc)
			}
		}
	}
	if c.QuietField != "" {
		cc.Flags().BoolVar(&rc.Quiet, "quiet", false, "Print only the "+c.QuietField+" of the result")
	}
	return cc
}

func (r runner) execute(ctx context.Context, rc *RunContext, c Command, args []string) error {
	if rc.Table && rc.Quiet {
		return NewUsageError("--table and --quiet cannot be combined")
	}
	if c.Run != nil {
		// Hand-written commands validate before connecting. Offline discovery
		// needs no config; version prints CLI metadata even if Connect fails.
		return c.Run(ctx, rc, args)
	}
	row, ok := r.lookup(c.Tool)
	if !ok {
		return NewInternalError("unknown tool %q", c.Tool)
	}
	candidates, err := genericBindings(row)
	if err != nil {
		return NewInternalError("%v", err)
	}
	built, err := rc.BuildRequest(args)
	if err != nil {
		return err
	}
	b, err := selectBinding(candidates, built.PathParams)
	if err != nil {
		return err
	}
	resp, err := rc.Call(ctx, b, built.PathParams, built.Query, built.Body)
	if err != nil {
		return err
	}
	return rc.Emit(resp, c.QuietField)
}

func useLine(c Command) string {
	parts := []string{c.Path[len(c.Path)-1]}
	for _, a := range c.Args {
		if a.Source != SourcePositional {
			continue
		}
		if a.Required {
			parts = append(parts, "<"+a.Name+">")
		} else {
			parts = append(parts, "["+a.Name+"]")
		}
	}
	return strings.Join(parts, " ")
}

func longHelp(c Command) string {
	var b strings.Builder
	b.WriteString(c.Short)
	var pos []string
	for _, a := range c.Args {
		if a.Source == SourcePositional {
			req := ""
			if a.Required {
				req = " (required)"
			}
			pos = append(pos, fmt.Sprintf("  %s  %s%s", a.Name, a.Description, req))
		}
	}
	if len(pos) > 0 {
		b.WriteString("\n\nArguments:\n" + strings.Join(pos, "\n"))
	}
	switch {
	case c.Tool != "":
		b.WriteString("\n\nMCP tool: " + c.Tool)
	case c.Marker == MarkerCLIOnly:
		b.WriteString("\n\nCLI-only command.")
	}
	return b.String()
}

func positionalArgs(c Command) cobra.PositionalArgs {
	var names []string
	required := 0
	for _, a := range c.Args {
		if a.Source == SourcePositional {
			names = append(names, a.Name)
			if a.Required {
				required++
			}
		}
	}
	// A composite content argument may be the next positional or --file.
	// The composite enforces mutual exclusion and requiredness before I/O.
	if c.Run != nil {
		for _, a := range c.Args {
			if a.Source == SourceContent {
				names = append(names, a.Name)
				break
			}
		}
	}
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < required {
			return NewUsageError("%s needs %d argument(s) (%s), got %d", cmd.CommandPath(), required, strings.Join(names[:required], ", "), len(args))
		}
		if len(args) > len(names) {
			return NewUsageError("%s accepts at most %d argument(s), got %d", cmd.CommandPath(), len(names), len(args))
		}
		return nil
	}
}

// BuildRequest resolves the running command's arguments (positionals in
// args, flags from the parsed command line) exactly as the generic runner
// does. Composites call it before their first Call.
func (rc *RunContext) BuildRequest(args []string) (BuiltRequest, error) {
	if rc.cobra == nil {
		return BuiltRequest{}, NewInternalError("BuildRequest called outside a command")
	}
	return buildRequest(rc, rc.command, rc.cobra, args)
}

// FlagValue returns a flag of the running command and whether the user set
// it. Unknown flags return ("", false).
func (rc *RunContext) FlagValue(name string) (string, bool) {
	if rc.cobra == nil {
		return "", false
	}
	f := rc.cobra.Flags().Lookup(name)
	if f == nil {
		return "", false
	}
	return f.Value.String(), f.Changed
}

// Connect selects the server and builds the client once. It sends nothing.
func (rc *RunContext) Connect(ctx context.Context) error {
	if rc.Client != nil {
		return nil
	}
	sel, err := SelectServer(rc.serverFlag, rc.caFlag, rc.Env.Getenv, os.ReadFile)
	if err != nil {
		return err
	}
	var caPEM []byte
	if sel.CACertPath != "" {
		if caPEM, err = readCACert(sel.CACertPath, os.ReadFile); err != nil {
			return err
		}
	}
	client, err := restclient.New(restclient.Config{
		BaseURL:   sel.URL,
		CACertPEM: caPEM,
		Token:     rc.Env.Getenv(EnvToken),
		Transport: rc.Env.Transport,
	})
	if err != nil {
		if sel.CACertPath != "" {
			return NewUsageError("CA certificate %s: %v", sel.CACertPath, err)
		}
		return NewUsageError("%v", err)
	}
	rc.Server, rc.Client = sel, client
	return nil
}

// Call sends one request for binding b. Path parameters are escaped with
// url.PathEscape ({name}) or per segment ("*"); b.Query is merged into
// query. Local errors (bad path values) are returned before any network
// traffic; the first Call of an invocation runs the Handshake.
func (rc *RunContext) Call(ctx context.Context, b apiparity.Binding, pathParams map[string]string, query url.Values, body []byte) (*restclient.Response, error) {
	path, err := expandPath(b.Path, pathParams)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	for k, vs := range query {
		q[k] = append([]string(nil), vs...)
	}
	if b.Query != "" {
		fixed, err := url.ParseQuery(b.Query)
		if err != nil {
			return nil, NewInternalError("binding %s %s has an invalid query %q", b.Method, b.Path, b.Query)
		}
		for k, vs := range fixed {
			q[k] = vs
		}
	}
	if err := rc.Connect(ctx); err != nil {
		return nil, err
	}
	if !rc.handshook {
		if _, err := rc.Handshake(ctx); err != nil {
			return nil, err
		}
	}
	return rc.Client.Do(ctx, restclient.Request{Method: b.Method, Path: path, Query: q, Body: body})
}

// Emit writes a 2xx body (--quiet field, --table, or the JSON value) or
// returns the *CLIError for a non-2xx response.
func (rc *RunContext) Emit(resp *restclient.Response, quietField string) error {
	if resp == nil {
		return NewInternalError("no response to emit")
	}
	if resp.Status < 200 || resp.Status > 299 {
		return errorFromResponse(resp, rc.Server.URL)
	}
	var err error
	switch {
	case rc.Quiet:
		err = writeQuietResult(rc.Stdout, resp.Body, quietField, rc.QuietAbsentWhenFalse)
	case rc.Table:
		// Cells are filtered individually (text filter, including the escaped
		// forms nested JSON cells contain) before they are sanitized, so the
		// table's own layout is written unfiltered.
		err = writeTable(rc.rawOut(), resp.Body, func(s string) string {
			return string(rc.redactBytes([]byte(s)))
		})
	default:
		err = WriteJSONValue(rc.jsonOut(), resp.Body, rc.Terminal)
	}
	var ce *CLIError
	if errors.As(err, &ce) && ce.Status == 0 {
		ce.Status = resp.Status
	}
	return err
}

// jsonOut is where arb's serialized JSON goes: credentials are removed from
// decoded values, never from the JSON syntax around them. Contexts built
// without a runner (tests) fall back to filtering what Stdout would receive.
func (rc *RunContext) jsonOut() io.Writer {
	if rc.JSONOut != nil {
		return rc.JSONOut
	}
	return &structuredWriter{rc: rc, w: rc.Stdout}
}

func (rc *RunContext) jsonErr() io.Writer {
	if rc.JSONErr != nil {
		return rc.JSONErr
	}
	return &structuredWriter{rc: rc, w: rc.Stderr}
}

// rawOut and rawErr are for output with no runtime values, or whose values
// were already filtered.
func (rc *RunContext) rawOut() io.Writer {
	if rc.RawOut != nil {
		return rc.RawOut
	}
	return rc.Stdout
}

func (rc *RunContext) rawErr() io.Writer {
	if rc.RawErr != nil {
		return rc.RawErr
	}
	return rc.Stderr
}

// Fail writes err as the stderr JSON envelope, with every registered secret
// redacted, and returns the exit code.
func (rc *RunContext) Fail(err error) int {
	ce := asCLIError(err)
	_ = rc.flushOutput() // held output precedes the envelope; its error cannot outrank err
	dst := rc.Stderr
	if rw, ok := dst.(*redactWriter); ok {
		dst = rw.w // the envelope below is already redacted field by field
	}
	_ = writeErrorEnvelope(dst, &CLIError{Code: rc.redact(ce.Code), Message: rc.redact(ce.Message), Status: ce.Status, Exit: ce.Exit})
	return ce.Exit
}

// expandPath substitutes {param} with url.PathEscape(value) and a trailing
// "*" with the value escaped segment by segment. Every parameter must be
// used exactly as the pattern names it.
func expandPath(pattern string, params map[string]string) (string, error) {
	used := map[string]bool{}
	var missing string
	out := pathParamPattern.ReplaceAllStringFunc(pattern, func(m string) string {
		name := paramName(m)
		v, ok := params[name]
		if !ok || v == "" {
			missing = name
			return m
		}
		used[name] = true
		return url.PathEscape(v)
	})
	if missing != "" {
		return "", NewInternalError("no value for path parameter {%s} of %s", missing, pattern)
	}
	if strings.HasSuffix(out, "/*") {
		v, ok := params["*"]
		if !ok || v == "" {
			return "", NewInternalError("no value for the * parameter of %s", pattern)
		}
		escaped, err := escapeWildcard(v)
		if err != nil {
			return "", err
		}
		used["*"] = true
		out = strings.TrimSuffix(out, "*") + escaped
	}
	for k := range params {
		if !used[k] {
			return "", NewInternalError("path parameter %q is not in %s", k, pattern)
		}
	}
	return out, nil
}

func escapeWildcard(v string) (string, error) {
	segs := strings.Split(v, "/")
	for i, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", NewUsageError("path %q must be relative, without empty, \".\" or \"..\" segments", v)
		}
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/"), nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
