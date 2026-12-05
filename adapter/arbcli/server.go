package arbcli

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Environment variables arb reads.
const (
	EnvServer = "ARB_SERVER"
	EnvCACert = "ARB_CA_CERT"
	EnvToken  = "ARB_TOKEN"
	EnvAPIKey = "ARB_API_KEY"
)

// DefaultServerURL matches the server's default local address.
const DefaultServerURL = "http://localhost:8080"

// ServerSelection.Source values.
const (
	ServerFromFlag    = "flag"
	ServerFromEnv     = "env"
	ServerFromConfig  = "config"
	ServerFromDefault = "default"
)

// ServerSelection is the server one invocation talks to.
type ServerSelection struct {
	// URL is the normalized server root: http or https, no credentials,
	// query, fragment or trailing slash.
	URL string
	// CACertPath is the extra CA certificate file, or "" for none.
	CACertPath string
	// Source says where URL came from: flag, env, config or default.
	Source string
}

// fileConfig is the whole arb config file. arb never writes it.
type fileConfig struct {
	Server string `yaml:"server"`
	CACert string `yaml:"ca_cert"`
}

// ConfigPath returns $XDG_CONFIG_HOME/arb/config.yaml, else
// $HOME/.config/arb/config.yaml, else "" when neither variable is set.
func ConfigPath(getenv func(string) string) string {
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "arb", "config.yaml")
	}
	if h := getenv("HOME"); h != "" {
		return filepath.Join(h, ".config", "arb", "config.yaml")
	}
	return ""
}

// SelectServer applies the precedence --server > ARB_SERVER > config
// "server" > DefaultServerURL, and --ca-cert > ARB_CA_CERT > config
// "ca_cert" for the extra CA. The config file is read only when a value is
// still missing; a missing file means defaults. URL diagnostics never echo
// the supplied URL, which might hold credentials.
func SelectServer(flagServer, flagCA string, getenv func(string) string, readFile func(string) ([]byte, error)) (ServerSelection, error) {
	if getenv == nil || readFile == nil {
		return ServerSelection{}, NewInternalError("SelectServer needs getenv and readFile")
	}
	var sel ServerSelection
	raw, label := "", ""
	switch {
	case flagServer != "":
		raw, label, sel.Source = flagServer, "--server", ServerFromFlag
	case getenv(EnvServer) != "":
		raw, label, sel.Source = getenv(EnvServer), EnvServer, ServerFromEnv
	}
	caPath := flagCA
	if caPath == "" {
		caPath = getenv(EnvCACert)
	}
	if raw == "" || caPath == "" {
		path := ConfigPath(getenv)
		cfg, err := loadConfigFile(path, readFile)
		if err != nil {
			return ServerSelection{}, err
		}
		if raw == "" && cfg.Server != "" {
			raw, label, sel.Source = cfg.Server, "server in "+path, ServerFromConfig
		}
		if caPath == "" && cfg.CACert != "" {
			caPath = cfg.CACert
			if !filepath.IsAbs(caPath) {
				caPath = filepath.Join(filepath.Dir(path), caPath)
			}
		}
	}
	if raw == "" {
		raw, label, sel.Source = DefaultServerURL, "default server", ServerFromDefault
	}
	u, err := normalizeServerURL(raw, label)
	if err != nil {
		return ServerSelection{}, err
	}
	sel.URL, sel.CACertPath = u, caPath
	return sel, nil
}

func loadConfigFile(path string, readFile func(string) ([]byte, error)) (fileConfig, error) {
	if path == "" {
		return fileConfig{}, nil
	}
	data, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileConfig{}, nil
	}
	if err != nil {
		return fileConfig{}, NewUsageError("cannot read config file %s: %s", path, fileErrReason(err))
	}
	var cfg fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return fileConfig{}, NewUsageError("config file %s is malformed (allowed keys: server, ca_cert)", path)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return fileConfig{}, NewUsageError("config file %s must contain exactly one YAML document (allowed keys: server, ca_cert)", path)
	}
	return cfg, nil
}

func normalizeServerURL(raw, label string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", NewUsageError("%s is not a valid URL", label)
	}
	if u.User != nil {
		return "", NewUsageError("%s must not contain credentials (user:password@); arb sends a token only from %s", label, EnvToken)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", NewUsageError("%s must be an http or https URL", label)
	}
	if u.Host == "" {
		return "", NewUsageError("%s has no host", label)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", NewUsageError("%s must not have a query or fragment", label)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/"), nil
}

// readCACert reads the extra CA file named by a ServerSelection.
func readCACert(path string, readFile func(string) ([]byte, error)) ([]byte, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, NewUsageError("cannot read CA certificate %s: %s", path, fileErrReason(err))
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, NewUsageError("CA certificate %s is empty", path)
	}
	return data, nil
}

// fileErrReason drops the path os.ReadFile repeats in its error.
func fileErrReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
