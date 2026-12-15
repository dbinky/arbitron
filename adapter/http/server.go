package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/httprate"
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// authRateLimitPerMinute caps requests per client IP to the unauthenticated
// /auth/* endpoints (login, callback, logout, device code/token). It throttles
// credential brute-force and auth-availability DoS while leaving normal
// interactive login well within budget.
const authRateLimitPerMinute = 20

// EngineService combines both Service and InstanceService interfaces.
// The concrete engine.Engine satisfies both.
type EngineService interface {
	Service
	InstanceService
}

// FileReader provides access to workflow-associated files on disk. The owner
// selects which user's private workspace to search first, with a shared
// fallback (uuid.Nil searches shared only).
type FileReader interface {
	ReadFile(owner uuid.UUID, workflowName string, relativePath string) ([]byte, error)
	ResolvePath(owner uuid.UUID, workflowName string, relativePath string) (string, error)
	FileExists(owner uuid.UUID, workflowName string, relativePath string) bool
}

// QueueManagerPort defines the queue manager operations used by the API layer.
type QueueManagerPort interface {
	UpdateConfig(globalCap, perUserCap int)
	Evaluate(ctx context.Context) error
}

// HoldReportService is the domain service behind GET /system/hold. The report is
// authorized INSIDE the service (engine.HoldReporter), so the handler only maps
// its sentinels; the route's admin gate is a second, transport-level check.
type HoldReportService interface {
	Report(ctx context.Context) (engine.HoldReport, error)
}

// RouterDeps bundles all dependencies required by NewRouter, replacing
// the previous 14-parameter function signature.
type RouterDeps struct {
	Service   EngineService
	Workflows workflow.Repository
	// WorkflowSvc resolves storage scope/authorization from the request identity
	// for the workflow CRUD/list/load handlers. Optional: when nil, a default
	// service over Workflows (no publisher lookup) is constructed by the handler.
	WorkflowSvc *workflow.Service
	// WorkflowRead supplies the canonical manifest plus retained arrangement.
	WorkflowRead *layout.WorkflowReadService
	Instances    instance.InstanceRepository
	NodeExecs    instance.NodeExecutionRepository
	Snapshots    instance.VariableSnapshotRepository
	// Dismissals is the per-user instance dismissal repository. When non-nil
	// (together with DismissalUsers), the dismiss/restore/dismiss-all routes are
	// registered and GET /instances becomes per-user-aware.
	Dismissals instance.DismissalRepository
	// DismissalUsers sources the acting user for the dismissal seam
	// (GetDefaultUser today). Distinct from Users, which is the admin
	// role-management UserService.
	DismissalUsers instance.UserRepository
	FileReader     FileReader
	EventBus       engine.EventBus
	Config         *config.Config
	// SystemSettings persists catalog and model-announcement settings separately from run notifications.
	SystemSettings *settings.Service
	// Settings is the synchronized owner of runtime-mutable Teams settings. When
	// nil, NewRouterFromDeps seeds one from Config so the HTTP handler stays the
	// sole writer; production wiring shares one store across HTTP, MCP, and the
	// Teams notifier so all three observe the same locked state.
	Settings            *config.SettingsStore
	QueueManager        QueueManagerPort
	QueueRepo           instance.QueueRepository
	DashboardHandler    http.Handler
	NotifHandler        *NotificationHandler
	ConversationHandler engine.ConversationHandler
	WebhookHandler      *WebhookHandler
	// MCPHandler, when non-nil, is mounted at /mcp for the MCP Streamable
	// HTTP transport so LLM clients can call tools over HTTP.
	MCPHandler http.Handler
	// ProfileChecker resolves a node's model_profile alias to its capability
	// kind during workflow validation. May be nil to skip the model_profile
	// validation pass (the workflow validator treats a nil checker as a no-op).
	ProfileChecker workflow.ProfileChecker
	// ConnChecker validates that a profile's non-empty ConnectionRef names an
	// existing connection during workflow validation. May be nil to skip the
	// connection-reference validation pass.
	ConnChecker workflow.ConnectionChecker
	// Auth, when non-nil, is mounted at the top of /api/v1 and wraps the /mcp
	// handler so REST, WS, and MCP all inherit one authz boundary. Nil disables
	// auth (legacy/tests) -- production wiring always sets it (Task 8).
	Auth *AuthMiddleware
	// AuthHandler serves the /auth/* login flow OUTSIDE the auth middleware
	// (these routes establish the session). Nil in local mode / when auth is
	// disabled.
	AuthHandler *AuthHandler
	// Tokens powers the personal API token endpoints under /api/v1/tokens. The
	// service scopes every operation to the request identity, so the routes sit
	// inside the authenticated group. Nil disables the token routes.
	Tokens *identity.TokenService
	// DeviceCodes powers the OAuth 2.0 device-grant endpoints. /auth/device/code
	// and /auth/device/token are unauthenticated (mounted outside /api/v1); the
	// approve/deny actions run behind the auth middleware. Nil disables them.
	DeviceCodes *identity.DeviceCodeService
	// PublicBaseURL is the externally reachable base URL used to build the device
	// verification_uri shown to the human approver.
	PublicBaseURL string
	// Users powers the admin-only role-management endpoints under /api/v1/users.
	// The admin gate and demotion floors live in the service. Nil disables them.
	Users *instance.UserService
	// DashboardStats powers GET /api/v1/dashboard/stats. The service clamps
	// requested departments to the caller's effective set (admins exempt). Nil
	// disables the route (legacy/tests).
	DashboardStats dashboardStatsService
	// ScheduleHandler powers the recurring-schedule management endpoints under
	// /api/v1/schedules (org-readiness Phase 3). Authz lives in the shared
	// schedule.Service. Nil disables the routes (legacy/tests).
	ScheduleHandler *ScheduleHandler
	// BackendHealth is the shared, TTL-cached backend-health component (codex
	// install/login readiness) constructed once in the composition root and
	// injected into BOTH this HTTP SystemHandler and the MCP server, so the cache
	// outlives any single request and the probe forks at most once per TTL. Nil
	// omits the backends list (legacy/tests).
	BackendHealth BackendHealthChecker
	// HoldReporter powers GET /system/hold, the maintenance report promotion's
	// drain and the stalled-launch procedure read. The route stays registered
	// when nil and reports itself unavailable (legacy/tests).
	HoldReporter HoldReportService
	// Layouts supplies authorized revision-scoped status/retry and the instance layout block.
	// Routes remain registered when nil, reporting explicit unavailability.
	Layouts LayoutQueryService
	// GraphState enables GET /instances/{id}/graph-state when non-nil.
	GraphState GraphStateService
	// SubtreeEvents enables ?subtree=1 only when GraphState is also set.
	// Otherwise subtree requests return 501; per-instance mode is unchanged.
	SubtreeEvents SubtreeSubscriber
	// RunnerKeys is the admin key-management service. Nil disables the routes.
	RunnerKeys RunnerKeyService
	// RunnerConnect is mounted outside user auth with header-only runner-key auth.
	// Nil disables the route.
	RunnerConnect *RunnerConnectHandler
	// RunnerTransfers uses runner-key and transfer-token auth outside user auth.
	RunnerTransfers *RunnerTransferHandler
	// Runners serves pool reads and admin writes; nil disables the routes.
	Runners RunnerService
	// SystemAdmin owns queue/Teams authorization and mutations. Nil builds a legacy fallback.
	SystemAdmin *settings.SystemAdmin
	// InstanceList owns the dismissal-aware list. Nil uses the handler's legacy seams.
	InstanceList *engine.InstanceListQuery
	// Version is the server build version reported by GET /api/v1/health
	// (buildinfo.Version in production). Empty is reported verbatim so a
	// missing composition-root wiring is visible.
	Version string
	// Connections powers the admin-only connection routes; nil disables them.
	Connections *provider.ConnectionService
	// ModelDiscovery powers connection model listing; nil reports unavailable.
	ModelDiscovery *provider.ModelDiscoveryService
	// Profiles enables profile and provider-capabilities routes.
	// Read/write authorization lives in the shared profile service.
	Profiles *provider.ProfileService
	// ModelCatalog enables GET /model-catalog and POST /model-catalog/refresh.
	// It is the same refresh coordinator admin face used by MCP. Nil omits routes.
	ModelCatalog ModelCatalogAdmin
	// IdentityPolicy enables GET/PUT /model-identity-policy (admin-only in the service).
	IdentityPolicy *modelidentity.PolicyService
	// AuditSvc backs GET /workflows/{name}/audit (admin gate in the service).
	// Nil keeps the route registered and answering 503 UNAVAILABLE.
	AuditSvc *audit.Service
	// InteractiveTurns serves detached sends, durable results and history. Nil disables the routes.
	InteractiveTurns engine.InteractiveTurnService
}

// NewRouter creates the chi router with all API routes wired up.
// If DashboardHandler is non-nil, unmatched routes fall through to the
// embedded SPA instead of returning chi's default 404.
// ConversationHandler may be nil if interactive messaging is not needed.
//
// Deprecated: Use NewRouterFromDeps instead.
func NewRouter(
	svc EngineService,
	workflows workflow.Repository,
	instances instance.InstanceRepository,
	nodeExecs instance.NodeExecutionRepository,
	snapshots instance.VariableSnapshotRepository,
	fileReader FileReader,
	eventBus engine.EventBus,
	cfg *config.Config,
	queueManager QueueManagerPort,
	queueRepo instance.QueueRepository,
	dashboardHandler http.Handler,
	notifHandler *NotificationHandler,
	conversationHandler engine.ConversationHandler,
	webhookHandler ...*WebhookHandler,
) chi.Router {
	var wh *WebhookHandler
	if len(webhookHandler) > 0 {
		wh = webhookHandler[0]
	}
	return NewRouterFromDeps(RouterDeps{
		Service:             svc,
		Workflows:           workflows,
		Instances:           instances,
		NodeExecs:           nodeExecs,
		Snapshots:           snapshots,
		FileReader:          fileReader,
		EventBus:            eventBus,
		Config:              cfg,
		QueueManager:        queueManager,
		QueueRepo:           queueRepo,
		DashboardHandler:    dashboardHandler,
		NotifHandler:        notifHandler,
		ConversationHandler: conversationHandler,
		WebhookHandler:      wh,
	})
}

// NewRouterFromDeps creates the chi router from a RouterDeps struct.
func NewRouterFromDeps(d RouterDeps) chi.Router {
	r := chi.NewRouter()

	// Middleware
	r.Use(middleware.Recoverer)
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(securityHeaders)
	// Authentication (Phase 6): d.Auth is mounted at the top of the /api/v1 group
	// (covering REST + the WS upgrade GETs) and wraps the /mcp handler below, so
	// all three surfaces share one authz boundary. In local mode it injects the
	// default admin identity (frictionless); in org mode it requires a valid
	// session. The /auth/* routes are registered OUTSIDE this guard. A nil Auth
	// disables authentication (legacy/tests only).
	//
	// NOTE: this is AUTHENTICATION (who is calling), not per-user VISIBILITY
	// scoping (which rows a caller may see) -- that is a later Phase 6 milestone.

	wfHandler := NewWorkflowHandler(d.Workflows, d.Service, d.FileReader, d.Instances, d.ProfileChecker)
	wfHandler.SetWorkflowService(d.WorkflowSvc)
	wfHandler.SetWorkflowRead(d.WorkflowRead)
	// Lifecycle, audit and group routes share the publisher-aware workflow service.
	wfAdmin := NewWorkflowAdminHandler(wfHandler.wfSvc, d.AuditSvc)
	if d.ConnChecker != nil {
		wfHandler.SetConnectionChecker(d.ConnChecker)
	}
	instHandler := NewInstanceHandler(d.Instances, d.NodeExecs, d.Snapshots, d.Service)
	instHandler.SetLayouts(d.Layouts)
	instHandler.SetInstanceList(d.InstanceList)
	layoutHandler := NewLayoutHandler(d.Layouts)
	if d.GraphState != nil {
		instHandler.SetGraphState(d.GraphState)
	}
	// One on/off decision for the whole feature. When enabled we wire the real
	// per-user repo + acting-user resolver; when disabled we wire a named Null
	// Object repo + resolver so the handler body never nil-checks the seam. The
	// dismiss/restore/dismiss-all routes are still only registered when enabled
	// (so the endpoints 404 rather than no-op-200 when the feature is off).
	dismissalsEnabled := d.Dismissals != nil && d.DismissalUsers != nil
	if dismissalsEnabled {
		instHandler.SetDismissals(d.Dismissals, NewCurrentUserResolver(d.DismissalUsers))
	} else {
		var (
			noopDismissals instance.DismissalRepository = nullDismissalRepository{}
			noopResolver   CurrentUserResolver          = nullUserResolver{}
		)
		instHandler.SetDismissals(noopDismissals, noopResolver)
	}
	streamHandler := NewStreamHandler(d.Instances, d.NodeExecs, d.EventBus, d.ConversationHandler, d.Service)
	if d.SubtreeEvents != nil && d.GraphState != nil {
		streamHandler.SetSubtreeStreaming(d.SubtreeEvents, d.GraphState, 0)
	}
	sysStreamHandler := NewSystemStreamHandler(d.EventBus, d.Instances)
	settingsStore := d.Settings
	if settingsStore == nil {
		settingsStore = config.NewSettingsStore(&d.Config.Notifications.Teams)
	}
	systemAdmin := d.SystemAdmin
	if systemAdmin == nil {
		// Legacy/test fallback over the same config and settings.
		var queue settings.QueueConfigurator
		if d.QueueManager != nil {
			queue = d.QueueManager
		}
		systemAdmin = settings.NewSystemAdmin(settingsStore, queue, config.NewQueueCapsStore(d.Config))
	}
	sysHandler := &SystemHandler{config: d.Config, settings: settingsStore, systemSettings: d.SystemSettings, admin: systemAdmin, queueRepo: d.QueueRepo, backendHealth: d.BackendHealth, holdReporter: d.HoldReporter}

	var interactiveHandler *InteractiveHandler
	if d.ConversationHandler != nil {
		interactiveHandler = NewInteractiveHandler(d.ConversationHandler, d.Instances, d.NodeExecs)
	}

	var deviceHandler *DeviceHandler
	if d.DeviceCodes != nil {
		deviceHandler = NewDeviceHandler(d.DeviceCodes, strings.TrimRight(d.PublicBaseURL, "/")+"/auth/device")
	}

	if d.RunnerConnect != nil {
		r.With(d.RunnerConnect.KeyAuth().Handler).Get("/api/v1/runners/connect", d.RunnerConnect.ServeHTTP)
	}

	if d.RunnerTransfers != nil {
		r.Route("/api/v1/runners/transfers", d.RunnerTransfers.Routes)
	}

	r.Route("/api/v1", func(r chi.Router) {
		if d.Auth != nil {
			// Covers every REST route AND the WS upgrade GETs in this group, since
			// the session cookie is sent on the upgrade request.
			r.Use(d.Auth.Handler)
		}

		// System-wide WebSocket stream
		r.Get("/ws", sysStreamHandler.HandleWebSocket)

		// System endpoints. /health is the arb version handshake: build version
		// plus the integer REST apiVersion.
		r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
			WriteJSON(w, http.StatusOK, apidto.Health{Status: "ok", Version: d.Version, APIVersion: apidto.APIVersion})
		})

		// Whoami: returns the caller's identity projection (RBAC Phase 1). Behind
		// the auth middleware (when enabled); in local mode it returns the
		// default-group admin. No secrets (subject/email) are serialized.
		meHandler := NewMeHandler(d.Config.Auth.Mode)
		r.Get("/me", meHandler.Me)

		r.Get("/system/settings", sysHandler.GetSettings)
		r.Put("/system/settings", sysHandler.UpdateSettings)
		r.Get("/system/config", sysHandler.GetConfig)
		r.Put("/system/config/queue", sysHandler.UpdateQueueConfig)
		r.Put("/system/config/teams", sysHandler.UpdateTeamsConfig)
		r.Get("/system/hold", sysHandler.GetHold)

		// Department dashboard stats (Phase 4). Inside the auth group so the
		// service reads the caller identity from context for the department clamp.
		if d.DashboardStats != nil {
			dashStatsHandler := NewDashboardHandler(d.DashboardStats)
			r.Get("/dashboard/stats", dashStatsHandler.Stats)
		}

		// Workflow endpoints
		r.Route("/workflows", func(r chi.Router) {
			r.Get("/", wfHandler.List)
			r.Post("/", wfHandler.Create)
			r.Get("/{name}", wfHandler.Get)
			r.Get("/{name}/group-layout", wfHandler.GroupLayout)
			r.Put("/{name}", wfHandler.Update)
			r.Delete("/{name}", wfHandler.Delete)
			r.Post("/{name}/validate", wfHandler.Validate)
			r.Post("/{name}/trigger", wfHandler.Trigger)
			r.Post("/{name}/publish", wfHandler.Publish)
			r.Put("/{name}/visibility", wfHandler.SetVisibility)
			r.Post("/{name}/copy", wfHandler.Copy)
			r.Get("/{name}/layout", layoutHandler.GetWorkflowLayout)
			r.Post("/{name}/layout/retry", layoutHandler.RetryWorkflowLayout)
			r.Get("/{name}/stats", wfHandler.Stats)
			r.Get("/{name}/files", wfHandler.ListFiles)
			r.Get("/{name}/files/*", wfHandler.ReadFile)
			r.Put("/{name}/files/*", wfHandler.WriteFile)
			r.Delete("/{name}/files/*", wfHandler.DeleteFile)
			r.Post("/{name}/rename", wfAdmin.Rename)
			r.Post("/{name}/duplicate", wfAdmin.Duplicate)
			r.Post("/{name}/unpublish", wfAdmin.Unpublish)
			r.Post("/{name}/archive", wfAdmin.Archive)
			r.Post("/{name}/unarchive", wfAdmin.Unarchive)
			r.Post("/{name}/transfer", wfAdmin.Transfer)
			r.Get("/{name}/audit", wfAdmin.Audit)
			r.Get("/{name}/groups", wfAdmin.ListGroups)
			r.Get("/{name}/groups/{nodeId}", wfAdmin.GetGroup)
			r.Put("/{name}/groups/{nodeId}", wfAdmin.UpsertGroup)
			r.Delete("/{name}/groups/{nodeId}", wfAdmin.DeleteGroup)
		})

		// Schedule endpoints (org-readiness Phase 3). Static /enable & /disable
		// are registered alongside the {id} wildcard; chi matches the longer
		// /{id}/enable pattern over GET /{id}, so ordering is unambiguous here.
		if d.ScheduleHandler != nil {
			r.Route("/schedules", func(r chi.Router) {
				r.Get("/", d.ScheduleHandler.List)
				r.Post("/", d.ScheduleHandler.Create)
				r.Get("/{id}", d.ScheduleHandler.Get)
				r.Put("/{id}", d.ScheduleHandler.Update)
				r.Delete("/{id}", d.ScheduleHandler.Delete)
				r.Post("/{id}/enable", d.ScheduleHandler.Enable)
				r.Post("/{id}/disable", d.ScheduleHandler.Disable)
				r.Post("/{id}/run", d.ScheduleHandler.RunNow)
			})
		}

		// Notification endpoints
		if d.NotifHandler != nil {
			r.Route("/notifications", func(r chi.Router) {
				r.Get("/", d.NotifHandler.List)
				r.Get("/unread-count", d.NotifHandler.UnreadCount)
				r.Post("/mark-read", d.NotifHandler.MarkRead)
				r.Post("/{id}/dismiss", d.NotifHandler.Dismiss)
			})
		}

		// Webhook endpoints
		if d.WebhookHandler != nil {
			r.Post("/webhooks/wait/{token}", d.WebhookHandler.ReceiveWebhook)
		}

		// Instance endpoints
		r.Route("/instances", func(r chi.Router) {
			// Register dismiss-all first so the static segment is not captured by
			// the {id} wildcard routes below.
			if dismissalsEnabled {
				r.Post("/dismiss-all", instHandler.DismissAll)
			}
			r.Get("/", instHandler.List)
			r.Get("/{id}", instHandler.Get)
			if dismissalsEnabled {
				r.Post("/{id}/dismiss", instHandler.Dismiss)
				r.Post("/{id}/restore", instHandler.Restore)
			}
			r.Post("/{id}/pause", instHandler.Pause)
			r.Post("/{id}/resume", instHandler.Resume)
			r.Post("/{id}/cancel", instHandler.Cancel)
			r.Post("/{id}/retry", instHandler.Retry)
			r.Post("/{id}/rerun", instHandler.Rerun)
			r.Post("/{id}/priority", instHandler.SetPriority)
			r.Get("/{id}/trace", instHandler.GetTrace)
			r.Get("/{id}/trace/{nodeId}", instHandler.GetNodeTrace)
			if d.GraphState != nil {
				r.Get("/{id}/graph-state", instHandler.GraphState)
			}
			r.Get("/{id}/variables", instHandler.GetVariables)
			r.Get("/{id}/variables/history", instHandler.GetVariableHistory)
			r.Get("/{id}/interventions", instHandler.GetInterventions)
			r.Get("/{id}/layout", layoutHandler.GetInstanceLayout)
			r.Post("/{id}/layout/retry", layoutHandler.RetryInstanceLayout)
			r.Get("/{id}/ws", streamHandler.HandleWebSocket)
			if interactiveHandler != nil {
				r.Post("/{id}/interact/end", interactiveHandler.EndSession)
				r.Post("/{id}/interactive/abandon", interactiveHandler.AbandonSession)
			}
			if d.InteractiveTurns != nil {
				turnHandler := NewInteractiveTurnHandler(d.InteractiveTurns)
				r.Post("/{id}/interact/messages", turnHandler.Send)
				r.Get("/{id}/interact/turns/{turnId}", turnHandler.Turn)
				r.Get("/{id}/interact/history", turnHandler.History)
			}
		})

		// Personal API token endpoints. The service scopes every call to the
		// request identity injected by the auth middleware above, so a caller can
		// only manage their own tokens.
		if d.Tokens != nil {
			th := NewTokenHandler(d.Tokens)
			r.Route("/tokens", func(r chi.Router) {
				r.Post("/", th.Create)
				r.Get("/", th.List)
				r.Delete("/{id}", th.Revoke)
			})
		}

		if d.RunnerKeys != nil {
			kh := NewRunnerKeyHandler(d.RunnerKeys)
			r.Get("/runners/keys", kh.List)
			r.Post("/runners/keys", kh.Create)
			r.Delete("/runners/keys/{id}", kh.Revoke)
		}

		// Device-grant approval actions run behind the auth middleware: the
		// approver must be a logged-in browser (the service reads their identity
		// from context to own the eventual token).
		if deviceHandler != nil {
			r.Post("/auth/device/approve", deviceHandler.Approve)
			r.Post("/auth/device/deny", deviceHandler.Deny)
		}

		// Admin-only user/role management. The service enforces admin + the
		// demotion floors; the routes sit inside the authenticated group.
		if d.Users != nil {
			uh := NewUserHandler(d.Users)
			r.Route("/users", func(r chi.Router) {
				r.Get("/", uh.List)
				r.Put("/{id}/role", uh.SetRole)
			})
		}

		if d.Runners != nil {
			rh := NewRunnerHandler(d.Runners)
			r.Route("/runners", func(r chi.Router) {
				r.Get("/", rh.List)
				r.Get("/events", rh.Events)
				r.Post("/sources/{sourceId}/probe", rh.ProbeSource)
				r.Get("/{id}", rh.Get)
				r.Patch("/{id}", rh.Update)
				r.Post("/{id}/cordon", rh.Cordon)
				r.Post("/{id}/drain", rh.Drain)
				r.Post("/{id}/uncordon", rh.Uncordon)
			})
		}

		// Model profiles and provider capabilities share the MCP service.
		if d.Profiles != nil {
			ph := NewProfileHandler(d.Profiles)
			r.Route("/profiles", func(r chi.Router) {
				r.Get("/", ph.List)
				r.Post("/", ph.Create)
				r.Get("/{alias}", ph.Get)
				r.Put("/{alias}", ph.Update)
				r.Delete("/{alias}", ph.Delete)
			})
			r.Get("/providers/capabilities", ph.Capabilities)
		}

		// Admin model catalog and identity policy use the same services as MCP.
		if d.ModelCatalog != nil {
			mh := NewModelCatalogHandler(d.ModelCatalog)
			r.Get("/model-catalog", mh.List)
			r.Post("/model-catalog/refresh", mh.Refresh)
		}
		if d.IdentityPolicy != nil {
			ih := NewIdentityPolicyHandler(d.IdentityPolicy)
			r.Get("/model-identity-policy", ih.Get)
			r.Put("/model-identity-policy", ih.Update)
		}

		// Connection authorization lives in the shared services.
		if d.Connections != nil {
			ch := NewConnectionHandler(d.Connections, d.ModelDiscovery)
			r.Route("/connections", func(r chi.Router) {
				r.Get("/", ch.List)
				r.Post("/", ch.Create)
				r.Get("/{name}", ch.Get)
				r.Put("/{name}", ch.Update)
				r.Delete("/{name}", ch.Delete)
				r.Get("/{name}/models", ch.Models)
			})
		}
	})

	// Mount the MCP Streamable HTTP endpoint so LLM clients can access tools
	// over HTTP instead of (or in addition to) the stdio transport.
	//
	// AUTH (Phase 6): /mcp is a sibling of the /api/v1 group, so it is wrapped
	// explicitly with d.Auth. It exposes destructive tools (workflow_delete,
	// instance_cancel, system_update_queue_config); in org mode an anonymous
	// request is rejected at the middleware before reaching any tool. In local
	// mode the default admin identity is injected. With auth disabled (nil) the
	// endpoint is unauthenticated and MUST NOT be exposed on untrusted networks.
	if d.MCPHandler != nil {
		mcp := d.MCPHandler
		if d.Auth != nil {
			mcp = d.Auth.Handler(mcp)
		}
		r.Mount("/mcp", mcp)
	}

	// Unauthenticated /auth/* surface (OIDC login flow + device-grant
	// code/token). These are registered OUTSIDE the /api/v1 group and NOT wrapped
	// by d.Auth — they establish the session the middleware later validates, so
	// they cannot require one. Because they are unauthenticated and credential-
	// adjacent, they are the natural DoS/brute-force target, so the whole group is
	// rate-limited per client IP (RealIP middleware above sets the key).
	r.Group(func(r chi.Router) {
		r.Use(httprate.LimitByIP(authRateLimitPerMinute, time.Minute))

		// OIDC browser login flow (Phase 6).
		if d.AuthHandler != nil {
			r.Get("/auth/login", d.AuthHandler.Login)
			r.Get("/auth/callback", d.AuthHandler.Callback)
			r.Post("/auth/logout", d.AuthHandler.Logout)
		}

		// Device authorization grant: /code (start) and /token (poll) are
		// unauthenticated — the browserless client has no session yet. The
		// approve/deny actions are registered INSIDE /api/v1 above (session-gated).
		if deviceHandler != nil {
			r.Post("/auth/device/code", deviceHandler.Start)
			r.Post("/auth/device/token", deviceHandler.Token)
		}
	})

	// Serve the embedded dashboard SPA for any route not matched by the API.
	//
	// AUTH (Phase 6): the SPA is the browser-navigation surface, so it is wrapped
	// with d.Auth too. In org mode an anonymous navigation (GET, Accept text/html)
	// is redirected to /auth/login by the middleware's reject(); after login the
	// session cookie is present and assets load. In local mode the default admin
	// identity is injected. /auth/* is registered above, OUTSIDE this guard.
	if d.DashboardHandler != nil {
		dash := d.DashboardHandler
		if d.Auth != nil {
			dash = d.Auth.Handler(dash)
		}
		r.NotFound(dash.ServeHTTP)
	}

	return r
}

// securityHeaders adds standard security headers to every HTTP response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

// BackendHealthChecker probes backend-scoped health (codex install/login
// readiness) and projects it into the transport-neutral RedactedBackend list.
// It is the injected, TTL-cached component (adapter/backendhealth.Checker) shared
// with the MCP surface; the handler depends on this seam, not the concrete type,
// so a frequently-polled GET /system/config forks at most one probe pair per TTL.
type BackendHealthChecker interface {
	Backends(ctx context.Context) []config.RedactedBackend
}

// SystemHandler handles transport parsing; SystemAdmin owns queue/Teams authorization and updates.
type SystemHandler struct {
	config         *config.Config
	settings       *config.SettingsStore // synchronized owner of Teams settings
	systemSettings *settings.Service
	admin          *settings.SystemAdmin
	queueRepo      instance.QueueRepository
	// backendHealth is the shared, TTL-cached backend-health component injected
	// from the composition root. When nil, the handler omits the backends list
	// (legacy/tests) rather than forking an uncached probe per request.
	backendHealth BackendHealthChecker
	// holdReporter powers GET /system/hold. When nil the route reports itself
	// unavailable rather than inventing a report (legacy/tests only: production
	// always builds one, with a nil hold when no flag file is configured).
	holdReporter HoldReportService
}

// requireAdmin refuses a server-wide read or write from anyone but an admin: 401
// with no identity, 403 for a non-admin. It reports whether the caller may
// proceed. GET /system/hold uses it ahead of its service's own check, so a
// non-admin is refused even when no hold reporter is configured.
func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		writeSystemSettingsError(w, identity.ErrUnauthenticated)
		return false
	}
	if !id.IsAdmin() {
		writeSystemSettingsError(w, identity.ErrForbidden)
		return false
	}
	return true
}

// writeSystemAdminError preserves the system routes' dependency error responses.
func writeSystemAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, settings.ErrQueueUnavailable):
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "queue manager not available")
	case errors.Is(err, settings.ErrTeamsUnavailable):
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "teams settings not available")
	default:
		writeSystemSettingsError(w, err)
	}
}

func writeSystemSettingsError(w http.ResponseWriter, err error) {
	c := apimap.ClassifyKnown(err, identity.ErrUnauthenticated, identity.ErrForbidden, settings.ErrInvalid)
	switch c.Code {
	case "UNAUTHENTICATED":
		WriteError(w, c.Status, c.Code, "authentication required")
	case "FORBIDDEN":
		WriteError(w, c.Status, c.Code, "admin only")
	case "INVALID_SETTINGS":
		WriteError(w, c.Status, c.Code, err.Error())
	default:
		// Documented local override: unknown settings errors have always been
		// code "INTERNAL" with a fixed message, not "INTERNAL_ERROR".
		WriteError(w, c.Status, "INTERNAL", "system settings unavailable")
	}
}

func (h *SystemHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	if h.systemSettings == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "system settings unavailable")
		return
	}
	values, err := h.systemSettings.Get(r.Context())
	if err != nil {
		writeSystemSettingsError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.SystemSettings(values))
}

func (h *SystemHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	if h.systemSettings == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "system settings unavailable")
		return
	}
	// Authorize before parsing; the service also gates the final write.
	id, ok := identity.FromContext(r.Context())
	if !ok {
		writeSystemSettingsError(w, identity.ErrUnauthenticated)
		return
	}
	if !id.IsAdmin() {
		writeSystemSettingsError(w, identity.ErrForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid settings patch")
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid settings patch")
		return
	}
	var patch settings.Patch
	for key, raw := range fields {
		var value string
		if string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "settings fields must be strings")
			return
		}
		switch key {
		case "catalogUrl":
			patch.CatalogURL = &value
		case "teamsWebhookUrl":
			patch.TeamsWebhookURL = &value
		default:
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "unknown settings field")
			return
		}
	}
	values, err := h.systemSettings.Update(r.Context(), patch)
	if err != nil {
		writeSystemSettingsError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.SystemSettings(values))
}

// GetConfig handles GET /system/config using the shared redacted allow-list.
func (h *SystemHandler) GetConfig(w http.ResponseWriter, r *http.Request) {
	var running, queued, waiting int
	if h.queueRepo != nil {
		running, _ = h.queueRepo.CountRunning(r.Context())
		queued, _ = h.queueRepo.CountQueued(r.Context())
		waiting, _ = h.queueRepo.CountWaiting(r.Context())
	}

	teams := h.settings.GetTeams()
	var resp config.RedactedConfig
	h.admin.ReadConfigLocked(func() { resp = config.Redact(h.config, teams) })

	resp.Queue.RunningCount = running
	resp.Queue.QueuedCount = queued
	resp.Queue.WaitingCount = waiting
	// Attach backend-scoped health (codex install/login readiness) so the UI can
	// pre-flight a run. Served from the shared, TTL-cached component injected at
	// the composition root: a cached read forks nothing, so a frequently-polled
	// (and, in local mode, unauthenticated) GET /system/config cannot fork a codex
	// probe pair per request. Nil seam ⇒ omit the list (legacy/tests).
	if h.backendHealth != nil {
		resp.Backends = h.backendHealth.Backends(r.Context())
	}
	WriteJSON(w, http.StatusOK, apimap.SystemConfig(resp))
}

// holdReportResponse is the wire shape of GET /system/hold. The lists are
// always present ([] never null) and the clock is RFC 3339 or null, because the
// drain and the stalled-launch procedure parse them rather than treat an absent
// key as zero.
type holdReportResponse struct {
	Held               bool             `json:"held"`
	Configured         bool             `json:"configured"`
	Walkers            []holdWalkerJSON `json:"walkers"`
	Turns              []uuid.UUID      `json:"turns"`
	LastInstanceUpdate *string          `json:"last_instance_update"`
	QuietSeconds       int64            `json:"quiet_seconds"`
	Quiet              bool             `json:"quiet"`
}

// holdWalkerJSON is one live walker registration in the hold report.
type holdWalkerJSON struct {
	InstanceID uuid.UUID `json:"instance_id"`
	NodeID     string    `json:"node_id"`
	NodeType   string    `json:"node_type"`
	Since      string    `json:"since"`
}

// GetHold handles GET /system/hold: whether the server is held, the walkers and
// interactive turns it is driving, and when an instance last changed. Admin
// only. The service re-checks the caller, so the authorization boundary does not
// depend on this gate.
func (h *SystemHandler) GetHold(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if h.holdReporter == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "maintenance report unavailable")
		return
	}
	report, err := h.holdReporter.Report(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrUnauthenticated):
			writeSystemSettingsError(w, identity.ErrUnauthenticated)
		case errors.Is(err, identity.ErrForbidden):
			writeSystemSettingsError(w, identity.ErrForbidden)
		default:
			slog.Error("system hold report failed", "error", err)
			WriteError(w, http.StatusInternalServerError, "INTERNAL", "maintenance report unavailable")
		}
		return
	}
	resp := holdReportResponse{
		Held:         report.Held,
		Configured:   report.Configured,
		Walkers:      make([]holdWalkerJSON, 0, len(report.Walkers)),
		Turns:        make([]uuid.UUID, 0, len(report.Turns)),
		QuietSeconds: report.QuietSeconds,
		Quiet:        report.Quiet,
	}
	if !report.LastInstanceUpdate.IsZero() {
		at := report.LastInstanceUpdate.UTC().Format(APITimeFormat)
		resp.LastInstanceUpdate = &at
	}
	for _, walker := range report.Walkers {
		resp.Walkers = append(resp.Walkers, holdWalkerJSON{
			InstanceID: walker.InstanceID,
			NodeID:     walker.NodeID,
			NodeType:   walker.NodeType,
			Since:      walker.Since.UTC().Format(APITimeFormat),
		})
	}
	resp.Turns = append(resp.Turns, report.Turns...)
	WriteJSON(w, http.StatusOK, resp)
}

// updateQueueConfigRequest is the JSON body for updating queue config.
type updateQueueConfigRequest struct {
	GlobalCap  *int `json:"globalCap"`
	PerUserCap *int `json:"perUserCap"`
}

// UpdateQueueConfig parses a partial update; the shared service authorizes and applies it.
func (h *SystemHandler) UpdateQueueConfig(w http.ResponseWriter, r *http.Request) {
	if err := h.admin.Authorize(r.Context()); err != nil {
		writeSystemSettingsError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var req *updateQueueConfigRequest
	if err := decoder.Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}
	if _, err := decoder.Token(); req == nil || err != io.EOF {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: expected one JSON object")
		return
	}

	// One checked range for every transport (G-26). A number that does not fit
	// a Go int, or a fraction, already failed decoding above.
	for _, c := range []struct {
		name string
		v    *int
	}{{"globalCap", req.GlobalCap}, {"perUserCap", req.PerUserCap}} {
		if c.v == nil {
			continue
		}
		if problem := settings.QueueCapProblem(c.name, int64(*c.v)); problem != "" {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", problem)
			return
		}
	}

	res, err := h.admin.PatchQueueConfig(r.Context(), req.GlobalCap, req.PerUserCap)
	if err != nil {
		writeSystemAdminError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.QueueConfig(res))
}

// updateTeamsConfigRequest is the JSON body for updating Teams notification
// config. Pointer fields distinguish "absent" (leave unchanged) from "set".
type updateTeamsConfigRequest struct {
	WebhookURL *string `json:"webhookUrl"`
	Enabled    *bool   `json:"enabled"`
}

// UpdateTeamsConfig handles PUT /system/config/teams. Partial updates are
// supported via pointer fields. A non-empty webhook URL must pass
// config.ValidateTeamsWebhookURL (absolute https + non-private host);
// otherwise the request is rejected and config is left unchanged.
func (h *SystemHandler) UpdateTeamsConfig(w http.ResponseWriter, r *http.Request) {
	if err := h.admin.Authorize(r.Context()); err != nil {
		writeSystemSettingsError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var req *updateTeamsConfigRequest
	if err := decoder.Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}
	if _, err := decoder.Token(); req == nil || err != io.EOF {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: expected one JSON object")
		return
	}

	if req.WebhookURL != nil {
		if err := config.ValidateTeamsWebhookURL(*req.WebhookURL); err != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
	}

	result, err := h.admin.UpdateTeamsConfig(r.Context(), settings.TeamsUpdate{WebhookURL: req.WebhookURL, Enabled: req.Enabled})
	if err != nil {
		writeSystemAdminError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.TeamsConfig(result))
}
