package node

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestPrinterSecretEncryptDecryptAndMask(t *testing.T) {
	secret := "super-secret-signing-key"
	plain := "87654321"

	enc, err := encryptPrinterSecret(secret, plain)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	if !strings.HasPrefix(enc, encPrefixV1) {
		t.Fatalf("expected v1: prefix, got %q", enc)
	}
	if strings.Contains(enc, plain) {
		t.Fatal("ciphertext must not contain plaintext")
	}

	got, err := decryptPrinterSecret(secret, enc)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if got != plain {
		t.Fatalf("got %q, want %q", got, plain)
	}

	// Wrong key must fail authentication tag check
	if _, err := decryptPrinterSecret("other-key", enc); err == nil {
		t.Fatal("expected decryption failure with wrong key")
	}

	// Tampered ciphertext must fail
	tampered := enc[:len(enc)-2] + "AA"
	if _, err := decryptPrinterSecret(secret, tampered); err == nil {
		t.Fatal("expected decryption failure on tampered ciphertext")
	}

	// Empty roundtrip
	if empty, err := encryptPrinterSecret(secret, ""); err != nil || empty != "" {
		t.Fatalf("expected empty encrypt, got %q %v", empty, err)
	}
	if empty, err := decryptPrinterSecret(secret, ""); err != nil || empty != "" {
		t.Fatalf("expected empty decrypt, got %q %v", empty, err)
	}

	// Masking
	if m := maskAccessCode("87654321"); m != "****4321" {
		t.Fatalf("maskAccessCode(87654321) = %q, want ****4321", m)
	}
	if m := maskAccessCode("12"); m != "****" {
		t.Fatalf("maskAccessCode(12) = %q, want ****", m)
	}
	if m := maskAccessCode(""); m != "" {
		t.Fatalf("maskAccessCode('') = %q, want ''", m)
	}
}

func TestPrinterValidationHelpers(t *testing.T) {
	if b, err := normalizePrinterBrand("flash_forge"); err != nil || b != "flashforge" {
		t.Fatalf("expected flashforge, got %q %v", b, err)
	}
	if b, err := normalizePrinterBrand("BambuLab"); err != nil || b != "bambulab" {
		t.Fatalf("expected bambulab, got %q %v", b, err)
	}
	if _, err := normalizePrinterBrand("unknown"); err == nil {
		t.Fatal("expected invalid brand error")
	}

	if ip, err := validatePrinterIP("192.168.1.50"); err != nil || ip != "192.168.1.50" {
		t.Fatalf("unexpected ip result: %q %v", ip, err)
	}
	if _, err := validatePrinterIP("not-an-ip"); err == nil {
		t.Fatal("expected invalid ip error")
	}
	if err := validatePrinterPort(8883); err != nil {
		t.Fatalf("unexpected port error: %v", err)
	}
	if err := validatePrinterPort(70000); err == nil {
		t.Fatal("expected out-of-range port error")
	}

	if _, err := validatePrinterFilename("../etc/passwd"); err == nil {
		t.Fatal("expected traversal filename rejection")
	}
	for _, bad := range []string{"a.gx\r\nDELE /b", "a.gx\n~M104 S300", "a\x00b", "a\rb", "a\\b", "a\x7fb", "  "} {
		if _, err := validatePrinterFilename(bad); err == nil {
			t.Fatalf("expected filename %q to be rejected", bad)
		}
	}
	if got, err := validatePrinterFilename(" /cache/a.3mf "); err != nil || got != "/cache/a.3mf" {
		t.Fatalf("expected absolute printer path to stay valid, got %q %v", got, err)
	}
	if _, err := validatePrinterBaseName("/etc/passwd"); err == nil {
		t.Fatal("expected leading slash rejection for timelapse base name")
	}
	if _, err := validatePrinterBaseName("sub/video.mp4"); err == nil {
		t.Fatal("expected path separator rejection for timelapse base name")
	}
	if got, err := validatePrinterBaseName("video_01.mp4"); err != nil || got != "video_01.mp4" {
		t.Fatalf("expected plain timelapse name valid, got %q %v", got, err)
	}
	if err := validatePrinterCommandParams("set_nozzle_temp", map[string]any{"temp_c": 450.0}); err == nil {
		t.Fatal("expected nozzle temp upper bound rejection")
	}
	if err := validatePrinterCommandParams("set_bed_temp", map[string]any{"temp_c": 60.0}); err != nil {
		t.Fatalf("expected valid bed temp, got: %v", err)
	}
	if err := validatePrinterCommandParams("set_fan_speed", map[string]any{"percent": 150.0}); err == nil {
		t.Fatal("expected fan percent bound rejection")
	}
	if err := validatePrinterCommandParams("jog", map[string]any{"distance_mm": 999.0}); err == nil {
		t.Fatal("expected jog bound rejection")
	}

	// Cloud proxy base_url allowlist
	if got, err := validateCloudBaseURL("bambulab", "https://api.bambulab.com/"); err != nil || got != "https://api.bambulab.com" {
		t.Fatalf("expected canonical bambu global URL, got %q %v", got, err)
	}
	if got, err := validateCloudBaseURL("bambulab", "https://api.bambulab.cn"); err != nil || got != "https://api.bambulab.cn" {
		t.Fatalf("expected canonical bambu CN URL, got %q %v", got, err)
	}
	if got, err := validateCloudBaseURL("flashforge", "https://api.fdmcloud.flashforge.com/"); err != nil || got != "https://api.fdmcloud.flashforge.com" {
		t.Fatalf("expected canonical flashforge URL, got %q %v", got, err)
	}
	for _, bad := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://127.0.0.1:8080",
		"https://evil.example.com",
		"http://api.bambulab.com",
		"https://api.bambulab.com/v1",
		"https://api.bambulab.com@evil.example.com",
		"https://api.fdmcloud.flashforge.com",
	} {
		if _, err := validateCloudBaseURL("bambulab", bad); err == nil {
			t.Fatalf("expected bambulab cloud base_url %q to be rejected", bad)
		}
	}
	if _, err := validateCloudBaseURL("flashforge", "https://api.bambulab.com"); err == nil {
		t.Fatal("expected cross-brand cloud base_url to be rejected")
	}

	// Camera stream URL validation
	if _, err := validateCameraStreamURL("http://192.168.1.50:8080/?action=stream", "192.168.1.50"); err != nil {
		t.Fatalf("expected valid LAN camera URL, got %v", err)
	}
	if _, err := validateCameraStreamURL("rtsp://192.168.1.50:554/stream", "192.168.1.50"); err != nil {
		t.Fatalf("expected valid LAN rtsp URL, got %v", err)
	}
	for _, tc := range []struct {
		url, printerIP string
	}{
		{"http://127.0.0.1:8080/?action=stream", "127.0.0.1"},
		{"http://169.254.169.254/latest/meta-data", "169.254.169.254"},
		{"http://100.100.100.200/latest/meta-data", "100.100.100.200"},
		{"http://[::1]:8080/stream", "::1"},
		{"http://[64:ff9b::169.254.169.254]/stream", "64:ff9b::169.254.169.254"},
		{"http://[fe80::1]/stream", "fe80::1"},
		{"http://192.168.1.51:8080/?action=stream", "192.168.1.50"},
		{"http://camera.local:8080/?action=stream", "192.168.1.50"},
		{"file:///etc/passwd", "192.168.1.50"},
		{"http://user:pass@192.168.1.50:8080/?action=stream", "192.168.1.50"},
		{"http://192.168.1.50:8080/\r\nX-Test: 1", "192.168.1.50"},
	} {
		if _, err := validateCameraStreamURL(tc.url, tc.printerIP); err == nil {
			t.Fatalf("expected camera URL %q (printer=%q) to be rejected", tc.url, tc.printerIP)
		}
	}
}

type mockCameraBridge struct {
	mu     sync.Mutex
	frames []string
	exited bool
	reason string
}

func (m *mockCameraBridge) OnFrame(jpegB64 string, _ uint64) {
	m.mu.Lock()
	m.frames = append(m.frames, jpegB64)
	m.mu.Unlock()
}

func (m *mockCameraBridge) OnExit(reason string) {
	m.mu.Lock()
	m.exited = true
	m.reason = reason
	m.mu.Unlock()
}

func TestHubCameraBridgeAndTickets(t *testing.T) {
	hub := NewHub()
	u := uuid.New()
	ws1 := uuid.New()
	ws2 := uuid.New()
	p1 := uuid.New()
	n1 := uuid.New()
	n2 := uuid.New()

	ticket := hub.CreateCameraTicket(u, ws1, p1, 30*time.Second)
	if !strings.HasPrefix(ticket, "ifct_") {
		t.Fatalf("expected ifct_ prefix, got %q", ticket)
	}
	// Wrong workspace must fail and consume
	if _, ok := hub.ConsumeCameraTicket(ticket, ws2, p1); ok {
		t.Fatal("camera ticket must reject mismatched workspace")
	}
	if _, ok := hub.ConsumeCameraTicket(ticket, ws1, p1); ok {
		t.Fatal("consumed camera ticket must not be reusable")
	}

	ticket2 := hub.CreateCameraTicket(u, ws1, p1, 30*time.Second)
	got, ok := hub.ConsumeCameraTicket(ticket2, ws1, p1)
	if !ok || got.UserID != u {
		t.Fatalf("expected valid camera ticket for user %v", u)
	}

	mb := &mockCameraBridge{}
	hub.RegisterCamera("cam-1", n1, mb)
	// Wrong node must not deliver
	hub.DispatchCameraFrame(n2, CameraFramePayload{SessionID: "cam-1", JPEGB64: "BAD"})
	hub.DispatchCameraFrame(n1, CameraFramePayload{SessionID: "cam-1", JPEGB64: "GOOD", TimestampMS: 123})
	hub.DispatchCameraExit(n1, CameraExitPayload{SessionID: "cam-1", Reason: "eof"})

	mb.mu.Lock()
	defer mb.mu.Unlock()
	if len(mb.frames) != 1 || mb.frames[0] != "GOOD" {
		t.Fatalf("unexpected frames: %+v", mb.frames)
	}
	if !mb.exited || mb.reason != "eof" {
		t.Fatalf("expected exit with eof, got exited=%v reason=%q", mb.exited, mb.reason)
	}
}

func TestExtractPrinterStateAndPollThrottle(t *testing.T) {
	if got := extractPrinterState([]byte(`{"state":"cancelled"}`)); got != "cancelled" {
		t.Fatalf("got %q, want cancelled", got)
	}
	if got := extractPrinterState([]byte(`{"state":"printing"}`)); got != "printing" {
		t.Fatalf("got %q, want printing", got)
	}
	if got := extractPrinterState([]byte(`{"state":{"unknown":"foo"}}`)); got != "unknown" {
		t.Fatalf("got %q, want unknown", got)
	}
	if got := extractPrinterState([]byte(`{}`)); got != "unknown" {
		t.Fatalf("got %q, want unknown", got)
	}

	h := NewHandler(nil, nil, nil, Options{})
	pid := uuid.New()
	now := time.Now().UTC()
	if !h.claimPrinterPollSlot(pid, now) {
		t.Fatal("first claim should succeed")
	}
	if h.claimPrinterPollSlot(pid, now.Add(500*time.Millisecond)) {
		t.Fatal("second claim within throttle window must be skipped")
	}
	if !h.claimPrinterPollSlot(pid, now.Add(printerPollThrottle)) {
		t.Fatal("claim after throttle window should succeed")
	}
}

func TestComputePrinterOnline(t *testing.T) {
	now := time.Now().UTC()
	fresh := now.Add(-10 * time.Second)
	stale := now.Add(-(printerOnlineStaleAfter + time.Second))

	cases := []struct {
		name string
		dto  NodePrinterDTO
		want bool
	}{
		{
			name: "node disconnected",
			dto:  NodePrinterDTO{NodeConnected: false, IP: "192.168.1.50", LastState: "idle", LastSeenAt: &fresh},
			want: false,
		},
		{
			name: "empty ip",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "  ", LastState: "idle", LastSeenAt: &fresh},
			want: false,
		},
		{
			name: "offline state",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "offline", LastSeenAt: &fresh},
			want: false,
		},
		{
			name: "offline state case-insensitive",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "OFFLINE", LastSeenAt: &fresh},
			want: false,
		},
		{
			name: "empty state",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "", LastSeenAt: &fresh},
			want: false,
		},
		{
			name: "nil last seen",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "idle", LastSeenAt: nil},
			want: false,
		},
		{
			name: "stale last seen",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "printing", LastSeenAt: &stale},
			want: false,
		},
		{
			name: "fresh idle",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "idle", LastSeenAt: &fresh},
			want: true,
		},
		{
			name: "fresh printing",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "printing", LastSeenAt: &fresh},
			want: true,
		},
		{
			name: "fresh unknown",
			dto:  NodePrinterDTO{NodeConnected: true, IP: "192.168.1.50", LastState: "unknown", LastSeenAt: &fresh},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computePrinterOnline(tc.dto, now); got != tc.want {
				t.Fatalf("computePrinterOnline() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParsePrinterUploadExtras(t *testing.T) {
	got, err := parsePrinterUploadExtras(
		`{"bed_leveling":false,"start_immediately":true}`,
		`[{"toolId":0,"slotId":1}]`,
		`[{"ams_id":0,"slot_id":2}]`,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := got["options"].(map[string]any); !ok {
		t.Fatalf("expected options map, got %T", got["options"])
	}
	if mm, ok := got["material_mappings"].([]any); !ok || len(mm) != 1 {
		t.Fatalf("expected material_mappings slice len 1, got %#v", got["material_mappings"])
	}
	if am2, ok := got["ams_mapping2"].([]any); !ok || len(am2) != 1 {
		t.Fatalf("expected ams_mapping2 slice len 1, got %#v", got["ams_mapping2"])
	}

	empty, err := parsePrinterUploadExtras(" ", "", "")
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty map without error, got %#v %v", empty, err)
	}

	for _, tc := range []struct {
		name            string
		opt, mm, am2    string
	}{
		{"invalid options json", `{bad`, "", ""},
		{"options array instead of object", `[1,2]`, "", ""},
		{"options null", `null`, "", ""},
		{"invalid material_mappings json", "", `[bad`, ""},
		{"material_mappings object", "", `{}`, ""},
		{"material_mappings null", "", `null`, ""},
		{"invalid ams_mapping2 json", "", "", `not-json`},
		{"ams_mapping2 null", "", "", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parsePrinterUploadExtras(tc.opt, tc.mm, tc.am2); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

func TestNodeAllowsPrinterControlAndEnsureGatewayNode(t *testing.T) {
	origGetNode := getNodeDTOForViewerFn
	defer func() { getNodeDTOForViewerFn = origGetNode }()

	wsID := uuid.New()
	nodeID := uuid.New()
	h := NewHandler(nil, nil, nil, Options{})

	var mockDTO NodeDTO
	var mockErr error
	var lastIncludeDisabled bool
	getNodeDTOForViewerFn = func(_ *Handler, _ context.Context, gotWS, gotNode uuid.UUID, includeDisabled bool) (NodeDTO, error) {
		lastIncludeDisabled = includeDisabled
		if gotWS != wsID || gotNode != nodeID {
			return NodeDTO{}, httpx.NotFound("node not found")
		}
		return mockDTO, mockErr
	}

	// Gateway node is always allowed.
	mockDTO, mockErr = NodeDTO{ID: nodeID, WorkspaceID: wsID, NodeKind: NodeKindGateway, Status: StatusOnline}, nil
	if _, err := h.ensureGatewayNodeInWorkspace(context.Background(), wsID, nodeID); err != nil {
		t.Fatalf("gateway node should be allowed, got: %v", err)
	}
	if lastIncludeDisabled {
		t.Fatal("ensureGatewayNodeInWorkspace must pass includeDisabled=false")
	}

	// Compute node without allow_printer_control (nil config, nil field, explicit false) must be rejected with 403.
	for _, tc := range []struct {
		name string
		cfg  *ComputeConfig
	}{
		{"nil compute_config", nil},
		{"unset allow_printer_control", &ComputeConfig{}},
		{"explicit false", &ComputeConfig{AllowPrinterControl: boolPtr(false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockDTO, mockErr = NodeDTO{ID: nodeID, WorkspaceID: wsID, NodeKind: NodeKindCompute, Status: StatusOnline, ComputeConfig: tc.cfg}, nil
			_, err := h.ensureGatewayNodeInWorkspace(context.Background(), wsID, nodeID)
			if err == nil {
				t.Fatalf("expected rejection for %s", tc.name)
			}
			appErr, ok := err.(*httpx.APIError)
			if !ok || appErr.Status != http.StatusForbidden || appErr.Code != "PRINTER_CONTROL_DISABLED" {
				t.Fatalf("expected 403 PRINTER_CONTROL_DISABLED, got %#v", err)
			}
		})
	}

	// Compute node with allow_printer_control=true is allowed (subject to status & online check).
	mockDTO, mockErr = NodeDTO{
		ID:            nodeID,
		WorkspaceID:   wsID,
		NodeKind:      NodeKindCompute,
		Status:        StatusOnline,
		ComputeConfig: &ComputeConfig{AllowPrinterControl: boolPtr(true)},
	}, nil
	if _, err := h.ensureGatewayNodeInWorkspace(context.Background(), wsID, nodeID); err != nil {
		t.Fatalf("compute node with allow_printer_control=true should be allowed, got: %v", err)
	}
	// Offline check still enforced.
	if _, err := h.ensureNodeInWorkspace(context.Background(), wsID, nodeID); err == nil {
		t.Fatal("expected offline conflict when hub has no connection")
	} else if appErr, ok := err.(*httpx.APIError); !ok || appErr.Status != http.StatusConflict || appErr.Code != "NODE_OFFLINE" {
		t.Fatalf("expected 409 NODE_OFFLINE, got %#v", err)
	}
	// Revoked check still enforced.
	mockDTO.Status = StatusRevoked
	if _, err := h.ensureNodeInWorkspace(context.Background(), wsID, nodeID); err == nil {
		t.Fatal("expected forbidden error for revoked node")
	} else if appErr, ok := err.(*httpx.APIError); !ok || appErr.Status != http.StatusForbidden || appErr.Code != "NODE_REVOKED" {
		t.Fatalf("expected 403 NODE_REVOKED, got %#v", err)
	}
	// Online compute node with allow_printer_control=true succeeds end-to-end.
	mockDTO.Status = StatusOnline
	ac := &AgentConn{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		NodeKind:    NodeKindCompute,
		done:        make(chan struct{}),
		pending:     make(map[string]chan RPCResponse),
	}
	h.hub.Register(ac)
	defer h.hub.Unregister(ac)
	if _, err := h.ensureNodeInWorkspace(context.Background(), wsID, nodeID); err != nil {
		t.Fatalf("online compute node with allow_printer_control=true should succeed, got: %v", err)
	}

	// Disabled workspace binding (returned as NotFound when includeDisabled=false) must be rejected.
	mockErr = httpx.NotFound("node not found")
	if _, err := h.ensureGatewayNodeInWorkspace(context.Background(), wsID, nodeID); err == nil {
		t.Fatal("expected rejection when workspace binding is disabled")
	}
}

func TestApplyUpdatePrinterTCPPort(t *testing.T) {
	// nil tcp_port makes no change.
	if got, changed, err := applyUpdatePrinterTCPPort(nil, map[string]any{"tcp_port": 8899}, nil); err != nil || changed || got != nil {
		t.Fatalf("expected no change for nil tcp_port, got %#v changed=%v err=%v", got, changed, err)
	}

	// Updating tcp_port without req.Extra preserves existing keys and doesn't mutate input map.
	existing := map[string]any{"camera_stream_url": "http://192.168.1.50:8080/stream", "tcp_port": 8899}
	merged, changed, err := applyUpdatePrinterTCPPort(nil, existing, intPtr(9900))
	if err != nil || !changed {
		t.Fatalf("unexpected error/changed: %v %v", err, changed)
	}
	if merged["tcp_port"] != 9900 || merged["camera_stream_url"] != "http://192.168.1.50:8080/stream" {
		t.Fatalf("unexpected merged extra: %#v", merged)
	}
	if existing["tcp_port"] != 8899 {
		t.Fatalf("must not mutate existing extra map: %#v", existing)
	}

	// Updating tcp_port alongside explicit req.Extra applies tcp_port on top of req.Extra.
	reqExtra := map[string]any{"custom": "val"}
	merged, changed, err = applyUpdatePrinterTCPPort(reqExtra, existing, intPtr(8898))
	if err != nil || !changed || merged["tcp_port"] != 8898 || merged["custom"] != "val" {
		t.Fatalf("unexpected merged extra with reqExtra: %#v %v %v", merged, changed, err)
	}

	// tcp_port=0 clears the override.
	merged, changed, err = applyUpdatePrinterTCPPort(nil, existing, intPtr(0))
	if err != nil || !changed {
		t.Fatalf("unexpected error/changed for tcp_port=0: %v %v", err, changed)
	}
	if _, exists := merged["tcp_port"]; exists {
		t.Fatalf("expected tcp_port deleted when set to 0, got %#v", merged)
	}
	if merged["camera_stream_url"] == "" {
		t.Fatalf("expected camera_stream_url preserved when clearing tcp_port, got %#v", merged)
	}

	// Out-of-range ports rejected.
	for _, bad := range []int{-1, 65536, 70000} {
		if _, _, err := applyUpdatePrinterTCPPort(nil, existing, intPtr(bad)); err == nil {
			t.Fatalf("expected error for tcp_port=%d", bad)
		}
	}
}

func TestComputeConfigAllowPrinterControlJSON(t *testing.T) {
	// Explicit false must serialize (not be dropped by omitempty) and round-trip as non-nil false.
	cfgFalse := ComputeConfig{AllowPrinterControl: boolPtr(false)}
	raw, err := json.Marshal(cfgFalse)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if !strings.Contains(string(raw), `"allow_printer_control":false`) {
		t.Fatalf("expected explicit false in JSON, got %s", string(raw))
	}
	var decodedFalse ComputeConfig
	if err := json.Unmarshal(raw, &decodedFalse); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decodedFalse.AllowPrinterControl == nil || *decodedFalse.AllowPrinterControl {
		t.Fatalf("expected non-nil false after round-trip, got %#v", decodedFalse.AllowPrinterControl)
	}

	// Explicit true round-trips cleanly.
	cfgTrue := ComputeConfig{AllowPrinterControl: boolPtr(true)}
	rawTrue, err := json.Marshal(cfgTrue)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decodedTrue ComputeConfig
	if err := json.Unmarshal(rawTrue, &decodedTrue); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decodedTrue.AllowPrinterControl == nil || !*decodedTrue.AllowPrinterControl {
		t.Fatalf("expected true after round-trip, got %#v", decodedTrue.AllowPrinterControl)
	}

	// Omitted field unmarshals to nil (treated as false by nodeAllowsPrinterControl).
	var decodedOmitted ComputeConfig
	if err := json.Unmarshal([]byte(`{}`), &decodedOmitted); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decodedOmitted.AllowPrinterControl != nil {
		t.Fatalf("expected nil when omitted, got %#v", decodedOmitted.AllowPrinterControl)
	}
	if nodeAllowsPrinterControl(NodeDTO{NodeKind: NodeKindCompute, ComputeConfig: &decodedOmitted}) {
		t.Fatal("omitted allow_printer_control must default to false")
	}
}
