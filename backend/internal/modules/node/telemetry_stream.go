package node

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
)

type telemetryScope uint8

const (
	scopeNodes    telemetryScope = 1 << iota
	scopeCompute
	scopePrinters
	scopeAll = scopeNodes | scopeCompute | scopePrinters
)

const (
	telemetryKeepaliveInterval = 20 * time.Second
	computeBindingsCacheTTL    = 5 * time.Second
	printerOwnerCacheTTL       = 10 * time.Second
	telemetryCacheCap          = 4096
)

func parseTelemetryScope(raw string) telemetryScope {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "all" {
		return scopeAll
	}
	var out telemetryScope
	for _, part := range strings.Split(s, ",") {
		switch strings.TrimSpace(part) {
		case "nodes", "node", "gateway":
			out |= scopeNodes
		case "compute":
			out |= scopeCompute
		case "printers", "printer":
			out |= scopePrinters
		case "all":
			return scopeAll
		}
	}
	if out == 0 {
		return scopeAll
	}
	return out
}

type telemetryNodeFrame struct {
	ID      uuid.UUID         `json:"id"`
	Kind    string            `json:"kind"`
	Metrics TelemetrySnapshot `json:"metrics"`
}

type telemetryPrinterFrame struct {
	ID         uuid.UUID         `json:"id"`
	Online     bool              `json:"online"`
	State      string            `json:"state"`
	Status     json.RawMessage   `json:"status,omitempty"`
	HMSDecoded []json.RawMessage `json:"hms_decoded,omitempty"`
	Timestamp  time.Time         `json:"ts"`
}

type telemetryStreamMessage struct {
	Seq      uint64                  `json:"seq"`
	TS       time.Time               `json:"ts"`
	Nodes    []telemetryNodeFrame    `json:"nodes,omitempty"`
	Printers []telemetryPrinterFrame `json:"printers,omitempty"`
}

type telemetrySubscriber struct {
	wsID            uuid.UUID
	userID          uuid.UUID
	principal       auth.Principal
	scope           telemetryScope
	nodeID          uuid.UUID // optional single-node filter
	includeDisabled bool

	mu              sync.Mutex
	allowedCompute  map[uuid.UUID]struct{}
	pendingNodes    map[uuid.UUID]telemetryNodeFrame
	pendingPrinters map[uuid.UUID]telemetryPrinterFrame
	notifyCh        chan struct{}
	seq             atomic.Uint64
}

func newTelemetrySubscriber(wsID, userID uuid.UUID, p auth.Principal, scope telemetryScope, nodeID uuid.UUID, includeDisabled bool) *telemetrySubscriber {
	return &telemetrySubscriber{
		wsID:            wsID,
		userID:          userID,
		principal:       p,
		scope:           scope,
		nodeID:          nodeID,
		includeDisabled: includeDisabled,
		allowedCompute:  make(map[uuid.UUID]struct{}),
		pendingNodes:    make(map[uuid.UUID]telemetryNodeFrame),
		pendingPrinters: make(map[uuid.UUID]telemetryPrinterFrame),
		notifyCh:        make(chan struct{}, 1),
	}
}

func (s *telemetrySubscriber) setAllowedCompute(ids map[uuid.UUID]struct{}) {
	s.mu.Lock()
	s.allowedCompute = ids
	s.mu.Unlock()
}

func (s *telemetrySubscriber) allowsNode(nodeID uuid.UUID, kind string) bool {
	if s.nodeID != uuid.Nil && s.nodeID != nodeID {
		return false
	}
	if kind == NodeKindCompute {
		if s.scope&scopeCompute == 0 && s.nodeID == uuid.Nil {
			return false
		}
		s.mu.Lock()
		_, ok := s.allowedCompute[nodeID]
		s.mu.Unlock()
		return ok
	}
	return s.scope&scopeNodes != 0
}

func (s *telemetrySubscriber) enqueueNode(frame telemetryNodeFrame) {
	if !s.allowsNode(frame.ID, frame.Kind) {
		return
	}
	s.mu.Lock()
	s.pendingNodes[frame.ID] = frame
	s.mu.Unlock()
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *telemetrySubscriber) enqueuePrinter(frame telemetryPrinterFrame) {
	if s.scope&scopePrinters == 0 {
		return
	}
	s.mu.Lock()
	s.pendingPrinters[frame.ID] = frame
	s.mu.Unlock()
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *telemetrySubscriber) drain() (telemetryStreamMessage, bool) {
	s.mu.Lock()
	if len(s.pendingNodes) == 0 && len(s.pendingPrinters) == 0 {
		s.mu.Unlock()
		return telemetryStreamMessage{}, false
	}
	msg := telemetryStreamMessage{
		Seq: s.seq.Add(1),
		TS:  time.Now().UTC(),
	}
	if len(s.pendingNodes) > 0 {
		msg.Nodes = make([]telemetryNodeFrame, 0, len(s.pendingNodes))
		for _, f := range s.pendingNodes {
			msg.Nodes = append(msg.Nodes, f)
		}
		clear(s.pendingNodes)
	}
	if len(s.pendingPrinters) > 0 {
		msg.Printers = make([]telemetryPrinterFrame, 0, len(s.pendingPrinters))
		for _, f := range s.pendingPrinters {
			msg.Printers = append(msg.Printers, f)
		}
		clear(s.pendingPrinters)
	}
	s.mu.Unlock()
	return msg, true
}

type computeBindingsCacheEntry struct {
	wsIDs     []uuid.UUID
	expiresAt time.Time
}

type printerOwnerCacheEntry struct {
	wsID          uuid.UUID
	nodeID        uuid.UUID
	lastState     string
	lastPersistAt time.Time
	expiresAt     time.Time
}

// TelemetryBroker manages in-memory latest-wins 5Hz telemetry fan-out to browsers
// and on-demand boost control (`telemetry_control`) pushed to connected agents.
// All fan-out paths are strictly non-blocking so slow browsers never stall agents.
type TelemetryBroker struct {
	h           *Handler
	revertDelay time.Duration

	verifyPrincipalFn     func(ctx context.Context, p auth.Principal) (bool, error)
	sendControlFn         func(nodeID uuid.UUID, payload TelemetryControlPayload) error
	loadBindingsFn        func(ctx context.Context, nodeID uuid.UUID) []uuid.UUID
	loadPrintersFn        func(ctx context.Context, wsID, nodeID uuid.UUID) []map[string]any
	allowPrinterControlFn func(ctx context.Context, nodeID uuid.UUID) bool

	mu                sync.RWMutex
	subs              map[uuid.UUID]map[*telemetrySubscriber]struct{}
	revertTimers      map[uuid.UUID]*time.Timer
	nodeIntervals     map[uuid.UUID]int
	nodePrinterActive map[uuid.UUID]bool
	computeBindings   map[uuid.UUID]computeBindingsCacheEntry
	printerOwners     map[uuid.UUID]printerOwnerCacheEntry
	printerLatest     map[uuid.UUID]struct {
		wsID  uuid.UUID
		frame telemetryPrinterFrame
	}
}

func NewTelemetryBroker(h *Handler) *TelemetryBroker {
	return &TelemetryBroker{
		h:                 h,
		revertDelay:       TelemetryRevertDelay,
		subs:              make(map[uuid.UUID]map[*telemetrySubscriber]struct{}),
		revertTimers:      make(map[uuid.UUID]*time.Timer),
		nodeIntervals:     make(map[uuid.UUID]int),
		nodePrinterActive: make(map[uuid.UUID]bool),
		computeBindings:   make(map[uuid.UUID]computeBindingsCacheEntry),
		printerOwners:     make(map[uuid.UUID]printerOwnerCacheEntry),
		printerLatest: make(map[uuid.UUID]struct {
			wsID  uuid.UUID
			frame telemetryPrinterFrame
		}),
	}
}

func (b *TelemetryBroker) sendControl(nodeID uuid.UUID, payload TelemetryControlPayload) error {
	if b.sendControlFn != nil {
		return b.sendControlFn(nodeID, payload)
	}
	if b.h == nil || b.h.hub == nil {
		return ErrNodeOffline
	}
	return b.h.hub.sendMessage(nodeID, "telemetry_control", payload)
}

func (b *TelemetryBroker) verifyPrincipal(ctx context.Context, p auth.Principal) (bool, error) {
	if b.verifyPrincipalFn != nil {
		return b.verifyPrincipalFn(ctx, p)
	}
	if b.h == nil || b.h.db == nil {
		return false, nil
	}
	var active bool
	if p.AuthKind == auth.AuthCookie && p.SessionHash != "" {
		err := b.h.db.QueryRow(ctx, `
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
		err := b.h.db.QueryRow(ctx, `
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
	err := b.h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND is_active = TRUE)`, p.UserID).Scan(&active)
	return active, err
}

func (b *TelemetryBroker) workspaceDemand(wsID uuid.UUID) (wantNodes, wantCompute, wantPrinters bool, singleNodes map[uuid.UUID]struct{}) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	set := b.subs[wsID]
	for sub := range set {
		if sub.nodeID != uuid.Nil {
			if singleNodes == nil {
				singleNodes = make(map[uuid.UUID]struct{})
			}
			singleNodes[sub.nodeID] = struct{}{}
			continue
		}
		if sub.scope&scopeNodes != 0 {
			wantNodes = true
		}
		if sub.scope&scopeCompute != 0 {
			wantCompute = true
		}
		if sub.scope&scopePrinters != 0 {
			wantPrinters = true
		}
	}
	return wantNodes, wantCompute, wantPrinters, singleNodes
}

func (b *TelemetryBroker) hasComputeDemand(wsID, nodeID uuid.UUID) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for sub := range b.subs[wsID] {
		if sub.nodeID == nodeID {
			return true
		}
		if sub.nodeID == uuid.Nil && sub.scope&scopeCompute != 0 {
			return true
		}
	}
	return false
}

// DesiredIntervalForNode computes the fastest telemetry cadence currently demanded for a node
// across all relevant workspaces (including shared compute bindings).
func (b *TelemetryBroker) DesiredIntervalForNode(ctx context.Context, nodeID, ownerWSID uuid.UUID, kind string) int {
	if kind == NodeKindCompute {
		for _, wsID := range b.computeBoundWorkspaces(ctx, nodeID) {
			if b.hasComputeDemand(wsID, nodeID) {
				return FastTelemetryIntervalMs
			}
		}
		return DefaultTelemetryIntervalMs
	}
	wantNodes, _, _, singleNodes := b.workspaceDemand(ownerWSID)
	if wantNodes {
		return FastTelemetryIntervalMs
	}
	if _, ok := singleNodes[nodeID]; ok {
		return FastTelemetryIntervalMs
	}
	return DefaultTelemetryIntervalMs
}

func (b *TelemetryBroker) desiredPrinterLiveForNode(ownerWSID uuid.UUID) bool {
	_, _, wantPrinters, _ := b.workspaceDemand(ownerWSID)
	return wantPrinters
}

func (b *TelemetryBroker) computeBoundWorkspaces(ctx context.Context, nodeID uuid.UUID) []uuid.UUID {
	if b.loadBindingsFn != nil {
		return b.loadBindingsFn(ctx, nodeID)
	}
	now := time.Now()
	b.mu.RLock()
	entry, ok := b.computeBindings[nodeID]
	b.mu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.wsIDs
	}
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil {
		return nil
	}
	rows, err := b.h.db.Query(ctx, `
		SELECT workspace_id FROM node_workspace_bindings WHERE node_id = $1
	`, nodeID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var wsID uuid.UUID
		if rows.Scan(&wsID) == nil {
			ids = append(ids, wsID)
		}
	}
	b.mu.Lock()
	if len(b.computeBindings) >= telemetryCacheCap {
		clear(b.computeBindings)
	}
	b.computeBindings[nodeID] = computeBindingsCacheEntry{
		wsIDs:     ids,
		expiresAt: now.Add(computeBindingsCacheTTL),
	}
	b.mu.Unlock()
	return ids
}

// InvalidateComputeBindings clears cached workspace bindings for a compute node.
func (b *TelemetryBroker) InvalidateComputeBindings(nodeID uuid.UUID) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.computeBindings, nodeID)
	b.mu.Unlock()
}

func (b *TelemetryBroker) loadAllowedComputeForUser(ctx context.Context, wsID uuid.UUID, includeDisabled bool) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{})
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil {
		return out
	}
	rows, err := b.h.db.Query(ctx, `
		SELECT node_id FROM node_workspace_bindings
		WHERE workspace_id = $1 AND ($2 OR enabled = TRUE)
	`, wsID, includeDisabled)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var nid uuid.UUID
		if rows.Scan(&nid) == nil {
			out[nid] = struct{}{}
		}
	}
	return out
}

func (b *TelemetryBroker) loadPrinterTargetsForNode(ctx context.Context, wsID, nodeID uuid.UUID) []map[string]any {
	if b.loadPrintersFn != nil {
		return b.loadPrintersFn(ctx, wsID, nodeID)
	}
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil {
		return nil
	}
	rows, err := b.h.db.Query(ctx, `
		SELECT `+printerSelectCols+`
		FROM node_printers p
		LEFT JOIN nodes n ON n.id = p.node_id
		WHERE p.workspace_id = $1 AND p.node_id = $2
	`, wsID, nodeID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	targets := make([]map[string]any, 0)
	for rows.Next() {
		rec, sErr := b.h.scanPrinterRecord(rows)
		if sErr != nil || strings.TrimSpace(rec.dto.IP) == "" {
			continue
		}
		tgt, tErr := b.h.buildPrinterTarget(rec)
		if tErr != nil {
			continue
		}
		targets = append(targets, tgt)
	}
	return targets
}

func (b *TelemetryBroker) computeAllowsPrinterControl(ctx context.Context, nodeID uuid.UUID) bool {
	if b.allowPrinterControlFn != nil {
		return b.allowPrinterControlFn(ctx, nodeID)
	}
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil {
		return false
	}
	var allowed bool
	if err := b.h.db.QueryRow(ctx, `
		SELECT COALESCE((compute_config->>'allow_printer_control')::boolean, FALSE)
		FROM nodes
		WHERE id = $1 AND node_kind = 'compute' AND status != 'revoked'
	`, nodeID).Scan(&allowed); err != nil {
		return false
	}
	return allowed
}

func (b *TelemetryBroker) desiredPrinterLiveForCompute(ctx context.Context, nodeID uuid.UUID) (bool, []uuid.UUID) {
	if !b.computeAllowsPrinterControl(ctx, nodeID) {
		return false, nil
	}
	var demanded []uuid.UUID
	for _, wsID := range b.computeBoundWorkspaces(ctx, nodeID) {
		if b.desiredPrinterLiveForNode(wsID) {
			demanded = append(demanded, wsID)
		}
	}
	return len(demanded) > 0, demanded
}

func (b *TelemetryBroker) loadPrinterTargetsForCompute(ctx context.Context, wsIDs []uuid.UUID, nodeID uuid.UUID) []map[string]any {
	if b.loadPrintersFn != nil {
		out := make([]map[string]any, 0)
		for _, wsID := range wsIDs {
			out = append(out, b.loadPrintersFn(ctx, wsID, nodeID)...)
		}
		return out
	}
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil || len(wsIDs) == 0 {
		return []map[string]any{}
	}
	rows, err := b.h.db.Query(ctx, `
		SELECT `+printerSelectCols+`
		FROM node_printers p
		JOIN nodes n ON n.id = p.node_id
		WHERE p.node_id = $1
		  AND p.workspace_id = ANY($2::uuid[])
		  AND n.node_kind = 'compute'
		  AND COALESCE((n.compute_config->>'allow_printer_control')::boolean, FALSE) = TRUE
		  AND EXISTS (
		    SELECT 1 FROM node_workspace_bindings b
		    WHERE b.node_id = n.id AND b.workspace_id = p.workspace_id AND b.enabled = TRUE
		  )
	`, nodeID, wsIDs)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	targets := make([]map[string]any, 0)
	for rows.Next() {
		rec, sErr := b.h.scanPrinterRecord(rows)
		if sErr != nil || strings.TrimSpace(rec.dto.IP) == "" {
			continue
		}
		tgt, tErr := b.h.buildPrinterTarget(rec)
		if tErr != nil {
			continue
		}
		targets = append(targets, tgt)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("failed to scan compute printer targets", "node_id", nodeID, "err", err)
	}
	return targets
}

// ReconcileNode pushes `telemetry_control` to a connected node when its desired interval or
// printer live target list differs from the last pushed state (or forcePrinters=true).
func (b *TelemetryBroker) ReconcileNode(ctx context.Context, nodeID, ownerWSID uuid.UUID, kind string, forcePrinters bool) {
	if b == nil {
		return
	}
	wantInterval := b.DesiredIntervalForNode(ctx, nodeID, ownerWSID, kind)
	var wantPrinters bool
	var computePrinterWSIDs []uuid.UUID
	canHavePrinters := true
	if kind == NodeKindCompute {
		wantPrinters, computePrinterWSIDs = b.desiredPrinterLiveForCompute(ctx, nodeID)
		canHavePrinters = wantPrinters || b.computeAllowsPrinterControl(ctx, nodeID)
	} else {
		wantPrinters = b.desiredPrinterLiveForNode(ownerWSID)
	}

	b.mu.Lock()
	prevInterval, hasPrevInterval := b.nodeIntervals[nodeID]
	prevPrinterActive := b.nodePrinterActive[nodeID]
	sendInterval := !hasPrevInterval || prevInterval != wantInterval
	sendPrinters := (canHavePrinters || prevPrinterActive) && (forcePrinters || prevPrinterActive != wantPrinters)
	b.nodeIntervals[nodeID] = wantInterval
	if sendPrinters || kind != NodeKindCompute {
		b.nodePrinterActive[nodeID] = wantPrinters
	}
	b.mu.Unlock()

	if !sendInterval && !sendPrinters {
		return
	}
	var payload TelemetryControlPayload
	if sendInterval {
		iv := wantInterval
		payload.TelemetryIntervalMS = &iv
	}
	if sendPrinters {
		if wantPrinters {
			if kind == NodeKindCompute {
				payload.PrinterLiveTargets = b.loadPrinterTargetsForCompute(ctx, computePrinterWSIDs, nodeID)
			} else {
				payload.PrinterLiveTargets = b.loadPrinterTargetsForNode(ctx, ownerWSID, nodeID)
			}
		} else {
			payload.PrinterLiveTargets = []map[string]any{}
		}
	}
	if err := b.sendControl(nodeID, payload); err != nil {
		b.mu.Lock()
		if sendInterval {
			delete(b.nodeIntervals, nodeID)
		}
		if sendPrinters {
			delete(b.nodePrinterActive, nodeID)
		}
		b.mu.Unlock()
	}
}

// ReconcileWorkspace updates telemetry_control for all online nodes associated with wsID.
func (b *TelemetryBroker) ReconcileWorkspace(ctx context.Context, wsID uuid.UUID, forcePrinters bool) {
	if b == nil || b.h == nil || b.h.hub == nil {
		return
	}
	// Gateway nodes belonging to wsID.
	for _, nid := range b.h.hub.OnlineGatewayNodeIDs(wsID) {
		b.ReconcileNode(ctx, nid, wsID, NodeKindGateway, forcePrinters)
	}
	// Compute nodes bound to wsID.
	for _, nid := range b.h.hub.OnlineNodeIDs(uuid.Nil) {
		ac := b.h.hub.GetConn(nid)
		if ac == nil || ac.NodeKind != NodeKindCompute {
			continue
		}
		for _, bws := range b.computeBoundWorkspaces(ctx, nid) {
			if bws == wsID {
				b.ReconcileNode(ctx, nid, ac.WorkspaceID, NodeKindCompute, forcePrinters)
				break
			}
		}
	}
}

// OnNodeOnline reconciles live printer targets for a freshly connected agent.
func (b *TelemetryBroker) OnNodeOnline(ctx context.Context, wsID, nodeID uuid.UUID, kind string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.nodeIntervals, nodeID)
	delete(b.nodePrinterActive, nodeID)
	b.mu.Unlock()
	b.ReconcileNode(ctx, nodeID, wsID, kind, kind != NodeKindCompute || b.computeAllowsPrinterControl(ctx, nodeID))
}

// OnNodeOffline clears per-connection control state for a disconnected agent.
func (b *TelemetryBroker) OnNodeOffline(nodeID uuid.UUID) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.nodeIntervals, nodeID)
	delete(b.nodePrinterActive, nodeID)
	b.mu.Unlock()
}

// OnWorkspacePrintersChanged refreshes live printer target lists when printers are added/edited/removed.
func (b *TelemetryBroker) OnWorkspacePrintersChanged(ctx context.Context, wsID uuid.UUID, deletedPrinterID ...uuid.UUID) {
	if b == nil {
		return
	}
	b.mu.Lock()
	for _, pid := range deletedPrinterID {
		delete(b.printerOwners, pid)
		delete(b.printerLatest, pid)
	}
	if len(deletedPrinterID) == 0 {
		// Force owner cache refresh on edits (node_id/ip/credentials may change).
		for pid, ent := range b.printerOwners {
			if ent.wsID == wsID {
				delete(b.printerOwners, pid)
			}
		}
	}
	b.mu.Unlock()
	if b.desiredPrinterLiveForNode(wsID) {
		b.ReconcileWorkspace(ctx, wsID, true)
	}
}

func (b *TelemetryBroker) subscribe(sub *telemetrySubscriber) func() {
	b.mu.Lock()
	if timer, ok := b.revertTimers[sub.wsID]; ok {
		timer.Stop()
		delete(b.revertTimers, sub.wsID)
	}
	set, ok := b.subs[sub.wsID]
	if !ok {
		set = make(map[*telemetrySubscriber]struct{})
		b.subs[sub.wsID] = set
	}
	set[sub] = struct{}{}
	b.mu.Unlock()

	go b.ReconcileWorkspace(context.Background(), sub.wsID, false)

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			if set, ok := b.subs[sub.wsID]; ok {
				delete(set, sub)
				if len(set) == 0 {
					delete(b.subs, sub.wsID)
					delay := b.revertDelay
					if delay <= 0 {
						delay = TelemetryRevertDelay
					}
					wsID := sub.wsID
					if prev, exists := b.revertTimers[wsID]; exists {
						prev.Stop()
					}
					b.revertTimers[wsID] = time.AfterFunc(delay, func() {
						b.mu.Lock()
						delete(b.revertTimers, wsID)
						stillEmpty := len(b.subs[wsID]) == 0
						b.mu.Unlock()
						if stillEmpty {
							b.ReconcileWorkspace(context.Background(), wsID, false)
						}
					})
					b.mu.Unlock()
					return
				}
			}
			b.mu.Unlock()
			// Other subscribers remain; reconcile in case scope narrowed (e.g. printers tab closed).
			go b.ReconcileWorkspace(context.Background(), sub.wsID, false)
		})
	}
}

// PublishNodeTelemetry fans out a live TelemetrySnapshot to matching local SSE subscribers.
func (b *TelemetryBroker) PublishNodeTelemetry(ctx context.Context, nodeID, ownerWSID uuid.UUID, kind string, snap TelemetrySnapshot) {
	if b == nil {
		return
	}
	frame := telemetryNodeFrame{ID: nodeID, Kind: kind, Metrics: snap}
	var targetWS []uuid.UUID
	if kind == NodeKindCompute {
		targetWS = b.computeBoundWorkspaces(ctx, nodeID)
	} else {
		targetWS = []uuid.UUID{ownerWSID}
	}
	b.mu.RLock()
	for _, wsID := range targetWS {
		for sub := range b.subs[wsID] {
			sub.enqueueNode(frame)
		}
	}
	b.mu.RUnlock()
}

// PublishPrinterStatus caches and fans out a pushed printer status snapshot to matching SSE subscribers.
func (b *TelemetryBroker) PublishPrinterStatus(wsID, printerID uuid.UUID, push PrinterStatusPushPayload) {
	if b == nil {
		return
	}
	frame := telemetryPrinterFrame{
		ID:         printerID,
		Online:     push.Online,
		State:      push.State,
		Status:     push.Status,
		HMSDecoded: push.HMSDecoded,
		Timestamp:  push.Timestamp,
	}
	b.mu.Lock()
	if len(b.printerLatest) >= telemetryCacheCap {
		clear(b.printerLatest)
	}
	b.printerLatest[printerID] = struct {
		wsID  uuid.UUID
		frame telemetryPrinterFrame
	}{wsID: wsID, frame: frame}
	for sub := range b.subs[wsID] {
		sub.enqueuePrinter(frame)
	}
	b.mu.Unlock()
}

func (b *TelemetryBroker) resolvePrinterOwner(ctx context.Context, printerID, nodeID, wsID uuid.UUID, kind string) (printerOwnerCacheEntry, bool) {
	now := time.Now()
	b.mu.RLock()
	ent, ok := b.printerOwners[printerID]
	b.mu.RUnlock()
	if ok && now.Before(ent.expiresAt) {
		if ent.nodeID != nodeID {
			return printerOwnerCacheEntry{}, false
		}
		if kind != NodeKindCompute && ent.wsID != wsID {
			return printerOwnerCacheEntry{}, false
		}
		return ent, true
	}
	if b.h == nil || b.h.db == nil || b.h.db.ActivePool() == nil {
		return printerOwnerCacheEntry{}, false
	}
	var dbWSID, dbNodeID uuid.UUID
	var lastState string
	err := b.h.db.QueryRow(ctx, `
		SELECT p.workspace_id, p.node_id, p.last_state
		FROM node_printers p
		JOIN nodes n ON n.id = p.node_id
		WHERE p.id = $1
		  AND p.node_id = $2
		  AND (
		    (n.node_kind = 'gateway' AND n.workspace_id = p.workspace_id AND p.workspace_id = $3)
		    OR (
		      n.node_kind = 'compute'
		      AND COALESCE((n.compute_config->>'allow_printer_control')::boolean, FALSE) = TRUE
		      AND EXISTS (
		        SELECT 1 FROM node_workspace_bindings b
		        WHERE b.node_id = n.id AND b.workspace_id = p.workspace_id AND b.enabled = TRUE
		      )
		    )
		  )
	`, printerID, nodeID, wsID).Scan(&dbWSID, &dbNodeID, &lastState)
	if err != nil {
		return printerOwnerCacheEntry{}, false
	}
	ent = printerOwnerCacheEntry{
		wsID:      dbWSID,
		nodeID:    dbNodeID,
		lastState: lastState,
		expiresAt: now.Add(printerOwnerCacheTTL),
	}
	b.mu.Lock()
	if len(b.printerOwners) >= telemetryCacheCap {
		clear(b.printerOwners)
	}
	b.printerOwners[printerID] = ent
	b.mu.Unlock()
	return ent, true
}

func (b *TelemetryBroker) shouldPersistPrinter(printerID uuid.UUID, newState string, now time.Time) (shouldPersist bool, stateChanged bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ent, ok := b.printerOwners[printerID]
	if !ok {
		return true, true
	}
	stateChanged = newState != "" && !strings.EqualFold(ent.lastState, newState)
	if stateChanged || ent.lastPersistAt.IsZero() || now.Sub(ent.lastPersistAt) >= PrinterPersistInterval {
		ent.lastState = newState
		ent.lastPersistAt = now
		b.printerOwners[printerID] = ent
		return true, stateChanged
	}
	return false, false
}

func (b *TelemetryBroker) seedInitialSnapshots(ctx context.Context, sub *telemetrySubscriber) {
	if b.h == nil || b.h.hub == nil {
		return
	}
	if sub.scope&(scopeNodes|scopeCompute) != 0 || sub.nodeID != uuid.Nil {
		for _, nid := range b.h.hub.OnlineNodeIDs(uuid.Nil) {
			ac := b.h.hub.GetConn(nid)
			if ac == nil {
				continue
			}
			if ac.NodeKind != NodeKindCompute && ac.WorkspaceID != sub.wsID {
				continue
			}
			if !sub.allowsNode(nid, ac.NodeKind) {
				continue
			}
			if snap, ok := b.h.hub.GetLatestMetrics(nid); ok {
				sub.enqueueNode(telemetryNodeFrame{ID: nid, Kind: ac.NodeKind, Metrics: snap})
			}
		}
	}
	if sub.scope&scopePrinters != 0 {
		b.mu.RLock()
		for _, ent := range b.printerLatest {
			if ent.wsID == sub.wsID {
				sub.enqueuePrinter(ent.frame)
			}
		}
		b.mu.RUnlock()
	}
	_ = ctx
}

// ServeTelemetrySSE streams coalesced 5Hz live node and printer snapshots over Server-Sent Events.
func (b *TelemetryBroker) ServeTelemetrySSE(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := requireWorkspaceRoleFn(r.Context(), b.h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	includeDisabled, err := b.h.canViewDisabledComputeBindings(r.Context(), wsRole, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	scope := parseTelemetryScope(r.URL.Query().Get("scope"))
	var singleNodeID uuid.UUID
	if rawNode := strings.TrimSpace(r.URL.Query().Get("node_id")); rawNode != "" {
		nid, pErr := id.Parse(rawNode)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id query parameter"))
			return
		}
		singleNodeID = nid
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteError(w, httpx.Internal("streaming unsupported"))
		return
	}

	sub := newTelemetrySubscriber(wsID, p.UserID, p, scope, singleNodeID, includeDisabled)
	sub.setAllowedCompute(b.loadAllowedComputeForUser(r.Context(), wsID, includeDisabled))

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Flush initial ready comment so browsers transition to "connected" immediately.
	_, _ = fmt.Fprint(w, ": ready\n\n")
	flusher.Flush()

	unsubscribe := b.subscribe(sub)
	defer unsubscribe()

	b.seedInitialSnapshots(r.Context(), sub)

	ctx := r.Context()
	ticker := time.NewTicker(telemetryKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			valid, vErr := b.verifyPrincipal(ctx, p)
			if vErr != nil || !valid {
				return
			}
			newRole, roleErr := requireWorkspaceRoleFn(ctx, b.h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
			if roleErr != nil {
				return
			}
			incDis, dErr := b.h.canViewDisabledComputeBindings(ctx, newRole, p.UserID)
			if dErr != nil {
				return
			}
			sub.includeDisabled = incDis
			sub.setAllowedCompute(b.loadAllowedComputeForUser(ctx, wsID, incDis))
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-sub.notifyCh:
			msg, has := sub.drain()
			if !has {
				continue
			}
			raw, mErr := json.Marshal(msg)
			if mErr != nil {
				slog.Debug("failed to marshal telemetry SSE frame", "err", mErr)
				continue
			}
			_, _ = fmt.Fprintf(w, "event: telemetry\ndata: %s\n\n", string(raw))
			flusher.Flush()
		}
	}
}
