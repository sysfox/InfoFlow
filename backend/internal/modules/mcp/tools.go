package mcp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	maxMCPInlineBytes       = int64(5 << 20) // 5 MiB total raw content size
	maxMCPInlineFiles       = 1000
	maxInlinePathLen        = 1024
	maxMCPLogBytes          = 64 << 10 // 64 KiB
	defaultMCPLogLines      = 200
	maxMCPLogLines          = 2000
	maxMCPArtifactTextBytes = int64(256 << 10) // 256 KiB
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
			Name:        "submit_compute_job",
			Description: "Submit a compute job using a cached bundle_id or inline_files (<= 5 MiB packed into an in-memory .zip).",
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
					"output_subdir":        map[string]any{"type": "string"},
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

func (h *Handler) toolSubmitComputeJob(ctx context.Context, p auth.Principal, sourceIP string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		WorkspaceID             string            `json:"workspace_id"`
		NodeID                  string            `json:"node_id"`
		Name                    string            `json:"name"`
		Command                 string            `json:"command"`
		EnvPreset               string            `json:"env_preset"`
		AutoInstallRequirements bool              `json:"auto_install_requirements"`
		BundleID                string            `json:"bundle_id"`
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
	if bundleID != nil && len(args.InlineFiles) > 0 {
		return nil, newInvalidParams("bundle_id and inline_files are mutually exclusive")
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

	// Never log file contents or extra_env values.
	details := map[string]any{
		"job_id":                    job.ID.String(),
		"env_preset":                job.EnvPreset,
		"auto_install_requirements": job.AutoInstallRequirements,
		"timeout_sec":               job.TimeoutSec,
		"inline_file_count":         len(args.InlineFiles),
		"inline_bytes":              inlineRawBytes,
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
