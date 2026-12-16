package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	configadapter "github.com/arbitron/arbitron/adapter/config"
	"github.com/arbitron/arbitron/adapter/renderreview"
)

// newConfigCmd is `arbitron config`, the config-inspection commands.
func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect the configuration serve would use",
	}
	cmd.AddCommand(newConfigResolveCmd())
	return cmd
}

// resolvedConfig is what `arbitron config resolve` prints: the settings an
// operator script needs to bind a server, and nothing else (no secret a
// config can hold is ever part of it).
type resolvedConfig struct {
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
	// Layout.Browser is the browser serve's layout renderer starts: the
	// configured layout.browserpath, or the one it detects on its PATH; empty
	// when there is none (serve still starts). promote-prod.sh matches the
	// server's resident browser against it (decision 0074).
	Layout struct {
		Browser string `json:"browser"`
	} `json:"layout"`
}

// newConfigResolveCmd is `arbitron config resolve`: the server's own loader,
// run against this process's --config, ARBITRON_CONFIG, HOME, working
// directory and ARBITRON_* environment, exactly as `serve` would read them.
// Run it with a server's arguments and environment to learn what that server
// uses, or with a unit's next-start environment to learn what its restart
// will use. It accepts serve's arguments (--mcp-stdio, and the trailing
// arguments serve ignores) so a server's command line replays as is.
//
// It reports only what exists and writes nothing: a missing config or
// workspace is refused (serve would create them; predicting that is not
// resolve's job), as is an address serve cannot listen on. A config the
// loader rejects is reported without the loader's message, which can quote
// config values.
func newConfigResolveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Print, as JSON, the address, database, workspace, hold flag, auth mode and layout browser serve would use",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := configPathFromCmd(cmd)
			if err != nil {
				return err
			}
			// serve checks the path as written; the loader's file provider
			// reads it cleaned. Both must name the existing file.
			for _, p := range []string{path, filepath.Clean(path)} {
				if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
					return fmt.Errorf("config %s does not exist as a file (serve would create a default one)", p)
				}
			}
			path = filepath.Clean(path)
			cfg, err := configadapter.LoadExisting(path)
			var ambiguous *configadapter.AmbiguousKeysError
			var envConflict *configadapter.EnvConflictError
			if errors.As(err, &ambiguous) || errors.As(err, &envConflict) {
				return fmt.Errorf("config %s: %w", path, err)
			}
			if err != nil {
				return fmt.Errorf("config %s cannot be loaded as serve would load it (run serve for the loader's message, which can quote config values)", path)
			}
			if cfg.Server.Port == 0 {
				return fmt.Errorf("config %s sets server.port 0: the kernel picks the port, so the endpoint is indeterminate", path)
			}
			if cfg.Server.Port < 0 || cfg.Server.Port > 65535 {
				return fmt.Errorf("config %s: serve cannot listen on port %d", path, cfg.Server.Port)
			}
			// serve listens on "host:port"; a host that does not form an
			// address there (an unbracketed IPv6 host) fails at its start.
			if _, _, err := net.SplitHostPort(fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)); err != nil || !hostSyntax(cfg.Server.Host) {
				// Named, not quoted: a mistaken value can carry a credential.
				return fmt.Errorf("config %s: serve cannot listen on its server.host", path)
			}
			// A connection string does not name the backing file directly.
			if cfg.Database.Path == ":memory:" {
				return fmt.Errorf("config %s: database.path is SQLite's in-memory database, not a file", path)
			}
			if strings.HasPrefix(cfg.Database.Path, "file:") || strings.Contains(cfg.Database.Path, "?") {
				return fmt.Errorf("config %s: database.path is a SQLite connection string, not a file path", path)
			}
			ws, err := existingWorkspace(cfg.Workspace.Path)
			if err != nil {
				return err
			}
			var r resolvedConfig
			r.Config = path
			r.Server.Host = cfg.Server.Host
			r.Server.Port = cfg.Server.Port
			r.Server.TLS = cfg.Server.TLS.Enabled
			r.Database.Path = cfg.Database.Path
			r.Workspace.Path = ws
			r.Queue.HoldFlagPath = cfg.Queue.HoldFlagPath
			r.Auth.Mode = cfg.Auth.Mode
			if b, err := renderreview.DetectBrowser(cfg.Layout.BrowserPath); err == nil {
				r.Layout.Browser = b
			}
			// JSON replaces bytes that are not UTF-8, which would name
			// another file.
			for name, v := range map[string]string{"config": r.Config, "server.host": r.Server.Host, "database.path": r.Database.Path,
				"workspace.path": r.Workspace.Path, "queue.holdflagpath": r.Queue.HoldFlagPath, "auth.mode": r.Auth.Mode,
				"layout.browser": r.Layout.Browser} {
				if !utf8.ValidString(v) {
					return fmt.Errorf("config %s: %s is not valid UTF-8, so JSON cannot carry it exactly", path, name)
				}
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			return enc.Encode(r)
		},
	}
	// serve's flag, accepted so its command line replays; inspection
	// ignores it.
	cmd.Flags().Bool("mcp-stdio", false, "accepted for serve's command line; ignored")
	return cmd
}

// existingWorkspace is the workspace root as serve's canonicalWorkspacePath
// spells it (absolute, symlinks resolved), for a root that already exists as
// a directory; resolve creates nothing.
func existingWorkspace(p string) (string, error) {
	if p == "" {
		return "", errors.New("workspace.path is empty")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", errors.New("workspace.path cannot be made absolute")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(resolved); err == nil && !fi.IsDir() {
			err = errors.New("a file")
		}
	}
	if err != nil {
		// Named, not quoted: a mistaken value can carry a credential.
		return "", errors.New("workspace.path is not an existing directory (serve would create it; resolve does not)")
	}
	return resolved, nil
}

// hostSyntax reports whether h is empty (every interface), an IP address, or
// a DNS host name (letters, digits, hyphens and dots), decided without a
// lookup.
func hostSyntax(h string) bool {
	if h == "" || net.ParseIP(h) != nil {
		return true
	}
	// serve formats "host:port", so an IPv6 host arrives bracketed.
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		_, err := netip.ParseAddr(h[1 : len(h)-1])
		return err == nil
	}
	if len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
