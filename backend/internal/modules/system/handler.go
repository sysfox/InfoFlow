package system

import (
	"context"
	"net/http"
	"time"

	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/webui"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct {
	db                *pgxpool.Pool
	redis             *redisx.Client
	registrationOpen  bool
	serveUI           bool
	readyRequireRedis bool
}

func NewHandler(db *pgxpool.Pool, redis *redisx.Client, registrationOpen, serveUI bool, readyRequireRedis ...bool) *Handler {
	reqRedis := false
	if len(readyRequireRedis) > 0 {
		reqRedis = readyRequireRedis[0]
	}
	return &Handler{
		db:                db,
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
	} else if redisMode == redisx.ModeDegraded {
		overall = "degraded"
	}

	httpx.WriteJSON(w, status, map[string]any{
		"status":     overall,
		"postgres":   pgOK,
		"redis":      redisOK,
		"redis_mode": redisMode,
	})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	var userCount int64
	if err := h.db.QueryRow(r.Context(), "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		httpx.WriteError(w, err)
		return
	}
	redisMode := redisx.ModeDisabled
	if h.redis != nil {
		redisMode = h.redis.Mode()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"name":              "InfoFlow",
		"initialized":       userCount > 0,
		"registration_open": h.registrationOpen,
		"ui_embedded":       webui.Embedded && h.serveUI,
		"redis_mode":        redisMode,
		"degraded":          redisMode == redisx.ModeDegraded,
	})
}
