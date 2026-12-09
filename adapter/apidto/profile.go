package apidto

// FollowTarget is the catalog provider/tier a following profile tracks.
type FollowTarget struct {
	Provider string `json:"provider"`
	Tier     string `json:"tier"`
}

// Profile is the REST projection of a stored model profile.
type Profile struct {
	Alias         string        `json:"alias"`
	SelectionMode string        `json:"selectionMode"`
	FollowTarget  *FollowTarget `json:"followTarget,omitempty"`
	Revision      int64         `json:"revision"`
	Kind          string        `json:"kind"`
	ConnectionRef string        `json:"connectionRef,omitempty"`
	Model         string        `json:"model,omitempty"`
	Backend       string        `json:"backend,omitempty"`
	AllowedTools  []string      `json:"allowedTools,omitempty"`
	ContextWindow string        `json:"contextWindow,omitempty"`
	Effort        string        `json:"effort,omitempty"`
}

// ProfileEffective is the floored, runtime-effective axis view echoed on a write.
type ProfileEffective struct {
	ContextWindow string `json:"contextWindow"`
	Effort        string `json:"effort"`
}

// ProfileMutation is the result of a profile create or update.
type ProfileMutation struct {
	Status    string           `json:"status"`
	Profile   Profile          `json:"profile"`
	Effective ProfileEffective `json:"effective"`
}

// ProfileDeleteResult is the result of a profile delete.
type ProfileDeleteResult struct {
	Status string `json:"status"`
	Alias  string `json:"alias"`
}

// ModelCapability is a per-model override inside a backend capability.
type ModelCapability struct {
	ContextTiers []string          `json:"contextTiers,omitempty"`
	EffortLevels []string          `json:"effortLevels,omitempty"`
	EffortFloor  map[string]string `json:"effortFloor,omitempty"`
}

// BackendCapability lists the axis values a backend accepts.
type BackendCapability struct {
	Backend        string                     `json:"backend"`
	ContextTiers   []string                   `json:"contextTiers,omitempty"`
	EffortLevels   []string                   `json:"effortLevels,omitempty"`
	ModelOverrides map[string]ModelCapability `json:"modelOverrides,omitempty"`
}

// CapabilityRules maps a backend name to its capability.
type CapabilityRules map[string]BackendCapability
