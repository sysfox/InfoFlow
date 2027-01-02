package mcp

import (
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

// toolScopes lists the PAT scopes (all required) for each MCP tool.
// Compute tools need the "compute" domain scope; mutating tools additionally need "write";
// collaboration tools are gated by the plain read/write method scopes.
var toolScopes = map[string][]string{
	"list_compute_nodes":                {auth.ScopeCompute},
	"get_compute_node_queue":            {auth.ScopeCompute},
	"get_compute_job":                   {auth.ScopeCompute},
	"get_compute_job_logs":              {auth.ScopeCompute},
	"list_compute_job_artifacts":        {auth.ScopeCompute},
	"read_compute_artifact_text":        {auth.ScopeCompute},
	"get_compute_artifact_download_url": {auth.ScopeCompute},

	"upload_compute_bundle":            {auth.ScopeCompute, auth.ScopeWrite},
	"create_compute_bundle_upload_url": {auth.ScopeCompute, auth.ScopeWrite},
	"complete_compute_bundle_upload":   {auth.ScopeCompute, auth.ScopeWrite},
	"submit_compute_job":               {auth.ScopeCompute, auth.ScopeWrite},
	"cancel_compute_job":               {auth.ScopeCompute, auth.ScopeWrite},

	"list_inbox":           {auth.ScopeRead},
	"list_intake":          {auth.ScopeRead},
	"list_my_issues":       {auth.ScopeRead},
	"get_project_insights": {auth.ScopeRead},
	"list_page_backlinks":  {auth.ScopeRead},
	"list_entity_links":    {auth.ScopeRead},

	"mark_inbox_read": {auth.ScopeWrite},
	"accept_intake":   {auth.ScopeWrite},
}

// requireToolScope enforces PAT scopes for an MCP tool call. Interactive sessions and
// unknown tools (rejected later as invalid params) pass through.
func requireToolScope(p auth.Principal, toolName string) error {
	for _, scope := range toolScopes[toolName] {
		if !auth.HasScope(p, scope) {
			return httpx.Forbidden("INSUFFICIENT_SCOPE", "API token does not have required scope: "+scope)
		}
	}
	return nil
}
