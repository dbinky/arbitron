package apidto

// SystemSettings is the public settings projection. CatalogURL retains the
// legacy REST value; TeamsWebhookURL is redacted.
type SystemSettings struct {
	CatalogURL      string `json:"catalogUrl"`
	TeamsWebhookURL string `json:"teamsWebhookUrl"`
	TeamsConfigured bool   `json:"teamsConfigured"`
}

// SystemConfig is the redacted configuration allow-list.
type SystemConfig struct {
	Server    SystemServer    `json:"server"`
	Database  SystemDatabase  `json:"database"`
	Workspace SystemWorkspace `json:"workspace"`
	LLM       SystemLLM       `json:"llm"`
	Logging   SystemLogging   `json:"logging"`
	Tracing   SystemTracing   `json:"tracing"`
	Queue     SystemQueue     `json:"queue"`
	Teams     SystemTeams     `json:"teams"`
	Auth      SystemAuth      `json:"auth"`
	Backends  []SystemBackend `json:"backends,omitempty"`
}

// SystemServer is the server listen configuration.
type SystemServer struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	PublicBaseURL string `json:"publicBaseUrl"`
}

// SystemDatabase reports whether a database path is configured.
type SystemDatabase struct {
	Configured bool `json:"configured"`
}

// SystemWorkspace is the workspace root.
type SystemWorkspace struct {
	Path string `json:"path"`
}

// SystemLLM carries the provider and redacted API key.
type SystemLLM struct {
	Provider string `json:"provider"`
	APIKey   string `json:"apiKey"`
}

// SystemLogging is the logging configuration.
type SystemLogging struct {
	Level string `json:"level"`
	File  string `json:"file"`
}

// SystemTracing is the tracing configuration.
type SystemTracing struct {
	Enabled   bool   `json:"enabled"`
	ExportDir string `json:"exportDir"`
}

// SystemQueue carries queue caps and live counts.
type SystemQueue struct {
	GlobalCap    int `json:"globalCap"`
	PerUserCap   int `json:"perUserCap"`
	RunningCount int `json:"runningCount"`
	QueuedCount  int `json:"queuedCount"`
	WaitingCount int `json:"waitingCount"`
}

// SystemTeams carries the Teams alert state and redacted URL.
type SystemTeams struct {
	Enabled    bool   `json:"enabled"`
	WebhookURL string `json:"webhookUrl"`
}

// SystemAuth is the auth mode and OIDC configuration state.
type SystemAuth struct {
	Mode           string `json:"mode"`
	OIDCConfigured bool   `json:"oidcConfigured"`
}

// SystemBackend is one backend readiness verdict.
type SystemBackend struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// QueueConfig is the queue cap update response.
type QueueConfig struct {
	GlobalCap  int `json:"globalCap"`
	PerUserCap int `json:"perUserCap"`
}

// TeamsConfig is the Teams update response with a redacted URL.
type TeamsConfig struct {
	Enabled    bool   `json:"enabled"`
	WebhookURL string `json:"webhookUrl"`
}
