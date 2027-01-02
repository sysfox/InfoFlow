package router

import (
	"context"
	"log/slog"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/admin"
	"github.com/infoflow/infoflow/backend/internal/modules/aiassist"
	"github.com/infoflow/infoflow/backend/internal/modules/alertroute"
	"github.com/infoflow/infoflow/backend/internal/modules/attachment"
	authmod "github.com/infoflow/infoflow/backend/internal/modules/auth"
	"github.com/infoflow/infoflow/backend/internal/modules/automation"
	"github.com/infoflow/infoflow/backend/internal/modules/channel"
	"github.com/infoflow/infoflow/backend/internal/modules/checkin"
	"github.com/infoflow/infoflow/backend/internal/modules/checklist"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/modules/customfield"
	"github.com/infoflow/infoflow/backend/internal/modules/cycle"
	"github.com/infoflow/infoflow/backend/internal/modules/entitylink"
	"github.com/infoflow/infoflow/backend/internal/modules/gitlink"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/infoflow/infoflow/backend/internal/modules/insights"
	"github.com/infoflow/infoflow/backend/internal/modules/intake"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/modules/issuerelation"
	"github.com/infoflow/infoflow/backend/internal/modules/module"
	"github.com/infoflow/infoflow/backend/internal/modules/myissues"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/modules/page"
	"github.com/infoflow/infoflow/backend/internal/modules/pageext"
	"github.com/infoflow/infoflow/backend/internal/modules/planning"
	"github.com/infoflow/infoflow/backend/internal/modules/project"
	"github.com/infoflow/infoflow/backend/internal/modules/savedview"
	"github.com/infoflow/infoflow/backend/internal/modules/search"
	"github.com/infoflow/infoflow/backend/internal/modules/slicer"
	"github.com/infoflow/infoflow/backend/internal/modules/system"
	"github.com/infoflow/infoflow/backend/internal/modules/timelog"
	"github.com/infoflow/infoflow/backend/internal/modules/token"
	"github.com/infoflow/infoflow/backend/internal/modules/whiteboard"
	"github.com/infoflow/infoflow/backend/internal/modules/workspace"
	"github.com/infoflow/infoflow/backend/internal/openapi"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/infoflow/infoflow/backend/internal/webui"
)

// RuntimeDeps bundles optional background services wired into the HTTP router.
type RuntimeDeps struct {
	Sessions                *auth.SessionStore
	Broker                  *realtime.Broker
	Backup                  *backup.Service
	HTTPCollector           *telemetry.HTTPCollector
	Reporter                *telemetry.Reporter
	Nodes                   *node.Handler
	Compute                 *compute.Handler
	MCP                     http.Handler
	OTA                     *ota.Service
	Storage                 storage.Service
	LocalStorage            storage.LocalObjectAccess
	SigningSecretPersistent bool
}

func New(cfg *config.Config, pool *db.Manager, rdb *redisx.Client, store storage.ObjectStore) http.Handler {
	sessions := auth.NewSessionStore(pool, rdb, cfg.SessionTTL)
	broker := realtime.NewBroker(rdb, pool)
	return NewWithRuntime(cfg, pool, rdb, store, RuntimeDeps{
		Sessions: sessions,
		Broker:   broker,
	})
}

func NewWithRuntime(cfg *config.Config, pool *db.Manager, rdb *redisx.Client, store storage.ObjectStore, deps RuntimeDeps) http.Handler {
	if err := httpx.ConfigureTrustedProxies(cfg.TrustedProxies); err != nil {
		slog.Warn("invalid trusted proxies configuration", "err", err)
	}
	sysaudit.ConfigureRequestExtractors(httpx.ClientIP, func(r *http.Request) string {
		if v, ok := r.Context().Value(httpx.RequestIDKey).(string); ok {
			return v
		}
		return strings.TrimSpace(r.Header.Get("X-Request-ID"))
	})
	sessions := deps.Sessions
	if sessions == nil {
		sessions = auth.NewSessionStore(pool, rdb, cfg.SessionTTL)
	}
	broker := deps.Broker
	if broker == nil {
		broker = realtime.NewBroker(rdb, pool)
	}

	r := chi.NewRouter()

	r.Use(httpx.RequestIDMiddleware)
	r.Use(httpx.RecovererMiddleware)
	r.Use(httpx.SecurityHeadersMiddleware)
	if deps.HTTPCollector != nil {
		r.Use(deps.HTTPCollector.Middleware)
	}
	r.Use(httpx.LoggingMiddleware)
	r.Use(httpx.CORSMiddleware(cfg.CORSOrigins))
	r.Use(httpx.RateLimitMiddleware(rdb, cfg.RateLimitPerMin))

	cookieCfg := auth.CookieConfig{
		Secure: cfg.CookieSecure,
		Domain: cfg.CookieDomain,
		TTL:    cfg.SessionTTL,
	}
	authenticator := auth.NewAuthenticator(sessions, pool, cfg.CORSOrigins).WithCookieSecure(cfg.CookieSecure)
	adminH := admin.NewHandler(pool, rdb, deps.Backup, deps.Reporter).
		WithOTA(deps.OTA).
		WithStorage(deps.Storage, deps.LocalStorage, deps.SigningSecretPersistent).
		WithMaxUploadBytes(cfg.MaxUploadBytes()).
		WithSessions(sessions).
		WithSigningSecret(cfg.SigningSecret)

	sysH := system.NewHandler(pool, rdb, cfg.AllowRegistration, cfg.ServeUI, cfg.ReadyRequireRedis)
	authH := authmod.NewHandler(pool, rdb, sessions, cookieCfg, cfg.AllowRegistration).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	tokenH := token.NewHandler(pool)
	wsH := workspace.NewHandler(pool, rdb, sessions, cookieCfg, broker).WithStorage(store).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	projH := project.NewHandler(pool, rdb, broker).WithStorage(store).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	issueH := issue.NewHandler(pool, broker).WithRedis(rdb).WithStorage(store).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	cycleH := cycle.NewHandler(pool, broker)
	modH := module.NewHandler(pool, broker).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	pageH := page.NewHandler(pool, broker).WithStorage(store).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	attH := attachment.NewHandler(pool, store, cfg.SigningSecret, cfg.MaxUploadBytes()).WithStorageService(deps.Storage)
	searchH := search.NewHandler(pool)
	slicerH := slicer.NewHandler(pool, cfg.SigningSecret)

	// Collaboration Suite handlers (Phases 1, 2, 3, 5)
	inboxH := inbox.NewHandler(pool, broker)
	intakeH := intake.NewHandler(pool, broker).WithRedis(rdb)
	savedViewH := savedview.NewHandler(pool, broker)
	issueRelH := issuerelation.NewHandler(pool, broker)
	checklistH := checklist.NewHandler(pool, broker)
	myIssuesH := myissues.NewHandler(pool, broker).WithRedis(rdb).WithStorage(store).WithStorageService(deps.Storage)
	planningH := planning.NewHandler(pool, broker)
	timelogH := timelog.NewHandler(pool, broker)
	insightsH := insights.NewHandler(pool, broker)
	pageExtH := pageext.NewHandler(pool, broker).WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)
	whiteboardH := whiteboard.NewHandler(pool, broker)
	channelH := channel.NewHandler(pool, broker)
	checkinH := checkin.NewHandler(pool, broker)
	customFieldH := customfield.NewHandler(pool, broker)
	automationH := automation.NewHandler(pool, broker)
	gitLinkH := gitlink.NewHandler(pool, broker, cfg.SigningSecret, cfg.PublicURL)
	entityLinkH := entitylink.NewHandler(pool, broker)
	alertRouteH := alertroute.NewHandler(pool, broker)
	aiAssistH := aiassist.NewHandler(pool, broker, aiassist.Options{
		SigningSecret:    cfg.SigningSecret,
		AllowLocalOllama: false,
	})
	nodeH := deps.Nodes
	if nodeH == nil {
		nodeH = node.NewHandler(pool, rdb, broker, node.Options{
			ReleasesDir:    cfg.AgentReleasesDir,
			MaxBinaryMB:    cfg.AgentMaxBinaryMB,
			SigningSecret:  cfg.SigningSecret,
			PublicURL:      cfg.PublicURL,
			AllowedOrigins: cfg.CORSOrigins,
			RequireHTTPS:   cfg.CookieSecure,
		}).WithStorage(deps.Storage)
	}
	if deps.OTA != nil {
		nodeH.WithOTA(deps.OTA)
	}
	computeH := deps.Compute
	if computeH == nil {
		computeH = compute.NewHandler(pool, nodeH.Hub(), broker, compute.Options{
			PublicURL:     cfg.PublicURL,
			SigningSecret: cfg.SigningSecret,
		})
		if deps.Storage != nil {
			computeH.WithStorage(deps.Storage)
		}
	}
	computeH.WithSigningSecret(cfg.SigningSecret)
	slicerH.WithCompute(nodeH.Hub(), computeH.Transfers())

	// Health checks
	r.Get("/healthz", sysH.Healthz)
	r.Get("/readyz", sysH.Readyz)

	runtimeMetricsFn := func() telemetry.RuntimeMetricsSnapshot {
		var snap telemetry.RuntimeMetricsSnapshot
		if broker != nil {
			snap.SSEConnections = broker.ActiveConnections()
		}
		if pool != nil {
			st := pool.Status()
			snap.DBState = string(st.State)
			snap.DBFailovers = st.FailoverCount
		}
		if rdb != nil {
			snap.RedisFallbackHits = rdb.Stats().FallbackHits
		}
		return snap
	}

	if cfg.MetricsToken != "" {
		r.Handle("/metrics", telemetry.NewPrometheusHandler(telemetry.PrometheusOptions{
			Collector:   deps.HTTPCollector,
			BearerToken: cfg.MetricsToken,
			RuntimeFunc: runtimeMetricsFn,
		}))
	}

	r.Route("/api/v1", func(api chi.Router) {
		api.Get("/system/status", sysH.Status)
		api.Get("/openapi.json", openapi.ServeSpec)

		// Public auth routes
		api.Post("/auth/setup", authH.Setup)
		api.Post("/auth/register", authH.Register)
		api.Post("/auth/login", authH.Login)
		api.With(authenticator.OptionalAuth).Post("/auth/logout", authH.Logout)

		// Public invite preview & dual-mode accept
		api.Get("/invites/{token}", wsH.PreviewInvite)
		api.With(authenticator.OptionalAuth).Post("/invites/{token}/accept", wsH.AcceptInvite)

		// Public intake forms, read-only shared pages, and git webhooks
		intakeH.RegisterPublicRoutes(api)
		pageExtH.RegisterPublicRoutes(api)
		gitLinkH.RegisterPublicRoutes(api)

		// Public avatar & logo endpoints (require valid non-expired HMAC signature bound to current storage key)
		api.Get("/users/{userId}/avatar", authH.ServeAvatar)
		api.Get("/workspaces/{wsId}/logo", wsH.ServeLogo)
		api.Get("/workspaces/{wsId}/projects/{projId}/logo", projH.ServeLogo)

		// Attachment download supports signed URLs or authenticated cookie/Bearer
		api.With(authenticator.OptionalAuth).Get("/workspaces/{wsId}/attachments/{attachmentId}", attH.Download)

		// Sub-node agent public/agent-token endpoints
		api.Get("/agent/install.sh", nodeH.ServeInstallScript)
		api.Get("/agent/install-compute.sh", nodeH.ServeComputeInstallSh)
		api.Get("/agent/install-compute.ps1", nodeH.ServeComputeInstallPs1)
		api.Get("/agent/compute/transfers/{ticket}", computeH.ServeAgentTransfer)
		api.Put("/agent/compute/transfers/{ticket}", computeH.ServeAgentTransfer)
		api.Get("/agent/releases/latest", nodeH.GetLatestReleaseForAgent)
		api.Get("/agent/releases/{releaseId}/download", nodeH.DownloadRelease)
		api.Post("/agent/enroll", nodeH.Enroll)
		api.Get("/agent/ws", nodeH.AgentWS)

		// Short-lived HMAC-SHA256 signed artifact download & bundle upload (never exposes PAT in URL)
		api.Get("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/signed", computeH.ServeSignedArtifactDownload)
		api.Put("/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed", computeH.ServeSignedBundleUpload)
		api.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/bundles/signed", computeH.ServeSignedBundleUpload)

		// WebSSH terminal WS supports single-use ticket OR cookie session (Origin strictly checked inside handler)
		api.With(authenticator.OptionalAuth).Get("/workspaces/{wsId}/nodes/{nodeId}/terminal/ws", nodeH.TerminalWS)
		// Printer camera live JPEG WS supports single-use ticket OR cookie session (Origin strictly checked inside handler)
		api.With(authenticator.OptionalAuth).Get("/workspaces/{wsId}/printers/{printerId}/camera/ws", nodeH.PrinterCameraWS)

		// Authenticated routes (Session or PAT)
		api.Group(func(pr chi.Router) {
			pr.Use(authenticator.RequireAuth)

			pr.Get("/auth/me", authH.Me)

			// Streamable HTTP MCP endpoint for compute jobs
			if deps.MCP != nil {
				pr.Handle("/mcp", deps.MCP)
			}

			// Session-only sensitive account routes (PAT rejected with 403 SESSION_REQUIRED)
			pr.Group(func(so chi.Router) {
				so.Use(auth.RequireSessionOnly)
				so.Patch("/auth/me", authH.UpdateMe)
				so.Post("/auth/me/avatar", authH.UploadAvatar)
				so.Delete("/auth/me/avatar", authH.DeleteAvatar)
				so.Post("/auth/password", authH.ChangePassword)

				so.Get("/tokens", tokenH.List)
				so.Post("/tokens", tokenH.Create)
				so.Delete("/tokens/{tokenId}", tokenH.Delete)
			})

			// Workspaces
			pr.Get("/workspaces", wsH.List)
			pr.Post("/workspaces", wsH.Create)
			pr.Get("/workspaces/{wsId}", wsH.Get)
			pr.Get("/workspaces/{wsId}/insights", wsH.Insights)
			pr.Patch("/workspaces/{wsId}", wsH.Update)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}", wsH.Delete)
			pr.Post("/workspaces/{wsId}/logo", wsH.UploadLogo)
			pr.Delete("/workspaces/{wsId}/logo", wsH.DeleteLogo)

			// Workspace members & invites
			pr.Get("/workspaces/{wsId}/members", wsH.ListMembers)
			pr.Get("/workspaces/{wsId}/members/{userId}/handoff-preview", wsH.HandoffPreview)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/members/{userId}/handoff", wsH.HandoffMemberIssues)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/members/{userId}", wsH.UpdateMember)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/members/{userId}", wsH.RemoveMember)
			pr.Get("/workspaces/{wsId}/invites", wsH.ListInvites)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/invites", wsH.CreateInvite)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/invites/{inviteId}", wsH.DeleteInvite)

			// Projects
			pr.Get("/workspaces/{wsId}/projects", projH.List)
			pr.Post("/workspaces/{wsId}/projects", projH.Create)
			pr.Get("/workspaces/{wsId}/projects/{projId}", projH.Get)
			pr.Patch("/workspaces/{wsId}/projects/{projId}", projH.Update)
			pr.Delete("/workspaces/{wsId}/projects/{projId}", projH.Delete)
			pr.Post("/workspaces/{wsId}/projects/{projId}/logo", projH.UploadLogo)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/logo", projH.DeleteLogo)

			// Project members
			pr.Get("/workspaces/{wsId}/projects/{projId}/members", projH.ListMembers)
			pr.Post("/workspaces/{wsId}/projects/{projId}/members", projH.AddMember)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/members/{userId}", projH.UpdateMember)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/members/{userId}", projH.RemoveMember)

			// States & labels
			pr.Get("/workspaces/{wsId}/projects/{projId}/states", projH.ListStates)
			pr.Post("/workspaces/{wsId}/projects/{projId}/states", projH.CreateState)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/states/{stateId}", projH.UpdateState)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/states/{stateId}", projH.DeleteState)

			pr.Get("/workspaces/{wsId}/projects/{projId}/labels", projH.ListLabels)
			pr.Post("/workspaces/{wsId}/projects/{projId}/labels", projH.CreateLabel)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/labels/{labelId}", projH.UpdateLabel)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/labels/{labelId}", projH.DeleteLabel)

			// Issues, reorder, comments, activities
			pr.Get("/workspaces/{wsId}/projects/{projId}/issues", issueH.List)
			pr.Post("/workspaces/{wsId}/projects/{projId}/issues", issueH.Create)
			pr.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}", issueH.Get)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/issues/{issueId}", issueH.Update)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}", issueH.Delete)
			pr.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/move", issueH.Move)

			pr.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments", issueH.ListComments)
			pr.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments", issueH.CreateComment)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}", issueH.UpdateComment)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/comments/{commentId}", issueH.DeleteComment)
			pr.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/activities", issueH.ListActivities)

			// Cycles
			pr.Get("/workspaces/{wsId}/projects/{projId}/cycles", cycleH.List)
			pr.Post("/workspaces/{wsId}/projects/{projId}/cycles", cycleH.Create)
			pr.Get("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", cycleH.Get)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", cycleH.Update)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", cycleH.Delete)
			pr.Post("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/issues/{issueId}", cycleH.AddIssue)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/issues/{issueId}", cycleH.RemoveIssue)
			pr.Post("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/rollover", cycleH.Rollover)

			// Modules
			pr.Get("/workspaces/{wsId}/projects/{projId}/modules", modH.List)
			pr.Post("/workspaces/{wsId}/projects/{projId}/modules", modH.Create)
			pr.Get("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", modH.Get)
			pr.Patch("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", modH.Update)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", modH.Delete)
			pr.Post("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}/issues/{issueId}", modH.AddIssue)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}/issues/{issueId}", modH.RemoveIssue)

			// Pages
			pr.Get("/workspaces/{wsId}/pages", pageH.List)
			pr.Post("/workspaces/{wsId}/pages", pageH.Create)
			pr.Get("/workspaces/{wsId}/pages/{pageId}", pageH.Get)
			pr.Patch("/workspaces/{wsId}/pages/{pageId}", pageH.Update)
			pr.Delete("/workspaces/{wsId}/pages/{pageId}", pageH.Delete)

			// Attachments
			pr.Post("/workspaces/{wsId}/attachments", attH.Upload)
			pr.Post("/workspaces/{wsId}/attachments/{attachmentId}/sign", attH.Sign)
			pr.Delete("/workspaces/{wsId}/attachments/{attachmentId}", attH.Delete)

			// Search
			pr.Get("/workspaces/{wsId}/search", searchH.Search)

			// Collaboration Suite (Phase 1: inbox, intake, saved views, relations, checklist, my-issues)
			inboxH.RegisterRoutes(pr)
			pr.Get("/workspaces/{wsId}/intake/summary", intakeH.Summary)
			pr.Get("/workspaces/{wsId}/projects/{projId}/intake", intakeH.List)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake", intakeH.Create)
			pr.Get("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}", intakeH.Get)
			pr.Delete("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}", intakeH.Delete)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/accept", intakeH.Accept)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/decline", intakeH.Decline)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/duplicate", intakeH.Duplicate)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/snooze", intakeH.Snooze)
			pr.Post("/workspaces/{wsId}/projects/{projId}/intake/{intakeId}/reopen", intakeH.Reopen)
			pr.Get("/workspaces/{wsId}/projects/{projId}/intake-forms", intakeH.ListForms)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/projects/{projId}/intake-forms", intakeH.CreateForm)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/projects/{projId}/intake-forms/{formId}", intakeH.UpdateForm)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/projects/{projId}/intake-forms/{formId}", intakeH.DeleteForm)
			savedViewH.RegisterRoutes(pr)
			issueRelH.RegisterRoutes(pr)
			checklistH.RegisterRoutes(pr)
			myIssuesH.RegisterRoutes(pr)

			// Collaboration Suite (Phase 2: planning, timelog/planner/workload, insights)
			planningH.RegisterRoutes(pr)
			timelogH.RegisterRoutes(pr)
			insightsH.RegisterRoutes(pr)

			// Collaboration Suite (Phase 3: page extensions, whiteboards)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/links", pageExtH.GetLinks)
			pr.Put("/workspaces/{wsId}/pages/{pageId}/links", pageExtH.PutLinks)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/backlinks", pageExtH.GetBacklinks)
			pr.Get("/workspaces/{wsId}/entities/{targetType}/{targetId}/backlinks", pageExtH.GetEntityBacklinks)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/comments", pageExtH.ListComments)
			pr.Post("/workspaces/{wsId}/pages/{pageId}/comments", pageExtH.CreateComment)
			pr.Patch("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}", pageExtH.UpdateComment)
			pr.Delete("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}", pageExtH.DeleteComment)
			pr.Post("/workspaces/{wsId}/pages/{pageId}/comments/{commentId}/resolve", pageExtH.ResolveComment)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/reactions", pageExtH.ListReactions)
			pr.Post("/workspaces/{wsId}/pages/{pageId}/reactions", pageExtH.AddReaction)
			pr.Delete("/workspaces/{wsId}/pages/{pageId}/reactions", pageExtH.RemoveReaction)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/versions", pageExtH.ListVersions)
			pr.Post("/workspaces/{wsId}/pages/{pageId}/versions", pageExtH.CreateVersion)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/versions/{versionId}", pageExtH.GetVersion)
			pr.Post("/workspaces/{wsId}/pages/{pageId}/versions/{versionId}/restore", pageExtH.RestoreVersion)
			pr.Get("/workspaces/{wsId}/page-templates", pageExtH.ListTemplates)
			pr.Post("/workspaces/{wsId}/page-templates", pageExtH.CreateTemplate)
			pr.Patch("/workspaces/{wsId}/page-templates/{templateId}", pageExtH.UpdateTemplate)
			pr.Delete("/workspaces/{wsId}/page-templates/{templateId}", pageExtH.DeleteTemplate)
			pr.Post("/workspaces/{wsId}/page-templates/{templateId}/instantiate", pageExtH.InstantiateTemplate)
			pr.Get("/workspaces/{wsId}/pages/{pageId}/shares", pageExtH.ListShares)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/pages/{pageId}/shares", pageExtH.CreateShare)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/pages/{pageId}/shares/{shareId}", pageExtH.DeleteShare)
			whiteboardH.RegisterRoutes(pr)

			// Collaboration Suite (Phase 4: channels, check-ins, custom fields, automations, git links)
			channelH.RegisterRoutes(pr)
			checkinH.RegisterRoutes(pr)
			customFieldH.RegisterRoutes(pr)
			automationH.RegisterRoutes(pr)
			gitLinkH.RegisterRoutes(pr)

			// Collaboration Suite (Phase 5: entity links, alert routes, workspace AI assist)
			entityLinkH.RegisterRoutes(pr)
			alertRouteH.RegisterRoutes(pr)
			pr.Get("/workspaces/{wsId}/ai/status", aiAssistH.Status)
			pr.Post("/workspaces/{wsId}/ai/summarize-page", aiAssistH.SummarizePage)
			pr.Post("/workspaces/{wsId}/ai/extract-actions", aiAssistH.ExtractActions)
			pr.Post("/workspaces/{wsId}/ai/draft-update", aiAssistH.DraftUpdate)

			// Realtime SSE
			pr.Get("/workspaces/{wsId}/events", broker.ServeSSE)
			pr.Get("/workspaces/{wsId}/telemetry/stream", nodeH.ServeTelemetrySSE)

			// Sub-node management (workspace RBAC enforced inside handlers)
			pr.Get("/workspaces/{wsId}/nodes", nodeH.ListNodes)
			pr.Get("/workspaces/{wsId}/nodes/auth-codes", nodeH.ListAuthCodes)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/nodes/auth-codes", nodeH.CreateAuthCode)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/nodes/auth-codes/{codeId}", nodeH.DeleteAuthCode)

			pr.Post("/workspaces/{wsId}/nodes/exec/batch", nodeH.BatchExec)
			pr.Post("/workspaces/{wsId}/nodes/update/batch", nodeH.BatchUpdate)

			pr.Get("/workspaces/{wsId}/nodes/tasks", nodeH.ListTasks)
			pr.Post("/workspaces/{wsId}/nodes/tasks", nodeH.CreateTask)
			pr.Patch("/workspaces/{wsId}/nodes/tasks/{taskId}", nodeH.UpdateTask)
			pr.Delete("/workspaces/{wsId}/nodes/tasks/{taskId}", nodeH.DeleteTask)
			pr.Post("/workspaces/{wsId}/nodes/tasks/{taskId}/run", nodeH.RunTaskNow)
			pr.Get("/workspaces/{wsId}/nodes/tasks/runs", nodeH.ListTaskRuns)

			pr.Get("/workspaces/{wsId}/nodes/monitors", nodeH.ListMonitors)
			pr.Post("/workspaces/{wsId}/nodes/monitors", nodeH.CreateMonitor)
			pr.Delete("/workspaces/{wsId}/nodes/monitors/{monitorId}", nodeH.DeleteMonitor)
			pr.Get("/workspaces/{wsId}/nodes/monitors/{monitorId}/results", nodeH.GetMonitorResults)

			pr.Get("/workspaces/{wsId}/nodes/alerts/rules", nodeH.ListAlertRules)
			pr.Post("/workspaces/{wsId}/nodes/alerts/rules", nodeH.CreateAlertRule)
			pr.Delete("/workspaces/{wsId}/nodes/alerts/rules/{ruleId}", nodeH.DeleteAlertRule)
			pr.Get("/workspaces/{wsId}/nodes/alerts/events", nodeH.ListAlertEvents)
			pr.Post("/workspaces/{wsId}/nodes/alerts/events/{eventId}/resolve", nodeH.ResolveAlertEvent)

			pr.Get("/workspaces/{wsId}/nodes/releases", nodeH.ListReleases)
			pr.Get("/workspaces/{wsId}/nodes/releases/{releaseId}/download-url", nodeH.GetWorkspaceReleaseDownloadURL)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Post("/workspaces/{wsId}/nodes/releases", nodeH.UploadRelease)
			pr.With(auth.RequireSystemOwner(pool)).Get("/workspaces/{wsId}/nodes/releases/ota", nodeH.GetAgentOTAStatus)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Patch("/workspaces/{wsId}/nodes/releases/ota/settings", nodeH.UpdateAgentOTASettings)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Post("/workspaces/{wsId}/nodes/releases/ota/check", nodeH.CheckAgentOTA)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Post("/workspaces/{wsId}/nodes/releases/sync", nodeH.SyncAgentReleases)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Delete("/workspaces/{wsId}/nodes/releases/{releaseId}", nodeH.DeleteRelease)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Post("/workspaces/{wsId}/nodes/releases/{releaseId}/latest", nodeH.SetLatestRelease)

			pr.Get("/workspaces/{wsId}/nodes/audit-logs", nodeH.ListAuditLogs)

			pr.Get("/workspaces/{wsId}/nodes/{nodeId}", nodeH.GetNode)
			pr.Patch("/workspaces/{wsId}/nodes/{nodeId}", nodeH.UpdateNode)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/nodes/{nodeId}", nodeH.DeleteNode)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/nodes/{nodeId}/revoke", nodeH.RevokeNode)
			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/metrics", nodeH.GetNodeMetrics)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/nodes/{nodeId}/terminal/ticket", nodeH.CreateTerminalTicket)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/exec", nodeH.ExecCommand)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/nodes/{nodeId}/power", nodeH.PowerAction)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/update", nodeH.TriggerNodeUpdate)

			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/files/list", nodeH.ListFiles)
			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/files/read", nodeH.ReadFile)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/files/write", nodeH.WriteFile)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/files/upload", nodeH.UploadFile)
			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/files/download", nodeH.DownloadFile)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/files/mkdir", nodeH.MkdirFile)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/files/rename", nodeH.RenameFile)
			pr.Delete("/workspaces/{wsId}/nodes/{nodeId}/files/delete", nodeH.DeleteFile)

			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/processes", nodeH.ListProcesses)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/processes/{pid}/signal", nodeH.SignalProcess)
			pr.Get("/workspaces/{wsId}/nodes/{nodeId}/services", nodeH.ListServices)
			pr.Post("/workspaces/{wsId}/nodes/{nodeId}/services/{name}/{action}", nodeH.ControlService)

			// Cross-workspace compute node bindings (system admin + SessionOnly)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Get("/workspaces/{wsId}/nodes/{nodeId}/bindings", computeH.ListNodeBindings)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Post("/workspaces/{wsId}/nodes/{nodeId}/bindings", computeH.UpsertNodeBinding)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Put("/workspaces/{wsId}/nodes/{nodeId}/bindings/{targetWsId}", computeH.UpsertNodeBinding)
			pr.With(auth.RequireSessionOnly, auth.RequireSystemOwner(pool)).Delete("/workspaces/{wsId}/nodes/{nodeId}/bindings/{targetWsId}", computeH.DeleteNodeBinding)

			// Compute nodes, queues, bundles, jobs, live logs & artifacts
			pr.Get("/workspaces/{wsId}/compute/nodes", computeH.ListComputeNodes)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}", computeH.GetComputeNode)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/binding", computeH.UpdateWorkspaceBinding)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/config", computeH.UpdateNodeComputeConfig)
			pr.With(auth.RequireSessionOnly).Get("/workspaces/{wsId}/compute/nodes/{nodeId}/members", computeH.ListNodeMembers)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/compute/nodes/{nodeId}/members", computeH.GrantNodeMember)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/compute/nodes/{nodeId}/members/{userId}", computeH.RevokeNodeMember)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/queue", computeH.GetNodeQueue)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/bundles", computeH.ListBundles)
			pr.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/bundles", computeH.UploadBundle)
			pr.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/jobs", computeH.SubmitJob)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/read-only", computeH.SetNodeEnvsReadOnly)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/rescan", computeH.RescanNodeEnvs)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/packages", computeH.GetNodeEnvPackages)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/conda", computeH.CreateNodeCondaEnv)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/conda/{envId}", computeH.DeleteNodeCondaEnv)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/operations/{opId}", computeH.GetEnvOp)
			pr.Get("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/operations/{opId}/stream", computeH.StreamEnvOpSSE)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/compute/nodes/{nodeId}/envs/operations/{opId}/cancel", computeH.CancelEnvOp)

			pr.Get("/workspaces/{wsId}/compute/bundles", computeH.ListWorkspaceBundles)
			pr.Post("/workspaces/{wsId}/compute/bundles/init", computeH.InitS3Bundle)
			pr.Post("/workspaces/{wsId}/compute/bundles/{bundleId}/complete", computeH.CompleteS3Bundle)
			pr.Delete("/workspaces/{wsId}/compute/bundles/{bundleId}", computeH.DeleteS3Bundle)

			pr.Get("/workspaces/{wsId}/compute/jobs", computeH.ListJobs)
			pr.Post("/workspaces/{wsId}/compute/jobs", computeH.SubmitJob)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}", computeH.GetJob)
			pr.Post("/workspaces/{wsId}/compute/jobs/{jobId}/cancel", computeH.CancelJob)
			pr.Patch("/workspaces/{wsId}/compute/jobs/{jobId}/priority", computeH.UpdateJobPriority)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/logs", computeH.GetJobLogs)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/logs/stream", computeH.StreamJobLogsSSE)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts", computeH.ListArtifacts)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/preview", computeH.PreviewArtifact)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/download", computeH.DownloadArtifact)
			pr.Get("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/archive", computeH.DownloadArtifactArchive)
			pr.Post("/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/archive/retry", computeH.RetryArtifactArchive)

			// 3D Printer management (proxied over sub-node agents)
			pr.Get("/workspaces/{wsId}/printers", nodeH.ListPrinters)
			pr.Post("/workspaces/{wsId}/printers/discover", nodeH.DiscoverPrinters)
			pr.Post("/workspaces/{wsId}/printers", nodeH.CreatePrinter)
			pr.Post("/workspaces/{wsId}/printers/hms/load", nodeH.LoadPrinterHMSCatalog)
			pr.Post("/workspaces/{wsId}/printers/hms/decode", nodeH.DecodePrinterHMS)
			pr.Post("/workspaces/{wsId}/printers/cloud/bambu", nodeH.BambuCloudAction)
			pr.Post("/workspaces/{wsId}/printers/cloud/flashforge", nodeH.FlashForgeCloudAction)
			pr.Get("/workspaces/{wsId}/printers/{printerId}", nodeH.GetPrinter)
			pr.Patch("/workspaces/{wsId}/printers/{printerId}", nodeH.UpdatePrinter)
			pr.Delete("/workspaces/{wsId}/printers/{printerId}", nodeH.DeletePrinter)
			pr.Get("/workspaces/{wsId}/printers/{printerId}/status", nodeH.GetPrinterStatus)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/connect", nodeH.ConnectPrinter)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/disconnect", nodeH.DisconnectPrinter)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/command", nodeH.ExecutePrinterCommand)
			pr.Get("/workspaces/{wsId}/printers/{printerId}/files", nodeH.ListPrinterFiles)
			pr.Get("/workspaces/{wsId}/printers/{printerId}/files/thumbnail", nodeH.FetchPrinterThumbnail)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/files/upload", nodeH.UploadPrinterFile)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/files/inspect-3mf", nodeH.InspectPrinter3MF)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/files/print", nodeH.StartPrinterJob)
			pr.Delete("/workspaces/{wsId}/printers/{printerId}/files", nodeH.DeletePrinterFile)
			pr.Get("/workspaces/{wsId}/printers/{printerId}/timelapses/download", nodeH.DownloadPrinterTimelapse)
			pr.Get("/workspaces/{wsId}/printers/{printerId}/camera/snapshot", nodeH.GetPrinterCameraSnapshot)
			pr.Post("/workspaces/{wsId}/printers/{printerId}/camera/ticket", nodeH.CreatePrinterCameraTicket)

			// Web 3D Slicer presets & optional external OrcaSlicer workers
			pr.Get("/workspaces/{wsId}/slicer/presets", slicerH.ListPresets)
			pr.Post("/workspaces/{wsId}/slicer/presets", slicerH.CreatePreset)
			pr.Patch("/workspaces/{wsId}/slicer/presets/{presetId}", slicerH.UpdatePreset)
			pr.Delete("/workspaces/{wsId}/slicer/presets/{presetId}", slicerH.DeletePreset)
			pr.Get("/workspaces/{wsId}/slicer/workers", slicerH.ListWorkers)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/slicer/workers", slicerH.CreateWorker)
			pr.With(auth.RequireSessionOnly).Patch("/workspaces/{wsId}/slicer/workers/{workerId}", slicerH.UpdateWorker)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}/slicer/workers/{workerId}", slicerH.DeleteWorker)
			pr.Post("/workspaces/{wsId}/slicer/workers/{workerId}/health", slicerH.CheckWorkerHealth)
			pr.Post("/workspaces/{wsId}/slicer/workers/{workerId}/slice", slicerH.ProxyWorkerSlice)
			pr.Get("/workspaces/{wsId}/slicer/compute-nodes", slicerH.ListComputeSlicerNodes)
			pr.Post("/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/health", slicerH.CheckComputeSlicerHealth)
			pr.With(auth.RequireSessionOnly).Post("/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/install", slicerH.InstallComputeSlicer)
			pr.Post("/workspaces/{wsId}/slicer/compute-nodes/{nodeId}/slice", slicerH.SliceWithComputeNode)

			// Admin Ops (strictly restricted to instance owners; mutations require interactive session)
			pr.Route("/admin", func(adm chi.Router) {
				adm.Use(auth.RequireScope(auth.ScopeAdmin), auth.RequireSystemOwner(pool))
				adm.Get("/overview", adminH.Overview)
				adm.Get("/migrations", adminH.Migrations)
				adm.Get("/db/status", adminH.DBStatus)
				adm.With(auth.RequireSessionOnly).Post("/db/failover", adminH.DBFailover)
				adm.With(auth.RequireSessionOnly).Post("/db/sync", adminH.DBSync)
				adm.Get("/backups", adminH.ListBackups)
				adm.With(auth.RequireSessionOnly).Post("/backups", adminH.CreateBackup)
				adm.With(auth.RequireSessionOnly).Post("/backups/{backupId}/verify", adminH.VerifyBackup)
				adm.With(auth.RequireSessionOnly).Get("/backups/{backupId}/download", adminH.DownloadBackup)
				adm.With(auth.RequireSessionOnly).Delete("/backups/{backupId}", adminH.DeleteBackup)
				adm.Get("/metrics/live", adminH.LiveMetrics)
				adm.Get("/metrics/prometheus", telemetry.NewPrometheusHandler(telemetry.PrometheusOptions{
					Collector:   deps.HTTPCollector,
					Authorize:   func(*http.Request) bool { return true },
					RuntimeFunc: runtimeMetricsFn,
				}).ServeHTTP)
				adm.With(auth.RequireSessionOnly).Get("/logs", adminH.ListSystemLogs)
				adm.With(auth.RequireSessionOnly).Get("/logs/export", adminH.ExportSystemLogs)
				adm.With(auth.RequireSessionOnly).Get("/logs/summary", adminH.GetSystemLogsSummary)
				adm.With(auth.RequireSessionOnly).Get("/logs/{logId}", adminH.GetSystemLog)
				adm.Get("/reports", adminH.ListReports)
				adm.Get("/reports/schedule", adminH.GetReportSchedule)
				adm.With(auth.RequireSessionOnly).Patch("/reports/schedule", adminH.UpdateReportSchedule)
				adm.With(auth.RequireSessionOnly).Post("/reports/generate", adminH.GenerateReport)
				adm.Get("/reports/{reportId}", adminH.GetReport)
				adm.With(auth.RequireSessionOnly).Delete("/reports/{reportId}", adminH.DeleteReport)
				adm.Get("/agent-ota/status", adminH.AgentOTAStatus)
				adm.With(auth.RequireSessionOnly).Patch("/agent-ota/settings", adminH.UpdateAgentOTASettings)
				adm.With(auth.RequireSessionOnly).Post("/agent-ota/check", adminH.CheckAgentOTA)
				adm.With(auth.RequireSessionOnly).Post("/agent-ota/sync", adminH.SyncAgentReleases)
				adm.Get("/storage/settings", adminH.GetStorageSettings)
				adm.With(auth.RequireSessionOnly).Patch("/storage/settings", adminH.UpdateStorageSettings)
				adm.With(auth.RequireSessionOnly).Post("/storage/test", adminH.TestStorageConnection)
				adm.With(auth.RequireSessionOnly).Post("/storage/test-moderation", adminH.TestModeration)
				adm.With(auth.RequireSessionOnly).Post("/storage/migrate-local", adminH.StartStorageMigration)
				adm.Get("/storage/migrate-local", adminH.GetStorageMigrationStatus)
				adm.Get("/ai-settings", aiAssistH.GetSettings)
				adm.With(auth.RequireSessionOnly).Patch("/ai-settings", aiAssistH.UpdateSettings)
				adm.With(auth.RequireSessionOnly).Post("/ai-settings/test", aiAssistH.TestConnection)
				adm.Get("/users", adminH.ListUsers)
				adm.With(auth.RequireSessionOnly).Post("/users", adminH.CreateUser)
				adm.With(auth.RequireSessionOnly).Patch("/users/{userId}", adminH.UpdateUser)
				adm.With(auth.RequireSessionOnly).Post("/users/{userId}/password", adminH.ResetUserPassword)
			})
		})
	})

	// Optional embedded SPA frontend (-tags embed_ui)
	if cfg.ServeUI {
		if uiHandler := webui.Handler(); uiHandler != nil {
			checkInitialized := func(ctx context.Context) (bool, error) {
				if pool == nil || pool.ActivePool() == nil {
					return false, nil
				}
				var initialized bool
				if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&initialized); err != nil {
					return false, err
				}
				return initialized, nil
			}
			r.NotFound(newEmbeddedUIHandler(checkInitialized, uiHandler).ServeHTTP)
		}
	}

	return r
}

func isSetupUIPath(rawPath string) bool {
	clean := path.Clean("/" + rawPath)
	return clean == "/setup" || strings.HasPrefix(clean, "/setup/")
}

func newEmbeddedUIHandler(checkInitialized func(ctx context.Context) (bool, error), uiHandler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSetupUIPath(r.URL.Path) && checkInitialized != nil {
			if initialized, err := checkInitialized(r.Context()); err == nil && initialized {
				w.Header().Set("Cache-Control", "no-store")
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					http.Redirect(w, r, "/", http.StatusFound)
					return
				}
				w.Header().Set("Allow", "GET, HEAD")
				httpx.WriteError(w, httpx.NewError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed"))
				return
			}
		}
		uiHandler.ServeHTTP(w, r)
	})
}
