package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/db"
)

const (
	eventPatternAll = "if:events:ws:*"
	eventTypeResync = "__resync__"
	subChannelBuf   = 32
)

// Event carries only minimal invalidation metadata (never sensitive entity bodies).
type Event struct {
	EventID        string     `json:"event_id"`
	Type           string     `json:"type"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	ProjectID      *uuid.UUID `json:"project_id,omitempty"`
	EntityID       *uuid.UUID `json:"entity_id,omitempty"`
	Timestamp      time.Time  `json:"ts"`
	OriginInstance string     `json:"origin,omitempty"`
}

func ChannelForWorkspace(wsID uuid.UUID) string {
	return "if:events:ws:" + wsID.String()
}

// Broker provides hybrid realtime SSE delivery:
// - Events always fan out immediately to local in-process subscribers (works with Redis down/disabled).
// - When Redis is available, events are also broadcast across peer replicas via a single shared PSubscribe loop.
type Broker struct {
	redis      *redisx.Client
	db         *db.Manager
	instanceID string

	mu          sync.RWMutex
	subs        map[uuid.UUID]map[chan Event]struct{}
	activeCount atomic.Int64
}

func NewBroker(redis *redisx.Client, db *db.Manager) *Broker {
	return &Broker{
		redis:      redis,
		db:         db,
		instanceID: id.New().String(),
		subs:       make(map[uuid.UUID]map[chan Event]struct{}),
	}
}

// ActiveConnections returns the number of currently open local SSE streams.
func (b *Broker) ActiveConnections() int64 {
	if b == nil {
		return 0
	}
	return b.activeCount.Load()
}

// Start runs a resilient Redis PSubscribe loop to receive events from peer replicas.
// If Redis is disabled or temporarily down, local delivery keeps working seamlessly.
func (b *Broker) Start(ctx context.Context) {
	if b == nil || b.redis == nil || b.redis.RDB == nil {
		return
	}

	everConnected := false
	backoff := 2 * time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}
		if !b.redis.IsAvailable() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < maxBackoff {
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		pubsub := b.redis.PSubscribe(ctx, eventPatternAll)
		if pubsub == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}

		if everConnected {
			b.broadcastResyncAll()
			slog.Info("realtime redis subscription recovered; triggered client resync")
		}
		everConnected = true
		backoff = 2 * time.Second

		msgCh := pubsub.Channel()
		loopActive := true
		for loopActive {
			select {
			case <-ctx.Done():
				_ = pubsub.Close()
				return
			case msg, ok := <-msgCh:
				if !ok {
					slog.Warn("realtime redis subscription closed; will reconnect")
					loopActive = false
					break
				}
				var ev Event
				if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
					continue
				}
				// Skip events originated by this instance (already fanned out locally).
				if ev.OriginInstance == b.instanceID {
					continue
				}
				b.fanOutLocal(ev)
			}
		}
		_ = pubsub.Close()

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (b *Broker) subscribe(wsID uuid.UUID) (chan Event, func()) {
	ch := make(chan Event, subChannelBuf)
	b.mu.Lock()
	set, ok := b.subs[wsID]
	if !ok {
		set = make(map[chan Event]struct{})
		b.subs[wsID] = set
	}
	set[ch] = struct{}{}
	b.mu.Unlock()
	b.activeCount.Add(1)

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if set, ok := b.subs[wsID]; ok {
				delete(set, ch)
				if len(set) == 0 {
					delete(b.subs, wsID)
				}
			}
			b.mu.Unlock()
			b.activeCount.Add(-1)
		})
	}
	return ch, unsubscribe
}

func (b *Broker) fanOutLocal(ev Event) {
	b.mu.RLock()
	set := b.subs[ev.WorkspaceID]
	if len(set) == 0 {
		b.mu.RUnlock()
		return
	}
	targets := make([]chan Event, 0, len(set))
	for ch := range set {
		targets = append(targets, ch)
	}
	b.mu.RUnlock()

	for _, ch := range targets {
		select {
		case ch <- ev:
		default:
			// Slow subscriber: drop instead of blocking publishers.
		}
	}
}

func (b *Broker) broadcastResyncAll() {
	b.mu.RLock()
	wsIDs := make([]uuid.UUID, 0, len(b.subs))
	for wsID := range b.subs {
		wsIDs = append(wsIDs, wsID)
	}
	b.mu.RUnlock()

	for _, wsID := range wsIDs {
		b.fanOutLocal(Event{
			Type:        eventTypeResync,
			WorkspaceID: wsID,
			Timestamp:   time.Now().UTC(),
		})
	}
}

func (b *Broker) Publish(ctx context.Context, ev Event) {
	if b == nil {
		return
	}
	if ev.EventID == "" {
		ev.EventID = id.New().String()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	ev.OriginInstance = b.instanceID

	// Always deliver locally first so single-instance & Redis-down deployments stay realtime.
	b.fanOutLocal(ev)

	if b.redis != nil && b.redis.IsAvailable() {
		if err := b.redis.PublishJSON(ctx, ChannelForWorkspace(ev.WorkspaceID), ev); err != nil {
			slog.Warn("failed to publish realtime event to redis; delivered locally",
				"type", ev.Type, "ws_id", ev.WorkspaceID, "err", err)
		}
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
	evCh, unsubscribe := b.subscribe(wsID)
	defer unsubscribe()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-evCh:
			if ev.Type == eventTypeResync {
				_, _ = fmt.Fprintf(w, "event: resync\ndata: {\"workspace_id\":%q}\n\n", wsID.String())
				flusher.Flush()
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

			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "id: %s\nevent: update\ndata: %s\n\n", ev.EventID, string(payload))
			flusher.Flush()
		}
	}
}
