package apidto

// APIVersion is the REST API compatibility version reported by
// GET /api/v1/health. It starts at 1 and is bumped only when REST changes
// incompatibly; MCP-only changes (phase 5) do not bump it.
const APIVersion = 1

// Health is the GET /api/v1/health response.
type Health struct {
	Status     string `json:"status"`
	Version    string `json:"version"`
	APIVersion int    `json:"apiVersion"`
}
