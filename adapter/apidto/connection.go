package apidto

// Connection is the secret-safe REST projection of a provider connection:
// metadata only, URL credentials redacted, never the API key.
type Connection struct {
	Name     string            `json:"name"`
	Provider string            `json:"provider"`
	BaseURL  string            `json:"baseUrl"`
	Extras   map[string]string `json:"extras,omitempty"`
}

// ConnectionMutation is the create/update result.
type ConnectionMutation struct {
	Status     string     `json:"status"`
	Connection Connection `json:"connection"`
}

// ConnectionDeleteResult is the delete result.
type ConnectionDeleteResult struct {
	Status     string `json:"status"`
	Connection string `json:"connection"`
}

// FactView is one capability fact: support is "supported", "unsupported" or "unknown".
type FactView struct {
	Support  string `json:"support"`
	Evidence string `json:"evidence,omitempty"`
}

// LimitView is a token limit; Known=false means unknown.
type LimitView struct {
	Known    bool   `json:"known"`
	Tokens   int    `json:"tokens,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// EffortView lists the efforts known to be supported on one axis.
type EffortView struct {
	Known    bool     `json:"known"`
	Levels   []string `json:"levels"`
	Evidence string   `json:"evidence,omitempty"`
}

// DiscoveredModel is one listed model with its known/unknown facts.
type DiscoveredModel struct {
	ID              string                `json:"id"`
	Family          string                `json:"family"`
	Tasks           map[string]FactView   `json:"tasks"`
	Backends        map[string]FactView   `json:"backends"`
	ContextTokens   LimitView             `json:"contextTokens"`
	OutputTokens    LimitView             `json:"outputTokens"`
	Efforts         map[string]EffortView `json:"efforts"`
	Reasoning       FactView              `json:"reasoning"`
	RequestSettings map[string]FactView   `json:"requestSettings"`
}

// DiscoveryView is the per-connection model discovery result.
type DiscoveryView struct {
	Connection       string            `json:"connection"`
	Provider         string            `json:"provider"`
	ListingSupported bool              `json:"listingSupported"`
	Note             string            `json:"note"`
	Models           []DiscoveredModel `json:"models"`
}
