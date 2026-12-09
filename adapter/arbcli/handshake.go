package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/restclient"
)

// MinAPIVersion is the oldest server API version arb supports.
const MinAPIVersion = 1

// Handshake calls GET /health once and refuses a server whose apiVersion is
// missing or older than MinAPIVersion (INCOMPATIBLE_SERVER, exit 1, naming
// both versions; "unknown" when absent). A newer server is accepted. The
// decoded health is returned even when the server is incompatible.
func (rc *RunContext) Handshake(ctx context.Context) (apidto.Health, error) {
	if rc.handshook {
		return rc.health, nil
	}
	if err := rc.Connect(ctx); err != nil {
		return apidto.Health{}, err
	}
	h, resp, err := rc.Client.Health(ctx)
	if err != nil {
		if errors.Is(err, restclient.ErrMalformedHealth) {
			return apidto.Health{}, &CLIError{Code: CodeInternal, Message: fmt.Sprintf("server at %s returned a malformed /health response", rc.Server.URL), Status: resp.Status, Exit: ExitError}
		}
		return apidto.Health{}, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return apidto.Health{}, errorFromResponse(resp, rc.Server.URL)
	}
	apiVersion := "unknown"
	if hasJSONKey(resp.Body, "apiVersion") {
		apiVersion = strconv.Itoa(h.APIVersion)
	}
	if apiVersion == "unknown" || h.APIVersion < MinAPIVersion {
		serverVersion := h.Version
		if serverVersion == "" {
			serverVersion = "unknown"
		}
		cliVersion := rc.Env.Version
		if cliVersion == "" {
			cliVersion = "dev"
		}
		return h, &CLIError{
			Code: CodeIncompatibleServer,
			Message: fmt.Sprintf("server at %s reports API version %s (server version %s); arb %s requires API version %d or newer",
				rc.Server.URL, apiVersion, serverVersion, cliVersion, MinAPIVersion),
			Exit: ExitError,
		}
	}
	rc.health = h
	rc.handshook = true
	return h, nil
}

func hasJSONKey(body []byte, key string) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return false
	}
	v, ok := obj[key]
	return ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}
