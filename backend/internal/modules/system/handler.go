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
	db               *pgxpool.Pool
	redis            *redisx.Client
	registrationOpen bool
	serveUI          bool
}

func NewHandler(db *pgxpool.Pool, redis *redisx.Client, registrationOpen, serveUI bool) *Handler {
	return &Handler{
		db:               db,
		redis:            redis,
		registrationOpen: registrationOpen,
		serveUI:          serveUI,
	}
}

func (h *Handler) Healthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) Readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	pgOK := h.db.Ping(ctx) == nil
	redisOK := h.redis.Ping(ctx) == nil
	status := http.StatusOK
	if !pgOK || !redisOK {
		status = http.StatusServiceUnavailable
	}
	httpx.WriteJSON(w, status, map[string]any{
		"postgres": pgOK,
		"redis":    redisOK,
	})
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	var userCount int64
	if err := h.db.QueryRow(r.Context(), "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"name":              "InfoFlow",
		"initialized":       userCount > 0,
		"registration_open": h.registrationOpen,
		"ui_embedded":       webui.Embedded && h.serveUI,
	})
}
