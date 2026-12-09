package arbcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/restclient"
)

// cliOnlyCommands returns the commands that implement no parity row.
func cliOnlyCommands() []Command {
	return []Command{
		{
			Path:   []string{"version"},
			Marker: MarkerCLIOnly,
			Short:  "Print arb's build metadata and the selected server's version and API version as JSON",
			Run:    runVersionCommand,
		},
		{
			Path:   []string{"commands"},
			Marker: MarkerCLIOnly,
			Short:  "Print the complete arb command inventory as JSON (sends no request)",
			Args: []Arg{
				{Name: "json", Type: TypeBoolean, Description: "Emit the inventory as JSON (the only format; accepted for explicitness)", Source: SourceFlag, Flag: "json", Dest: DestNone},
			},
			Run: runCommandsCommand,
		},
		instanceWatchCommand(),
		systemWatchCommand(),
		checkRefsCommand(),
	}
}

// versionReport is the `arb version` stdout document.
type versionReport struct {
	CLI    versionCLI `json:"cli"`
	Server any        `json:"server"` // versionServer, or "unknown" when the server could not be asked
}

type versionCLI struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
}

type versionServer struct {
	Version    string `json:"version"`
	APIVersion any    `json:"apiVersion"` // int, or "unknown" when the server does not report one
}

// runVersionCommand calls /health exactly once, always prints the CLI build
// metadata, and returns the outcome: nil (supported), INCOMPATIBLE_SERVER
// (exit 1), UNREACHABLE (exit 6), a status-derived error, or INTERNAL (exit 1).
func runVersionCommand(ctx context.Context, rc *RunContext, _ []string) error {
	report := versionReport{
		CLI:    versionCLI{Version: rc.Env.Version, Commit: rc.Env.Commit, Date: rc.Env.Date},
		Server: "unknown",
	}
	var failure error
	if cerr := rc.Connect(ctx); cerr != nil {
		// Server selection failed (bad --server, CA file or config): nothing
		// was sent; the CLI half of the report is still printed.
		failure = cerr
	} else {
		health, resp, err := rc.Client.Health(ctx)
		failure = versionOutcome(rc, health, resp, err, &report)
	}
	body, merr := json.Marshal(report)
	if merr != nil {
		return NewInternalError("encode version report: %s", merr)
	}
	if werr := WriteJSONValue(rc.jsonOut(), body, rc.Terminal); werr != nil {
		return NewInternalError("write version report: %s", werr)
	}
	return failure
}

func versionOutcome(rc *RunContext, health apidto.Health, resp *restclient.Response, err error, report *versionReport) error {
	if resp != nil && (resp.Status < 200 || resp.Status > 299) {
		return rc.Emit(resp, "")
	}
	if err != nil {
		var unreachable *restclient.UnreachableError
		if errors.As(err, &unreachable) {
			return &CLIError{Code: CodeUnreachable, Message: "server unreachable at " + unreachable.URL, Exit: ExitUnavailable}
		}
		status := 0
		if resp != nil {
			status = resp.Status
		}
		return &CLIError{Code: CodeInternal, Message: "unparseable /health response", Status: status, Exit: ExitError}
	}
	server := versionServer{Version: health.Version, APIVersion: health.APIVersion}
	if server.Version == "" {
		server.Version = "unknown"
	}
	if health.APIVersion <= 0 {
		server.APIVersion = "unknown"
	}
	report.Server = server
	if health.APIVersion < MinAPIVersion {
		return &CLIError{
			Code: CodeIncompatibleServer,
			Message: fmt.Sprintf("server %s reports API version %v; arb %s requires API version %d or newer",
				server.Version, server.APIVersion, rc.Env.Version, MinAPIVersion),
			Status: resp.Status,
			Exit:   ExitError,
		}
	}
	return nil
}

// inventoryEntry is one element of `arb commands --json` (field names pinned
// by README and the golden test).
type inventoryEntry struct {
	Path        string                `json:"path"`
	Description string                `json:"description"`
	Tool        string                `json:"tool"`
	Marker      string                `json:"marker"`
	Positionals []inventoryPositional `json:"positionals"`
	Flags       []inventoryFlag       `json:"flags"`
	Inputs      []inventoryInput      `json:"inputs"`
}

type inventoryPositional struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type inventoryFlag struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
}

// inventoryInput describes a non-flag input source: a document, file content,
// a secret (file/stdin/environment) or typed trigger inputs.
type inventoryInput struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Flags    []string `json:"flags"`
	Env      string   `json:"env"`
	Required bool     `json:"required"`
}

func runCommandsCommand(_ context.Context, rc *RunContext, _ []string) error {
	body, err := json.Marshal(commandInventory(CommandTable()))
	if err != nil {
		return NewInternalError("encode command inventory: %s", err)
	}
	// The inventory is static (generated from the command table, no runtime
	// values), so it bypasses credential filtering: a short credential such as
	// "true" must not corrupt its booleans.
	if err := WriteJSONValue(rc.rawOut(), body, rc.Terminal); err != nil {
		return NewInternalError("write command inventory: %s", err)
	}
	return nil
}

// commandInventory renders the command table, in table order.
func commandInventory(table []Command) []inventoryEntry {
	out := make([]inventoryEntry, 0, len(table))
	for _, c := range table {
		e := inventoryEntry{
			Path:        strings.Join(c.Path, " "),
			Description: c.Short,
			Tool:        c.Tool,
			Marker:      string(c.Marker),
			Positionals: []inventoryPositional{},
			Flags:       []inventoryFlag{},
			Inputs:      []inventoryInput{},
		}
		for _, g := range GlobalFlags() {
			e.Flags = append(e.Flags, inventoryFlag{Name: g.Name, Type: g.Type, Required: g.Required, Description: g.Description})
		}
		for _, a := range c.Args {
			switch a.Source {
			case SourcePositional:
				e.Positionals = append(e.Positionals, inventoryPositional{Name: a.Name, Description: a.Description, Required: a.Required})
			case SourceFlag, SourceWindow:
				e.Flags = append(e.Flags, inventoryFlag{Name: inventoryFlagName(a), Type: inventoryFlagType(a), Required: a.Required, Description: a.Description})
			case SourceDocument:
				e.Flags = append(e.Flags, inventoryFlag{Name: argFlagName(a), Type: "file", Required: a.Required, Description: a.Description})
				e.Inputs = append(e.Inputs, inventoryInput{Name: a.Name, Kind: "document", Flags: []string{argFlagName(a)}, Env: "", Required: a.Required})
			case SourceContent:
				e.Flags = append(e.Flags, inventoryFlag{Name: argFlagName(a), Type: "file", Required: false, Description: a.Description})
				e.Inputs = append(e.Inputs, inventoryInput{Name: a.Name, Kind: "content", Flags: []string{argFlagName(a)}, Env: "", Required: a.Required})
			case SourceURL:
				for _, f := range DerivedFlags(a) {
					e.Flags = append(e.Flags, inventoryFlag{Name: f.Name, Type: f.Type, Required: false, Description: f.Description})
				}
				e.Inputs = append(e.Inputs, inventoryInput{Name: a.Name, Kind: "url", Flags: []string{argFlagName(a), argFlagName(a) + "-file"}, Env: "", Required: a.Required})
			case SourceSecret:
				e.Flags = append(e.Flags, inventoryFlag{Name: argFlagName(a), Type: "file", Required: false, Description: a.Description})
				e.Inputs = append(e.Inputs, inventoryInput{Name: a.Name, Kind: "secret", Flags: []string{argFlagName(a)}, Env: a.EnvVar, Required: a.Required})
			case SourceInputs:
				e.Flags = append(e.Flags,
					inventoryFlag{Name: "input", Type: "key=value", Required: false, Description: "Input as key=value (string value; repeatable; wins over --inputs-json for the same key)"},
					inventoryFlag{Name: "inputs-json", Type: "json", Required: false, Description: "Typed inputs as a JSON object, @file, or - for stdin"},
				)
				e.Inputs = append(e.Inputs, inventoryInput{Name: a.Name, Kind: "inputs", Flags: []string{"input", "inputs-json"}, Env: "", Required: a.Required})
			}
		}
		if c.QuietField != "" {
			e.Flags = append(e.Flags, inventoryFlag{Name: "quiet", Type: TypeBoolean, Required: false, Description: "Print only the " + c.QuietField + " of the result"})
		}
		out = append(out, e)
	}
	return out
}

func inventoryFlagName(a Arg) string {
	if a.Flag != "" {
		return a.Flag
	}
	return FlagName(a.Name)
}

// inventoryFlagType is the value syntax a flag accepts: JSON for object and
// array arguments, RFC 3339 for times, an integer for list windows.
func inventoryFlagType(a Arg) string {
	if a.Source == SourceWindow {
		return TypeInteger
	}
	if a.Conversion == ConvRFC3339 {
		return "rfc3339"
	}
	switch a.Type {
	case TypeObject, TypeArray:
		return "json"
	}
	return a.Type
}
