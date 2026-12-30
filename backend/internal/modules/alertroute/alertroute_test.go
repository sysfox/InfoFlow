package alertroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNormalizeSeveritiesAndNodeIDs(t *testing.T) {
	sevs, err := normalizeSeverities([]string{" Critical ", "WARNING", "critical", ""})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sevs) != 2 || sevs[0] != "critical" || sevs[1] != "warning" {
		t.Fatalf("unexpected normalized severities: %+v", sevs)
	}

	tooMany := make([]string, maxSeverityCount+1)
	if _, err := normalizeSeverities(tooMany); err == nil {
		t.Fatal("expected error for too many severities")
	}

	n1 := uuid.New()
	n2 := uuid.New()
	nodes, err := normalizeNodeIDs([]uuid.UUID{n1, n2, n1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected deduplicated node IDs length 2, got %d", len(nodes))
	}
	if _, err := normalizeNodeIDs([]uuid.UUID{uuid.Nil}); err == nil {
		t.Fatal("expected error for nil UUID")
	}
}

func TestMatchesFilters(t *testing.T) {
	if !matchesSeverity(nil, "critical") {
		t.Fatal("empty severity filter should match everything")
	}
	if !matchesSeverity([]string{"critical", "warning"}, "CRITICAL") {
		t.Fatal("severity filter should match case-insensitively")
	}
	if matchesSeverity([]string{"critical"}, "info") {
		t.Fatal("severity filter should reject non-matching severity")
	}

	n1 := uuid.New()
	n2 := uuid.New()
	if !matchesNode(nil, nil) {
		t.Fatal("empty node filter should match nil nodeID")
	}
	if matchesNode([]uuid.UUID{n1}, nil) {
		t.Fatal("non-empty node filter should reject nil nodeID")
	}
	if !matchesNode([]uuid.UUID{n1, n2}, &n2) {
		t.Fatal("node filter should match included nodeID")
	}
	n3 := uuid.New()
	if matchesNode([]uuid.UUID{n1, n2}, &n3) {
		t.Fatal("node filter should reject excluded nodeID")
	}
}

func TestCooldownTrackerBoundAndExpiry(t *testing.T) {
	ct := &cooldownTracker{entries: make(map[string]time.Time)}
	now := time.Now().UTC()

	if !ct.allow("k1", 30*time.Second, now) {
		t.Fatal("expected first call to be allowed")
	}
	if ct.allow("k1", 30*time.Second, now.Add(10*time.Second)) {
		t.Fatal("expected second call within cooldown to be suppressed")
	}
	if !ct.allow("k1", 30*time.Second, now.Add(31*time.Second)) {
		t.Fatal("expected call after cooldown expiry to be allowed")
	}

	for i := 0; i < maxCooldownMapCap+200; i++ {
		ct.allow(fmt.Sprintf("k-%d", i), time.Hour, now)
	}
	if len(ct.entries) > maxCooldownMapCap {
		t.Fatalf("cooldown tracker exceeded max cap: got %d > %d", len(ct.entries), maxCooldownMapCap)
	}
}

func TestRouteEventWithContinuesOnError(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	wsID := uuid.New()
	nodeID := uuid.New()
	r1 := AlertRoute{ID: uuid.New(), WorkspaceID: wsID, ProjectID: uuid.New(), SourceType: "node_alert", AutoCreateIssue: true, CooldownSec: 60}
	r2 := AlertRoute{ID: uuid.New(), WorkspaceID: wsID, ProjectID: uuid.New(), SourceType: "node_alert", AutoCreateIssue: false, CooldownSec: 60}
	r3 := AlertRoute{ID: uuid.New(), WorkspaceID: wsID, ProjectID: uuid.New(), SourceType: "node_alert", SeverityFilter: []string{"info"}, AutoCreateIssue: false, CooldownSec: 60}
	r4 := AlertRoute{ID: uuid.New(), WorkspaceID: wsID, ProjectID: uuid.New(), SourceType: "node_alert", AutoCreateIssue: false, CooldownSec: 60}

	evt := AlertEvent{
		WorkspaceID: wsID,
		SourceType:  "node_alert",
		Severity:    "critical",
		NodeID:      &nodeID,
		Title:       "High CPU",
	}

	errR1 := errors.New("deleted default state")
	errR4 := errors.New("intake insert timeout")
	intakeID := uuid.New()
	var called []uuid.UUID

	results, err := routeEventWith(
		ctx,
		[]AlertRoute{r1, r2, r3, r4},
		evt,
		&cooldownTracker{entries: make(map[string]time.Time)},
		now,
		func(_ context.Context, rt AlertRoute, _ AlertEvent) (uuid.UUID, error) {
			called = append(called, rt.ID)
			return uuid.Nil, errR1
		},
		func(_ context.Context, rt AlertRoute, _ AlertEvent, _ json.RawMessage) (uuid.UUID, error) {
			called = append(called, rt.ID)
			if rt.ID == r4.ID {
				return uuid.Nil, errR4
			}
			return intakeID, nil
		},
	)

	if len(called) != 3 || called[0] != r1.ID || called[1] != r2.ID || called[2] != r4.ID {
		t.Fatalf("expected routes [r1, r2, r4] to be executed (r3 filtered), got %+v", called)
	}
	if len(results) != 1 || results[0].RouteID != r2.ID || results[0].Action != "intake_created" || results[0].IntakeID == nil || *results[0].IntakeID != intakeID {
		t.Fatalf("unexpected results: %+v", results)
	}
	if !errors.Is(err, errR1) || !errors.Is(err, errR4) {
		t.Fatalf("expected joined error containing both errR1 and errR4, got %v", err)
	}
	if !strings.Contains(err.Error(), r1.ID.String()) || !strings.Contains(err.Error(), r4.ID.String()) {
		t.Fatalf("expected route IDs in error message, got %v", err)
	}
}

func TestRouteEventWithCooldown(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	rt := AlertRoute{ID: uuid.New(), ProjectID: uuid.New(), SourceType: "printer_fail", CooldownSec: 120}
	evt := AlertEvent{WorkspaceID: uuid.New(), SourceType: "printer_fail", Title: "Jam"}
	cd := &cooldownTracker{entries: make(map[string]time.Time)}
	intakeID := uuid.New()

	res1, err := routeEventWith(ctx, []AlertRoute{rt}, evt, cd, now, nil,
		func(context.Context, AlertRoute, AlertEvent, json.RawMessage) (uuid.UUID, error) { return intakeID, nil },
	)
	if err != nil || len(res1) != 1 || res1[0].Action != "intake_created" {
		t.Fatalf("first dispatch failed: res=%+v err=%v", res1, err)
	}

	res2, err := routeEventWith(ctx, []AlertRoute{rt}, evt, cd, now.Add(30*time.Second), nil,
		func(context.Context, AlertRoute, AlertEvent, json.RawMessage) (uuid.UUID, error) {
			t.Fatal("should have been suppressed by cooldown")
			return uuid.Nil, nil
		},
	)
	if err != nil || len(res2) != 1 || res2[0].Action != "skipped_cooldown" {
		t.Fatalf("expected skipped_cooldown, got res=%+v err=%v", res2, err)
	}
}
