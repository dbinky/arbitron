// Package config defines the domain configuration types for Arbitron.
package config

import (
	"errors"
	"fmt"
)

// Config is the top-level configuration structure for the Arbitron system.
type Config struct {
	Server        ServerConfig
	Database      DatabaseConfig
	Workspace     WorkspaceConfig
	LLM           LLMConfig
	Logging       LoggingConfig
	Tracing       TracingConfig
	Queue         QueueConfig
	Script        ScriptConfig
	Notifications NotificationsConfig
	Profiles      []ProfileConfig
	Auth          AuthConfig
	Samples       SamplesConfig
	// Layout configures automatic workflow arrangement and its rendered review.
	Layout LayoutConfig
	// Runners configures runner limits, probes, transient retries and event retention.
	// Validated by adapter/config.Load before boot.
	Runners RunnersConfig
	// CapabilitiesPath is the path to an optional capability-ruleset override file
	// (profile-editing Phase 2). Empty or a non-existent path falls back to the
	// embedded default ruleset (LoadCapabilityRules treats a missing file as
	// "use the default", not an error). Default: ~/.arbitron/capabilities.yaml.
	CapabilitiesPath string
	// LoadWarnings contains only non-fatal normalization warnings for the root to log.
	LoadWarnings []string
}

// AuthConfig selects the operating mode and holds the org-mode auth settings.
// Local mode (the default) requires none of the sub-configs.
type AuthConfig struct {
	// Mode is "local" (default) or "org". It drives every downstream auth branch:
	// local mode injects a fixed admin identity; org mode validates a session.
	Mode string
	// BootstrapAdmins lists identity subjects/emails provisioned as admins on
	// first login. Declared here so the config shape is complete; CONSUMED in
	// Phase 2 (JIT provisioning). Phase 1 reads but does not enforce it.
	BootstrapAdmins []string
	// RBAC holds the role-based-access-control settings (auth mode only). With
	// an empty GroupClaim and no Leads, every authenticated user is a member of
	// the single DefaultGroup — the deployment behaves as one shared workspace
	// with administrators. CONSUMED by the group-resolution helper and the
	// provisioner/middleware (RBAC Phase 1).
	RBAC    RBACConfig
	OIDC    OIDCConfig
	Session SessionConfig
	// Edge holds the edge-trusted-SSO settings (auth mode `edge` only).
	Edge EdgeConfig
}

// EdgeConfig configures edge-trusted SSO (auth.mode == "edge"). Both fields are
// REQUIRED when Mode == "edge". No secret lives here: verification uses the
// edge proxy's PUBLIC signing keys discovered from TeamDomain. See the
// org-readiness Phase 1 design.
type EdgeConfig struct {
	// TeamDomain is the Cloudflare Access team domain, e.g.
	// "https://acme.cloudflareaccess.com". It is BOTH the JWKS source
	// (/cdn-cgi/access/certs) and the expected token issuer (iss).
	TeamDomain string
	// Audiences is the set of application AUD tag(s) to accept. A token whose
	// aud is not in this set is rejected.
	Audiences []string
}

// RBACConfig configures department-based RBAC (auth mode only). It is the
// load-time shape; adapter/config maps it into the resolution-time
// identity.GroupConfig (kept separate so domain/config imports nothing from
// domain/identity).
type RBACConfig struct {
	// GroupClaim is the token claim name carrying a user's group membership.
	// Empty ("") means no claim is read and every user falls back to the default
	// group only.
	GroupClaim string
	// DefaultGroup is the sentinel department for claimless users. Defaults to
	// "default".
	DefaultGroup string
	// Leads maps a department name to the identifiers (subjects and/or emails) of
	// its lead users. Department keys and identifiers are normalized to lower-case
	// at load. A lead of a department always sees and can publish-to-public that
	// department even if their token omits it.
	Leads map[string][]string
	// Mapping maps a raw group-claim VALUE to a friendly department NAME, so opaque
	// claim values (e.g. directory GUIDs) become readable department names. Keys
	// and values are normalized to lower-case + trimmed at load. A claim value with
	// no entry falls back to its own normalized value (verbatim). Suppliable via
	// env/secrets (ARBITRON_AUTH_RBAC_MAPPING_<RAWVALUE>=friendly) or YAML.
	Mapping map[string]string
}

// OIDCConfig configures the self-hosted OIDC authorization-code login flow.
// All fields are required when Mode == "org".
type OIDCConfig struct {
	IssuerURL    string   // e.g. "https://login.example.com" (OIDC discovery root)
	ClientID     string   //
	ClientSecret string   // SECURITY: sensitive; never echoed on a read surface
	RedirectURL  string   // must equal PublicBaseURL + "/auth/callback"
	Scopes       []string // default openid,profile,email
}

// SessionConfig configures server-side cookie sessions (the session is the
// Arbitron credential; OIDC is only the login mechanism).
type SessionConfig struct {
	TTLSeconds   int    // session lifetime; default 43200 (12h)
	CookieName   string // default "arbitron_session"
	CookieSecure bool   // default true; Secure attribute on the session cookie
}

// Mode constants kept as strings here to avoid a domain/identity import cycle
// (domain/identity defines the typed Mode and converts from this string).
const (
	AuthModeLocal = "local"
	AuthModeOrg   = "org"
	AuthModeEdge  = "edge"
)

// FollowTargetConfig names the stable catalog provider and capability tier.
type FollowTargetConfig struct {
	Provider string
	Tier     string
}

// ProfileConfig is the config-file shape of one profile-registry entry. It
// mirrors domain/provider.Profile but stays in the config package to keep
// config free of a provider-package import; adapter/config maps it across.
// Revision is deliberately absent: only persistence assigns it.
type ProfileConfig struct {
	SelectionMode string              `koanf:"selection_mode" yaml:"selection_mode"`
	FollowTarget  *FollowTargetConfig `koanf:"follow_target" yaml:"follow_target"`
	Alias         string
	Kind          string // "chat" | "agent"
	ConnectionRef string // -> Connection.Name; empty = claude-cli no-key (subscription)
	Model         string
	// Backend selects the agent CLI for agent-kind profiles (org-readiness
	// Phase 2): "" (inherit deployment default) | "claude-code" | "opencode" | "codex".
	// INDEPENDENT of the provider/connection. Ignored for chat-kind profiles.
	Backend string
	// AllowedTools is the per-profile tool allowlist for agent-kind profiles
	// (PR #18 item 1b). It is forwarded as the per-request tool scope to the
	// agent adapter and takes precedence over the adapter's global
	// cfg.LLM.AllowedTools, so each agent profile (reviewer/coder/...) runs
	// against an explicit minimal allowlist rather than the YOLO all-tools
	// default. Empty/omitted means "use the adapter's global scope" (which,
	// under the fail-closed buildArgs default, is the empty set when unset).
	// Ignored for chat-kind profiles, which are tool-suppressed by construction.
	AllowedTools []string
}

// ScriptConfig holds settings for script/tool_call process nodes.
type ScriptConfig struct {
	// EnvPassthrough lists engine-env variable NAMES (not values) that script
	// and tool_call nodes may inherit, in addition to the base allowlist.
	// SECURITY: secrets stay in the deploy environment; only names live here.
	// Without this, a process node sees only the base allowlist.
	EnvPassthrough []string
}

// QueueConfig holds queue management settings.
type QueueConfig struct {
	GlobalCap  int // 0 = unlimited (config.yaml only; API writes accept 1..256, G-26)
	PerUserCap int // 0 = unlimited (config.yaml only; API writes accept 1..256, G-26)
	// HoldFlagPath is the maintenance flag file. While it exists the queue
	// admits nothing new. Empty (the default) disables the hold.
	HoldFlagPath string
}

// ServerConfig holds HTTP server settings.
type ServerConfig struct {
	Host string
	Port int
	// PublicBaseURL is the externally reachable base URL of the dashboard
	// (e.g. "http://localhost:8080"), used to build deep links in outbound
	// notifications. Static: set via config file / env only, never UI-editable.
	// Any trailing "/" is trimmed by the loader so callers can concatenate
	// "/instances/<id>" deterministically.
	PublicBaseURL string
	// TLS configures direct HTTPS serving. When Enabled, exactly one of
	// {CertFile+KeyFile} or {AutocertDomain} must be set. Disabled (default) =
	// plain HTTP, intended for deployments behind a TLS-terminating tunnel/proxy.
	TLS TLSConfig
}

// TLSConfig configures direct HTTPS serving by the arbitron HTTP server.
type TLSConfig struct {
	// Enabled turns on HTTPS. When false, the server listens on plain HTTP.
	Enabled bool
	// CertFile / KeyFile are paths to a PEM cert/key pair (BYO or internal CA).
	CertFile string
	KeyFile  string
	// AutocertDomain enables automatic Let's Encrypt for this hostname; mutually
	// exclusive with CertFile/KeyFile. Requires AutocertCacheDir for cert storage.
	AutocertDomain   string
	AutocertCacheDir string
	// AllowUnauthenticated is the explicit escape hatch for serving direct TLS in
	// local mode (which has NO authentication — a fixed auto-admin) on a
	// non-loopback host. That combination is rejected at load by default because
	// a real cert and a green padlock would otherwise front a fully
	// unauthenticated admin API reachable by an unauthenticated GET. Set true
	// only for a genuinely trusted internal network where the operator
	// understands the API is unauthenticated.
	AllowUnauthenticated bool
}

// TeamsConfig holds the single global Microsoft Teams webhook settings.
// Stored in memory only (admin-editable at runtime, not persisted), mirroring
// the QueueConfig precedent.
type TeamsConfig struct {
	// WebhookURL is the Teams Workflows webhook URL. Treated as sensitive:
	// never echoed back on any read surface.
	WebhookURL string
	// Enabled gates delivery. When false, Teams forwarding is a clean no-op.
	Enabled bool
}

// NotificationsConfig groups external notification-channel settings. Today it
// holds only Teams; future channels join here.
type NotificationsConfig struct {
	Teams TeamsConfig
}

// DatabaseConfig holds database connection settings.
type DatabaseConfig struct {
	Path string
}

// WorkspaceConfig holds workspace directory settings.
type WorkspaceConfig struct {
	Path string
	// GroupLaunchMaxBytes is the server-owned budget for one parallel_group
	// launch's eager copies: the parent area's size times (tasks + 1) must not
	// exceed it. A non-positive value falls back to DefaultGroupLaunchMaxBytes;
	// the budget cannot be disabled and no workflow setting overrides it.
	GroupLaunchMaxBytes int64
}

// DefaultGroupLaunchMaxBytes is the default GroupLaunchMaxBytes (16 GiB).
const DefaultGroupLaunchMaxBytes int64 = 16 << 30

// EffectiveGroupLaunchMaxBytes returns GroupLaunchMaxBytes, or the default
// when it is not positive.
func (w WorkspaceConfig) EffectiveGroupLaunchMaxBytes() int64 {
	if w.GroupLaunchMaxBytes > 0 {
		return w.GroupLaunchMaxBytes
	}
	return DefaultGroupLaunchMaxBytes
}

// SamplesConfig controls boot-time seeding of bundled sample workflows.
type SamplesConfig struct {
	// Seed enables seeding sample workflows from SourceDir into the shared
	// scope at boot. Default true; a no-op when SourceDir is empty/missing.
	Seed bool
	// SourceDir is the absolute path to the on-disk sample source (the install
	// hierarchy's samples/ dir). Empty disables seeding.
	SourceDir string
}

// LayoutConfig configures automatic arrangement and rendered review of saved workflows.
type LayoutConfig struct {
	// MaxAttempts is the total attempt budget. Default 5; values below 1 are
	// clamped to 1 by the loader with a LoadWarnings entry.
	MaxAttempts int
	// BrowserPath selects Chrome/Chromium. Empty means auto-detect.
	BrowserPath string
	// ArtifactDir stores overview and tile captures. Empty means the root uses
	// <directory of database.path>/layout-artifacts.
	ArtifactDir string
	// BrowserNoSandbox disables the browser sandbox. SECURITY: default false;
	// enable only in containers that cannot provide the Chrome sandbox.
	BrowserNoSandbox bool
}

// LLMConfig holds LLM provider settings.
//
// TODO(claude-cli sub-config): If provider-specific policy fields accumulate
// (e.g., MaxTurns, Verbose, additional claude knobs), refactor into a typed
// `ClaudeCLI` sub-config on this struct. Today's flat shape is intentional —
// see the architect/10x debate on PR #8 (threads 3291921376 / 3291934464).
type LLMConfig struct {
	Provider string
	APIKey   string
	// BinaryPath is the path to the `claude` binary (claude-cli provider).
	// Empty means auto-resolve from PATH.
	BinaryPath string
	// Model is the default model passed to the provider when a node does not
	// specify one.
	Model string
	// TimeoutSeconds bounds a single provider call.
	// SECURITY: a non-positive value is a trivial queue-pinning / hang-forever
	// DoS — a stuck or hostile subprocess or HTTP endpoint runs forever and
	// never frees its queue slot, and it is the only deadline the shared
	// http.Client relies on. The config loader therefore FLOORS a non-positive
	// value up to the sane default (1800s / 30 minutes); 0 can no longer
	// silently disable every deadline.
	TimeoutSeconds int
	// SkipPermissions, when true, emits `--dangerously-skip-permissions` to the
	// claude CLI, removing every tool-permission prompt. The agent will run
	// Bash/Write/Edit/etc. with no human in the loop.
	//
	// SECURITY: this is RCE-equivalent whenever any input that reaches an LLM
	// prompt can be influenced by an untrusted caller (workflow inputs,
	// upstream node outputs, file contents, tool responses). The default is
	// false. Only flip in deployments where every prompt input is trusted, or
	// pair with a strict AllowedTools allowlist.
	SkipPermissions bool
	// AllowedTools is forwarded to claude as `--allowedTools` (comma-joined).
	// Required for permissionful runs (SkipPermissions=false) because
	// headless `--print` mode cannot show interactive approval prompts.
	AllowedTools []string
	// MaxResponseBytes caps the per-request total bytes the runner will
	// accept from claude's stdout. Default 256 MB. 0 means no cap (test
	// convenience only).
	//
	// SECURITY: bounds the DoS surface where a hostile prompt instructs the
	// agent to emit unbounded tool output (e.g. `dd if=/dev/urandom`).
	// Without this, an unbounded ReadBytes('\n') would OOM the engine.
	MaxResponseBytes int64
	// AgentAllowAllTools is the operator knob (a) for the opencode agent path's
	// permission posture. SECURITY: it defaults to FALSE (CLOSED). Setting it
	// true grants every non-claude agent provider driven through opencode run a
	// permission-free, allow-all tool posture; on a credential-bearing subprocess
	// fed model-influenced prompts that is RCE-equivalent (the lethal trifecta),
	// so allow-all is an explicit operator opt-in rather than the shipped default.
	// Per-profile ResolvedBinding.AllowedTools (knob (b)) narrows independently
	// of this switch.
	AgentAllowAllTools bool
	// DefaultAgentBackend is the deployment-wide default agent backend
	// (org-readiness Phase 2) applied when neither the node nor its profile names
	// one. Values: "claude-code" | "opencode" | "codex". The config loader FLOORS
	// an empty value to "claude-code" so the deployment policy lives in exactly one
	// place; the agent executor and the adapter factory both read it. INDEPENDENT
	// of the provider — it only selects which agent CLI runs the loop.
	DefaultAgentBackend string
}

// LoggingConfig holds logging settings.
type LoggingConfig struct {
	Level string
	File  string
}

// TracingConfig holds tracing/observability settings.
type TracingConfig struct {
	Enabled   bool
	ExportDir string
}

// Runner pool defaults. adapter/config's defaults map reads these so the
// default lives in exactly one place.
const (
	DefaultRunnerStepLimit             = 8
	DefaultRunnerProbeIntervalSeconds  = 60
	DefaultRunnerProbeJitterSeconds    = 10
	DefaultRunnerTransientMaxAttempts  = 3
	DefaultRunnerTransientBackoffMinMs = 1000
	DefaultRunnerTransientBackoffMaxMs = 30000
	DefaultRunnerEventRetention        = 1000
)

// RunnersConfig configures the runner pool (Remote Runners). Phase 1 fields
// only; later phases append their own fields and extend Validate.
type RunnersConfig struct {
	// DefaultStepLimit is the concurrent-step limit a newly registered runner
	// (including the built-in runner) starts with. 1..256; default 8.
	DefaultStepLimit int
	// ProbeIntervalSeconds is the periodic source-health probe cadence. >= 5.
	ProbeIntervalSeconds int
	// ProbeJitterSeconds is the random spread added to each probe and to the
	// probation verification after a reset. >= 0.
	ProbeJitterSeconds int
	// TransientMaxAttempts bounds same-source retries on transient/busy
	// outcomes before the step fails with an ordinary error. 1..10.
	TransientMaxAttempts int
	// TransientBackoffMinMs / TransientBackoffMaxMs bound the exponential
	// backoff between transient retries; Retry-After remains a provider minimum even when larger than Max.
	TransientBackoffMinMs int
	TransientBackoffMaxMs int
	// EventRetention is how many pool events the persisted log keeps. >= 100.
	EventRetention      int
	HeartbeatSeconds    int
	SuspectAfterSeconds int
	LostAfterSeconds    int
	OfferTTLSeconds     int
	OutputBufferFrames  int
	TelemetryWindow     int
	ScratchRoot         string

	// Phase 3: workspace mobility.
	MoveLoadThresholdPct    int
	MoveSizeCapBytes        int64
	RestartGraceSeconds     int
	TransferPartBytes       int64
	StagingDir              string
	CheckpointDir           string
	StagingRetentionSeconds int

	TurnLeaseSeconds       int // 15..3600; renewed every TTL/3
	SessionBundleRetention int // 1..16 successful turn bundles
	RebuildMaxAttempts     int // 1..5
}

// Validate reports every violation at once (errors.Join). It is called from
// adapter/config.Load so an invalid pool configuration refuses to boot.
func (c RunnersConfig) Validate() error {
	var errs []error
	if c.DefaultStepLimit < 1 || c.DefaultStepLimit > 256 {
		errs = append(errs, fmt.Errorf("runners.defaultsteplimit %d must be between 1 and 256", c.DefaultStepLimit))
	}
	if c.ProbeIntervalSeconds < 5 {
		errs = append(errs, fmt.Errorf("runners.probeintervalseconds %d must be at least 5", c.ProbeIntervalSeconds))
	}
	if c.ProbeJitterSeconds < 0 {
		errs = append(errs, fmt.Errorf("runners.probejitterseconds %d must not be negative", c.ProbeJitterSeconds))
	}
	if c.TransientMaxAttempts < 1 || c.TransientMaxAttempts > 10 {
		errs = append(errs, fmt.Errorf("runners.transientmaxattempts %d must be between 1 and 10", c.TransientMaxAttempts))
	}
	if c.TransientBackoffMinMs < 1 {
		errs = append(errs, fmt.Errorf("runners.transientbackoffminms %d must be at least 1", c.TransientBackoffMinMs))
	}
	if c.TransientBackoffMaxMs < c.TransientBackoffMinMs {
		errs = append(errs, fmt.Errorf("runners.transientbackoffmaxms %d must be at least runners.transientbackoffminms (%d)", c.TransientBackoffMaxMs, c.TransientBackoffMinMs))
	}
	if c.EventRetention < 100 {
		errs = append(errs, fmt.Errorf("runners.eventretention %d must be at least 100", c.EventRetention))
	}
	errs = append(errs, c.validatePhase2()...)
	errs = append(errs, c.validatePhase3()...)
	errs = append(errs, c.validatePhase4()...)
	return errors.Join(errs...)
}

// validatePhase2 returns one error per Phase-2 violation, each naming its key.
func (c RunnersConfig) validatePhase2() []error {
	var errs []error
	if c.HeartbeatSeconds < 1 || c.HeartbeatSeconds > 60 {
		errs = append(errs, fmt.Errorf("runners.heartbeatseconds must be 1..60, got %d", c.HeartbeatSeconds))
	}
	if c.SuspectAfterSeconds <= c.HeartbeatSeconds {
		errs = append(errs, fmt.Errorf("runners.suspectafterseconds (%d) must be greater than runners.heartbeatseconds (%d)", c.SuspectAfterSeconds, c.HeartbeatSeconds))
	}
	if c.LostAfterSeconds <= c.SuspectAfterSeconds {
		errs = append(errs, fmt.Errorf("runners.lostafterseconds (%d) must be greater than runners.suspectafterseconds (%d)", c.LostAfterSeconds, c.SuspectAfterSeconds))
	}
	if c.OfferTTLSeconds < 1 || c.OfferTTLSeconds >= c.LostAfterSeconds {
		errs = append(errs, fmt.Errorf("runners.offerttlseconds (%d) must be >= 1 and less than runners.lostafterseconds (%d)", c.OfferTTLSeconds, c.LostAfterSeconds))
	}
	if c.OutputBufferFrames < 64 || c.OutputBufferFrames > 1<<20 {
		errs = append(errs, fmt.Errorf("runners.outputbufferframes must be 64..1048576, got %d", c.OutputBufferFrames))
	}
	if c.TelemetryWindow < 1 || c.TelemetryWindow > 3600 {
		errs = append(errs, fmt.Errorf("runners.telemetrywindow must be 1..3600, got %d", c.TelemetryWindow))
	}
	return errs
}
