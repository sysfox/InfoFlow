package mcp

import (
	"testing"

	"github.com/google/uuid"
)

func TestFilterComputeLinksHidesUngrantedTargets(t *testing.T) {
	okJob, hiddenJob := uuid.New(), uuid.New()
	okBundle, hiddenBundle := uuid.New(), uuid.New()
	hiddenNode := uuid.New()
	pageID, issueID := uuid.New(), uuid.New()

	items := []entityLinkItem{
		{ID: uuid.New(), EntityType: "compute_job", EntityID: okJob},
		{ID: uuid.New(), EntityType: "compute_job", EntityID: hiddenJob},
		{ID: uuid.New(), EntityType: "compute_bundle", EntityID: okBundle},
		{ID: uuid.New(), EntityType: "compute_bundle", EntityID: hiddenBundle},
		{ID: uuid.New(), EntityType: "node", EntityID: hiddenNode},
		{ID: uuid.New(), EntityType: "page", EntityID: pageID},
		{ID: uuid.New(), EntityType: "printer", EntityID: issueID},
	}
	allowed := map[string]map[uuid.UUID]struct{}{
		"compute_job":    {okJob: {}},
		"compute_bundle": {okBundle: {}},
	}

	got := filterComputeLinks(items, allowed)
	seen := map[uuid.UUID]bool{}
	for _, it := range got {
		seen[it.EntityID] = true
	}
	for _, id := range []uuid.UUID{hiddenJob, hiddenBundle, hiddenNode} {
		if seen[id] {
			t.Fatalf("ungranted compute target %s leaked", id)
		}
	}
	for _, id := range []uuid.UUID{okJob, okBundle, pageID, issueID} {
		if !seen[id] {
			t.Fatalf("target %s should remain visible", id)
		}
	}

	// No allow-list at all (e.g. member with zero grants) hides every gated link.
	for _, it := range filterComputeLinks(items, map[string]map[uuid.UUID]struct{}{}) {
		if computeGatedLinkTypes[it.EntityType] {
			t.Fatalf("gated link %s survived empty allow-list", it.EntityType)
		}
	}
}
