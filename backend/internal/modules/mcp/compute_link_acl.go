package mcp

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
)

type entityLinkItem struct {
	ID         uuid.UUID `json:"id"`
	EntityType string    `json:"entity_type"`
	EntityID   uuid.UUID `json:"entity_id"`
	Label      string    `json:"label"`
	CreatedAt  time.Time `json:"created_at"`
}

// computeGatedLinkTypes are entity link types whose targets live behind the
// compute_node_members ACL (see compute.AuthorizeComputeAccess).
var computeGatedLinkTypes = map[string]bool{
	"compute_job":    true,
	"compute_bundle": true,
	"node":           true,
}

// filterComputeLinks drops compute-gated links whose target is not in allowed[entityType].
func filterComputeLinks(items []entityLinkItem, allowed map[string]map[uuid.UUID]struct{}) []entityLinkItem {
	out := make([]entityLinkItem, 0, len(items))
	for _, it := range items {
		if computeGatedLinkTypes[it.EntityType] {
			if _, ok := allowed[it.EntityType][it.EntityID]; !ok {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// allowedComputeLinkTargets resolves which compute-gated link targets a non-manager
// member may see: the node must have an enabled workspace binding and the member must
// hold a compute_node_members grant.
func (h *Handler) allowedComputeLinkTargets(ctx context.Context, wsID, userID uuid.UUID, items []entityLinkItem) (map[string]map[uuid.UUID]struct{}, error) {
	byType := make(map[string][]uuid.UUID)
	for _, it := range items {
		if computeGatedLinkTypes[it.EntityType] {
			byType[it.EntityType] = append(byType[it.EntityType], it.EntityID)
		}
	}
	allowed := make(map[string]map[uuid.UUID]struct{}, len(byType))
	queries := map[string]string{
		"compute_job": `SELECT id FROM compute_jobs WHERE workspace_id = $1 AND id = ANY($2::uuid[]) AND ` +
			compute.NodeAccessPredicate("compute_jobs.workspace_id", "compute_jobs.node_id", "FALSE", "$3"),
		"compute_bundle": `SELECT id FROM compute_bundles WHERE workspace_id = $1 AND id = ANY($2::uuid[]) AND ` +
			compute.NodeAccessPredicate("compute_bundles.workspace_id", "compute_bundles.node_id", "FALSE", "$3"),
		"node": `SELECT id FROM nodes WHERE workspace_id = $1 AND id = ANY($2::uuid[]) AND (node_kind <> 'compute' OR ` +
			compute.NodeAccessPredicate("nodes.workspace_id", "nodes.id", "FALSE", "$3") + `)`,
	}
	for typ, ids := range byType {
		rows, err := h.db.Query(ctx, queries[typ], wsID, ids, userID)
		if err != nil {
			return nil, err
		}
		set := make(map[uuid.UUID]struct{}, len(ids))
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			set[id] = struct{}{}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		allowed[typ] = set
	}
	return allowed, nil
}
