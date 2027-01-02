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
	TargetUserID   *uuid.UUID `json:"target_user_id,omitempty"`
	Timestamp      time.Time  `json:"ts"`
	OriginInstance string     `json:"origin,omitempty"`
}

func ChannelForWorkspace(wsID uuid.UUID) string {
	return "if:events:ws:" + wsID.String()
}

type subscriber struct {
	userID uuid.UUID
	ch     chan Event
	dirty  atomic.Bool
}

// Broker provides hybrid realtime SSE delivery:
// - Events always fan out immediately to local in-process subscribers (works with Redis down/disabled).
// - When Redis is available, events are also broadcast across peer replicas via a single shared PSubscribe loop.
type Broker struct {
	redis      *redisx.Client
	db         *db.Manager
	instanceID string

	keepaliveInterval time.Duration
	verifyPrincipalFn func(ctx context.Context, p auth.Principal) (bool, error)
	loadACLFn         func(ctx context.Context, wsID, userID uuid.UUID) (map[uuid.UUID]struct{}, bool, string, error)

	mu          sync.RWMutex
	subs        map[uuid.UUID]map[*subscriber]struct{}
	activeCount atomic.Int64
}

func NewBroker(redis *redisx.Client, db *db.Manager) *Broker {
	return &Broker{
		redis:             redis,
		db:                db,
		instanceID:        id.New().String(),
		keepaliveInterval: 20 * time.Second,
		subs:              make(map[uuid.UUID]map[*subscriber]struct{}),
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

func (b *Broker) subscribe(wsID, userID uuid.UUID) (*subscriber, func()) {
	sub := &subscriber{
		userID: userID,
		ch:     make(chan Event, subChannelBuf),
	}
	b.mu.Lock()
	set, ok := b.subs[wsID]
	if !ok {
		set = make(map[*subscriber]struct{})
		b.subs[wsID] = set
	}
	set[sub] = struct{}{}
	b.mu.Unlock()
	b.activeCount.Add(1)

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if set, ok := b.subs[wsID]; ok {
				delete(set, sub)
				if len(set) == 0 {
					delete(b.subs, wsID)
				}
			}
			b.mu.Unlock()
			b.activeCount.Add(-1)
		})
	}
	return sub, unsubscribe
}

func (b *Broker) fanOutLocal(ev Event) {
	b.mu.RLock()
	set := b.subs[ev.WorkspaceID]
	if len(set) == 0 {
		b.mu.RUnlock()
		return
	}
	targets := make([]*subscriber, 0, len(set))
	for sub := range set {
		targets = append(targets, sub)
	}
	b.mu.RUnlock()

	for _, sub := range targets {
		if ev.TargetUserID != nil && *ev.TargetUserID != sub.userID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber: mark dirty so ServeSSE reloads ACLs and emits a resync
			// before delivering any further events (preventing stale-ACL leaks on dropped
			// member.*/project.* updates).
			sub.dirty.Store(true)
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

func shouldDeliverEvent(ev Event, wsRole string, userID uuid.UUID, allowedIDs map[uuid.UUID]struct{}, allProjects bool) bool {
	if ev.TargetUserID != nil && *ev.TargetUserID != userID {
		return false
	}

	// Project-scoped events require access to the specific project.
	if ev.ProjectID != nil {
		if allProjects {
			return true
		}
		_, canSee := allowedIDs[*ev.ProjectID]
		return canSee
	}

	// Workspace-level events: guests may only observe workspace lifecycle updates and
	// their own membership events; hide other members' member.*, page.*, node.*, etc.
	if wsRole == auth.RoleGuest {
		if strings.HasPrefix(ev.Type, "workspace.") {
			return true
		}
		if strings.HasPrefix(ev.Type, "member.") {
			return ev.EntityID != nil && *ev.EntityID == userID
		}
		return false
	}
	return true
}

func (b *Broker) verifyPrincipalDB(ctx context.Context, p auth.Principal) (bool, error) {
	if b.db == nil {
		return false, fmt.Errorf("database manager not configured")
	}
	var active bool
	if p.AuthKind == auth.AuthCookie && p.SessionHash != "" {
		err := b.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM user_sessions s
				JOIN users u ON u.id = s.user_id
				WHERE s.token_hash = $1
				  AND s.user_id = $2
				  AND s.expires_at > NOW()
				  AND u.is_active = TRUE
			)
		`, p.SessionHash, p.UserID).Scan(&active)
		return active, err
	}
	if p.AuthKind == auth.AuthPAT && p.TokenHash != "" {
		err := b.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM api_tokens t
				JOIN users u ON u.id = t.user_id
				WHERE t.token_hash = $1
				  AND t.user_id = $2
				  AND (t.expires_at IS NULL OR t.expires_at > NOW())
				  AND u.is_active = TRUE
			)
		`, p.TokenHash, p.UserID).Scan(&active)
		return active, err
	}
	err := b.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM users WHERE id = $1 AND is_active = TRUE
		)
	`, p.UserID).Scan(&active)
	return active, err
}

func (b *Broker) ServeSSE(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteErrorForRequest(w, r, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	loadACL := b.loadACLFn
	if loadACL == nil {
		loadACL = func(ctx context.Context, wsID, userID uuid.UUID) (map[uuid.UUID]struct{}, bool, string, error) {
			return auth.AccessibleProjectIDs(ctx, b.db, wsID, userID)
		}
	}
	verifyPrincipal := b.verifyPrincipalFn
	if verifyPrincipal == nil {
		verifyPrincipal = b.verifyPrincipalDB
	}

	allowedIDs, allProjects, wsRole, err := loadACL(r.Context(), wsID, principal.UserID)
	if err != nil {
		httpx.WriteErrorForRequest(w, r, err)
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

	emitResync := func() {
		_, _ = fmt.Fprintf(w, "event: resync\ndata: {\"workspace_id\":%q}\n\n", wsID.String())
		flusher.Flush()
	}

	// Emit resync on every connect/reconnect so clients refresh active queries cleanly.
	emitResync()

	ctx := r.Context()
	sub, unsubscribe := b.subscribe(wsID, principal.UserID)
	defer unsubscribe()

	interval := b.keepaliveInterval
	if interval <= 0 {
		interval = 20 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	refreshAndVerify := func() bool {
		valid, vErr := verifyPrincipal(ctx, principal)
		if vErr != nil || !valid {
			return false
		}
		refreshedIDs, refreshedAll, refreshedRole, aclErr := loadACL(ctx, wsID, principal.UserID)
		if aclErr != nil {
			return false
		}
		allowedIDs, allProjects, wsRole = refreshedIDs, refreshedAll, refreshedRole
		return true
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !refreshAndVerify() {
				return
			}
			if sub.dirty.Swap(false) {
				emitResync()
			}
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-sub.ch:
			// If any events were dropped due to channel backpressure, immediately reload ACLs
			// and re-verify the session BEFORE delivering buffered events, and force a resync.
			if sub.dirty.Swap(false) {
				if !refreshAndVerify() {
					return
				}
				emitResync()
			}

			if ev.Type == eventTypeResync {
				if !refreshAndVerify() {
					return
				}
				emitResync()
				continue
			}

			// Refresh subscriber ACL cache when membership or project visibility changes.
			if strings.HasPrefix(ev.Type, "project.") || strings.HasPrefix(ev.Type, "member.") {
				refreshedIDs, refreshedAll, refreshedRole, aclErr := loadACL(ctx, wsID, principal.UserID)
				if aclErr != nil {
					// User may have been removed from workspace; close stream.
					return
				}
				allowedIDs, allProjects, wsRole = refreshedIDs, refreshedAll, refreshedRole
			}

			if !shouldDeliverEvent(ev, wsRole, principal.UserID, allowedIDs, allProjects) {
				continue
			}

			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "id: %s\nevent: update\ndata: %s\n\n", ev.EventID, string(payload))
			flusher.Flush()

			if ev.Type == "workspace.deleted" {
				return
			}
		}
	}
}
