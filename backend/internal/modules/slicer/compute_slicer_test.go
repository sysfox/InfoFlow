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
