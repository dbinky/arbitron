package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/require"
)

// runParityCase issues the case to MCP on mw and to REST on rw.
func runParityCase(t *testing.T, c parityCase, mw, rw *parityWorld) (caseInput, parityCapture) {
	t.Helper()
	mIn := c.Build(t, mw)
	rIn := mIn
	if rw != mw {
		rIn = c.Build(t, rw)
	}
	ctx, base := mw.admin, rw.adminURL
	if c.AsUser {
		ctx, base = mw.userCtx, rw.userURL
	}
	var mRead, rRead func() []string
	if !c.Mutates {
		mRead = parityReadObserver(t, c, mw)
		rRead = parityReadObserver(t, c, rw)
	}
	mStarted := time.Now()
	res := callMCPTool(t, mw.mcp, ctx, c.Tool, mIn.Args)
	mEnded := time.Now()
	cp := parityCapture{MCPError: res.IsError, MCPText: mcpText(t, res), SameWorld: rw == mw}
	if c.Tool == "interactive_send_message" && !cp.MCPError {
		var sent struct{ Status, InstanceID string }
		require.NoError(t, decodeParityValue([]byte(cp.MCPText), &sent))
		require.Equal(t, "sent", sent.Status)
		require.Equal(t, mIn.Path["id"], sent.InstanceID)
	}
	if c.Mutates {
		require.NotNil(t, mIn.Observe, "%s: mutating MCP fixture requires durable observer", c.Name)
		mIn.Observe(t, mw)
	} else {
		require.Empty(t, mRead())
	}

	b, err := pickParityBinding(c.Tool, rIn.Role, rIn.Path)
	require.NoError(t, err)
	path, err := expandParityPath(b.Path, rIn.Path)
	require.NoError(t, err)
	q := url.Values{}
	for k, vs := range rIn.Query {
		q[k] = append([]string(nil), vs...)
	}
	if rIn.Legacy {
		require.Equal(t, apiparity.CanonicalQuery, b.Query, "%s: a legacy case needs a canonical binding", c.Name)
		cp.LegacyKind = legacyKindFor(b)
		require.NotEmpty(t, cp.LegacyKind, "%s: no legacy REST-only entry for %s %s", c.Name, b.Method, b.Path)
	} else if b.Query != "" {
		fixed, err := url.ParseQuery(b.Query)
		require.NoError(t, err)
		for k, vs := range fixed {
			q[k] = vs
		}
	}
	target := base + "/api/v1" + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	var body []byte
	contentType := ""
	switch {
	case rIn.RawBody != nil:
		body, contentType = []byte(*rIn.RawBody), "text/plain"
	case rIn.Body != nil:
		body, err = json.Marshal(rIn.Body)
		require.NoError(t, err)
		contentType = "application/json"
	}
	rStarted := time.Now()
	cp.RESTStatus, cp.RESTType, cp.RESTBody = doParityRequest(t, b.Method, target, body, contentType)
	rEnded := time.Now()

	if b.Role == "accept" && cp.RESTStatus == http.StatusAccepted {
		cp.Accepted = true
		var receipt apidto.InteractiveTurnReceipt
		require.NoError(t, json.Unmarshal(cp.RESTBody, &receipt))
		require.True(t, receipt.Accepted)
		require.Equal(t, rIn.Path["id"], receipt.InstanceID)
		require.NotEmpty(t, receipt.TurnID)
		params := map[string]string{"id": receipt.InstanceID, "turnId": receipt.TurnID}
		rb, err := pickParityBinding(c.Tool, "result", params)
		require.NoError(t, err)
		rp, err := expandParityPath(rb.Path, params)
		require.NoError(t, err)
		var result apidto.InteractiveTurnResult
		require.Eventually(t, func() bool {
			status, ctype, raw := doParityRequest(t, rb.Method, base+"/api/v1"+rp, nil, "")
			if status != http.StatusOK || json.Unmarshal(raw, &result) != nil || result.Status == "pending" {
				return false
			}
			cp.RESTStatus, cp.RESTType, cp.RESTBody = status, ctype, raw
			return true
		}, 30*time.Second, 50*time.Millisecond, "%s: accepted turn never finished", c.Name)
		require.Equal(t, receipt.InstanceID, result.InstanceID)
		require.Equal(t, receipt.TurnID, result.TurnID)
		if result.Status == "failed" && result.Error != nil {
			cp.RESTStatus = result.Error.Status
		}
	}
	if c.Mutates {
		require.NotNil(t, rIn.Observe, "%s: mutating REST fixture requires durable observer", c.Name)
		rIn.Observe(t, rw)
	} else {
		require.Empty(t, rRead())
	}
	require.Empty(t, validateParityExpected(c, rIn, cp), "%s: raw output expectations", c.Name)
	if !cp.MCPError {
		cp.MCPAliases = captureAliases(t, c, mIn, mw, []byte(cp.MCPText), mStarted, mEnded)
		cp.RESTAliases = captureAliases(t, c, rIn, rw, cp.RESTBody, rStarted, rEnded)
	}
	return rIn, cp
}

func doParityRequest(t *testing.T, method, target string, body []byte, contentType string) (int, string, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, target, r)
	require.NoError(t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header.Get("Content-Type"), raw
}

var parityPathParam = regexp.MustCompile(`\{([^}:]+)(?::[^}]*)?\}`)

// expandParityPath substitutes {param} and a trailing * (segment-escaped).
func expandParityPath(pattern string, params map[string]string) (string, error) {
	var missing []string
	out := parityPathParam.ReplaceAllStringFunc(pattern, func(m string) string {
		name := parityPathParam.FindStringSubmatch(m)[1]
		v, ok := params[name]
		if !ok {
			missing = append(missing, name)
			return m
		}
		return url.PathEscape(v)
	})
	if strings.HasSuffix(out, "/*") {
		v, ok := params["*"]
		if !ok {
			missing = append(missing, "*")
		} else {
			segs := strings.Split(v, "/")
			for i := range segs {
				segs[i] = url.PathEscape(segs[i])
			}
			out = strings.TrimSuffix(out, "*") + strings.Join(segs, "/")
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("missing path parameters %v for %s", missing, pattern)
	}
	return out, nil
}

// pickParityBinding returns the first binding with role whose path
// parameters are all supplied.
func pickParityBinding(tool, role string, params map[string]string) (apiparity.Binding, error) {
	row, ok := apiparity.Lookup(tool)
	if !ok {
		return apiparity.Binding{}, fmt.Errorf("no parity row for %s", tool)
	}
	for _, b := range row.REST {
		if b.Role != role {
			continue
		}
		if _, err := expandParityPath(b.Path, params); err == nil {
			return b, nil
		}
	}
	return apiparity.Binding{}, fmt.Errorf("%s has no %q binding whose parameters are all in %v", tool, role, params)
}

func legacyKindFor(b apiparity.Binding) apiparity.ResultKind {
	for _, ro := range apiparity.RESTOnlyRoutes() {
		if ro.Method != b.Method || ro.Path != b.Path {
			continue
		}
		for _, k := range []apiparity.ResultKind{apiparity.ResultLegacyRaw, apiparity.ResultLegacyNoContent, apiparity.ResultLegacyJSON} {
			if strings.HasPrefix(ro.Reason, string(k)+": ") {
				return k
			}
		}
	}
	return ""
}
