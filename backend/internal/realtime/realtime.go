package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Event carries only minimal invalidation metadata (never sensitive entity bodies).
type Event struct {
	EventID     string     `json:"event_id"`
	Type        string     `json:"type"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   *uuid.UUID `json:"project_id,omitempty"`
	EntityID    *uuid.UUID `json:"entity_id,omitempty"`
	Timestamp   time.Time  `json:"ts"`
}

func ChannelForWorkspace(wsID uuid.UUID) string {
	return "if:events:ws:" + wsID.String()
}

type Broker struct {
	redis *redisx.Client
	db    *pgxpool.Pool
}

func NewBroker(redis *redisx.Client, db *pgxpool.Pool) *Broker {
	return &Broker{redis: redis, db: db}
}

func (b *Broker) Publish(ctx context.Context, ev Event) {
	if b == nil || b.redis == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = id.New().String()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if err := b.redis.PublishJSON(ctx, ChannelForWorkspace(ev.WorkspaceID), ev); err != nil {
		slog.Warn("failed to publish realtime event", "type", ev.Type, "ws_id", ev.WorkspaceID, "err", err)
	}
}

func (b *Broker) ServeSSE(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	allowedIDs, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), b.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteError(w, httpx.Internal("streaming unsupported"))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Emit resync on every connect/reconnect so clients refresh active queries cleanly.
	_, _ = fmt.Fprintf(w, "event: resync\ndata: {\"workspace_id\":%q}\n\n", wsID.String())
	flusher.Flush()

	ctx := r.Context()
	pubsub := b.redis.Subscribe(ctx, ChannelForWorkspace(wsID))
	defer pubsub.Close()

	msgCh := pubsub.Channel()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case msg, ok := <-msgCh:
			if !ok {
				return
			}
			var ev Event
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				continue
			}

			// Refresh subscriber ACL cache when membership or project visibility changes.
			if strings.HasPrefix(ev.Type, "project.") || strings.HasPrefix(ev.Type, "member.") {
				refreshedIDs, refreshedAll, refreshedRole, aclErr := auth.AccessibleProjectIDs(ctx, b.db, wsID, principal.UserID)
				if aclErr != nil {
					// User may have been removed from workspace; close stream.
					return
				}
				allowedIDs, allProjects, wsRole = refreshedIDs, refreshedAll, refreshedRole
			}

			// Filter project-scoped events so guests/non-members never observe inaccessible project IDs.
			if ev.ProjectID != nil && !allProjects {
				if _, canSee := allowedIDs[*ev.ProjectID]; !canSee {
					continue
				}
			}
			// Workspace-level page events are hidden from guests.
			if ev.ProjectID == nil && strings.HasPrefix(ev.Type, "page.") && wsRole == auth.RoleGuest {
				continue
			}

			_, _ = fmt.Fprintf(w, "id: %s\nevent: update\ndata: %s\n\n", ev.EventID, msg.Payload)
			flusher.Flush()
		}
	}
}
