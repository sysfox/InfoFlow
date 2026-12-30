package compute

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

func TestSchedulerRespectsGlobalAndWorkspaceConcurrency(t *testing.T) {
	wsA := uuid.New()
	wsB := uuid.New()
	wsDisabled := uuid.New()
	nodeID := uuid.New()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	jA1 := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsA, Priority: 10, QueuedAt: t0}
	jA2 := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsA, Priority: 5, QueuedAt: t0.Add(time.Second)}
	jA3 := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsA, Priority: 10, QueuedAt: t0.Add(2 * time.Second)}
	jB1 := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsB, Priority: 1, QueuedAt: t0.Add(3 * time.Second)}
	jB2 := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsB, Priority: 8, QueuedAt: t0.Add(4 * time.Second)}
	jDis := SchedulerCandidate{ID: uuid.New(), WorkspaceID: wsDisabled, Priority: 100, QueuedAt: t0.Add(-time.Minute)}

	// 1. Paused node dispatches nothing.
	paused := SelectDispatchCandidates(SchedulerNodeState{
		NodeID:               nodeID,
		Online:               true,
		Paused:               true,
		GlobalMaxConcurrency: 4,
		BindingMaxByWS:       map[uuid.UUID]int{wsA: 4},
		BindingEnabledByWS:   map[uuid.UUID]bool{wsA: true},
	}, []SchedulerCandidate{jA1})
	if len(paused) != 0 {
		t.Fatalf("expected 0 candidates when paused, got %v", paused)
	}

	// 2. Offline node dispatches nothing.
	offline := SelectDispatchCandidates(SchedulerNodeState{
		NodeID:               nodeID,
		Online:               false,
		GlobalMaxConcurrency: 4,
		BindingMaxByWS:       map[uuid.UUID]int{wsA: 4},
		BindingEnabledByWS:   map[uuid.UUID]bool{wsA: true},
	}, []SchedulerCandidate{jA1})
	if len(offline) != 0 {
		t.Fatalf("expected 0 candidates when offline, got %v", offline)
	}

	// 3. Global cap + per-workspace cap + disabled binding skipped + priority DESC, queued_at ASC.
	// global=3, activeGlobal=0; wsA max=1, wsB max=2, wsDisabled enabled=false.
	// Expected order:
	//   jDis skipped (disabled)
	//   jA1 selected (prio 10, earlier than jA3; wsA active -> 1 == max 1)
	//   jA3 skipped (wsA full)
	//   jB2 selected (prio 8; wsB active -> 1 < max 2)
	//   jA2 skipped (wsA full)
	//   jB1 selected (prio 1; wsB active -> 2 == max 2; global -> 3 == max 3)
	got := SelectDispatchCandidates(SchedulerNodeState{
		NodeID:               nodeID,
		Online:               true,
		Paused:               false,
		GlobalMaxConcurrency: 3,
		ActiveGlobal:         0,
		ActiveByWorkspace:    map[uuid.UUID]int{},
		BindingMaxByWS:       map[uuid.UUID]int{wsA: 1, wsB: 2, wsDisabled: 4},
		BindingEnabledByWS:   map[uuid.UUID]bool{wsA: true, wsB: true, wsDisabled: false},
	}, []SchedulerCandidate{jB1, jA2, jA3, jDis, jB2, jA1})

	wantIDs := []uuid.UUID{jA1.ID, jB2.ID, jB1.ID}
	gotIDs := make([]uuid.UUID, 0, len(got))
	for _, c := range got {
		gotIDs = append(gotIDs, c.ID)
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("selected candidates mismatch: got=%v want=%v", gotIDs, wantIDs)
	}

	// 4. Existing active counts reduce remaining global and workspace slots.
	gotActive := SelectDispatchCandidates(SchedulerNodeState{
		NodeID:               nodeID,
		Online:               true,
		GlobalMaxConcurrency: 2,
		ActiveGlobal:         1,
		ActiveByWorkspace:    map[uuid.UUID]int{wsA: 1},
		BindingMaxByWS:       map[uuid.UUID]int{wsA: 2, wsB: 1},
		BindingEnabledByWS:   map[uuid.UUID]bool{wsA: true, wsB: true},
	}, []SchedulerCandidate{jA1, jB2})
	if len(gotActive) != 1 || gotActive[0].ID != jA1.ID {
		t.Fatalf("expected only jA1 to fit in remaining 1 global slot, got %v", gotActive)
	}

	// 5. Saturated global slots dispatch nothing.
	full := SelectDispatchCandidates(SchedulerNodeState{
		NodeID:               nodeID,
		Online:               true,
		GlobalMaxConcurrency: 2,
		ActiveGlobal:         2,
		ActiveByWorkspace:    map[uuid.UUID]int{wsA: 1, wsB: 1},
		BindingMaxByWS:       map[uuid.UUID]int{wsA: 2, wsB: 2},
		BindingEnabledByWS:   map[uuid.UUID]bool{wsA: true, wsB: true},
	}, []SchedulerCandidate{jA1, jB2})
	if len(full) != 0 {
		t.Fatalf("expected 0 candidates when global concurrency saturated, got %v", full)
	}
}

func TestSubmitJobValidatesEnvAndTimeout(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origBinding := loadBindingFn
	origMember := isMemberAuthorizedFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadBindingFn = origBinding
		isMemberAuthorizedFn = origMember
	})

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) {
		return auth.RoleMember, nil
	}
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) {
		return false, nil
	}
	loadBindingFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (WorkspaceBindingDTO, error) {
		return WorkspaceBindingDTO{ID: uuid.New(), NodeID: nodeID, WorkspaceID: wsID, Enabled: true}, nil
	}
	isMemberAuthorizedFn = func(_ context.Context, _ *db.Manager, _, _, _ uuid.UUID) (bool, error) {
		return true, nil
	}

	h := NewHandler(nil, node.NewHub(), nil, Options{})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/compute/nodes/{nodeId}/jobs", h.SubmitJob)

	cases := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"timeout_below_60", `{"name":"j1","command":"echo hi","timeout_sec":59}`, "INVALID_TIMEOUT"},
		{"timeout_zero", `{"name":"j1","command":"echo hi","timeout_sec":0}`, "INVALID_TIMEOUT"},
		{"timeout_negative", `{"name":"j1","command":"echo hi","timeout_sec":-10}`, "INVALID_TIMEOUT"},
		{"timeout_above_7d", `{"name":"j1","command":"echo hi","timeout_sec":604801}`, "INVALID_TIMEOUT"},
		{"env_infoflow_prefix", `{"name":"j1","command":"echo hi","extra_env":{"INFOFLOW_JOB_ID":"evil"}}`, "INVALID_ENV_KEY"},
		{"env_infoflow_lowercase", `{"name":"j1","command":"echo hi","extra_env":{"infoflow_shared_ds":"/etc"}}`, "INVALID_ENV_KEY"},
		{"env_path_upper", `{"name":"j1","command":"echo hi","extra_env":{"PATH":"/tmp/evil"}}`, "INVALID_ENV_KEY"},
		{"env_path_mixed", `{"name":"j1","command":"echo hi","extra_env":{"Path":"C:\\evil"}}`, "INVALID_ENV_KEY"},
		{"env_ld_preload", `{"name":"j1","command":"echo hi","extra_env":{"LD_PRELOAD":"/tmp/x.so"}}`, "INVALID_ENV_KEY"},
		{"env_bad_key_chars", `{"name":"j1","command":"echo hi","extra_env":{"BAD-KEY":"1"}}`, "INVALID_ENV_KEY"},
		{"env_nul_value", `{"name":"j1","command":"echo hi","extra_env":{"OK_KEY":"a\u0000b"}}`, "INVALID_ENV_VALUE"},
		{"working_subdir_traversal", `{"name":"j1","command":"echo hi","working_subdir":"../etc"}`, "INVALID_PATH"},
		{"output_subdir_abs", `{"name":"j1","command":"echo hi","output_subdir":"/etc/passwd"}`, "INVALID_PATH"},
		{"output_subdir_reserved_logs", `{"name":"j1","command":"echo hi","output_subdir":"logs"}`, "INVALID_PATH"},
		{"output_subdir_reserved_logs_sub", `{"name":"j1","command":"echo hi","output_subdir":"LOGS/run1"}`, "INVALID_PATH"},
		{"output_subdir_reserved_work", `{"name":"j1","command":"echo hi","output_subdir":"work"}`, "INVALID_PATH"},
		{"output_subdir_reserved_work_sub", `{"name":"j1","command":"echo hi","output_subdir":"work/out"}`, "INVALID_PATH"},
		{"working_subdir_win_drive", `{"name":"j1","command":"echo hi","working_subdir":"C:\\Windows"}`, "INVALID_PATH"},
		{"missing_command", `{"name":"j1","command":"   "}`, "INVALID_COMMAND"},
		{"missing_name", `{"name":"  ","command":"echo hi"}`, "INVALID_NAME"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/compute/nodes/"+nodeID.String()+"/jobs", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 Bad Request, got %d: %s", rec.Code, rec.Body.String())
			}
			var decoded struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("decode error JSON: %v", err)
			}
			if decoded.Error.Code != tc.wantCode {
				t.Fatalf("expected code %q, got %q (%s)", tc.wantCode, decoded.Error.Code, rec.Body.String())
			}
		})
	}

	// Verify valid boundary values pass validation cleanly.
	minT := 60
	maxT := 604800
	for _, to := range []*int{nil, &minT, &maxT} {
		v, err := validateJobSubmission(SubmitJobRequest{
			Name:       "valid-rl-run",
			Command:    "python train.py",
			TimeoutSec: to,
			ExtraEnv: map[string]string{
				"WANDB_MODE":           "offline",
				"PYTHONPATH":           ".",
				"CUDA_VISIBLE_DEVICES": "0",
			},
			WorkingSubdir: "src/rl",
			OutputSubdir:  "outputs/run1",
		})
		if err != nil {
			t.Fatalf("expected valid submission to pass (timeout=%v), got %v", to, err)
		}
		if to == nil && v.TimeoutSec != DefaultJobTimeoutSec {
			t.Fatalf("expected default timeout %d, got %d", DefaultJobTimeoutSec, v.TimeoutSec)
		}
	}
}

func TestTruncateLogTailRespects64KiBAndUTF8(t *testing.T) {
	short := "hello world"
	if got := truncateLogTail(short, maxLogTailBytes); got != short {
		t.Fatalf("expected short log unchanged, got %q", got)
	}

	// Build > 64 KiB string containing multi-byte UTF-8 characters.
	repeated := strings.Repeat("训练日志line\n", 10000)
	got := truncateLogTail(repeated, maxLogTailBytes)
	if len(got) > maxLogTailBytes {
		t.Fatalf("expected truncated log <= %d bytes, got %d", maxLogTailBytes, len(got))
	}
	if !strings.HasSuffix(repeated, got) {
		t.Fatal("expected truncated log to be an exact suffix of the input")
	}
	if got[0]&0xC0 == 0x80 {
		t.Fatalf("expected valid UTF-8 start byte, got continuation byte 0x%x", got[0])
	}
}

type captureLogSink struct {
	mu     sync.Mutex
	chunks []LogChunk
}

func (s *captureLogSink) Publish(_ uuid.UUID, chunk LogChunk) {
	s.mu.Lock()
	s.chunks = append(s.chunks, chunk)
	s.mu.Unlock()
}

func TestHandleAgentMessageLogSinkOwnership(t *testing.T) {
	h := NewHandler(nil, node.NewHub(), nil, Options{})
	sink := &captureLogSink{}
	h.WithLogSink(sink)

	nodeA := uuid.New()
	nodeB := uuid.New()
	wsID := uuid.New()
	jobID := uuid.New()
	h.trackActiveJob(jobID, nodeA, wsID, nil)

	payload, _ := json.Marshal(map[string]any{
		"job_id": jobID.String(),
		"stream": "stdout",
		"data":   "epoch 1 loss=0.42\n",
		"offset": 18,
	})

	// Spoofed nodeB must be dropped silently.
	h.HandleAgentMessage(context.Background(), nodeB, wsID, "compute.job_log", payload)
	if len(sink.chunks) != 0 {
		t.Fatalf("expected spoofed log chunk dropped, got %d", len(sink.chunks))
	}

	// Owning nodeA delivers to LogSink.
	h.HandleAgentMessage(context.Background(), nodeA, wsID, "compute.job_log", payload)
	if len(sink.chunks) != 1 || sink.chunks[0].Data != "epoch 1 loss=0.42\n" || sink.chunks[0].Stream != "stdout" {
		t.Fatalf("expected 1 delivered log chunk, got %+v", sink.chunks)
	}
}

func TestSanitizeArtifactsSummaryOverflowAndNegative(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"normal", `{"file_count":3,"total_bytes":1024}`, `{"file_count":3,"total_bytes":1024}`},
		{"zero", `{"total_bytes":0}`, `{"total_bytes":0}`},
		{"negative", `{"total_bytes":-42}`, `{"total_bytes":0}`},
		{"negative_huge", `{"total_bytes":-99999999999999999999999}`, `{"total_bytes":0}`},
		{"19_digit_int64", `{"total_bytes":5000000000000000000}`, `{"total_bytes":999999999999999999}`},
		{"overflow_bigint", `{"total_bytes":99999999999999999999999}`, `{"total_bytes":999999999999999999}`},
		{"scientific_huge", `{"total_bytes":1e30}`, `{"total_bytes":999999999999999999}`},
		{"scientific_neg", `{"total_bytes":-1e30}`, `{"total_bytes":0}`},
		{"float_value", `{"total_bytes":12.5}`, `{"total_bytes":0}`},
		{"string_value", `{"total_bytes":"99999999999999999999"}`, `{"total_bytes":0}`},
		{"array_input", `[1,2,3]`, `{}`},
		{"invalid_json", `{bad`, `{}`},
		{"trailing_garbage", `{"total_bytes":1} {}`, `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(sanitizeArtifactsSummary(json.RawMessage(tc.input)))
			if got != tc.want {
				t.Fatalf("sanitizeArtifactsSummary(%s) = %s, want %s", tc.input, got, tc.want)
			}
		})
	}
}

func TestJobWriteReadbackSQLRoutesToWritePool(t *testing.T) {
	for name, sql := range map[string]string{
		"insertJobSQL":         insertJobSQL,
		"cancelQueuedJobSQL":   cancelQueuedJobSQL,
		"cancelActiveJobSQL":   cancelActiveJobSQL,
		"updateJobPrioritySQL": updateJobPrioritySQL,
		"insertBundleSQL":      insertBundleSQL,
		"validateBundleSQL":    validateBundleSQL,
		"queryJobForWriteSQL":  queryJobForWriteSQL,
	} {
		if db.IsReadOnlySQL(sql) {
			t.Fatalf("expected %s to route to write pool (IsReadOnlySQL=false), got true", name)
		}
	}
	if !db.IsReadOnlySQL(queryJobReadSQL) {
		t.Fatal("expected queryJobReadSQL to remain read-only for GET read-only failover mode")
	}
	if !strings.Contains(workspaceArtifactBytesSQL, "^[0-9]{1,18}$") || !strings.Contains(workspaceArtifactBytesSQL, "length(artifacts_summary->>'total_bytes') <= 18") {
		t.Fatalf("workspaceArtifactBytesSQL missing 18-digit bigint overflow guard: %s", workspaceArtifactBytesSQL)
	}
}
