package system

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/redisx"
)

func TestHealthzAlwaysOK(t *testing.T) {
	h := NewHandler(nil, nil, false, false)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.Healthz(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if env.Data["status"] != "ok" {
		t.Fatalf("status field = %v, want ok", env.Data["status"])
	}
}

func TestReadyzReportsUnavailableWithoutPostgres(t *testing.T) {
	ctx := context.Background()
	rdb, err := redisx.ConnectOptional(ctx, "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	cases := []struct {
		name              string
		dbMgr             *db.Manager
		redis             *redisx.Client
		readyRequireRedis bool
		wantDBState       string
		wantRedisMode     string
	}{
		{
			name:              "nil db manager and nil redis",
			dbMgr:             nil,
			redis:             nil,
			readyRequireRedis: false,
			wantDBState:       string(db.StateDegraded),
			wantRedisMode:     redisx.ModeDisabled,
		},
		{
			name:              "wrapped nil pool with disabled redis",
			dbMgr:             db.WrapSinglePool(nil),
			redis:             rdb,
			readyRequireRedis: true,
			wantDBState:       string(db.StatePrimaryActive),
			wantRedisMode:     redisx.ModeDisabled,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(tc.dbMgr, tc.redis, false, false, tc.readyRequireRedis)
			req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
			rec := httptest.NewRecorder()
			h.Readyz(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
			}
			var env struct {
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if env.Data["status"] != "unavailable" {
				t.Fatalf("status = %v, want unavailable", env.Data["status"])
			}
			if env.Data["postgres"] != false {
				t.Fatalf("postgres = %v, want false", env.Data["postgres"])
			}
			if env.Data["redis"] != false {
				t.Fatalf("redis = %v, want false", env.Data["redis"])
			}
			if env.Data["db_state"] != tc.wantDBState {
				t.Fatalf("db_state = %v, want %s", env.Data["db_state"], tc.wantDBState)
			}
			if env.Data["redis_mode"] != tc.wantRedisMode {
				t.Fatalf("redis_mode = %v, want %s", env.Data["redis_mode"], tc.wantRedisMode)
			}
		})
	}
}

func TestStatusReturnsErrorWhenDBUnavailable(t *testing.T) {
	h := NewHandler(db.WrapSinglePool(nil), nil, true, true)
	if !h.registrationOpen || !h.serveUI || h.readyRequireRedis {
		t.Fatalf("unexpected handler flags: %+v", h)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	rec := httptest.NewRecorder()
	h.Status(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when pool is nil (body=%s)", rec.Code, rec.Body.String())
	}
}
