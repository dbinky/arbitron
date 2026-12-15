// Package restclient is the HTTP client arb uses to call the Arbitron REST
// API under <server>/api/v1. It never retries, never caches, never reads a
// credential from anywhere but its Config, and offers no way to turn TLS
// certificate verification off: trust is the system pool plus an optional
// extra CA.
package restclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
)

// APIPrefix is prepended to every Request.Path.
const APIPrefix = "/api/v1"

// ErrInvalidConfig wraps every error New returns.
var ErrInvalidConfig = errors.New("restclient: invalid config")

// ErrMalformedHealth wraps the error Health returns when a 2xx /health body
// is not an apidto.Health JSON object.
var ErrMalformedHealth = errors.New("restclient: malformed health response")

// Config configures a Client.
type Config struct {
	// BaseURL is the server root, e.g. http://localhost:8080. It must use
	// http or https and must not carry credentials, a query or a fragment.
	BaseURL string
	// CACertPEM is an optional extra trusted CA bundle (PEM), added to the
	// system trust store.
	CACertPEM []byte
	// Token, when non-empty, is sent as "Authorization: Bearer <Token>".
	Token string
	// Transport replaces the default transport (tests, operational scripts).
	// With CACertPEM set it must be an *http.Transport.
	Transport http.RoundTripper
	// Timeout bounds each request; zero means no client-side timeout.
	Timeout time.Duration
}

// Client calls the REST API of one server.
type Client struct {
	base  string
	token string
	http  *http.Client
	// ws dials event streams with the same server, trust and token as HTTP.
	ws *wsDialer
}

// Request is one REST call. Path is relative to /api/v1, starts with "/" and
// is already escaped (arbcli escapes path parameters).
type Request struct {
	Method, Path string
	Query        url.Values
	Body         []byte
}

// Response is the raw result of a call. Envelope is the decoded flat REST
// error envelope for non-2xx responses whose body is one, else nil. Status is
// authoritative even when the body is empty, HTML or malformed.
type Response struct {
	Status   int
	Body     []byte
	Envelope *ErrorEnvelope
}

// ErrorEnvelope is the flat REST error body written by
// adapter/http/errors.go:WriteError.
type ErrorEnvelope struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// UnreachableError reports a transport failure. URL is the request URL that
// was tried, without its query string.
type UnreachableError struct {
	URL string
	Err error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("cannot reach server at %s: %v", e.URL, e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// New validates cfg and builds a Client.
func New(cfg Config) (*Client, error) {
	base, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	rt, err := transportFor(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{
		base:  base,
		token: cfg.Token,
		http:  &http.Client{Transport: rt, Timeout: cfg.Timeout, CheckRedirect: noRedirect},
		ws:    newWSDialer(base, rt, cfg.Token),
	}, nil
}

// BaseURL returns the normalized server root (no trailing slash, no /api/v1).
func (c *Client) BaseURL() string { return c.base }

// Do sends one request. Transport failures return *UnreachableError; a
// cancelled or expired ctx returns ctx.Err(). Any HTTP status is a Response.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	if req.Method == "" {
		return nil, errors.New("restclient: request method is empty")
	}
	if !strings.HasPrefix(req.Path, "/") {
		return nil, fmt.Errorf("restclient: request path %q must start with /", req.Path)
	}
	tried := c.base + APIPrefix + req.Path
	target := tried
	if len(req.Query) > 0 {
		target += "?" + req.Query.Encode()
	}
	var body io.Reader
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	hreq, err := http.NewRequestWithContext(ctx, req.Method, target, body)
	if err != nil {
		return nil, fmt.Errorf("restclient: build request for %s: %w", tried, err)
	}
	hreq.Header.Set("Accept", "application/json")
	if req.Body != nil {
		if json.Valid(req.Body) {
			hreq.Header.Set("Content-Type", "application/json")
		} else {
			hreq.Header.Set("Content-Type", "application/octet-stream")
		}
	}
	if c.token != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.token)
	}
	hresp, err := c.http.Do(hreq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &UnreachableError{URL: tried, Err: innerURLError(err)}
	}
	defer hresp.Body.Close()
	data, err := io.ReadAll(hresp.Body)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &UnreachableError{URL: tried, Err: err}
	}
	resp := &Response{Status: hresp.StatusCode, Body: data}
	if hresp.StatusCode < 200 || hresp.StatusCode > 299 {
		resp.Envelope = decodeEnvelope(data)
	}
	return resp, nil
}

// Health calls GET /api/v1/health. A non-2xx status returns the Response and
// a nil error (the caller maps the status); a 2xx body that is not a JSON
// object returns an error wrapping ErrMalformedHealth together with the
// Response. A missing apiVersion decodes as 0; callers that must tell
// "missing" from 0 inspect Response.Body.
func (c *Client) Health(ctx context.Context) (apidto.Health, *Response, error) {
	resp, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/health"})
	if err != nil {
		return apidto.Health{}, nil, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return apidto.Health{}, resp, nil
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return apidto.Health{}, resp, fmt.Errorf("%w: expected a JSON object", ErrMalformedHealth)
	}
	var h apidto.Health
	if err := json.Unmarshal(trimmed, &h); err != nil {
		return apidto.Health{}, resp, fmt.Errorf("%w: %v", ErrMalformedHealth, err)
	}
	return h, resp, nil
}

func normalizeBaseURL(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: base URL is empty", ErrInvalidConfig)
	}
	u, err := url.Parse(raw)
	if err != nil {
		// The raw value is not echoed: it may carry credentials.
		return "", fmt.Errorf("%w: base URL is not a valid URL", ErrInvalidConfig)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: base URL must not contain credentials", ErrInvalidConfig)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%w: base URL scheme must be http or https", ErrInvalidConfig)
	}
	if u.Host == "" {
		return "", fmt.Errorf("%w: base URL has no host", ErrInvalidConfig)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%w: base URL must not have a query or fragment", ErrInvalidConfig)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/"), nil
}

func transportFor(cfg Config) (http.RoundTripper, error) {
	if len(cfg.CACertPEM) == 0 {
		if cfg.Transport != nil {
			return cfg.Transport, nil
		}
		return http.DefaultTransport.(*http.Transport).Clone(), nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(cfg.CACertPEM) {
		return nil, fmt.Errorf("%w: CA certificate contains no PEM certificate", ErrInvalidConfig)
	}
	base := cfg.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	t, ok := base.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("%w: an extra CA certificate needs an *http.Transport, got %T", ErrInvalidConfig, base)
	}
	t = t.Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	return t, nil
}

// noRedirect stops the client at the first 3xx so the response is returned
// as is. The REST API never redirects, and Go's default policy would still
// forward Authorization to another port or scheme of the same host.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func innerURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func decodeEnvelope(body []byte) *ErrorEnvelope {
	var env ErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	if env.Error == "" && env.Code == "" {
		return nil
	}
	return &env
}
