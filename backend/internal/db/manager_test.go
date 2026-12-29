package db

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestApplicationTablesOrderAndUniqueness(t *testing.T) {
	seen := make(map[string]bool)
	selfRefFound := map[string]bool{}
	for _, spec := range ApplicationTables {
		if seen[spec.Name] {
			t.Fatalf("duplicate table %q in ApplicationTables", spec.Name)
		}
		seen[spec.Name] = true
		if spec.SelfRefColumn != "" {
			selfRefFound[spec.Name] = true
		}
	}
	if !selfRefFound["issues"] || !selfRefFound["pages"] {
		t.Fatalf("expected issues and pages to mark SelfRefColumn, got %+v", selfRefFound)
	}
}

func TestIsReadOnlySQL(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"SELECT id FROM users", true},
		{"SELECT\r\n  id, updated_at\r\nFROM users", true},
		{"  -- comment\nSELECT count(*) FROM issues", true},
		{"/* block */ SELECT * FROM projects", true},
		{"WITH cte AS (SELECT id FROM users) SELECT * FROM cte", true},
		{"WITH RECURSIVE anc AS (SELECT id, parent_id FROM pages) SELECT * FROM anc", true},
		{"SELECT updated_at FROM issues WHERE title = 'UPDATE DELETE INSERT'", true},
		{"SELECT * FROM issues FOR UPDATE", false},
		{"SELECT * FROM issues\r\nFOR\nUPDATE", false},
		{"SELECT * FROM issues FOR/*comment*/UPDATE", false},
		{"SELECT * FROM projects FOR\tNO\nKEY\r\nUPDATE", false},
		{"SELECT * FROM projects FOR SHARE", false},
		{"WITH x AS (UPDATE users SET name='a') SELECT * FROM x", false},
		{"WITH x AS (DELETE\nFROM users RETURNING id) SELECT * FROM x", false},
		{"INSERT INTO users (id) VALUES ($1)", false},
		{"INSERT\nINTO users (id) VALUES ($1) RETURNING id", false},
		{"UPDATE users SET name='b' RETURNING id", false},
		{"DELETE FROM users RETURNING id", false},
		{"SELECT pg_advisory_lock(1)", false},
		{"SELECT nextval('node_metrics_id_seq')", false},
		{"SELECT 1; DROP TABLE users", false},
	}
	for _, tc := range cases {
		if got := IsReadOnlySQL(tc.sql); got != tc.want {
			t.Errorf("IsReadOnlySQL(%q) = %v, want %v", tc.sql, got, tc.want)
		}
	}
}

func TestIsFailoverError(t *testing.T) {
	if !IsFailoverError(io.EOF) {
		t.Error("expected io.EOF to be failover error")
	}
	if !IsFailoverError(&net.DNSError{Err: "no such host"}) {
		t.Error("expected net.Error to be failover error")
	}
	for _, code := range []string{"08006", "08001", "57P01", "57P02", "57P03", "25006"} {
		if !IsFailoverError(&pgconn.PgError{Code: code}) {
			t.Errorf("expected SQLSTATE %s to be failover error", code)
		}
	}
	if IsFailoverError(&pgconn.PgError{Code: "23505"}) {
		t.Error("unique violation 23505 must NOT trigger failover")
	}
	if IsFailoverError(errors.New("validation error")) {
		t.Error("generic validation error must NOT trigger failover")
	}
}

func TestManagerFailoverStateMachine(t *testing.T) {
	now := time.Now()
	pHealthy, pInRec := true, false
	sHealthy, sInRec := true, false

	m := &Manager{
		cfg: ManagerConfig{
			Mode:              ModeFailover,
			FailoverThreshold: 2,
			RecoveryThreshold: 2,
			AutoFailback:      false,
		},
		primary:   &nodeState{role: RolePrimary, configured: true, healthy: true},
		secondary: &nodeState{role: RoleSecondary, configured: true, healthy: true},
		active:    RolePrimary,
		state:     StatePrimaryActive,
		events:    []FailoverEvent{},
		nowFn:     func() time.Time { return now },
	}
	m.probeFn = func(_ context.Context, n *nodeState) probeResult {
		if n.role == RolePrimary {
			if !pHealthy {
				return probeResult{healthy: false, err: errors.New("primary down")}
			}
			return probeResult{healthy: true, inRecovery: pInRec, latencyMS: 1}
		}
		if !sHealthy {
			return probeResult{healthy: false, err: errors.New("secondary down")}
		}
		return probeResult{healthy: true, inRecovery: sInRec, latencyMS: 2}
	}

	ctx := context.Background()

	// 1. Primary crashes -> after 2 failed probes, fail over to writable secondary.
	pHealthy = false
	m.RunHealthCheck(ctx)
	if m.Status().ActiveNode != RolePrimary {
		t.Fatalf("expected to stay on primary after 1 failure, got %s", m.Status().ActiveNode)
	}
	m.RunHealthCheck(ctx)
	st := m.Status()
	if st.ActiveNode != RoleSecondary || st.State != StateSecondaryActive || st.FailoverCount != 1 {
		t.Fatalf("expected failover to secondary_active, got %+v", st)
	}

	// 2. Primary recovers with AutoFailback=false -> MUST stay on secondary (anti-split-brain).
	pHealthy = true
	m.RunHealthCheck(ctx)
	m.RunHealthCheck(ctx)
	if m.Status().ActiveNode != RoleSecondary {
		t.Fatalf("expected to stay on secondary when AutoFailback=false, got %s", m.Status().ActiveNode)
	}

	// 3. Manual SwitchTo primary succeeds.
	if err := m.SwitchTo(ctx, RolePrimary, false); err != nil {
		t.Fatalf("manual SwitchTo primary failed: %v", err)
	}
	if m.Status().ActiveNode != RolePrimary || m.Status().State != StatePrimaryActive {
		t.Fatalf("unexpected status after manual switchover: %+v", m.Status())
	}

	// 4. Primary crashes while secondary is in recovery -> enter read-only survival mode.
	sInRec = true
	pHealthy = false
	m.RunHealthCheck(ctx)
	m.RunHealthCheck(ctx)
	st = m.Status()
	if st.ActiveNode != RoleSecondary || st.State != StateSecondaryReadOnly {
		t.Fatalf("expected secondary_readonly, got %+v", st)
	}
	if _, _, err := m.selectWritePool(); err == nil {
		t.Fatal("expected write pool selection to fail in read-only mode")
	}

	// 5. AutoFailback=true switches back automatically after RecoveryThreshold.
	m.cfg.AutoFailback = true
	pHealthy = true
	m.RunHealthCheck(ctx)
	if m.Status().ActiveNode != RoleSecondary {
		t.Fatalf("expected to wait for RecoveryThreshold, got %s", m.Status().ActiveNode)
	}
	m.RunHealthCheck(ctx)
	if m.Status().ActiveNode != RolePrimary || m.Status().State != StatePrimaryActive {
		t.Fatalf("expected auto failback to primary_active, got %+v", m.Status())
	}
}

func TestReadOnlySurvivalModeGatesMutatingQueryAndQueryRow(t *testing.T) {
	m := &Manager{
		cfg:       ManagerConfig{Mode: ModeFailover, FailoverThreshold: 1}.withDefaults(),
		primary:   &nodeState{role: RolePrimary, configured: true, healthy: false},
		secondary: &nodeState{role: RoleSecondary, configured: true, healthy: true, inRecovery: true},
		active:    RoleSecondary,
		state:     StateSecondaryReadOnly,
		events:    []FailoverEvent{},
		nowFn:     time.Now,
	}

	ctx := context.Background()
	// Mutating Query (... RETURNING) must return ReadOnlyError without touching read pool.
	if _, err := m.Query(ctx, "DELETE FROM user_sessions WHERE user_id = $1 RETURNING token_hash", "u1"); !errors.Is(err, ErrReadOnlyMode) {
		var roErr ReadOnlyError
		if !errors.As(err, &roErr) {
			t.Fatalf("expected ReadOnlyError from mutating Query, got %v", err)
		}
	}

	// Mutating QueryRow (... RETURNING) must return ReadOnlyError via errRow.
	var id string
	if err := m.QueryRow(ctx, "INSERT INTO users (id) VALUES ($1) RETURNING id", "u1").Scan(&id); err == nil {
		t.Fatal("expected error from mutating QueryRow in secondary_readonly")
	} else {
		var roErr ReadOnlyError
		if !errors.As(err, &roErr) {
			t.Fatalf("expected ReadOnlyError from mutating QueryRow, got %v", err)
		}
	}

	// SQLSTATE 25006 on secondary while already in StateSecondaryReadOnly must NOT degrade healthy replica.
	m.noteRuntimeFailure(RoleSecondary, &pgconn.PgError{Code: "25006", Message: "cannot execute INSERT in a read-only transaction"})
	st := m.Status()
	if st.State != StateSecondaryReadOnly || !st.Secondary.Healthy {
		t.Fatalf("expected secondary_readonly & healthy secondary to stay intact, got state=%s healthy=%v", st.State, st.Secondary.Healthy)
	}
}

func TestManagerConcurrentHealthCheckAndClose(t *testing.T) {
	m := &Manager{
		cfg:       ManagerConfig{Mode: ModeFailover, FailoverThreshold: 3, RecoveryThreshold: 3}.withDefaults(),
		primary:   &nodeState{role: RolePrimary, configured: true, healthy: true},
		secondary: &nodeState{role: RoleSecondary, configured: true, healthy: true},
		active:    RolePrimary,
		state:     StatePrimaryActive,
		events:    []FailoverEvent{},
		nowFn:     time.Now,
	}
	m.probeFn = func(_ context.Context, _ *nodeState) probeResult {
		return probeResult{healthy: true, latencyMS: 1}
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				m.RunHealthCheck(ctx)
				_ = m.Status()
				_ = m.ActivePool()
			}
		}()
	}
	time.Sleep(time.Millisecond)
	m.Close()
	wg.Wait()
}

type mockDBRow struct {
	scan func(dest ...any) error
}

func (r mockDBRow) Scan(dest ...any) error { return r.scan(dest...) }

type mockSeqRows struct {
	items [][2]string
	idx   int
}

func (r *mockSeqRows) Close()                                       {}
func (r *mockSeqRows) Err() error                                   { return nil }
func (r *mockSeqRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *mockSeqRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *mockSeqRows) Next() bool {
	r.idx++
	return r.idx < len(r.items)
}
func (r *mockSeqRows) Scan(dest ...any) error {
	*(dest[0].(*string)) = r.items[r.idx][0]
	*(dest[1].(*string)) = r.items[r.idx][1]
	return nil
}
func (r *mockSeqRows) Values() ([]any, error) { return nil, nil }
func (r *mockSeqRows) RawValues() [][]byte    { return nil }
func (r *mockSeqRows) Conn() *pgx.Conn        { return nil }
func (r *mockSeqRows) TypeMap() *pgtype.Map   { return nil }

type mockSeqQuerier struct {
	setvalSQL  string
	setvalArgs []any
}

func (q *mockSeqQuerier) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return &mockSeqRows{items: [][2]string{{"id", "public.node_metrics_id_seq"}}, idx: -1}, nil
}

func (q *mockSeqQuerier) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.setvalSQL = sql
	q.setvalArgs = args
	return mockDBRow{scan: func(dest ...any) error {
		*(dest[0].(*int64)) = 42
		return nil
	}}
}

func TestResetTableSequences(t *testing.T) {
	q := &mockSeqQuerier{}
	if err := ResetTableSequences(context.Background(), q, "node_metrics"); err != nil {
		t.Fatalf("ResetTableSequences: %v", err)
	}
	if !strings.Contains(q.setvalSQL, `setval($1, COALESCE(MAX("id"), 1), MAX("id") IS NOT NULL) FROM "node_metrics"`) {
		t.Fatalf("unexpected setval SQL: %s", q.setvalSQL)
	}
	if len(q.setvalArgs) != 1 || q.setvalArgs[0] != "public.node_metrics_id_seq" {
		t.Fatalf("unexpected setval args: %#v", q.setvalArgs)
	}
}
