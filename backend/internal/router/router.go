package router

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/config"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/admin"
	"github.com/infoflow/infoflow/backend/internal/modules/attachment"
	authmod "github.com/infoflow/infoflow/backend/internal/modules/auth"
	"github.com/infoflow/infoflow/backend/internal/modules/cycle"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/modules/module"
	"github.com/infoflow/infoflow/backend/internal/modules/page"
	"github.com/infoflow/infoflow/backend/internal/modules/project"
	"github.com/infoflow/infoflow/backend/internal/modules/search"
	"github.com/infoflow/infoflow/backend/internal/modules/system"
	"github.com/infoflow/infoflow/backend/internal/modules/token"
	"github.com/infoflow/infoflow/backend/internal/modules/workspace"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/infoflow/infoflow/backend/internal/webui"
)

// RuntimeDeps bundles optional background services wired into the HTTP router.
type RuntimeDeps struct {
	Sessions      *auth.SessionStore
	Broker        *realtime.Broker
	Backup        *backup.Service
	HTTPCollector *telemetry.HTTPCollector
	Reporter      *telemetry.Reporter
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
	authenticator := auth.NewAuthenticator(sessions, pool, cfg.CORSOrigins)
	adminH := admin.NewHandler(pool, rdb, deps.Backup, deps.Reporter)

	sysH := system.NewHandler(pool, rdb, cfg.AllowRegistration, cfg.ServeUI, cfg.ReadyRequireRedis)
	authH := authmod.NewHandler(pool, rdb, sessions, cookieCfg, cfg.AllowRegistration)
	tokenH := token.NewHandler(pool)
	wsH := workspace.NewHandler(pool, rdb, sessions, cookieCfg, broker)
	projH := project.NewHandler(pool, rdb, broker)
	issueH := issue.NewHandler(pool, broker)
	cycleH := cycle.NewHandler(pool, broker)
	modH := module.NewHandler(pool, broker)
	pageH := page.NewHandler(pool, broker)
	attH := attachment.NewHandler(pool, store, cfg.SigningSecret, cfg.MaxUploadBytes())
	searchH := search.NewHandler(pool)

	// Health checks
	r.Get("/healthz", sysH.Healthz)
	r.Get("/readyz", sysH.Readyz)

	r.Route("/api/v1", func(api chi.Router) {
		api.Get("/system/status", sysH.Status)

		// Public auth routes
		api.Post("/auth/setup", authH.Setup)
		api.Post("/auth/register", authH.Register)
		api.Post("/auth/login", authH.Login)
		api.With(authenticator.OptionalAuth).Post("/auth/logout", authH.Logout)

		// Public invite preview & dual-mode accept
		api.Get("/invites/{token}", wsH.PreviewInvite)
		api.With(authenticator.OptionalAuth).Post("/invites/{token}/accept", wsH.AcceptInvite)

		// Attachment download supports signed URLs or authenticated cookie/Bearer
		api.With(authenticator.OptionalAuth).Get("/workspaces/{wsId}/attachments/{attachmentId}", attH.Download)

		// Authenticated routes (Session or PAT)
		api.Group(func(pr chi.Router) {
			pr.Use(authenticator.RequireAuth)

			pr.Get("/auth/me", authH.Me)

			// Session-only sensitive account routes (PAT rejected with 403 SESSION_REQUIRED)
			pr.Group(func(so chi.Router) {
				so.Use(auth.RequireSessionOnly)
				so.Patch("/auth/me", authH.UpdateMe)
				so.Post("/auth/password", authH.ChangePassword)

				so.Get("/tokens", tokenH.List)
				so.Post("/tokens", tokenH.Create)
				so.Delete("/tokens/{tokenId}", tokenH.Delete)
			})

			// Workspaces
			pr.Get("/workspaces", wsH.List)
			pr.Post("/workspaces", wsH.Create)
			pr.Get("/workspaces/{wsId}", wsH.Get)
			pr.Patch("/workspaces/{wsId}", wsH.Update)
			pr.With(auth.RequireSessionOnly).Delete("/workspaces/{wsId}", wsH.Delete)

			// Workspace members & invites
			pr.Get("/workspaces/{wsId}/members", wsH.ListMembers)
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

			// Realtime SSE
			pr.Get("/workspaces/{wsId}/events", broker.ServeSSE)

			// Admin Ops (strictly restricted to instance owners; mutations require interactive session)
			pr.Route("/admin", func(adm chi.Router) {
				adm.Use(auth.RequireSystemOwner(pool))
				adm.Get("/overview", adminH.Overview)
				adm.Get("/migrations", adminH.Migrations)
				adm.Get("/db/status", adminH.DBStatus)
				adm.With(auth.RequireSessionOnly).Post("/db/failover", adminH.DBFailover)
				adm.With(auth.RequireSessionOnly).Post("/db/sync", adminH.DBSync)
				adm.Get("/backups", adminH.ListBackups)
				adm.With(auth.RequireSessionOnly).Post("/backups", adminH.CreateBackup)
				adm.Post("/backups/{backupId}/verify", adminH.VerifyBackup)
				adm.With(auth.RequireSessionOnly).Get("/backups/{backupId}/download", adminH.DownloadBackup)
				adm.With(auth.RequireSessionOnly).Delete("/backups/{backupId}", adminH.DeleteBackup)
				adm.Get("/metrics/live", adminH.LiveMetrics)
				adm.Get("/reports", adminH.ListReports)
				adm.Get("/reports/{reportId}", adminH.GetReport)
				adm.With(auth.RequireSessionOnly).Post("/reports/generate", adminH.GenerateReport)
			})
		})
	})

	// Optional embedded SPA frontend (-tags embed_ui)
	if cfg.ServeUI {
		if uiHandler := webui.Handler(); uiHandler != nil {
			r.NotFound(uiHandler.ServeHTTP)
		}
	}

	return r
}
