package slicer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

type fakeComputeHub struct {
	online bool
	fn     func(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (node.RPCResponse, error)
}

func (f *fakeComputeHub) IsOnline(_ uuid.UUID) bool { return f.online }
func (f *fakeComputeHub) SendRequest(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (node.RPCResponse, error) {
	return f.fn(ctx, nodeID, op, payload, timeout)
}

func TestComputeSlicerHelpersAndMeta(t *testing.T) {
	if got := sliceOutputStem("my part.stl"); got != "my part" {
		t.Fatalf("sliceOutputStem = %q, want %q", got, "my part")
	}
	if got := safeSliceFilename(`C:\tmp\evil.stl`); got != "evil.stl" {
		t.Fatalf("safeSliceFilename = %q, want %q", got, "evil.stl")
	}

	h := NewHandler(nil, "secret")
	row := computeSlicerRow{dto: ComputeSlicerNodeDTO{ID: uuid.New(), Status: node.StatusOffline}}
	h.populateComputeSlicerMeta(&row, []byte(`{"allow_slicer":false,"paused":true}`), []byte(`{"slicer":{"available":true,"engine":"orcaslicer","version":"2.3.0"}}`))
	if row.dto.HostAllowSlicer {
		t.Fatal("expected HostAllowSlicer=false")
	}
	if !row.dto.Paused {
		t.Fatal("expected Paused=true")
	}
	if !row.dto.SlicerAvailable || row.dto.SlicerVersion != "2.3.0" {
		t.Fatalf("unexpected slicer info: %+v", row.dto)
	}
}

func TestComputeSlicerStreamingTicketRelay(t *testing.T) {
	wsID := uuid.New()
	nodeID := uuid.New()
	reg := compute.NewTransferRegistry("secret", 16)

	r := chi.NewRouter()
	r.Get("/agent/compute/transfers/{ticket}", reg.ServeAgentTransfer)
	r.Put("/agent/compute/transfers/{ticket}", reg.ServeAgentTransfer)
	srv := httptest.NewServer(r)
	defer srv.Close()

	hub := &fakeComputeHub{
		online: true,
		fn: func(_ context.Context, _ uuid.UUID, op string, payload any, _ time.Duration) (node.RPCResponse, error) {
			if op != "compute.slicer_slice" {
				return node.RPCResponse{OK: false, Error: "bad op"}, nil
			}
			m := payload.(map[string]any)
			inURL := srv.URL + m["input_transfer_url"].(string)
			outURL := srv.URL + m["output_transfer_url"].(string)

			getResp, err := http.Get(inURL)
			if err != nil {
				return node.RPCResponse{OK: false, Error: err.Error()}, nil
			}
			inBytes, _ := io.ReadAll(getResp.Body)
			_ = getResp.Body.Close()
			if !strings.Contains(string(inBytes), "solid cube") {
				return node.RPCResponse{OK: false, Error: "missing input"}, nil
			}

			putReq, _ := http.NewRequest(http.MethodPut, outURL, bytes.NewReader([]byte("PK\x03\x04fake3mf")))
			putReq.Header.Set("X-Node-ID", nodeID.String())
			putResp, err := http.DefaultClient.Do(putReq)
			if err != nil {
				return node.RPCResponse{OK: false, Error: err.Error()}, nil
			}
			_ = putResp.Body.Close()
			if putResp.StatusCode != http.StatusOK {
				return node.RPCResponse{OK: false, Error: "put failed"}, nil
			}
			return node.RPCResponse{OK: true, Payload: json.RawMessage(`{"engine":"orcaslicer"}`)}, nil
		},
	}

	pullT, _, err := reg.CreatePullTicketWithTTL(compute.TransferMeta{
		NodeID: nodeID, WorkspaceID: wsID, Filename: "cube.stl", MaxBytes: 1024,
	}, io.NopCloser(strings.NewReader("solid cube")), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	pushT, _, err := reg.CreatePushTicketWithTTL(compute.TransferMeta{
		NodeID: nodeID, WorkspaceID: wsID, Filename: "cube.gcode.3mf", MaxBytes: 1024,
	}, pw, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan node.RPCResponse, 1)
	go func() {
		resp, _ := hub.SendRequest(context.Background(), nodeID, "compute.slicer_slice", map[string]any{
			"input_transfer_url":  "/agent/compute/transfers/" + pullT,
			"output_transfer_url": "/agent/compute/transfers/" + pushT,
		}, 10*time.Second)
		if !resp.OK {
			_ = pw.Close()
		}
		done <- resp
	}()

	outBytes, err := io.ReadAll(pr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(outBytes, []byte("PK\x03\x04fake3mf")) {
		t.Fatalf("unexpected streamed output: %q", string(outBytes))
	}
	if res := <-done; !res.OK {
		t.Fatalf("rpc failed: %s", res.Error)
	}
}

func TestBuildComputeSliceRPCPayloadAndArrange(t *testing.T) {
	a, err := parseOptionalArrange("")
	if err != nil || a != nil {
		t.Fatalf("expected nil arrange for empty string, got %v, %v", a, err)
	}
	aTrue, err := parseOptionalArrange("true")
	if err != nil || aTrue == nil || !*aTrue {
		t.Fatalf("expected true arrange, got %v, %v", aTrue, err)
	}
	if _, err := parseOptionalArrange("maybe"); err == nil {
		t.Fatal("expected error for invalid arrange value")
	}

	sid := uuid.New()
	p := buildComputeSliceRPCPayload(sid, "part.stl", "FlashForge", "Ad5x", aTrue, map[string]any{"k": "v"}, "pull", "push")
	if p["brand"] != "flashforge" {
		t.Fatalf("brand = %v, want flashforge", p["brand"])
	}
	if p["model"] != "Ad5x" {
		t.Fatalf("model = %v, want Ad5x", p["model"])
	}
	if p["arrange"] != true {
		t.Fatalf("arrange = %v, want true", p["arrange"])
	}

	pNoArrange := buildComputeSliceRPCPayload(sid, "part.stl", "", "", nil, map[string]any{}, "pull", "push")
	if _, exists := pNoArrange["arrange"]; exists {
		t.Fatal("expected arrange omitted when nil")
	}
	if _, exists := pNoArrange["brand"]; exists {
		t.Fatal("expected brand omitted when empty")
	}
	if _, exists := pNoArrange["model"]; exists {
		t.Fatal("expected model omitted when empty")
	}
}

func TestBuildComputeSliceStatsPropagationAndFallback(t *testing.T) {
	row := computeSlicerRow{dto: ComputeSlicerNodeDTO{SlicerEngine: "orca-flashforge", SlicerVersion: "1.7.24"}}

	// Propagates full RPC metadata
	rawRPC := json.RawMessage(`{"engine":"orca-flashforge","version":"1.7.24","layerCount":145,"estimatedSeconds":3610,"filamentWeightG":12.4,"filamentLengthMm":4150.2}`)
	got := buildComputeSliceStats(row, rawRPC, nil, true)
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatal(err)
	}
	if m["engine"] != "orca-flashforge" || m["source"] != "compute" || m["version"] != "1.7.24" {
		t.Fatalf("unexpected meta: %v", m)
	}
	if m["layerCount"] != float64(145) || m["estimatedSeconds"] != float64(3610) || m["filamentWeightG"] != 12.4 {
		t.Fatalf("unexpected stats: %v", m)
	}

	// Extracts plain G-code header stats when RPC payload not yet arrived
	gcode := []byte("; total layer number: 88\n; estimated printing time (normal mode) = 1h 5m 10s\nG28\n")
	gotGcode := buildComputeSliceStats(row, nil, gcode, false)
	var mg map[string]any
	if err := json.Unmarshal([]byte(gotGcode), &mg); err != nil {
		t.Fatal(err)
	}
	if mg["layerCount"] != float64(88) || mg["estimatedSeconds"] != float64(3910) {
		t.Fatalf("unexpected gcode stats: %v", mg)
	}

	// Safe fallback when agent omits stats
	fallbackRow := computeSlicerRow{}
	fallback := buildComputeSliceStats(fallbackRow, nil, nil, true)
	var mf map[string]any
	if err := json.Unmarshal([]byte(fallback), &mf); err != nil {
		t.Fatal(err)
	}
	if mf["engine"] != "orcaslicer" || mf["source"] != "compute" {
		t.Fatalf("unexpected fallback: %v", mf)
	}

	// Push header stats captured before RPC completes are preserved
	hdrStats := json.RawMessage(`{"engine":"orcaslicer","version":"2.3.0","layerCount":55,"estimatedSeconds":1234,"filamentWeightG":8.5,"filamentLengthMm":2800.1}`)
	fromHdr := buildComputeSliceStatsWithHeader(row, nil, hdrStats, nil, true)
	var mh map[string]any
	if err := json.Unmarshal([]byte(fromHdr), &mh); err != nil {
		t.Fatal(err)
	}
	if mh["layerCount"] != float64(55) || mh["estimatedSeconds"] != float64(1234) || mh["filamentWeightG"] != 8.5 {
		t.Fatalf("unexpected header stats: %v", mh)
	}
}

func TestPushTicketCapturesSliceStatsHeader(t *testing.T) {
	reg := compute.NewTransferRegistry("secret", 16)
	r := chi.NewRouter()
	r.Put("/agent/compute/transfers/{ticket}", reg.ServeAgentTransfer)
	srv := httptest.NewServer(r)
	defer srv.Close()

	nodeID := uuid.New()
	pr, pw := io.Pipe()
	var gotStats, gotFile string
	ticket, _, err := reg.CreatePushTicketWithHeaders(compute.TransferMeta{
		NodeID: nodeID, WorkspaceID: uuid.New(), Filename: "cube.gcode.3mf", MaxBytes: 1024,
	}, pw, time.Minute, func(hdr http.Header) {
		gotStats = hdr.Get("X-Slice-Stats")
		gotFile = hdr.Get("X-Slice-Filename")
	})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/agent/compute/transfers/"+ticket, strings.NewReader("PK\x03\x04data"))
		req.Header.Set("X-Node-ID", nodeID.String())
		req.Header.Set("X-Slice-Stats", `{"layerCount":12,"estimatedSeconds":90}`)
		req.Header.Set("X-Slice-Filename", "cube.gcode.3mf")
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			done <- doErr
			return
		}
		_ = resp.Body.Close()
		done <- nil
	}()

	data, err := io.ReadAll(pr)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if string(data) != "PK\x03\x04data" {
		t.Fatalf("unexpected body: %q", string(data))
	}
	if gotStats != `{"layerCount":12,"estimatedSeconds":90}` || gotFile != "cube.gcode.3mf" {
		t.Fatalf("unexpected captured headers: stats=%q file=%q", gotStats, gotFile)
	}
}

func TestTryConsumeSliceRPCNoDeadlockOnEarlyErrorOrEmpty(t *testing.T) {
	// Channel not ready yet
	chPending := make(chan computeSliceRPCResult, 1)
	if payload, done := tryConsumeSliceRPC(chPending); done || payload != nil {
		t.Fatalf("expected (nil, false), got (%q, %v)", payload, done)
	}

	// Early RPC error must mark done=true so caller does not block on a second receive
	chErr := make(chan computeSliceRPCResult, 1)
	chErr <- computeSliceRPCResult{err: io.ErrUnexpectedEOF}
	if payload, done := tryConsumeSliceRPC(chErr); !done || payload != nil {
		t.Fatalf("expected (nil, true) on error, got (%q, %v)", payload, done)
	}

	// Early !OK response must mark done=true
	chNotOK := make(chan computeSliceRPCResult, 1)
	chNotOK <- computeSliceRPCResult{resp: node.RPCResponse{OK: false, Error: "boom"}}
	if payload, done := tryConsumeSliceRPC(chNotOK); !done || payload != nil {
		t.Fatalf("expected (nil, true) on !OK, got (%q, %v)", payload, done)
	}

	// Early OK response with empty payload must mark done=true
	chEmpty := make(chan computeSliceRPCResult, 1)
	chEmpty <- computeSliceRPCResult{resp: node.RPCResponse{OK: true}}
	if payload, done := tryConsumeSliceRPC(chEmpty); !done || payload != nil {
		t.Fatalf("expected (nil, true) on empty OK payload, got (%q, %v)", payload, done)
	}

	// Early OK response with payload returns payload and done=true
	chOK := make(chan computeSliceRPCResult, 1)
	chOK <- computeSliceRPCResult{resp: node.RPCResponse{OK: true, Payload: json.RawMessage(`{"layerCount":42}`)}}
	payload, done := tryConsumeSliceRPC(chOK)
	if !done || string(payload) != `{"layerCount":42}` {
		t.Fatalf("expected payload + done=true, got (%q, %v)", payload, done)
	}
}
