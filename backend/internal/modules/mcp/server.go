package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/buildinfo"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

const (
	defaultProtocolVersion = "2025-03-26"
	compatProtocolVersion  = "2024-11-05"
	maxMCPRequestBytes     = 16 << 20 // 16 MiB (accommodates 5 MiB inline_files or 10 MiB base64 .zip)

	errCodeParseError     = -32700
	errCodeInvalidRequest = -32600
	errCodeMethodNotFound = -32601
	errCodeInvalidParams  = -32602
	errCodeInternal       = -32603
	errCodeUnauthorized   = -32001
	errCodeForbidden      = -32003
	errCodeNotFound       = -32004
	errCodeUnavailable    = -32005
)

type computeService interface {
	CheckUserActive(ctx context.Context, userID uuid.UUID) (bool, error)
	AuthorizeWorkspaceMember(ctx context.Context, wsID, userID uuid.UUID) (string, error)
	AuthorizeComputeAccess(ctx context.Context, wsID, nodeID, userID uuid.UUID, requireAdmin bool) (compute.ComputeAccess, error)
	ListComputeNodesForMCP(ctx context.Context, wsID, userID uuid.UUID) ([]compute.ComputeNodeDTO, error)
	GetNodeQueueEntries(ctx context.Context, wsID, nodeID, userID uuid.UUID, isAdmin bool) ([]any, error)
	ValidateJobSubmission(req compute.SubmitJobRequest) error
	IsNodeOnline(nodeID uuid.UUID) bool
	IsS3WriteEnabled() bool
	StreamBundleFromReader(ctx context.Context, wsID, nodeID, userID uuid.UUID, filename string, sizeHint int64, r io.Reader) (compute.BundleDTO, error)
	SignBundleUploadURL(wsID, nodeID, userID uuid.UUID, filename string, sizeHint int64) (string, string, time.Time, error)
	InitS3SingleBundle(ctx context.Context, wsID, userID uuid.UUID, req compute.InitS3BundleRequest, sourceIP string) (compute.InitS3BundleResponse, error)
	CompleteS3BundleByID(ctx context.Context, wsID, bundleID, userID uuid.UUID, sourceIP string) (compute.BundleDTO, error)
	CreateJob(ctx context.Context, wsID, nodeID, userID uuid.UUID, source string, req compute.SubmitJobRequest) (compute.JobDTO, error)
	LoadJob(ctx context.Context, wsID, jobID uuid.UUID) (compute.JobDTO, error)
	GetJobLogsData(ctx context.Context, wsID, jobID, userID uuid.UUID, tailLines, maxBytes int) (compute.JobLogsDTO, error)
	CancelJobForActor(ctx context.Context, wsID, jobID, userID uuid.UUID, requireAllowMCP bool) (compute.JobDTO, string, error)
	ListArtifactsData(ctx context.Context, wsID, jobID, userID uuid.UUID, rawPath string) (compute.ArtifactListDTO, error)
	ReadArtifactText(ctx context.Context, wsID, jobID, userID uuid.UUID, relPath string, maxBytes int64) (string, error)
	SignArtifactDownloadURL(wsID, jobID, userID uuid.UUID, relPath string) (string, time.Time, error)
	RecordAudit(ctx context.Context, wsID uuid.UUID, nodeID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string)
}

var _ computeService = (*compute.Handler)(nil)

// Handler serves the unified Streamable HTTP MCP endpoint at POST /api/v1/mcp.
type Handler struct {
	db            *db.Manager
	computeH      *compute.Handler
	svc           computeService
	broker        *realtime.Broker
	signingSecret string
	publicURL     string
}

// NewHandler constructs a Streamable HTTP MCP handler backed by computeH.
func NewHandler(dbMgr *db.Manager, computeH *compute.Handler, signingSecret, publicURL string) *Handler {
	h := &Handler{
		db:            dbMgr,
		computeH:      computeH,
		signingSecret: signingSecret,
		publicURL:     strings.TrimRight(strings.TrimSpace(publicURL), "/"),
	}
	if computeH != nil {
		h.svc = computeH
	}
	return h
}

// WithBroker attaches an optional realtime SSE broker for collab tool mutations.
func (h *Handler) WithBroker(broker *realtime.Broker) *Handler {
	h.broker = broker
	return h
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type toolsCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

type toolTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content []toolTextContent `json:"content"`
	IsError bool              `json:"isError"`
}

type invalidParamsError struct {
	msg string
}

func (e invalidParamsError) Error() string {
	return e.msg
}

func newInvalidParams(msg string) error {
	return invalidParamsError{msg: msg}
}

func isNullOrEmptyJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func writeJSONRPC(w http.ResponseWriter, status int, resp jsonRPCResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if len(bytes.TrimSpace(resp.ID)) == 0 {
		resp.ID = json.RawMessage("null")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func mapToolError(err error) *jsonRPCError {
	var inv invalidParamsError
	if errors.As(err, &inv) {
		return &jsonRPCError{
			Code:    errCodeInvalidParams,
			Message: inv.msg,
		}
	}
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) {
		code := errCodeInternal
		switch apiErr.Status {
		case http.StatusBadRequest:
			code = errCodeInvalidParams
		case http.StatusUnauthorized:
			code = errCodeUnauthorized
		case http.StatusForbidden:
			code = errCodeForbidden
		case http.StatusNotFound:
			code = errCodeNotFound
		case http.StatusConflict,
			http.StatusGone,
			http.StatusRequestEntityTooLarge,
			http.StatusUnsupportedMediaType,
			http.StatusTooManyRequests,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			code = errCodeUnavailable
		}
		return &jsonRPCError{
			Code:    code,
			Message: apiErr.Message,
			Data: map[string]any{
				"code":   apiErr.Code,
				"status": apiErr.Status,
			},
		}
	}
	slog.Warn("mcp tool call failed", "err", err)
	return &jsonRPCError{
		Code:    errCodeInternal,
		Message: "internal server error",
	}
}

func decodeSingleObject(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("empty body")
	}
	if trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

// ServeHTTP handles POST /api/v1/mcp JSON-RPC 2.0 requests using Streamable HTTP semantics.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpx.WriteError(w, httpx.NewError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST is required for /api/v1/mcp"))
		return
	}

	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, httpx.Unauthorized("authentication required"))
		return
	}
	if !auth.HasScope(p, auth.ScopeRead) && !auth.HasScope(p, auth.ScopeCompute) {
		httpx.WriteError(w, httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have a scope that grants MCP access"))
		return
	}

	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPRequestBytes+1))
	if err != nil {
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: errCodeParseError, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxMCPRequestBytes {
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: errCodeInvalidRequest, Message: "request body exceeds maximum allowed size"},
		})
		return
	}

	var req jsonRPCRequest
	if err := decodeSingleObject(body, &req); err != nil {
		code := errCodeParseError
		msg := "invalid JSON"
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			code = errCodeInvalidRequest
			msg = "batch requests are not supported"
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: code, Message: msg},
		})
		return
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: errCodeInvalidRequest, Message: "invalid JSON-RPC 2.0 request"},
		})
		return
	}

	isNotification := isNullOrEmptyJSON(req.ID)
	switch req.Method {
	case "initialize":
		proto := defaultProtocolVersion
		if !isNullOrEmptyJSON(req.Params) {
			var ip initializeParams
			if err := json.Unmarshal(req.Params, &ip); err != nil {
				writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &jsonRPCError{Code: errCodeInvalidParams, Message: "invalid initialize params"},
				})
				return
			}
			if ip.ProtocolVersion == compatProtocolVersion {
				proto = compatProtocolVersion
			}
		}
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    "infoflow-compute-mcp",
					"version": buildinfo.Version,
				},
			},
		})

	case "notifications/initialized":
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		})

	case "tools/list":
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(),
			},
		})

	case "tools/call":
		var params toolsCallParams
		if err := decodeStrictJSON(req.Params, &params); err != nil {
			writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: errCodeInvalidParams, Message: "invalid tools/call params"},
			})
			return
		}
		if strings.TrimSpace(params.Name) == "" {
			writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: errCodeInvalidParams, Message: "tool name is required"},
			})
			return
		}

		res, callErr := h.callTool(r.Context(), p, httpx.ClientIP(r), params.Name, params.Arguments)
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if callErr != nil {
			writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   mapToolError(callErr),
			})
			return
		}
		encoded, encErr := json.Marshal(res)
		if encErr != nil {
			writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: errCodeInternal, Message: "failed to encode tool result"},
			})
			return
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: callToolResult{
				Content: []toolTextContent{{Type: "text", Text: string(encoded)}},
				IsError: false,
			},
		})

	default:
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: errCodeMethodNotFound, Message: "method not found"},
		})
	}
}
