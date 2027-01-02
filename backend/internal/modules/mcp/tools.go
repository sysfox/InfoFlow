package mcp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
)

const (
	maxMCPInlineBytes          = int64(5 << 20)   // 5 MiB total raw content size
	maxMCPInlineFiles          = 1000
	maxMCPZipBytes             = int64(10 << 20)  // 10 MiB raw .zip (fits in 16 MiB JSON-RPC body after base64)
	maxMCPZipEntries           = 10000
	maxMCPZipUncompressedBytes = int64(512 << 20) // 512 MiB central-directory safety cap
	defaultMCPZipFilename      = "mcp-upload.zip"
	maxInlinePathLen           = 1024
	maxMCPLogBytes             = 64 << 10 // 64 KiB
	defaultMCPLogLines         = 200
	maxMCPLogLines             = 2000
	maxMCPArtifactTextBytes    = int64(256 << 10) // 256 KiB
)

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func toolDefinitions() []toolDefinition {
	defs := []toolDefinition{
		{
			Name:        "list_compute_nodes",
			Description: "List compute nodes accessible to the caller in a workspace with GPU metrics, environment presets, and queue depth.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_compute_node_queue",
			Description: "Inspect a compute node queue; cross-workspace jobs are strictly masked.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"node_id":      map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "node_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "upload_compute_bundle",
			Description: "Upload a base64-encoded .zip archive (<= 10 MiB raw) directly to an online compute node and return its reusable bundle_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"node_id":      map[string]any{"type": "string", "format": "uuid"},
					"filename":     map[string]any{"type": "string", "description": "Archive filename ending in .zip (default: mcp-upload.zip)."},
					"zip_base64":   map[string]any{"type": "string", "description": "Standard base64-encoded .zip file contents (<= 10 MiB raw)."},
				},
				"required":             []string{"workspace_id", "node_id", "zip_base64"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "create_compute_bundle_upload_url",
			Description: "Issue a short-lived upload URL for large .zip/.tar.gz/.tgz/.tar bundles without exposing any PAT. Uses single-step node streaming by default when online, or S3 single-PUT presigned URL (<= 64 MiB, requires size_bytes and sha256) when offline or storage_mode='s3'.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"node_id":      map[string]any{"type": "string", "format": "uuid"},
					"filename":     map[string]any{"type": "string", "description": "Archive filename ending in .zip, .tar.gz, .tgz, or .tar (default: bundle.zip)."},
					"size_bytes":   map[string]any{"type": "integer", "minimum": 1, "description": "Archive size in bytes (required for S3 uploads; optional max-size guard for node streaming)."},
					"sha256":       map[string]any{"type": "string", "description": "64-char hex SHA-256 checksum (required for S3 uploads)."},
					"storage_mode": map[string]any{"type": "string", "enum": []string{"auto", "node", "s3"}, "description": "Upload target: 'auto' (default), 'node', or 's3'."},
				},
				"required":             []string{"workspace_id", "node_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "complete_compute_bundle_upload",
			Description: "Finalize an S3 single-PUT bundle upload created by create_compute_bundle_upload_url (mode='s3_single') and mark the bundle ready.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"node_id":      map[string]any{"type": "string", "format": "uuid"},
					"bundle_id":    map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "node_id", "bundle_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "submit_compute_job",
			Description: "Submit a compute job using a cached bundle_id, inline_files (<= 5 MiB packed into an in-memory .zip), or bundle_zip_base64 (<= 10 MiB raw .zip).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id":              map[string]any{"type": "string", "format": "uuid"},
					"node_id":                   map[string]any{"type": "string", "format": "uuid"},
					"name":                      map[string]any{"type": "string"},
					"command":                   map[string]any{"type": "string"},
					"env_preset":                map[string]any{"type": "string"},
					"auto_install_requirements": map[string]any{"type": "boolean"},
					"bundle_id":                 map[string]any{"type": "string", "format": "uuid"},
					"bundle_zip_base64":         map[string]any{"type": "string", "description": "Standard base64-encoded .zip file contents (<= 10 MiB raw). Mutually exclusive with bundle_id and inline_files."},
					"bundle_filename":           map[string]any{"type": "string", "description": "Optional filename ending in .zip when using bundle_zip_base64."},
					"inline_files": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"path":    map[string]any{"type": "string"},
								"content": map[string]any{"type": "string"},
							},
							"required":             []string{"path", "content"},
							"additionalProperties": false,
						},
					},
					"working_subdir":       map[string]any{"type": "string"},
					"output_subdir":        map[string]any{"type": "string", "description": "Relative output directory inside the job root (default: 'outputs'; 'logs' and 'work' are reserved)."},
					"conda_env_mode":       map[string]any{"type": "string", "enum": []string{"existing", "per_task"}},
					"conda_python_version": map[string]any{"type": "string"},
					"conda_packages":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"conda_pip_packages":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"conda_torch_gpu":      map[string]any{"type": "string", "enum": []string{"", "auto", "cu118", "cu121", "cu124", "cu126", "cu128"}},
					"timeout_sec":          map[string]any{"type": "integer", "minimum": 60, "maximum": 604800},
					"extra_env": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
					},
				},
				"required":             []string{"workspace_id", "node_id", "name", "command"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_compute_job",
			Description: "Get compute job status, exit code, timing, GPU peaks, and artifact summary.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "job_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_compute_job_logs",
			Description: "Read live or final compute job log tail (capped at 64 KiB).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
					"tail_lines":   map[string]any{"type": "integer", "minimum": 1, "maximum": maxMCPLogLines},
				},
				"required":             []string{"workspace_id", "job_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "cancel_compute_job",
			Description: "Cancel a compute job owned by the caller (or any job in the workspace for workspace admins).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "job_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_compute_job_artifacts",
			Description: "Browse the outputs directory tree of a compute job.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
					"path":         map[string]any{"type": "string"},
				},
				"required":             []string{"workspace_id", "job_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "read_compute_artifact_text",
			Description: "Read a whitelisted text artifact from a compute job output directory (capped at 256 KiB).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
					"path":         map[string]any{"type": "string"},
					"max_bytes":    map[string]any{"type": "integer", "minimum": 1, "maximum": maxMCPArtifactTextBytes},
				},
				"required":             []string{"workspace_id", "job_id", "path"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_compute_artifact_download_url",
			Description: "Issue a short-lived HMAC-signed download URL for a job artifact or full .zip archive.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"job_id":       map[string]any{"type": "string", "format": "uuid"},
					"path":         map[string]any{"type": "string"},
				},
				"required":             []string{"workspace_id", "job_id"},
				"additionalProperties": false,
			},
		},
	}
	return append(defs, collabToolDefinitions()...)
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	if trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func parseRequiredUUID(field, raw string) (uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return uuid.Nil, newInvalidParams(field + " is required")
	}
	parsed, err := id.Parse(trimmed)
	if err != nil || parsed == uuid.Nil {
		return uuid.Nil, newInvalidParams("invalid " + field)
	}
	return parsed, nil
}

func parseOptionalUUID(field, raw string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := id.Parse(trimmed)
	if err != nil || parsed == uuid.Nil {
		return nil, newInvalidParams("invalid " + field)
	}
	return &parsed, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func validateInlineFilePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", newInvalidParams("inline_files path must not contain NUL bytes")
	}
	if strings.ContainsRune(raw, '\\') {
		return "", newInvalidParams("inline_files path must not contain backslashes")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", newInvalidParams("inline_files path must not contain control characters")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxInlinePathLen {
		return "", newInvalidParams("inline_files path is too long")
	}
	if trimmed == "" || trimmed == "." {
		return "", newInvalidParams("inline_files path is required")
	}
	if strings.HasPrefix(trimmed, "/") {
		return "", newInvalidParams("inline_files path must be relative")
	}
	if len(trimmed) >= 2 && isASCIIAlpha(trimmed[0]) && trimmed[1] == ':' {
		return "", newInvalidParams("inline_files path must be relative")
	}
	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", newInvalidParams("inline_files path must not contain parent traversal")
		}
		clean = append(clean, seg)
	}
	joined := strings.Join(clean, "/")
	if joined == "" {
		return "", newInvalidParams("inline_files path is required")
	}
	return joined, nil
}

type inlineFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func validateAndPackInlineFiles(files []inlineFileInput) ([]byte, int64, error) {
	if len(files) > maxMCPInlineFiles {
		return nil, 0, newInvalidParams(fmt.Sprintf("inline_files supports at most %d files", maxMCPInlineFiles))
	}

	type normalizedEntry struct {
		path    string
		content string
	}
	entries := make([]normalizedEntry, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	var totalBytes int64

	for _, f := range files {
		cleanPath, err := validateInlineFilePath(f.Path)
		if err != nil {
			return nil, 0, err
		}
		if _, dup := seen[cleanPath]; dup {
			return nil, 0, newInvalidParams(fmt.Sprintf("duplicate inline_files path %q", cleanPath))
		}
		seen[cleanPath] = struct{}{}

		size := int64(len(f.Content))
		if size > maxMCPInlineBytes-totalBytes {
			return nil, 0, newInvalidParams("inline_files total size exceeds 5 MiB limit")
		}
		totalBytes += size
		entries = append(entries, normalizedEntry{path: cleanPath, content: f.Content})
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.path,
			Method: zip.Deflate,
		}
		hdr.SetMode(0o644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
		if _, err := io.WriteString(w, e.content); err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), totalBytes, nil
}

func validateZipFilename(raw, defaultName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultName, nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", newInvalidParams("filename must not contain NUL bytes")
	}
	if strings.ContainsAny(trimmed, `/\`) {
		return "", newInvalidParams("filename must not contain path separators")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || r == '"' {
			return "", newInvalidParams("filename contains invalid characters")
		}
	}
	base := path.Base(trimmed)
	if base == "" || base == "." || base == ".." {
		return "", newInvalidParams("invalid filename")
	}
	if len([]rune(base)) > 200 {
		return "", newInvalidParams("filename is too long")
	}
	if !strings.HasSuffix(strings.ToLower(base), ".zip") {
		return "", newInvalidParams("filename must end with .zip")
	}
	return base, nil
}

func validateZipEntryPath(raw string) error {
	if strings.ContainsRune(raw, 0) {
		return newInvalidParams("zip entry path must not contain NUL bytes")
	}
	if strings.ContainsRune(raw, '\\') {
		return newInvalidParams("zip entry path must not contain backslashes")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return newInvalidParams("zip entry path must not contain control characters")
		}
	}
	if len(raw) > maxInlinePathLen {
		return newInvalidParams("zip entry path is too long")
	}
	if strings.HasPrefix(raw, "/") {
		return newInvalidParams("zip entry path must be relative")
	}
	if len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':' {
		return newInvalidParams("zip entry path must be relative")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return newInvalidParams("zip entry path must not contain parent traversal")
		}
	}
	return nil
}

func stripASCIIWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func decodeAndValidateZipBase64(rawB64, rawFilename, defaultName string) ([]byte, string, int, error) {
	filename, err := validateZipFilename(rawFilename, defaultName)
	if err != nil {
		return nil, "", 0, err
	}
	cleaned := stripASCIIWhitespace(rawB64)
	if cleaned == "" {
		return nil, "", 0, newInvalidParams("zip_base64 must not be empty")
	}
	if int64(base64.StdEncoding.DecodedLen(len(cleaned))) > maxMCPZipBytes {
		return nil, "", 0, newInvalidParams("zip archive exceeds 10 MiB limit")
	}
	data, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, "", 0, newInvalidParams("invalid base64 encoding for zip archive")
	}
	if len(data) == 0 {
		return nil, "", 0, newInvalidParams("zip archive must not be empty")
	}
	if int64(len(data)) > maxMCPZipBytes {
		return nil, "", 0, newInvalidParams("zip archive exceeds 10 MiB limit")
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", 0, newInvalidParams("invalid zip archive")
	}
	if len(zr.File) == 0 {
		return nil, "", 0, newInvalidParams("zip archive contains no entries")
	}
	if len(zr.File) > maxMCPZipEntries {
		return nil, "", 0, newInvalidParams(fmt.Sprintf("zip archive supports at most %d entries", maxMCPZipEntries))
	}
	var totalUncompressed uint64
	maxUncompressed := uint64(maxMCPZipUncompressedBytes)
	for _, zf := range zr.File {
		if zf.Mode()&os.ModeSymlink != 0 {
			return nil, "", 0, newInvalidParams("zip archive must not contain symbolic links")
		}
		if err := validateZipEntryPath(zf.Name); err != nil {
			return nil, "", 0, err
		}
		if zf.UncompressedSize64 > maxUncompressed-totalUncompressed {
			return nil, "", 0, newInvalidParams("zip archive uncompressed size exceeds 512 MiB limit")
		}
		totalUncompressed += zf.UncompressedSize64
	}
	return data, filename, len(zr.File), nil
}

func (h *Handler) authorizeActiveUser(ctx context.Context, userID uuid.UUID) error {
	active, err := h.svc.CheckUserActive(ctx, userID)
	if err != nil {
		return err
	}
	if !active {
		return httpx.Forbidden("USER_DISABLED", "user account is disabled")
	}
	return nil
}

func (h *Handler) authorizeMCPWorkspace(ctx context.Context, wsID, userID uuid.UUID) error {
	if err := h.authorizeActiveUser(ctx, userID); err != nil {
		return err
	}
	_, err := h.svc.AuthorizeWorkspaceMember(ctx, wsID, userID)
	return err
}

func (h *Handler) authorizeMCPNode(ctx context.Context, wsID, nodeID, userID uuid.UUID, requireSubmit bool) (compute.ComputeAccess, error) {
	if err := h.authorizeActiveUser(ctx, userID); err != nil {
		return compute.ComputeAccess{}, err
	}
	access, err := h.svc.AuthorizeComputeAccess(ctx, wsID, nodeID, userID, false)
	if err != nil {
		return compute.ComputeAccess{}, err
	}
	if !access.AllowMCP {
		return compute.ComputeAccess{}, httpx.Forbidden("MCP_DISABLED", "MCP access is disabled for this compute node")
	}
	if requireSubmit && !access.AllowMCPSubmit {
		return compute.ComputeAccess{}, httpx.Forbidden("MCP_SUBMIT_DISABLED", "MCP job submission is disabled for this compute node")
	}
	return access, nil
}

func (h *Handler) authorizeMCPJobNode(ctx context.Context, wsID uuid.UUID, job compute.JobDTO, userID uuid.UUID) (compute.ComputeAccess, error) {
	if job.NodeID != nil {
		return h.authorizeMCPNode(ctx, wsID, *job.NodeID, userID, false)
	}
	if err := h.authorizeActiveUser(ctx, userID); err != nil {
		return compute.ComputeAccess{}, err
	}
	wsRole, err := h.svc.AuthorizeWorkspaceMember(ctx, wsID, userID)
	if err != nil {
		return compute.ComputeAccess{}, err
	}
	isAdmin := auth.IsWorkspaceManager(wsRole)
	if !isAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return compute.ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "not authorized to access this compute job")
	}
	return compute.ComputeAccess{
		WorkspaceRole: wsRole,
		IsAdmin:       isAdmin,
	}, nil
}

func (h *Handler) authorizeOwnJob(access compute.ComputeAccess, job compute.JobDTO, userID uuid.UUID, action string) error {
	if access.IsAdmin {
		return nil
	}
	if job.SubmittedBy != nil && *job.SubmittedBy == userID {
		return nil
	}
	return httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can "+action)
}

func (h *Handler) auditMCP(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, userID uuid.UUID, toolName, target string, details map[string]any, sourceIP string) {
	if details == nil {
		details = map[string]any{}
	}
	details["source"] = "mcp"
	uid := userID
	h.svc.RecordAudit(ctx, wsID, nodeID, &uid, "mcp."+toolName, target, details, sourceIP)
}

func (h *Handler) auditMCPDenied(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, userID uuid.UUID, toolName string, err error, sourceIP string) {
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Code == "USER_DISABLED" {
		return
	}
	h.auditMCP(ctx, wsID, nodeID, userID, toolName, "", map[string]any{
		"outcome":    "denied",
		"error_code": apiErr.Code,
	}, sourceIP)
}

func (h *Handler) callTool(ctx context.Context, p auth.Principal, sourceIP, toolName string, rawArgs json.RawMessage) (any, error) {
	if err := requireToolScope(p, toolName); err != nil {
		return nil, err
	}
	if res, handled, err := h.dispatchCollabTool(ctx, p, toolName, rawArgs); handled {
		return res, err
	}
	if h.svc == nil {
		return nil, httpx.NewError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "compute service is unavailable")
	}

	switch toolName {
	case "list_compute_nodes":
		return h.toolListComputeNodes(ctx, p, sourceIP, rawArgs)
	case "get_compute_node_queue":
		return h.toolGetComputeNodeQueue(ctx, p, sourceIP, rawArgs)
	case "upload_compute_bundle":
		return h.toolUploadComputeBundle(ctx, p, sourceIP, rawArgs)
	case "create_compute_bundle_upload_url":
		return h.toolCreateComputeBundleUploadURL(ctx, p, sourceIP, rawArgs)
	case "complete_compute_bundle_upload":
		return h.toolCompleteComputeBundleUpload(ctx, p, sourceIP, rawArgs)
	case "submit_compute_job":
		return h.toolSubmitComputeJob(ctx, p, sourceIP, rawArgs)
	case "get_compute_job":
		return h.toolGetComputeJob(ctx, p, sourceIP, rawArgs)
	case "get_compute_job_logs":
		return h.toolGetComputeJobLogs(ctx, p, sourceIP, rawArgs)
	case "cancel_compute_job":
		return h.toolCancelComputeJob(ctx, p, sourceIP, rawArgs)
	case "list_compute_job_artifacts":
		return h.toolListComputeJobArtifacts(ctx, p, sourceIP, rawArgs)
	case "read_compute_artifact_text":
		return h.toolReadComputeArtifactText(ctx, p, sourceIP, rawArgs)
	case "get_compute_artifact_download_url":
		return h.toolGetComputeArtifactDownloadURL(ctx, p, sourceIP, rawArgs)
	default:
		return nil, newInvalidParams("unknown tool: " + toolName)
	}
}

func (h *Handler) toolListComputeNodes(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if err := h.authorizeActiveUser(ctx, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "list_compute_nodes", err, sourceIP)
		return nil, err
	}
	nodes, err := h.svc.ListComputeNodesForMCP(ctx, wsID, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "list_compute_nodes", err, sourceIP)
		return nil, err
	}
	h.auditMCP(ctx, wsID, nil, p.UserID, "list_compute_nodes", "", map[string]any{
		"count": len(nodes),
	}, sourceIP)
	return map[string]any{"items": nodes}, nil
}

func (h *Handler) toolGetComputeNodeQueue(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		NodeID      string `json:"node_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	nodeID, err := parseRequiredUUID("node_id", args.NodeID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPNode(ctx, wsID, nodeID, p.UserID, false)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, &nodeID, p.UserID, "get_compute_node_queue", err, sourceIP)
		return nil, err
	}
	items, err := h.svc.GetNodeQueueEntries(ctx, wsID, nodeID, p.UserID, access.IsAdmin)
	if err != nil {
		return nil, err
	}
	h.auditMCP(ctx, wsID, &nodeID, p.UserID, "get_compute_node_queue", "", map[string]any{
		"count": len(items),
	}, sourceIP)
	return map[string]any{"items": items}, nil
}

func (h *Handler) toolUploadComputeBundle(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		NodeID      string `json:"node_id"`
		Filename    string `json:"filename"`
		ZipBase64   string `json:"zip_base64"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	nodeID, err := parseRequiredUUID("node_id", args.NodeID)
	if err != nil {
		return nil, err
	}
	if _, err := h.authorizeMCPNode(ctx, wsID, nodeID, p.UserID, true); err != nil {
		h.auditMCPDenied(ctx, wsID, &nodeID, p.UserID, "upload_compute_bundle", err, sourceIP)
		return nil, err
	}

	zipBytes, filename, entryCount, err := decodeAndValidateZipBase64(args.ZipBase64, args.Filename, defaultMCPZipFilename)
	if err != nil {
		return nil, err
	}

	bundle, err := h.svc.StreamBundleFromReader(ctx, wsID, nodeID, p.UserID, filename, int64(len(zipBytes)), bytes.NewReader(zipBytes))
	if err != nil {
		return nil, err
	}

	// Never log base64 archive contents.
	h.auditMCP(ctx, wsID, &nodeID, p.UserID, "upload_compute_bundle", bundle.Filename, map[string]any{
		"bundle_id":   bundle.ID.String(),
		"size_bytes":  bundle.SizeBytes,
		"entry_count": entryCount,
	}, sourceIP)
	return bundle, nil
}

func (h *Handler) toolCreateComputeBundleUploadURL(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		NodeID      string `json:"node_id"`
		Filename    string `json:"filename"`
		SizeBytes   *int64 `json:"size_bytes"`
		SHA256      string `json:"sha256"`
		StorageMode string `json:"storage_mode"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	nodeID, err := parseRequiredUUID("node_id", args.NodeID)
	if err != nil {
		return nil, err
	}
	if args.SizeBytes != nil && *args.SizeBytes <= 0 {
		return nil, newInvalidParams("size_bytes must be greater than zero")
	}
	mode := strings.ToLower(strings.TrimSpace(args.StorageMode))
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "node" && mode != "s3" {
		return nil, newInvalidParams("storage_mode must be 'auto', 'node', or 's3'")
	}

	if _, err := h.authorizeMCPNode(ctx, wsID, nodeID, p.UserID, true); err != nil {
		h.auditMCPDenied(ctx, wsID, &nodeID, p.UserID, "create_compute_bundle_upload_url", err, sourceIP)
		return nil, err
	}

	nodeOnline := h.svc.IsNodeOnline(nodeID)
	s3Ready := h.svc.IsS3WriteEnabled()

	useS3 := false
	switch mode {
	case "s3":
		if !s3Ready {
			return nil, httpx.NewError(http.StatusServiceUnavailable, "STORAGE_NOT_CONFIGURED", "S3 object storage is not configured")
		}
		useS3 = true
	case "node":
		if !nodeOnline {
			return nil, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
		}
	case "auto":
		if !nodeOnline {
			if s3Ready && args.SizeBytes != nil && strings.TrimSpace(args.SHA256) != "" {
				useS3 = true
			} else if s3Ready {
				return nil, newInvalidParams("compute node is offline; provide size_bytes and sha256 to use S3 presigned upload")
			} else {
				return nil, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
			}
		}
	}

	if useS3 {
		if args.SizeBytes == nil || *args.SizeBytes <= 0 {
			return nil, newInvalidParams("size_bytes is required for S3 bundle upload")
		}
		if strings.TrimSpace(args.SHA256) == "" {
			return nil, newInvalidParams("sha256 is required for S3 bundle upload")
		}
		filename := strings.TrimSpace(args.Filename)
		if filename == "" {
			filename = "bundle.zip"
		}
		resp, err := h.svc.InitS3SingleBundle(ctx, wsID, p.UserID, compute.InitS3BundleRequest{
			Filename:  filename,
			SizeBytes: *args.SizeBytes,
			SHA256:    args.SHA256,
		}, sourceIP)
		if err != nil {
			return nil, err
		}
		// Never record presigned upload URL in audit details.
		h.auditMCP(ctx, wsID, &nodeID, p.UserID, "create_compute_bundle_upload_url", resp.Bundle.Filename, map[string]any{
			"bundle_id":  resp.Bundle.ID.String(),
			"mode":       "s3_single",
			"size_bytes": resp.Bundle.SizeBytes,
		}, sourceIP)
		return map[string]any{
			"mode":       "s3_single",
			"bundle_id":  resp.Bundle.ID,
			"filename":   resp.Bundle.Filename,
			"method":     http.MethodPut,
			"upload_url": resp.UploadURL,
			"headers": map[string]string{
				"Content-Type": resp.ContentType,
			},
			"expires_at": resp.ExpiresAt.UTC(),
			"next_step":  "complete_compute_bundle_upload",
		}, nil
	}

	var sizeHint int64
	if args.SizeBytes != nil && *args.SizeBytes > 0 && *args.SizeBytes <= math.MaxInt64 {
		sizeHint = *args.SizeBytes
	}
	uploadURL, safeName, exp, err := h.svc.SignBundleUploadURL(wsID, nodeID, p.UserID, args.Filename, sizeHint)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(uploadURL, "/") && h.publicURL != "" {
		uploadURL = h.publicURL + uploadURL
	}

	// Never record the signed upload URL or token in audit details.
	h.auditMCP(ctx, wsID, &nodeID, p.UserID, "create_compute_bundle_upload_url", safeName, map[string]any{
		"mode":       "node_stream",
		"size_bytes": sizeHint,
	}, sourceIP)
	return map[string]any{
		"mode":       "node_stream",
		"filename":   safeName,
		"method":     http.MethodPut,
		"upload_url": uploadURL,
		"headers": map[string]string{
			"Content-Type": "application/zip",
		},
		"expires_at": exp.UTC(),
	}, nil
}

func (h *Handler) toolCompleteComputeBundleUpload(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		NodeID      string `json:"node_id"`
		BundleID    string `json:"bundle_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	nodeID, err := parseRequiredUUID("node_id", args.NodeID)
	if err != nil {
		return nil, err
	}
	bundleID, err := parseRequiredUUID("bundle_id", args.BundleID)
	if err != nil {
		return nil, err
	}
	if _, err := h.authorizeMCPNode(ctx, wsID, nodeID, p.UserID, true); err != nil {
		h.auditMCPDenied(ctx, wsID, &nodeID, p.UserID, "complete_compute_bundle_upload", err, sourceIP)
		return nil, err
	}
	bundle, err := h.svc.CompleteS3BundleByID(ctx, wsID, bundleID, p.UserID, sourceIP)
	if err != nil {
		return nil, err
	}
	h.auditMCP(ctx, wsID, &nodeID, p.UserID, "complete_compute_bundle_upload", bundle.Filename, map[string]any{
		"bundle_id":  bundle.ID.String(),
		"size_bytes": bundle.SizeBytes,
	}, sourceIP)
	return bundle, nil
}

func (h *Handler) toolSubmitComputeJob(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID             string            `json:"workspace_id"`
		NodeID                  string            `json:"node_id"`
		Name                    string            `json:"name"`
		Command                 string            `json:"command"`
		EnvPreset               string            `json:"env_preset"`
		AutoInstallRequirements bool              `json:"auto_install_requirements"`
		BundleID                string            `json:"bundle_id"`
		BundleZipBase64         string            `json:"bundle_zip_base64"`
		BundleFilename          string            `json:"bundle_filename"`
		InlineFiles             []inlineFileInput `json:"inline_files"`
		WorkingSubdir           string            `json:"working_subdir"`
		OutputSubdir            string            `json:"output_subdir"`
		CondaEnvMode            string            `json:"conda_env_mode"`
		CondaPythonVersion      string            `json:"conda_python_version"`
		CondaPackages           []string          `json:"conda_packages"`
		CondaPipPackages        []string          `json:"conda_pip_packages"`
		CondaTorchGPU           string            `json:"conda_torch_gpu"`
		TimeoutSec              *int              `json:"timeout_sec"`
		ExtraEnv                map[string]string `json:"extra_env"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	nodeID, err := parseRequiredUUID("node_id", args.NodeID)
	if err != nil {
		return nil, err
	}
	bundleID, err := parseOptionalUUID("bundle_id", args.BundleID)
	if err != nil {
		return nil, err
	}
	hasZip := strings.TrimSpace(args.BundleZipBase64) != ""
	sourceCount := 0
	if bundleID != nil {
		sourceCount++
	}
	if len(args.InlineFiles) > 0 {
		sourceCount++
	}
	if hasZip {
		sourceCount++
	}
	if sourceCount > 1 {
		return nil, newInvalidParams("bundle_id, inline_files, and bundle_zip_base64 are mutually exclusive")
	}
	if !hasZip && strings.TrimSpace(args.BundleFilename) != "" {
		return nil, newInvalidParams("bundle_filename is only supported with bundle_zip_base64")
	}

	if _, err := h.authorizeMCPNode(ctx, wsID, nodeID, p.UserID, true); err != nil {
		h.auditMCPDenied(ctx, wsID, &nodeID, p.UserID, "submit_compute_job", err, sourceIP)
		return nil, err
	}

	req := compute.SubmitJobRequest{
		NodeID:                  &nodeID,
		Name:                    args.Name,
		Command:                 args.Command,
		EnvPreset:               args.EnvPreset,
		AutoInstallRequirements: args.AutoInstallRequirements,
		ExtraEnv:                args.ExtraEnv,
		BundleID:                bundleID,
		WorkingSubdir:           args.WorkingSubdir,
		OutputSubdir:            args.OutputSubdir,
		CondaEnvMode:            args.CondaEnvMode,
		CondaPythonVersion:      args.CondaPythonVersion,
		CondaPackages:           args.CondaPackages,
		CondaPipPackages:        args.CondaPipPackages,
		CondaTorchGPU:           args.CondaTorchGPU,
		TimeoutSec:              args.TimeoutSec,
	}
	if err := h.svc.ValidateJobSubmission(req); err != nil {
		return nil, err
	}

	var inlineRawBytes int64
	var zipRawBytes int64
	var zipEntryCount int
	if len(args.InlineFiles) > 0 {
		zipBytes, rawBytes, pErr := validateAndPackInlineFiles(args.InlineFiles)
		if pErr != nil {
			return nil, pErr
		}
		inlineRawBytes = rawBytes
		bundle, bErr := h.svc.StreamBundleFromReader(ctx, wsID, nodeID, p.UserID, "mcp-inline.zip", int64(len(zipBytes)), bytes.NewReader(zipBytes))
		if bErr != nil {
			return nil, bErr
		}
		bid := bundle.ID
		req.BundleID = &bid
	} else if hasZip {
		zipBytes, filename, entryCount, zErr := decodeAndValidateZipBase64(args.BundleZipBase64, args.BundleFilename, "mcp-inline.zip")
		if zErr != nil {
			return nil, zErr
		}
		zipRawBytes = int64(len(zipBytes))
		zipEntryCount = entryCount
		bundle, bErr := h.svc.StreamBundleFromReader(ctx, wsID, nodeID, p.UserID, filename, int64(len(zipBytes)), bytes.NewReader(zipBytes))
		if bErr != nil {
			return nil, bErr
		}
		bid := bundle.ID
		req.BundleID = &bid
	}

	job, err := h.svc.CreateJob(ctx, wsID, nodeID, p.UserID, "mcp", req)
	if err != nil {
		return nil, err
	}

	envKeys := make([]string, 0, len(req.ExtraEnv))
	for k := range req.ExtraEnv {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	// Never log file contents, zip base64, or extra_env values.
	details := map[string]any{
		"job_id":                    job.ID.String(),
		"env_preset":                job.EnvPreset,
		"auto_install_requirements": job.AutoInstallRequirements,
		"timeout_sec":               job.TimeoutSec,
		"inline_file_count":         len(args.InlineFiles),
		"inline_bytes":              inlineRawBytes,
	}
	if zipRawBytes > 0 {
		details["zip_bytes"] = zipRawBytes
		details["zip_entry_count"] = zipEntryCount
	}
	if len(envKeys) > 0 {
		details["extra_env_keys"] = envKeys
	}
	if job.BundleID != nil {
		details["bundle_id"] = job.BundleID.String()
	}
	h.auditMCP(ctx, wsID, &nodeID, p.UserID, "submit_compute_job", job.Name, details, sourceIP)
	return job, nil
}

func (h *Handler) toolGetComputeJob(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}
	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "get_compute_job", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "get_compute_job", err, sourceIP)
		return nil, err
	}
	h.auditMCP(ctx, wsID, job.NodeID, p.UserID, "get_compute_job", job.Name, map[string]any{
		"job_id": job.ID.String(),
		"status": job.Status,
	}, sourceIP)
	return compute.RedactJobForViewer(job, p.UserID, access.IsAdmin), nil
}

func (h *Handler) toolGetComputeJobLogs(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
		TailLines   *int   `json:"tail_lines"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}
	tailLines := defaultMCPLogLines
	if args.TailLines != nil {
		if *args.TailLines < 0 {
			return nil, newInvalidParams("tail_lines must be positive")
		}
		if *args.TailLines > 0 {
			tailLines = *args.TailLines
		}
		if tailLines > maxMCPLogLines {
			tailLines = maxMCPLogLines
		}
	}

	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "get_compute_job_logs", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "get_compute_job_logs", err, sourceIP)
		return nil, err
	}
	if err := h.authorizeOwnJob(access, job, p.UserID, "access this job's logs"); err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "get_compute_job_logs", err, sourceIP)
		return nil, err
	}

	logs, err := h.svc.GetJobLogsData(ctx, wsID, jobID, p.UserID, tailLines, maxMCPLogBytes)
	if err != nil {
		return nil, err
	}
	if len(logs.Logs) > maxMCPLogBytes {
		logs.Logs = compute.TruncateLogTail(logs.Logs, maxMCPLogBytes)
		logs.Truncated = true
	}

	h.auditMCP(ctx, wsID, job.NodeID, p.UserID, "get_compute_job_logs", job.Name, map[string]any{
		"job_id":     job.ID.String(),
		"tail_lines": tailLines,
		"bytes":      len(logs.Logs),
	}, sourceIP)
	return logs, nil
}

func (h *Handler) toolCancelComputeJob(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}
	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "cancel_compute_job", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "cancel_compute_job", err, sourceIP)
		return nil, err
	}
	if err := h.authorizeOwnJob(access, job, p.UserID, "cancel this job"); err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "cancel_compute_job", err, sourceIP)
		return nil, err
	}

	updated, prevStatus, err := h.svc.CancelJobForActor(ctx, wsID, jobID, p.UserID, true)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "cancel_compute_job", err, sourceIP)
		return nil, err
	}
	h.auditMCP(ctx, wsID, updated.NodeID, p.UserID, "cancel_compute_job", updated.Name, map[string]any{
		"job_id": updated.ID.String(),
		"prev":   prevStatus,
		"status": updated.Status,
	}, sourceIP)
	return updated, nil
}

func (h *Handler) toolListComputeJobArtifacts(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
		Path        string `json:"path"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}
	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "list_compute_job_artifacts", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "list_compute_job_artifacts", err, sourceIP)
		return nil, err
	}
	if err := h.authorizeOwnJob(access, job, p.UserID, "access this job's artifacts"); err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "list_compute_job_artifacts", err, sourceIP)
		return nil, err
	}

	res, err := h.svc.ListArtifactsData(ctx, wsID, jobID, p.UserID, args.Path)
	if err != nil {
		return nil, err
	}
	h.auditMCP(ctx, wsID, job.NodeID, p.UserID, "list_compute_job_artifacts", job.Name, map[string]any{
		"job_id": job.ID.String(),
		"path":   res.Path,
		"count":  len(res.Entries),
	}, sourceIP)
	return res, nil
}

func (h *Handler) toolReadComputeArtifactText(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
		Path        string `json:"path"`
		MaxBytes    *int64 `json:"max_bytes"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Path) == "" {
		return nil, newInvalidParams("path is required")
	}
	limit := maxMCPArtifactTextBytes
	if args.MaxBytes != nil {
		if *args.MaxBytes < 0 {
			return nil, newInvalidParams("max_bytes must be positive")
		}
		if *args.MaxBytes > 0 && *args.MaxBytes < limit {
			limit = *args.MaxBytes
		}
	}

	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "read_compute_artifact_text", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "read_compute_artifact_text", err, sourceIP)
		return nil, err
	}
	if err := h.authorizeOwnJob(access, job, p.UserID, "access this job's artifacts"); err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "read_compute_artifact_text", err, sourceIP)
		return nil, err
	}

	text, err := h.svc.ReadArtifactText(ctx, wsID, jobID, p.UserID, args.Path, limit)
	if err != nil {
		return nil, err
	}
	if int64(len(text)) > limit {
		return nil, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("artifact exceeds limit of %d bytes", limit))
	}

	// Never log artifact text content.
	h.auditMCP(ctx, wsID, job.NodeID, p.UserID, "read_compute_artifact_text", job.Name, map[string]any{
		"job_id":    job.ID.String(),
		"path":      strings.TrimSpace(args.Path),
		"max_bytes": limit,
		"bytes":     len(text),
	}, sourceIP)
	return map[string]any{
		"job_id":    job.ID,
		"path":      strings.TrimSpace(args.Path),
		"content":   text,
		"bytes":     len(text),
		"max_bytes": limit,
	}, nil
}

func (h *Handler) toolGetComputeArtifactDownloadURL(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		JobID       string `json:"job_id"`
		Path        string `json:"path"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	jobID, err := parseRequiredUUID("job_id", args.JobID)
	if err != nil {
		return nil, err
	}

	if err := h.authorizeMCPWorkspace(ctx, wsID, p.UserID); err != nil {
		h.auditMCPDenied(ctx, wsID, nil, p.UserID, "get_compute_artifact_download_url", err, sourceIP)
		return nil, err
	}
	job, err := h.svc.LoadJob(ctx, wsID, jobID)
	if err != nil {
		return nil, err
	}
	access, err := h.authorizeMCPJobNode(ctx, wsID, job, p.UserID)
	if err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "get_compute_artifact_download_url", err, sourceIP)
		return nil, err
	}
	if err := h.authorizeOwnJob(access, job, p.UserID, "access this job's artifacts"); err != nil {
		h.auditMCPDenied(ctx, wsID, job.NodeID, p.UserID, "get_compute_artifact_download_url", err, sourceIP)
		return nil, err
	}
	if job.ArtifactsPurged {
		return nil, httpx.NewError(http.StatusGone, "ARTIFACTS_PURGED", "job artifacts have been purged")
	}

	signedURL, exp, err := h.svc.SignArtifactDownloadURL(wsID, jobID, p.UserID, args.Path)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(signedURL, "/") && h.publicURL != "" {
		signedURL = h.publicURL + signedURL
	}

	// Do not record the signed URL or token in audit details.
	h.auditMCP(ctx, wsID, job.NodeID, p.UserID, "get_compute_artifact_download_url", job.Name, map[string]any{
		"job_id": job.ID.String(),
		"path":   strings.TrimSpace(args.Path),
	}, sourceIP)
	return map[string]any{
		"job_id":     job.ID,
		"path":       strings.TrimSpace(args.Path),
		"url":        signedURL,
		"expires_at": exp.UTC(),
	}, nil
}
