package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// NodeRole identifies the primary or secondary database node.
type NodeRole string

const (
	RolePrimary   NodeRole = "primary"
	RoleSecondary NodeRole = "secondary"
)

// DBMode controls how the secondary database is used.
type DBMode string

const (
	ModeFailover    DBMode = "failover"
	ModeReadReplica DBMode = "read_replica"
	ModeStandbySync DBMode = "standby_sync"
)

// ClusterState summarizes the active routing posture of the database manager.
type ClusterState string

const (
	StatePrimaryActive     ClusterState = "primary_active"
	StateSecondaryActive   ClusterState = "secondary_active"
	StateSecondaryReadOnly ClusterState = "secondary_readonly"
	StateDegraded          ClusterState = "degraded"
)

// ReadOnlyError is returned on write attempts while operating in read-only failover survival mode.
type ReadOnlyError struct {
	Reason string
}

func (e ReadOnlyError) Error() string {
	if e.Reason != "" {
		return "database is in read-only failover mode: " + e.Reason
	}
	return "database is in read-only failover mode"
}

func (e ReadOnlyError) HTTPStatusError() (int, string, string) {
	return http.StatusServiceUnavailable, "DB_READ_ONLY", e.Error()
}

// ErrReadOnlyMode is the sentinel error for read-only survival mode.
var ErrReadOnlyMode = ReadOnlyError{}

// ManagerConfig configures the dual-database crash-prevention manager.
type ManagerConfig struct {
	PrimaryURL        string
	SecondaryURL      string
	Mode              DBMode
	HealthInterval    time.Duration
	FailoverThreshold int
	RecoveryThreshold int
	AutoFailback      bool
	SyncInterval      time.Duration
}

func (c ManagerConfig) withDefaults() ManagerConfig {
	if c.Mode == "" {
		c.Mode = ModeFailover
	}
	if c.HealthInterval <= 0 {
		c.HealthInterval = 5 * time.Second
	}
	if c.FailoverThreshold <= 0 {
		c.FailoverThreshold = 3
	}
	if c.RecoveryThreshold <= 0 {
		c.RecoveryThreshold = 3
	}
	if c.SyncInterval <= 0 {
		c.SyncInterval = 5 * time.Minute
	}
	return c
}

// PoolStatsSnapshot captures lightweight pgxpool metrics.
type PoolStatsSnapshot struct {
	AcquiredConns int32 `json:"acquired_conns"`
	IdleConns     int32 `json:"idle_conns"`
	TotalConns    int32 `json:"total_conns"`
	MaxConns      int32 `json:"max_conns"`
}

// NodeStatus represents the live health status of a single DB node.
type NodeStatus struct {
	Role                 NodeRole          `json:"role"`
	Configured           bool              `json:"configured"`
	Healthy              bool              `json:"healthy"`
	InRecovery           bool              `json:"in_recovery"`
	LatencyMS            int64             `json:"latency_ms"`
	ConsecutiveFailures  int               `json:"consecutive_failures"`
	ConsecutiveSuccesses int               `json:"consecutive_successes"`
	LastError            string            `json:"last_error,omitempty"`
	LastCheckedAt        time.Time         `json:"last_checked_at,omitempty"`
	PoolStats            PoolStatsSnapshot `json:"pool_stats"`
}

// FailoverEvent records a switchover or failover transition.
type FailoverEvent struct {
	Timestamp time.Time `json:"timestamp"`
	From      NodeRole  `json:"from"`
	To        NodeRole  `json:"to"`
	Reason    string    `json:"reason"`
	Automatic bool      `json:"automatic"`
}

// SyncReport summarizes one logical standby synchronization run.
type SyncReport struct {
	StartedAt    time.Time `json:"started_at"`
	CompletedAt  time.Time `json:"completed_at"`
	Source       NodeRole  `json:"source"`
	Target       NodeRole  `json:"target"`
	TablesSynced int       `json:"tables_synced"`
	TotalRows    int64     `json:"total_rows"`
	DurationMS   int64     `json:"duration_ms"`
	Error        string    `json:"error,omitempty"`
}

// ClusterStatus is the JSON-serializable overview returned by admin and health endpoints.
type ClusterStatus struct {
	Mode          DBMode          `json:"mode"`
	State         ClusterState    `json:"state"`
	ActiveNode    NodeRole        `json:"active_node"`
	AutoFailback  bool            `json:"auto_failback"`
	FailoverCount int64           `json:"failover_count"`
	Primary       NodeStatus      `json:"primary"`
	Secondary     NodeStatus      `json:"secondary"`
	LastSync      *SyncReport     `json:"last_sync,omitempty"`
	Events        []FailoverEvent `json:"events"`
}

type probeResult struct {
	healthy    bool
	inRecovery bool
	latencyMS  int64
	err        error
}

type nodeState struct {
	role                 NodeRole
	dsn                  string
	pool                 *pgxpool.Pool
	configured           bool
	healthy              bool
	inRecovery           bool
	latencyMS            int64
	consecutiveFailures  int
	consecutiveSuccesses int
	lastError            string
	lastCheckedAt        time.Time
}

const maxFailoverEvents = 50

// Manager coordinates a primary and optional secondary PostgreSQL pool with automatic failover,
// read-only survival mode when failing over to a replica, and optional logical standby sync.
type Manager struct {
	cfg ManagerConfig

	mu            sync.RWMutex
	closed        bool
	primary       *nodeState
	secondary     *nodeState
	active        NodeRole
	state         ClusterState
	failoverCount int64
	events        []FailoverEvent
	lastSync      *SyncReport

	syncMu  sync.Mutex
	probeFn func(ctx context.Context, n *nodeState) probeResult
	nowFn   func() time.Time
}

// NewManager opens the primary pool and optional secondary pool.
// If the primary is unreachable at startup but a secondary is configured and reachable,
// InfoFlow boots directly in failover mode on the secondary instead of crashing.
func NewManager(ctx context.Context, cfg ManagerConfig) (*Manager, error) {
	cfg = cfg.withDefaults()
	if strings.TrimSpace(cfg.PrimaryURL) == "" {
		return nil, errors.New("primary database URL is required")
	}

	m := &Manager{
		cfg: cfg,
		primary: &nodeState{
			role:       RolePrimary,
			dsn:        cfg.PrimaryURL,
			configured: true,
		},
		secondary: &nodeState{
			role:       RoleSecondary,
			dsn:        strings.TrimSpace(cfg.SecondaryURL),
			configured: strings.TrimSpace(cfg.SecondaryURL) != "",
		},
		active: RolePrimary,
		state:  StatePrimaryActive,
		events: []FailoverEvent{},
		nowFn:  time.Now,
	}
	m.probeFn = m.defaultProbe

	// Connect primary.
	primaryPool, primaryErr := Connect(ctx, cfg.PrimaryURL)
	if primaryErr == nil {
		m.primary.pool = primaryPool
		pr := m.probeFn(ctx, m.primary)
		m.applyProbeResult(m.primary, pr)
	} else {
		m.primary.healthy = false
		m.primary.lastError = primaryErr.Error()
		m.primary.lastCheckedAt = m.nowFn().UTC()
	}

	// Connect optional secondary (non-fatal if temporarily down).
	if m.secondary.configured {
		secPool, secErr := Connect(ctx, m.secondary.dsn)
		if secErr == nil {
			m.secondary.pool = secPool
			pr := m.probeFn(ctx, m.secondary)
			m.applyProbeResult(m.secondary, pr)
		} else {
			m.secondary.healthy = false
			m.secondary.lastError = secErr.Error()
			m.secondary.lastCheckedAt = m.nowFn().UTC()
			slog.Warn("secondary database unreachable at startup; will retry in background", "err", secErr)
		}
	}

	// Startup crash-prevention: if primary failed and secondary is healthy, boot on secondary.
	if primaryErr != nil {
		if m.secondary.configured && m.secondary.healthy {
			m.active = RoleSecondary
			if m.secondary.inRecovery {
				m.state = StateSecondaryReadOnly
			} else {
				m.state = StateSecondaryActive
			}
			m.failoverCount++
			m.recordEventLocked(RolePrimary, RoleSecondary, "primary unreachable at startup: "+primaryErr.Error(), true)
			slog.Error("primary database down at startup; booted in failover mode on secondary",
				"state", m.state, "err", primaryErr)
			return m, nil
		}
		m.Close()
		return nil, fmt.Errorf("connect primary database: %w", primaryErr)
	}

	return m, nil
}

// WrapSinglePool wraps an existing single pool into a Manager (useful for tests/CLI).
func WrapSinglePool(pool *pgxpool.Pool) *Manager {
	return &Manager{
		cfg: ManagerConfig{Mode: ModeFailover}.withDefaults(),
		primary: &nodeState{
			role:       RolePrimary,
			pool:       pool,
			configured: pool != nil,
			healthy:    pool != nil,
		},
		secondary: &nodeState{role: RoleSecondary},
		active:    RolePrimary,
		state:     StatePrimaryActive,
		events:    []FailoverEvent{},
		nowFn:     time.Now,
	}
}

func (m *Manager) defaultProbe(ctx context.Context, n *nodeState) probeResult {
	m.mu.RLock()
	if m.closed || n == nil || !n.configured {
		m.mu.RUnlock()
		return probeResult{healthy: false, err: errors.New("node not configured")}
	}
	pool := n.pool
	dsn := n.dsn
	m.mu.RUnlock()

	if pool == nil {
		newPool, err := Connect(ctx, dsn)
		if err != nil {
			return probeResult{healthy: false, err: err}
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			newPool.Close()
			return probeResult{healthy: false, err: errors.New("database manager closed")}
		}
		if n.pool != nil {
			pool = n.pool
			m.mu.Unlock()
			newPool.Close()
		} else {
			n.pool = newPool
			pool = newPool
			m.mu.Unlock()
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	var inRecovery bool
	err := pool.QueryRow(probeCtx, "SELECT pg_is_in_recovery()").Scan(&inRecovery)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return probeResult{healthy: false, latencyMS: latency, err: err}
	}
	return probeResult{healthy: true, inRecovery: inRecovery, latencyMS: latency}
}

func (m *Manager) applyProbeResult(n *nodeState, pr probeResult) {
	n.lastCheckedAt = m.nowFn().UTC()
	n.latencyMS = pr.latencyMS
	if pr.healthy {
		n.healthy = true
		n.inRecovery = pr.inRecovery
		n.consecutiveFailures = 0
		n.consecutiveSuccesses++
		n.lastError = ""
		return
	}
	n.healthy = false
	n.consecutiveSuccesses = 0
	n.consecutiveFailures++
	if pr.err != nil {
		n.lastError = pr.err.Error()
	}
}

func (m *Manager) recordEventLocked(from, to NodeRole, reason string, automatic bool) {
	ev := FailoverEvent{
		Timestamp: m.nowFn().UTC(),
		From:      from,
		To:        to,
		Reason:    reason,
		Automatic: automatic,
	}
	m.events = append(m.events, ev)
	if len(m.events) > maxFailoverEvents {
		m.events = m.events[len(m.events)-maxFailoverEvents:]
	}
}

func (m *Manager) nodeByRoleLocked(role NodeRole) *nodeState {
	if role == RoleSecondary {
		return m.secondary
	}
	return m.primary
}

func (m *Manager) peerRole(role NodeRole) NodeRole {
	if role == RolePrimary {
		return RoleSecondary
	}
	return RolePrimary
}

// evaluateTransitions advances the failover state machine based on latest node health.
func (m *Manager) evaluateTransitionsLocked() {
	active := m.nodeByRoleLocked(m.active)
	peerRole := m.peerRole(m.active)
	peer := m.nodeByRoleLocked(peerRole)

	// Active primary unhealthy -> fail over to healthy secondary.
	if m.active == RolePrimary && active.consecutiveFailures >= m.cfg.FailoverThreshold {
		if peer.configured && peer.healthy {
			m.active = RoleSecondary
			if peer.inRecovery {
				m.state = StateSecondaryReadOnly
			} else {
				m.state = StateSecondaryActive
			}
			m.failoverCount++
			m.recordEventLocked(RolePrimary, RoleSecondary,
				fmt.Sprintf("primary failed %d consecutive health checks: %s", active.consecutiveFailures, active.lastError), true)
			slog.Error("automatic database failover triggered", "from", RolePrimary, "to", RoleSecondary, "state", m.state)
			return
		}
		m.state = StateDegraded
		return
	}

	// Currently on secondary.
	if m.active == RoleSecondary {
		if m.secondary.healthy {
			if m.secondary.inRecovery {
				m.state = StateSecondaryReadOnly
			} else {
				m.state = StateSecondaryActive
			}
		} else if m.primary.healthy {
			// Secondary died while primary is healthy -> fail back immediately to avoid outage.
			m.active = RolePrimary
			m.state = StatePrimaryActive
			m.failoverCount++
			m.recordEventLocked(RoleSecondary, RolePrimary, "secondary became unhealthy; recovered onto primary", true)
			slog.Warn("secondary unhealthy; automatically recovered onto primary")
			return
		} else {
			m.state = StateDegraded
			return
		}

		// Optional auto-failback when primary recovers.
		if m.cfg.AutoFailback && m.primary.healthy && !m.primary.inRecovery && m.primary.consecutiveSuccesses >= m.cfg.RecoveryThreshold {
			m.active = RolePrimary
			m.state = StatePrimaryActive
			m.failoverCount++
			m.recordEventLocked(RoleSecondary, RolePrimary,
				fmt.Sprintf("primary recovered (%d consecutive checks)", m.primary.consecutiveSuccesses), true)
			slog.Info("automatic database failback to primary completed")
		}
		return
	}

	// Active primary healthy.
	if active.healthy {
		m.state = StatePrimaryActive
	}
}

// StartHealthMonitor periodically probes both nodes and executes automatic failover transitions.
func (m *Manager) StartHealthMonitor(ctx context.Context) {
	if m == nil {
		return
	}
	ticker := time.NewTicker(m.cfg.HealthInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.RunHealthCheck(ctx)
		}
	}
}

// RunHealthCheck executes one probe cycle across primary and secondary nodes.
func (m *Manager) RunHealthCheck(ctx context.Context) {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return
	}
	primary := m.primary
	secondary := m.secondary
	secConfigured := secondary != nil && secondary.configured
	probeFn := m.probeFn
	m.mu.RUnlock()

	if probeFn == nil {
		return
	}

	pRes := probeFn(ctx, primary)
	var sRes probeResult
	if secConfigured {
		sRes = probeFn(ctx, secondary)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.applyProbeResult(m.primary, pRes)
	if m.secondary.configured {
		m.applyProbeResult(m.secondary, sRes)
	}
	m.evaluateTransitionsLocked()
}

// SwitchTo manually routes traffic to target ("primary" or "secondary").
func (m *Manager) SwitchTo(ctx context.Context, target NodeRole, force bool) error {
	if target != RolePrimary && target != RoleSecondary {
		return fmt.Errorf("invalid target node %q (must be primary or secondary)", target)
	}

	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return errors.New("database manager is closed")
	}
	node := m.nodeByRoleLocked(target)
	configured := node != nil && node.configured
	probeFn := m.probeFn
	m.mu.RUnlock()

	if !configured {
		return fmt.Errorf("target database node %q is not configured", target)
	}

	if probeFn != nil {
		pr := probeFn(ctx, node)
		m.mu.Lock()
		if !m.closed {
			m.applyProbeResult(node, pr)
		}
		m.mu.Unlock()
		if !pr.healthy && !force {
			return fmt.Errorf("target node %q is unhealthy: %v", target, pr.err)
		}
		if pr.inRecovery && target == RolePrimary && !force {
			return fmt.Errorf("target node %q is in recovery (read-only); pass force=true to override", target)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("database manager is closed")
	}
	prev := m.active
	if prev == target {
		return nil
	}
	m.active = target
	if target == RoleSecondary {
		if node.inRecovery {
			m.state = StateSecondaryReadOnly
		} else {
			m.state = StateSecondaryActive
		}
	} else {
		if node.healthy {
			m.state = StatePrimaryActive
		} else {
			m.state = StateDegraded
		}
	}
	m.failoverCount++
	m.recordEventLocked(prev, target, fmt.Sprintf("manual switchover (force=%v)", force), false)
	slog.Warn("manual database switchover completed", "from", prev, "to", target, "state", m.state, "force", force)
	return nil
}

// Status returns a full snapshot of the dual-database cluster state.
func (m *Manager) Status() ClusterStatus {
	if m == nil {
		return ClusterStatus{State: StateDegraded}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	events := make([]FailoverEvent, len(m.events))
	copy(events, m.events)

	var lastSync *SyncReport
	if m.lastSync != nil {
		cp := *m.lastSync
		lastSync = &cp
	}

	return ClusterStatus{
		Mode:          m.cfg.Mode,
		State:         m.state,
		ActiveNode:    m.active,
		AutoFailback:  m.cfg.AutoFailback,
		FailoverCount: m.failoverCount,
		Primary:       snapshotNode(m.primary),
		Secondary:     snapshotNode(m.secondary),
		LastSync:      lastSync,
		Events:        events,
	}
}

func snapshotNode(n *nodeState) NodeStatus {
	st := NodeStatus{
		Role:                 n.role,
		Configured:           n.configured,
		Healthy:              n.healthy,
		InRecovery:           n.inRecovery,
		LatencyMS:            n.latencyMS,
		ConsecutiveFailures:  n.consecutiveFailures,
		ConsecutiveSuccesses: n.consecutiveSuccesses,
		LastError:            n.lastError,
		LastCheckedAt:        n.lastCheckedAt,
	}
	if n.pool != nil {
		ps := n.pool.Stat()
		st.PoolStats = PoolStatsSnapshot{
			AcquiredConns: ps.AcquiredConns(),
			IdleConns:     ps.IdleConns(),
			TotalConns:    ps.TotalConns(),
			MaxConns:      ps.MaxConns(),
		}
	}
	return st
}

// PrimaryPool returns the underlying primary *pgxpool.Pool (may be nil if unavailable).
func (m *Manager) PrimaryPool() *pgxpool.Pool {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.primary.pool
}

// SecondaryPool returns the underlying secondary *pgxpool.Pool (may be nil if unconfigured/unavailable).
func (m *Manager) SecondaryPool() *pgxpool.Pool {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.secondary.pool
}

// ActivePool returns the currently active *pgxpool.Pool.
func (m *Manager) ActivePool() *pgxpool.Pool {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.nodeByRoleLocked(m.active).pool
}

// ActiveRole returns the currently active NodeRole.
func (m *Manager) ActiveRole() NodeRole {
	if m == nil {
		return RolePrimary
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

func (m *Manager) selectReadPool(sql string) (*pgxpool.Pool, *pgxpool.Pool, NodeRole) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	active := m.nodeByRoleLocked(m.active)
	peerRole := m.peerRole(m.active)
	peer := m.nodeByRoleLocked(peerRole)

	// In read_replica mode, prefer healthy secondary for pure read queries.
	if m.cfg.Mode == ModeReadReplica && m.active == RolePrimary && m.secondary.configured && m.secondary.healthy && m.secondary.pool != nil && IsReadOnlySQL(sql) {
		return m.secondary.pool, m.primary.pool, RoleSecondary
	}
	var fallback *pgxpool.Pool
	if peer.configured && peer.pool != nil {
		fallback = peer.pool
	}
	return active.pool, fallback, m.active
}

func (m *Manager) selectWritePool() (*pgxpool.Pool, NodeRole, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.state == StateSecondaryReadOnly {
		return nil, m.active, ReadOnlyError{Reason: "active secondary node is in recovery"}
	}
	active := m.nodeByRoleLocked(m.active)
	if active.pool == nil {
		return nil, m.active, errors.New("no active database pool available")
	}
	return active.pool, m.active, nil
}

func isReadOnlyTransactionError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "25006"
}

func (m *Manager) noteRuntimeFailure(role NodeRole, err error) {
	if !IsFailoverError(err) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Already operating in read-only survival mode on a streaming replica: SQLSTATE 25006
	// is an expected read-only rejection, not a secondary node outage.
	if m.state == StateSecondaryReadOnly && role == RoleSecondary && isReadOnlyTransactionError(err) {
		return
	}
	n := m.nodeByRoleLocked(role)
	n.consecutiveFailures++
	n.consecutiveSuccesses = 0
	n.healthy = false
	n.lastError = err.Error()
	n.lastCheckedAt = m.nowFn().UTC()
	m.evaluateTransitionsLocked()
}

// Query executes a query on the active (or read-replica) pool with single retry on healthy peer for read-only SQL.
// Non-read-only queries (e.g. INSERT/UPDATE/DELETE ... RETURNING or SELECT ... FOR UPDATE) are strictly gated through selectWritePool.
func (m *Manager) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	readOnly := IsReadOnlySQL(sql)
	if !readOnly {
		pool, role, err := m.selectWritePool()
		if err != nil {
			return nil, err
		}
		rows, err := pool.Query(ctx, sql, args...)
		if err != nil && IsFailoverError(err) {
			m.noteRuntimeFailure(role, err)
		}
		return rows, err
	}
	pool, fallback, role := m.selectReadPool(sql)
	if pool == nil {
		if fallback != nil {
			return fallback.Query(ctx, sql, args...)
		}
		return nil, errors.New("no active database pool available")
	}
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil && IsFailoverError(err) {
		m.noteRuntimeFailure(role, err)
		if fallback != nil {
			return fallback.Query(ctx, sql, args...)
		}
	}
	return rows, err
}

type failoverRow struct {
	row      pgx.Row
	mgr      *Manager
	ctx      context.Context
	sql      string
	args     []any
	readOnly bool
	role     NodeRole
	fallback *pgxpool.Pool
}

func (fr failoverRow) Scan(dest ...any) error {
	err := fr.row.Scan(dest...)
	if err != nil && IsFailoverError(err) {
		fr.mgr.noteRuntimeFailure(fr.role, err)
		if fr.readOnly && fr.fallback != nil {
			return fr.fallback.QueryRow(fr.ctx, fr.sql, fr.args...).Scan(dest...)
		}
	}
	return err
}

type errRow struct{ err error }

func (e errRow) Scan(_ ...any) error { return e.err }

// QueryRow executes a single-row query with transparent failover retry for pure read-only SQL.
// Non-read-only queries (e.g. INSERT/UPDATE/DELETE ... RETURNING) are strictly gated through selectWritePool.
func (m *Manager) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	readOnly := IsReadOnlySQL(sql)
	if !readOnly {
		pool, role, err := m.selectWritePool()
		if err != nil {
			return errRow{err: err}
		}
		return failoverRow{
			row:      pool.QueryRow(ctx, sql, args...),
			mgr:      m,
			ctx:      ctx,
			sql:      sql,
			args:     args,
			readOnly: false,
			role:     role,
		}
	}
	pool, fallback, role := m.selectReadPool(sql)
	if pool == nil {
		if fallback != nil {
			return fallback.QueryRow(ctx, sql, args...)
		}
		return errRow{err: errors.New("no active database pool available")}
	}
	return failoverRow{
		row:      pool.QueryRow(ctx, sql, args...),
		mgr:      m,
		ctx:      ctx,
		sql:      sql,
		args:     args,
		readOnly: true,
		role:     role,
		fallback: fallback,
	}
}

// Exec executes a mutating statement on the active writable pool.
func (m *Manager) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	pool, role, err := m.selectWritePool()
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := pool.Exec(ctx, sql, args...)
	if err != nil && IsFailoverError(err) {
		m.noteRuntimeFailure(role, err)
	}
	return tag, err
}

// Begin starts a read/write transaction on the active writable pool.
func (m *Manager) Begin(ctx context.Context) (pgx.Tx, error) {
	pool, role, err := m.selectWritePool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil && IsFailoverError(err) {
		m.noteRuntimeFailure(role, err)
	}
	return tx, err
}

// BeginTx starts a transaction with explicit options. Read-only transactions are allowed in read-only survival mode.
func (m *Manager) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	var pool *pgxpool.Pool
	var role NodeRole
	var err error
	if txOptions.AccessMode == pgx.ReadOnly {
		pool = m.ActivePool()
		role = m.ActiveRole()
		if pool == nil {
			err = errors.New("no active database pool available")
		}
	} else {
		pool, role, err = m.selectWritePool()
	}
	if err != nil {
		return nil, err
	}
	tx, err := pool.BeginTx(ctx, txOptions)
	if err != nil && IsFailoverError(err) {
		m.noteRuntimeFailure(role, err)
	}
	return tx, err
}

// Ping checks the currently active database pool.
func (m *Manager) Ping(ctx context.Context) error {
	pool := m.ActivePool()
	if pool == nil {
		return errors.New("no active database pool available")
	}
	return pool.Ping(ctx)
}

// Acquire acquires a raw connection from the active pool.
func (m *Manager) Acquire(ctx context.Context) (*pgxpool.Conn, error) {
	pool := m.ActivePool()
	if pool == nil {
		return nil, errors.New("no active database pool available")
	}
	return pool.Acquire(ctx)
}

// Close closes both primary and secondary pools cleanly.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	var pPool, sPool *pgxpool.Pool
	if m.primary != nil && m.primary.pool != nil {
		pPool = m.primary.pool
		m.primary.pool = nil
	}
	if m.secondary != nil && m.secondary.pool != nil {
		sPool = m.secondary.pool
		m.secondary.pool = nil
	}
	m.mu.Unlock()

	if pPool != nil {
		pPool.Close()
	}
	if sPool != nil {
		sPool.Close()
	}
}

// IsReadOnlySQL conservatively returns true only for pure SELECT or read-only WITH ... SELECT
// queries without locking, DML, DDL, or side-effecting function calls.
func IsReadOnlySQL(sql string) bool {
	norm, ok := normalizeSQLForReadOnly(sql)
	if !ok || norm == "" {
		return false
	}
	// Trim optional trailing semicolon; reject multi-statement SQL.
	norm = strings.TrimRight(norm, " ;")
	if strings.ContainsRune(norm, ';') {
		return false
	}

	tokens := splitSQLWordTokens(norm)
	if len(tokens) == 0 {
		return false
	}
	if tokens[0] != "SELECT" && tokens[0] != "WITH" {
		return false
	}

	// Reject row-level locking clauses (whitespace already normalized to single spaces).
	lockingClauses := []string{
		"FOR UPDATE",
		"FOR NO KEY UPDATE",
		"FOR SHARE",
		"FOR KEY SHARE",
	}
	for _, clause := range lockingClauses {
		if strings.Contains(norm, clause) {
			return false
		}
	}

	for _, tok := range tokens {
		switch tok {
		case "INSERT", "UPDATE", "DELETE", "MERGE", "CREATE", "ALTER", "DROP",
			"TRUNCATE", "GRANT", "REVOKE", "COPY", "LOCK", "CALL", "DO",
			"VACUUM", "REINDEX", "CLUSTER", "REFRESH", "RETURNING",
			"NEXTVAL", "SETVAL":
			return false
		}
		if strings.HasPrefix(tok, "PG_ADVISORY") {
			return false
		}
	}
	return true
}

// normalizeSQLForReadOnly strips SQL comments, collapses string literals and quoted identifiers,
// rejects dollar-quoted strings conservatively, normalizes all whitespace to single ASCII spaces,
// and uppercases the result.
func normalizeSQLForReadOnly(sql string) (string, bool) {
	var b strings.Builder
	b.Grow(len(sql))
	lastSpace := true
	writeSpace := func() {
		if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}

	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]

		// Collapse ASCII whitespace (\t, \n, \v, \f, \r, ' ').
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			writeSpace()
			i++
			continue
		}

		// Line comment: -- ... \n
		if c == '-' && i+1 < n && sql[i+1] == '-' {
			writeSpace()
			i += 2
			for i < n && sql[i] != '\n' {
				i++
			}
			continue
		}

		// Block comment: /* ... */ (supports nesting in PostgreSQL)
		if c == '/' && i+1 < n && sql[i+1] == '*' {
			writeSpace()
			depth := 1
			i += 2
			for i < n && depth > 0 {
				if sql[i] == '/' && i+1 < n && sql[i+1] == '*' {
					depth++
					i += 2
				} else if sql[i] == '*' && i+1 < n && sql[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			if depth > 0 {
				return "", false
			}
			continue
		}

		// Single-quoted string literal: '...' with '' escapes.
		if c == '\'' {
			i++
			closed := false
			for i < n {
				if sql[i] == '\'' {
					if i+1 < n && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return "", false
			}
			b.WriteString("''")
			lastSpace = false
			continue
		}

		// Double-quoted identifier: "..." with "" escapes.
		if c == '"' {
			i++
			closed := false
			for i < n {
				if sql[i] == '"' {
					if i+1 < n && sql[i+1] == '"' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return "", false
			}
			b.WriteByte('_')
			lastSpace = false
			continue
		}

		// Dollar-quoted strings ($tag$...$tag$ or $$...$$): conservatively reject.
		// Positional parameters ($1, $2, ...) remain allowed.
		if c == '$' && i+1 < n && (sql[i+1] < '0' || sql[i+1] > '9') {
			return "", false
		}

		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b.WriteByte(c)
		lastSpace = false
		i++
	}
	return strings.TrimSpace(b.String()), true
}

func splitSQLWordTokens(s string) []string {
	var tokens []string
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		isWord := (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
		if isWord {
			if start == -1 {
				start = i
			}
		} else if start != -1 {
			tokens = append(tokens, s[start:i])
			start = -1
		}
	}
	if start != -1 {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

// IsFailoverError identifies transport disconnects, shutdown SQLSTATEs, and read-only violations.
func IsFailoverError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case strings.HasPrefix(pgErr.Code, "08"): // connection exception
			return true
		case pgErr.Code == "57P01", pgErr.Code == "57P02", pgErr.Code == "57P03", pgErr.Code == "25006":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"conn closed",
		"closed pool",
		"unexpected eof",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
