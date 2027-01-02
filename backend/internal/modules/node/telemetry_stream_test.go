package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestParseTelemetryScope(t *testing.T) {
	if got := parseTelemetryScope(""); got != scopeAll {
		t.Fatalf("empty scope = %v, want scopeAll", got)
	}
	if got := parseTelemetryScope("nodes"); got != scopeNodes {
		t.Fatalf("nodes scope = %v, want scopeNodes", got)
	}
	if got := parseTelemetryScope("compute,printers"); got != (scopeCompute | scopePrinters) {
		t.Fatalf("compute,printers scope = %v, want %v", got, scopeCompute|scopePrinters)
	}
	if got := parseTelemetryScope("unknown"); got != scopeAll {
		t.Fatalf("unknown scope = %v, want scopeAll", got)
	}
}

func TestTelemetrySubscriberLatestWinsCoalescing(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	sub := newTelemetrySubscriber(wsID, uuid.New(), auth.Principal{}, scopeNodes, uuid.Nil, false)

	// Push 10 rapid snapshots without draining; only the latest must survive and never block.
	for i := 1; i <= 10; i++ {
		sub.enqueueNode(telemetryNodeFrame{
			ID:      nodeID,
			Kind:    NodeKindGateway,
			Metrics: TelemetrySnapshot{CPUPercent: float64(i * 10)},
		})
	}

	msg, ok := sub.drain()
	if !ok {
		t.Fatal("expected pending message")
	}
	if len(msg.Nodes) != 1 || msg.Nodes[0].Metrics.CPUPercent != 100 {
		t.Fatalf("expected coalesced cpu=100, got %+v", msg.Nodes)
	}
	if msg.Seq != 1 {
		t.Fatalf("expected seq=1, got %d", msg.Seq)
	}
	if _, again := sub.drain(); again {
		t.Fatal("expected empty buffer after drain")
	}
}

func TestTelemetryBrokerOnDemandBoostAndDebouncedRevert(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	h := NewHandler(nil, nil, nil, Options{})
	b := h.Telemetry()
	b.revertDelay = 40 * time.Millisecond

	ac := &AgentConn{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		NodeKind:    NodeKindGateway,
		done:        make(chan struct{}),
		pending:     make(map[string]chan RPCResponse),
	}
	h.hub.Register(ac)
	defer h.hub.Unregister(ac)

	var mu sync.Mutex
	var events []TelemetryControlPayload
	b.sendControlFn = func(id uuid.UUID, payload TelemetryControlPayload) error {
		if id != nodeID {
			t.Errorf("unexpected target node %v", id)
		}
		mu.Lock()
		events = append(events, payload)
		mu.Unlock()
		return nil
	}
	b.loadPrintersFn = func(_ context.Context, _ uuid.UUID, _ uuid.UUID) []map[string]any {
		return []map[string]any{{"printer_id": "p1", "brand": "bambulab", "ip": "192.168.1.5"}}
	}

	sub := newTelemetrySubscriber(wsID, uuid.New(), auth.Principal{}, scopeNodes|scopePrinters, uuid.Nil, false)
	unsub := b.subscribe(sub)

	waitFor := func(cond func() bool) bool {
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if cond() {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}

	if !waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) >= 1 && events[0].TelemetryIntervalMS != nil && *events[0].TelemetryIntervalMS == FastTelemetryIntervalMs && len(events[0].PrinterLiveTargets) == 1
	}) {
		t.Fatalf("expected boost telemetry_control (200ms + printers), got %+v", events)
	}

	// Disconnect and verify debounced revert back to 2000ms + empty printer list.
	unsub()
	if !waitFor(func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(events) < 2 {
			return false
		}
		last := events[len(events)-1]
		return last.TelemetryIntervalMS != nil && *last.TelemetryIntervalMS == DefaultTelemetryIntervalMs && last.PrinterLiveTargets != nil && len(last.PrinterLiveTargets) == 0
	}) {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("expected revert telemetry_control (2000ms + empty printers), got %+v", events)
	}
}

func TestTelemetryBrokerComputeMultiWorkspaceMinInterval(t *testing.T) {
	wsA := uuid.New()
	wsB := uuid.New()
	computeID := uuid.New()

	h := NewHandler(nil, nil, nil, Options{})
	b := h.Telemetry()
	b.loadBindingsFn = func(_ context.Context, nodeID uuid.UUID) []uuid.UUID {
		if nodeID == computeID {
			return []uuid.UUID{wsA, wsB}
		}
		return nil
	}

	subA := newTelemetrySubscriber(wsA, uuid.New(), auth.Principal{}, scopeCompute, uuid.Nil, false)
	subA.setAllowedCompute(map[uuid.UUID]struct{}{computeID: {}})
	b.subs[wsA] = map[*telemetrySubscriber]struct{}{subA: {}}

	// wsB has no subscriber; wsA demands compute -> must still select FastTelemetryIntervalMs.
	if got := b.DesiredIntervalForNode(context.Background(), computeID, wsB, NodeKindCompute); got != FastTelemetryIntervalMs {
		t.Fatalf("DesiredIntervalForNode = %d, want %d", got, FastTelemetryIntervalMs)
	}

	// Publishing compute telemetry fans out to wsA only (not unsubscribed wsB).
	b.PublishNodeTelemetry(context.Background(), computeID, wsB, NodeKindCompute, TelemetrySnapshot{CPUPercent: 55.5})
	msg, ok := subA.drain()
	if !ok || len(msg.Nodes) != 1 || msg.Nodes[0].Metrics.CPUPercent != 55.5 {
		t.Fatalf("expected compute telemetry delivered to wsA, got ok=%v msg=%+v", ok, msg)
	}

	// Revoking compute visibility prevents further delivery to subA.
	subA.setAllowedCompute(map[uuid.UUID]struct{}{})
	b.PublishNodeTelemetry(context.Background(), computeID, wsB, NodeKindCompute, TelemetrySnapshot{CPUPercent: 88.8})
	if _, ok := subA.drain(); ok {
		t.Fatal("expected compute telemetry to be blocked after binding revoked")
	}
}

func TestTelemetryBrokerPrinterPersistThrottle(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{})
	b := h.Telemetry()
	pid := uuid.New()
	now := time.Now().UTC()

	b.printerOwners[pid] = printerOwnerCacheEntry{
		wsID:          uuid.New(),
		nodeID:        uuid.New(),
		lastState:     "idle",
		lastPersistAt: now,
		expiresAt:     now.Add(time.Minute),
	}

	if persist, changed := b.shouldPersistPrinter(pid, "idle", now.Add(200*time.Millisecond)); persist || changed {
		t.Fatalf("expected same state within 2s to skip persist, got persist=%v changed=%v", persist, changed)
	}
	if persist, changed := b.shouldPersistPrinter(pid, "printing", now.Add(400*time.Millisecond)); !persist || !changed {
		t.Fatalf("expected state change to persist immediately, got persist=%v changed=%v", persist, changed)
	}
	if persist, changed := b.shouldPersistPrinter(pid, "printing", now.Add(PrinterPersistInterval+500*time.Millisecond)); !persist || changed {
		t.Fatalf("expected persist after interval without state change, got persist=%v changed=%v", persist, changed)
	}
}

func TestServeTelemetrySSERejectsGuest(t *testing.T) {
	origRoleFn := requireWorkspaceRoleFn
	requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID, _ uuid.UUID, _ ...string) (string, error) {
		return "", httpx.Forbidden("FORBIDDEN", "guest role cannot access telemetry stream")
	}
	defer func() { requireWorkspaceRoleFn = origRoleFn }()

	wsID := uuid.New()
	h := NewHandler(nil, nil, nil, Options{})

	r := chi.NewRouter()
	r.Get("/api/v1/workspaces/{wsId}/telemetry/stream", func(w http.ResponseWriter, req *http.Request) {
		ctx := auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie})
		h.ServeTelemetrySSE(w, req.WithContext(ctx))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+wsID.String()+"/telemetry/stream", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for guest, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTelemetryBrokerComputePrinterLiveTargets(t *testing.T) {
	wsA := uuid.New()
	wsB := uuid.New()
	computeID := uuid.New()

	h := NewHandler(nil, nil, nil, Options{})
	b := h.Telemetry()

	allowed := false
	b.allowPrinterControlFn = func(_ context.Context, id uuid.UUID) bool {
		return id == computeID && allowed
	}
	b.loadBindingsFn = func(_ context.Context, id uuid.UUID) []uuid.UUID {
		if id == computeID {
			return []uuid.UUID{wsA, wsB}
		}
		return nil
	}
	b.loadPrintersFn = func(_ context.Context, wsID, nodeID uuid.UUID) []map[string]any {
		if nodeID != computeID || wsID != wsA {
			return nil
		}
		return []map[string]any{{"printer_id": "p-win-1", "brand": "bambulab", "ip": "192.168.1.9"}}
	}

	var mu sync.Mutex
	var sent []TelemetryControlPayload
	b.sendControlFn = func(_ uuid.UUID, payload TelemetryControlPayload) error {
		mu.Lock()
		sent = append(sent, payload)
		mu.Unlock()
		return nil
	}

	subA := newTelemetrySubscriber(wsA, uuid.New(), auth.Principal{}, scopePrinters, uuid.Nil, false)
	b.subs[wsA] = map[*telemetrySubscriber]struct{}{subA: {}}

	// Compute node without allow_printer_control must NOT receive printer_live_targets.
	b.ReconcileNode(context.Background(), computeID, wsB, NodeKindCompute, true)
	mu.Lock()
	if len(sent) != 1 || sent[0].PrinterLiveTargets != nil {
		mu.Unlock()
		t.Fatalf("expected no printer_live_targets when disabled, got %+v", sent)
	}
	sent = nil
	mu.Unlock()

	// Enable allow_printer_control -> must push targets from wsA even though node owner is wsB.
	allowed = true
	b.ReconcileNode(context.Background(), computeID, wsB, NodeKindCompute, false)
	mu.Lock()
	if len(sent) != 1 || len(sent[0].PrinterLiveTargets) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 printer target when enabled, got %+v", sent)
	}
	sent = nil
	mu.Unlock()

	// Turn allow_printer_control back off -> must clear active printer live targets.
	allowed = false
	b.ReconcileNode(context.Background(), computeID, wsB, NodeKindCompute, false)
	mu.Lock()
	if len(sent) != 1 || sent[0].PrinterLiveTargets == nil || len(sent[0].PrinterLiveTargets) != 0 {
		mu.Unlock()
		t.Fatalf("expected empty printer_live_targets reset when disabled, got %+v", sent)
	}
	mu.Unlock()
}
