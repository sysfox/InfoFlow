package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBrokerLocalFanOutWithoutRedis(t *testing.T) {
	broker := NewBroker(nil, nil)
	wsID := uuid.New()
	otherWS := uuid.New()

	ch1, unsub1 := broker.subscribe(wsID)
	defer unsub1()
	ch2, unsub2 := broker.subscribe(wsID)
	defer unsub2()
	chOther, unsubOther := broker.subscribe(otherWS)
	defer unsubOther()

	if got := broker.ActiveConnections(); got != 3 {
		t.Fatalf("expected 3 active connections, got %d", got)
	}

	broker.Publish(context.Background(), Event{
		Type:        "issue.updated",
		WorkspaceID: wsID,
	})

	for i, ch := range []chan Event{ch1, ch2} {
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
	case ev := <-chOther:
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

func TestBrokerNonBlockingSlowSubscriber(t *testing.T) {
	broker := NewBroker(nil, nil)
	wsID := uuid.New()
	ch, unsub := broker.subscribe(wsID)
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

	if len(ch) != subChannelBuf {
		t.Fatalf("expected channel full at %d, got %d", subChannelBuf, len(ch))
	}
}
