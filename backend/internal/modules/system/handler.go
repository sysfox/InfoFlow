package system

import (
	"context"
	"net/http"
	"time"

	"github.com/infoflow/infoflow/backend/internal/buildinfo"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/webui"
)

type Handler struct {
	db                *db.Manager
	redis             *redisx.Client
	registrationOpen  bool
	serveUI           bool
	readyRequireRedis bool
}

func NewHandler(dbMgr *db.Manager, redis *redisx.Client, registrationOpen, serveUI bool, readyRequireRedis ...bool) *Handler {
	reqRedis := false
	if len(readyRequireRedis) > 0 {
		reqRedis = readyRequireRedis[0]
	}
	return &Handler{
		db:                dbMgr,
		redis:             redis,
		registrationOpen:  registrationOpen,
		serveUI:           serveUI,
		readyRequireRedis: reqRedis,
	}
}

func (h *Handler) Healthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) Readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	pgOK := h.db.Ping(ctx) == nil
	dbStatus := h.db.Status()
	redisMode := redisx.ModeDisabled
	redisOK := false
	if h.redis != nil {
		redisMode = h.redis.Mode()
		if redisMode != redisx.ModeDisabled {
			redisOK = h.redis.Ping(ctx) == nil
			redisMode = h.redis.Mode()
		}
	}

	overall := "ok"
	status := http.StatusOK
	if !pgOK || (h.readyRequireRedis && !redisOK) {
		overall = "unavailable"
		status = http.StatusServiceUnavailable
	} else if redisMode == redisx.ModeDegraded || dbStatus.State != db.StatePrimaryActive {
		overall = "degraded"
	}

	httpx.WriteJSON(w, status, map[string]any{
		"status":                  overall,
		"postgres":                pgOK,
		"db_active_node":          dbStatus.ActiveNode,
		"db_state":                dbStatus.State,
		"db_secondary_configured": dbStatus.Secondary.Configured,
		"db_secondary_healthy":    dbStatus.Secondary.Healthy,
		"redis":                   redisOK,
		"redis_mode":              redisMode,
	})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	var userCount int64
	if err := h.db.QueryRow(r.Context(), "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		httpx.WriteError(w, err)
		return
	}
	initialized := userCount > 0
	redisMode := redisx.ModeDisabled
	if h.redis != nil {
		redisMode = h.redis.Mode()
	}
	dbStatus := h.db.Status()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"name":              "InfoFlow",
		"version":           buildinfo.Version,
		"initialized":       initialized,
		"registration_open": h.registrationOpen && initialized,
		"ui_embedded":       webui.Embedded && h.serveUI,
		"redis_mode":        redisMode,
		"db_state":          dbStatus.State,
		"db_active_node":    dbStatus.ActiveNode,
		"degraded":          redisMode == redisx.ModeDegraded || dbStatus.State != db.StatePrimaryActive,
	})
}
