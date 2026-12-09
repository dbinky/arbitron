package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/arbitron/arbitron/adapter/restclient"
)

// fakeFS is an in-memory readFile. Paths absent from files return
// fs.ErrNotExist; paths in fail return that error.
type fakeFS struct {
	files map[string]string
	fail  map[string]error
	reads []string
}

func (f *fakeFS) readFile(path string) ([]byte, error) {
	f.reads = append(f.reads, path)
	if err, ok := f.fail[path]; ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	if s, ok := f.files[path]; ok {
		return []byte(s), nil
	}
	return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

const xdgConfig = "/xdg/arb/config.yaml"

func TestSelectServerPrecedence(t *testing.T) {
	config := "server: http://config.invalid:7000\nca_cert: /cfg/ca.pem\n"
	cases := []struct {
		name             string
		flagServer, flCA string
		env              map[string]string
		wantURL, wantCA  string
		wantSource       string
	}{
		{"flag beats env and config", "http://flag.invalid:1/", "/flag/ca.pem",
			map[string]string{"ARB_SERVER": "http://env.invalid:2", "ARB_CA_CERT": "/env/ca.pem", "XDG_CONFIG_HOME": "/xdg"},
			"http://flag.invalid:1", "/flag/ca.pem", ServerFromFlag},
		{"env beats config", "", "",
			map[string]string{"ARB_SERVER": "https://env.invalid:2", "ARB_CA_CERT": "/env/ca.pem", "XDG_CONFIG_HOME": "/xdg"},
			"https://env.invalid:2", "/env/ca.pem", ServerFromEnv},
		{"config beats default", "", "",
			map[string]string{"XDG_CONFIG_HOME": "/xdg"},
			"http://config.invalid:7000", "/cfg/ca.pem", ServerFromConfig},
		{"flag server with config CA", "http://flag.invalid:1", "",
			map[string]string{"XDG_CONFIG_HOME": "/xdg"},
			"http://flag.invalid:1", "/cfg/ca.pem", ServerFromFlag},
		{"default when nothing set", "", "",
			map[string]string{"XDG_CONFIG_HOME": "/empty"},
			DefaultServerURL, "", ServerFromDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFS{files: map[string]string{xdgConfig: config}}
			sel, err := SelectServer(tc.flagServer, tc.flCA, envOf(tc.env), f.readFile)
			if err != nil {
				t.Fatalf("SelectServer: %v", err)
			}
			want := ServerSelection{URL: tc.wantURL, CACertPath: tc.wantCA, Source: tc.wantSource}
			if sel != want {
				t.Fatalf("got %+v, want %+v", sel, want)
			}
		})
	}
}

func TestSelectServerSkipsConfigWhenFlagsDecide(t *testing.T) {
	cases := []struct {
		name, server, ca string
		env              map[string]string
		want             ServerSelection
	}{
		{"flags", "http://flag.invalid:1", "/flag/ca.pem", nil,
			ServerSelection{"http://flag.invalid:1", "/flag/ca.pem", ServerFromFlag}},
		{"environment", "", "", map[string]string{EnvServer: "https://env.invalid", EnvCACert: "relative.pem"},
			ServerSelection{"https://env.invalid", "relative.pem", ServerFromEnv}},
		{"mixed", "https://flag.invalid/root/", "", map[string]string{EnvCACert: "relative.pem"},
			ServerSelection{"https://flag.invalid/root", "relative.pem", ServerFromFlag}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFS{files: map[string]string{xdgConfig: "server: [broken"}}
			env := map[string]string{"XDG_CONFIG_HOME": "/xdg"}
			for k, v := range tc.env {
				env[k] = v
			}
			sel, err := SelectServer(tc.server, tc.ca, envOf(env), f.readFile)
			if err != nil || sel != tc.want || len(f.reads) != 0 {
				t.Fatalf("sel=%+v err=%v reads=%v", sel, err, f.reads)
			}
		})
	}
}

func TestConfigPathXDGAndHome(t *testing.T) {
	if got := ConfigPath(envOf(map[string]string{"XDG_CONFIG_HOME": "/x", "HOME": "/h"})); got != filepath.Join("/x", "arb", "config.yaml") {
		t.Fatalf("XDG set: %q", got)
	}
	if got := ConfigPath(envOf(map[string]string{"HOME": "/h"})); got != filepath.Join("/h", ".config", "arb", "config.yaml") {
		t.Fatalf("XDG unset: %q", got)
	}
	if got := ConfigPath(envOf(nil)); got != "" {
		t.Fatalf("neither set: %q", got)
	}
}

func TestSelectServerReadsHomeConfigWhenXDGUnset(t *testing.T) {
	f := &fakeFS{files: map[string]string{"/home/u/.config/arb/config.yaml": "server: http://home.invalid:9\nca_cert: certs/ca.pem\n"}}
	sel, err := SelectServer("", "", envOf(map[string]string{"HOME": "/home/u"}), f.readFile)
	if err != nil {
		t.Fatal(err)
	}
	want := ServerSelection{URL: "http://home.invalid:9", CACertPath: "/home/u/.config/arb/certs/ca.pem", Source: ServerFromConfig}
	if sel != want {
		t.Fatalf("got %+v, want %+v", sel, want)
	}
}

func TestSelectServerConfigFileEdgeCases(t *testing.T) {
	env := envOf(map[string]string{"XDG_CONFIG_HOME": "/xdg"})
	cases := []struct {
		name    string
		files   map[string]string
		fail    map[string]error
		wantErr string
		wantURL string
	}{
		{"missing file uses default", nil, nil, "", DefaultServerURL},
		{"empty file uses default", map[string]string{xdgConfig: ""}, nil, "", DefaultServerURL},
		{"malformed YAML", map[string]string{xdgConfig: "server: [broken"}, nil, "config file " + xdgConfig + " is malformed", ""},
		{"unknown key", map[string]string{xdgConfig: "server: http://a.invalid\ntoken: x\n"}, nil, "config file " + xdgConfig + " is malformed", ""},
		{"unreadable", nil, map[string]error{xdgConfig: fs.ErrPermission}, "cannot read config file " + xdgConfig + ": permission denied", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFS{files: tc.files, fail: tc.fail}
			sel, err := SelectServer("", "", env, f.readFile)
			if tc.wantErr == "" {
				if err != nil || sel.URL != tc.wantURL {
					t.Fatalf("sel=%+v err=%v", sel, err)
				}
				return
			}
			var ce *CLIError
			if !errors.As(err, &ce) || ce.Exit != ExitUsage || ce.Code != CodeUsage || !strings.Contains(ce.Message, tc.wantErr) {
				t.Fatalf("err = %v, want USAGE containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestSelectServerRejectsBadURLsWithoutEcho(t *testing.T) {
	const cred = "SYNTHETIC-PW"
	bad := []string{
		"https://user:" + cred + "@example.invalid/x",
		"http://" + cred + "@example.invalid",
		"ftp://example.invalid",
		"example.invalid:8080",
		"http://",
		"http://example.invalid/?" + cred,
		"http://example.invalid/#" + cred,
		"http://user:" + cred + "@[::1",
	}
	for _, raw := range bad {
		for _, src := range []string{"flag", "env", "config"} {
			flag, env, files := "", map[string]string{"XDG_CONFIG_HOME": "/xdg", EnvServer: "http://env.invalid"}, map[string]string{xdgConfig: "server: http://config.invalid\n"}
			switch src {
			case "flag":
				flag = raw
			case "env":
				env["ARB_SERVER"] = raw
			case "config":
				delete(env, EnvServer)
				files[xdgConfig] = "server: \"" + raw + "\"\n"
			}
			f := &fakeFS{files: files}
			_, err := SelectServer(flag, "", envOf(env), f.readFile)
			var ce *CLIError
			if !errors.As(err, &ce) || ce.Exit != ExitUsage {
				t.Fatalf("%s %q: err = %v, want USAGE", src, raw, err)
			}
			label := map[string]string{"flag": "--server", "env": EnvServer, "config": "server in " + xdgConfig}[src]
			if ce.Code != CodeUsage || ce.Status != 0 || !strings.Contains(ce.Message, label) {
				t.Fatalf("%s: diagnostic = %+v, want local USAGE naming %s", src, ce, label)
			}
			if strings.Contains(ce.Message, cred) {
				t.Fatalf("%s %q: message echoes the secret: %q", src, raw, ce.Message)
			}
		}
	}
}

func TestSelectServerNeedsSeams(t *testing.T) {
	if _, err := SelectServer("", "", nil, os.ReadFile); err == nil {
		t.Fatal("nil getenv accepted")
	}
	if _, err := SelectServer("", "", envOf(nil), nil); err == nil {
		t.Fatal("nil readFile accepted")
	}
}

// Exercise local rejection with real files and the actual downstream client:
// accepting a bad config would reach the request sink, not merely a mock hop.
func TestSelectServerRejectsTrailingDocumentsAndRedactsYAMLErrors(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"status":"ok","version":"test","apiVersion":1}`)
	}))
	defer srv.Close()
	cases := []struct{ name, config string }{
		{"second mapping", "server: " + srv.URL + "\n---\nserver: " + srv.URL + "\n"},
		{"second scalar", "server: " + srv.URL + "\n---\nSYNTHETIC-PW\n"},
		{"malformed second document", "server: " + srv.URL + "\n---\n[broken: SYNTHETIC-PW"},
		{"secret scalar", "SYNTHETIC-PW\n"},
		{"secret sequence", "server: [SYNTHETIC-PW]\n"},
		{"secret unknown key", "SYNTHETIC-PW: value\n"},
		{"secret parse error", "server: \"SYNTHETIC-PW\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			getenv := envOf(map[string]string{"XDG_CONFIG_HOME": root, "HOME": root})
			path := filepath.Join(root, "arb", "config.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			sel, err := SelectServer("", "", getenv, os.ReadFile)
			if err == nil {
				client, clientErr := restclient.New(restclient.Config{BaseURL: sel.URL})
				if clientErr == nil {
					_, _, _ = client.Health(context.Background())
				}
				t.Errorf("accepted invalid config: %+v", sel)
			}
			var ce *CLIError
			if !errors.As(err, &ce) || ce.Exit != ExitUsage || ce.Code != CodeUsage || ce.Status != 0 {
				t.Errorf("err = %v, want local USAGE exit 2", err)
			} else {
				var stderr bytes.Buffer
				if err := writeErrorEnvelope(&stderr, ce); err != nil {
					t.Fatal(err)
				}
				var out errorEnvelope
				if err := json.Unmarshal(stderr.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if out.Error.Code != CodeUsage || out.Error.Status != 0 || !strings.Contains(out.Error.Message, path) || !strings.Contains(out.Error.Message, "allowed keys: server, ca_cert") {
					t.Errorf("unexpected diagnostic: %s", &stderr)
				}
				if strings.Contains(stderr.String(), "SYNTHETIC-PW") {
					t.Error("diagnostic echoes config secret")
				}
			}
			if requests.Load() != 0 {
				t.Error("local config rejection sent a request")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.config || !after.ModTime().Equal(before.ModTime()) {
				t.Error("read-only configuration was written")
			}
		})
	}
}

func TestSelectServerExtraCAFromConfig(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/api/v1/health" {
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"status":"ok","version":"config-ca-test","apiVersion":1}`)
	}))
	defer srv.Close()
	root := t.TempDir()
	getenv := envOf(map[string]string{"XDG_CONFIG_HOME": root, "HOME": root})
	path := filepath.Join(root, "arb", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("server: "+srv.URL+"/\nca_cert: ca.pem\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "ca.pem"), cert, 0o600); err != nil {
		t.Fatal(err)
	}
	sel, err := SelectServer("", "", getenv, os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	if sel.URL != srv.URL || sel.Source != ServerFromConfig || sel.CACertPath != filepath.Join(filepath.Dir(path), "ca.pem") {
		t.Fatalf("selection = %+v", sel)
	}
	ca, err := readCACert(sel.CACertPath, os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ca, cert) {
		t.Fatal("CA bytes differ from the real certificate file")
	}
	client, err := restclient.New(restclient.Config{BaseURL: sel.URL, CACertPEM: ca})
	if err != nil {
		t.Fatal(err)
	}
	health, resp, err := client.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != http.StatusOK || health.Status != "ok" || health.Version != "config-ca-test" || health.APIVersion != 1 || requests.Load() != 1 {
		t.Fatalf("health = %+v, response = %+v, requests = %d", health, resp, requests.Load())
	}
}

func TestReadCACert(t *testing.T) {
	f := &fakeFS{files: map[string]string{"/ok.pem": "-----BEGIN CERTIFICATE-----\nAA==\n-----END CERTIFICATE-----\n", "/empty.pem": " \n"}}
	if data, err := readCACert("/ok.pem", f.readFile); err != nil || !strings.HasPrefix(string(data), "-----BEGIN") {
		t.Fatalf("ok: %q %v", data, err)
	}
	for path, want := range map[string]string{"/missing.pem": "cannot read CA certificate /missing.pem: file does not exist", "/empty.pem": "CA certificate /empty.pem is empty"} {
		_, err := readCACert(path, f.readFile)
		var ce *CLIError
		if !errors.As(err, &ce) || ce.Exit != ExitUsage || ce.Message != want {
			t.Fatalf("%s: err = %v, want %q", path, err, want)
		}
	}
}
