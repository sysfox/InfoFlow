package realtime

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestBrokerLocalFanOutWithoutRedis(t *testing.T) {
	broker := NewBroker(nil, nil)
	wsID := uuid.New()
	otherWS := uuid.New()

	sub1, unsub1 := broker.subscribe(wsID, uuid.New())
	defer unsub1()
	sub2, unsub2 := broker.subscribe(wsID, uuid.New())
	defer unsub2()
	subOther, unsubOther := broker.subscribe(otherWS, uuid.New())
	defer unsubOther()

	if got := broker.ActiveConnections(); got != 3 {
		t.Fatalf("expected 3 active connections, got %d", got)
	}

	broker.Publish(context.Background(), Event{
		Type:        "issue.updated",
		WorkspaceID: wsID,
	})

	for i, ch := range []chan Event{sub1.ch, sub2.ch} {
		select {
		case ev := <-ch:
			if ev.Type != "issue.updated" || ev.WorkspaceID != wsID {
				t.Fatalf("subscriber %d got unexpected event: %+v", i, ev)
			}
			if ev.EventID == "" || ev.OriginInstance == "" {
				t.Fatalf("subscriber %d missing event metadata: %+v", i, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d timed out waiting for event", i)
		}
	}

	select {
	case ev := <-subOther.ch:
		t.Fatalf("other workspace should not receive event, got %+v", ev)
	default:
	}

	unsub1()
	if got := broker.ActiveConnections(); got != 2 {
		t.Fatalf("expected 2 active connections after unsub1, got %d", got)
	}
	// Idempotent unsubscribe
	unsub1()
	if got := broker.ActiveConnections(); got != 2 {
		t.Fatalf("expected idempotent unsub, got %d", got)
	}
}

func TestBrokerNonBlockingSlowSubscriberMarksDirty(t *testing.T) {
	broker := NewBroker(nil, nil)
	wsID := uuid.New()
	sub, unsub := broker.subscribe(wsID, uuid.New())
	defer unsub()

	done := make(chan struct{})
	go func() {
		for i := 0; i < subChannelBuf+20; i++ {
			broker.Publish(context.Background(), Event{
				Type:        "issue.created",
				WorkspaceID: wsID,
			})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on slow subscriber")
	}

	if len(sub.ch) != subChannelBuf {
		t.Fatalf("expected channel full at %d, got %d", subChannelBuf, len(sub.ch))
	}
	if !sub.dirty.Load() {
		t.Fatal("expected slow subscriber to be marked dirty after channel-full drops")
	}
}

func TestShouldDeliverEventGuestFiltering(t *testing.T) {
	guestID := uuid.New()
	otherUserID := uuid.New()
	allowedProj := uuid.New()
	privateProj := uuid.New()
	nodeID := uuid.New()
	pageID := uuid.New()
	wsID := uuid.New()

	allowed := map[uuid.UUID]struct{}{allowedProj: {}}

	cases := []struct {
		name string
		ev   Event
		role string
		all  bool
		want bool
	}{
		{"guest hides other member.joined", Event{Type: "member.joined", EntityID: &otherUserID}, auth.RoleGuest, false, false},
		{"guest hides other member.updated", Event{Type: "member.updated", EntityID: &otherUserID}, auth.RoleGuest, false, false},
		{"guest hides other member.removed", Event{Type: "member.removed", EntityID: &otherUserID}, auth.RoleGuest, false, false},
		{"guest sees self member.updated", Event{Type: "member.updated", EntityID: &guestID}, auth.RoleGuest, false, true},
		{"guest hides workspace page.created", Event{Type: "page.created", EntityID: &pageID}, auth.RoleGuest, false, false},
		{"guest hides workspace node.online", Event{Type: "node.online", EntityID: &nodeID}, auth.RoleGuest, false, false},
		{"guest hides workspace node.alert", Event{Type: "node.alert", EntityID: &nodeID}, auth.RoleGuest, false, false},
		{"guest sees workspace.deleted", Event{Type: "workspace.deleted", EntityID: &wsID}, auth.RoleGuest, false, true},
		{"guest sees assigned project issue.updated", Event{Type: "issue.updated", ProjectID: &allowedProj}, auth.RoleGuest, false, true},
		{"guest hides unassigned project issue.updated", Event{Type: "issue.updated", ProjectID: &privateProj}, auth.RoleGuest, false, false},
		{"member sees workspace node.online", Event{Type: "node.online", EntityID: &nodeID}, auth.RoleMember, false, true},
		{"member sees other member.joined", Event{Type: "member.joined", EntityID: &otherUserID}, auth.RoleMember, false, true},
		{"member hides unassigned private project", Event{Type: "issue.updated", ProjectID: &privateProj}, auth.RoleMember, false, false},
		{"owner sees all projects", Event{Type: "issue.updated", ProjectID: &privateProj}, auth.RoleOwner, true, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldDeliverEvent(tc.ev, tc.role, guestID, allowed, tc.all)
			if got != tc.want {
				t.Fatalf("shouldDeliverEvent(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

type syncRecorder struct {
	mu     sync.Mutex
	header http.Header
	code   int
	buf    bytes.Buffer
}

func newSyncRecorder() *syncRecorder {
	return &syncRecorder{header: make(http.Header), code: http.StatusOK}
}

func (s *syncRecorder) Header() http.Header { return s.header }
func (s *syncRecorder) WriteHeader(code int) {
	s.mu.Lock()
	s.code = code
	s.mu.Unlock()
}
func (s *syncRecorder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *syncRecorder) Flush() {}
func (s *syncRecorder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func newSSERequest(ctx context.Context, wsID, userID uuid.UUID) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/events", nil).WithContext(ctx)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("wsId", wsID.String())
	ctx = context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = auth.ContextWithPrincipal(ctx, auth.Principal{
		UserID:      userID,
		AuthKind:    auth.AuthCookie,
		SessionHash: "sesshash",
	})
	return req.WithContext(ctx)
}

func TestServeSSEReverifiesSessionOnKeepaliveTick(t *testing.T) {
	wsID := uuid.New()
	userID := uuid.New()
	var sessionValid atomic.Bool
	sessionValid.Store(true)

	broker := NewBroker(nil, nil)
	broker.keepaliveInterval = 15 * time.Millisecond
	broker.verifyPrincipalFn = func(_ context.Context, _ auth.Principal) (bool, error) {
		return sessionValid.Load(), nil
	}
	broker.loadACLFn = func(_ context.Context, _, _ uuid.UUID) (map[uuid.UUID]struct{}, bool, string, error) {
		return map[uuid.UUID]struct{}{}, true, auth.RoleOwner, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec := newSyncRecorder()
	done := make(chan struct{})
	go func() {
		broker.ServeSSE(rec, newSSERequest(ctx, wsID, userID))
		close(done)
	}()

	// Wait until subscribed, then revoke session.
	deadline := time.Now().Add(time.Second)
	for broker.ActiveConnections() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	sessionValid.Store(false)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ServeSSE did not terminate after session revocation on keepalive tick")
	}
}

func TestServeSSEWorkspaceDeletedClosesStreamAndDropTriggersResync(t *testing.T) {
	wsID := uuid.New()
	userID := uuid.New()
	var aclReloads atomic.Int32

	broker := NewBroker(nil, nil)
	broker.keepaliveInterval = time.Hour
	broker.verifyPrincipalFn = func(_ context.Context, _ auth.Principal) (bool, error) {
		return true, nil
	}
	broker.loadACLFn = func(_ context.Context, _, _ uuid.UUID) (map[uuid.UUID]struct{}, bool, string, error) {
		aclReloads.Add(1)
		return map[uuid.UUID]struct{}{}, false, auth.RoleGuest, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec := newSyncRecorder()
	done := make(chan struct{})
	go func() {
		broker.ServeSSE(rec, newSSERequest(ctx, wsID, userID))
		close(done)
	}()

	deadline := time.Now().Add(time.Second)
	for broker.ActiveConnections() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// Mark subscriber dirty directly to deterministically exercise the channel-drop resync path.
	broker.mu.RLock()
	for sub := range broker.subs[wsID] {
		sub.dirty.Store(true)
	}
	broker.mu.RUnlock()

	otherUser := uuid.New()
	broker.Publish(context.Background(), Event{
		Type:        "member.joined",
		WorkspaceID: wsID,
		EntityID:    &otherUser,
	})
	broker.Publish(context.Background(), Event{
		Type:        "workspace.deleted",
		WorkspaceID: wsID,
		EntityID:    &wsID,
	})

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ServeSSE did not close after workspace.deleted")
	}

	out := rec.String()
	if strings.Count(out, "event: resync") < 2 {
		t.Fatalf("expected initial resync + drop-triggered resync, got output:\n%s", out)
	}
	if strings.Contains(out, "member.joined") {
		t.Fatalf("guest must not receive other user's member.joined event:\n%s", out)
	}
	if !strings.Contains(out, `"type":"workspace.deleted"`) {
		t.Fatalf("expected workspace.deleted event in SSE stream:\n%s", out)
	}
	if aclReloads.Load() < 2 {
		t.Fatalf("expected ACL reload on dirty drop, reloads=%d", aclReloads.Load())
	}
}

func TestBrokerTargetUserIDFilter(t *testing.T) {
	broker := NewBroker(nil, nil)
	wsID := uuid.New()
	userA := uuid.New()
	userB := uuid.New()

	subA, unsubA := broker.subscribe(wsID, userA)
	defer unsubA()
	subB, unsubB := broker.subscribe(wsID, userB)
	defer unsubB()

	broker.Publish(context.Background(), Event{
		Type:         "compute.job.finished",
		WorkspaceID:  wsID,
		TargetUserID: &userA,
	})

	select {
	case ev := <-subA.ch:
		if ev.Type != "compute.job.finished" || ev.TargetUserID == nil || *ev.TargetUserID != userA {
			t.Fatalf("userA got unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("userA timed out waiting for targeted event")
	}

	select {
	case ev := <-subB.ch:
		t.Fatalf("userB must not receive event targeted at userA, got %+v", ev)
	default:
	}

	// Verify shouldDeliverEvent also enforces TargetUserID.
	if !shouldDeliverEvent(Event{Type: "compute.job.finished", TargetUserID: &userA}, auth.RoleMember, userA, nil, false) {
		t.Fatal("expected shouldDeliverEvent true for target user")
	}
	if shouldDeliverEvent(Event{Type: "compute.job.finished", TargetUserID: &userA}, auth.RoleOwner, userB, nil, true) {
		t.Fatal("expected shouldDeliverEvent false for non-target owner")
	}

	// Verify ServeSSE end-to-end delivery filters out non-target subscribers.
	sseBroker := NewBroker(nil, nil)
	sseBroker.keepaliveInterval = time.Hour
	sseBroker.verifyPrincipalFn = func(_ context.Context, _ auth.Principal) (bool, error) {
		return true, nil
	}
	sseBroker.loadACLFn = func(_ context.Context, _, _ uuid.UUID) (map[uuid.UUID]struct{}, bool, string, error) {
		return map[uuid.UUID]struct{}{}, true, auth.RoleMember, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	recA := newSyncRecorder()
	recB := newSyncRecorder()
	doneA := make(chan struct{})
	doneB := make(chan struct{})
	go func() {
		sseBroker.ServeSSE(recA, newSSERequest(ctx, wsID, userA))
		close(doneA)
	}()
	go func() {
		sseBroker.ServeSSE(recB, newSSERequest(ctx, wsID, userB))
		close(doneB)
	}()

	deadline := time.Now().Add(time.Second)
	for sseBroker.ActiveConnections() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	sseBroker.Publish(context.Background(), Event{
		Type:         "compute.job.finished",
		WorkspaceID:  wsID,
		TargetUserID: &userA,
	})
	sseBroker.Publish(context.Background(), Event{
		Type:        "workspace.deleted",
		WorkspaceID: wsID,
		EntityID:    &wsID,
	})

	select {
	case <-doneA:
	case <-time.After(time.Second):
		t.Fatal("ServeSSE for userA did not close after workspace.deleted")
	}
	select {
	case <-doneB:
	case <-time.After(time.Second):
		t.Fatal("ServeSSE for userB did not close after workspace.deleted")
	}

	if !strings.Contains(recA.String(), `"type":"compute.job.finished"`) {
		t.Fatalf("userA SSE stream missing compute.job.finished:\n%s", recA.String())
	}
	if strings.Contains(recB.String(), `"type":"compute.job.finished"`) {
		t.Fatalf("userB SSE stream must not receive userA targeted event:\n%s", recB.String())
	}
}
