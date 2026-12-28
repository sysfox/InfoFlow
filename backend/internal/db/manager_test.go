package db

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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
		{"  -- comment\nSELECT count(*) FROM issues", true},
		{"/* block */ SELECT * FROM projects", true},
		{"SELECT * FROM issues FOR UPDATE", false},
		{"SELECT * FROM projects FOR SHARE", false},
		{"WITH x AS (UPDATE users SET name='a') SELECT * FROM x", false},
		{"INSERT INTO users (id) VALUES ($1)", false},
		{"UPDATE users SET name='b'", false},
		{"DELETE FROM users", false},
		{"SELECT pg_advisory_lock(1)", false},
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
