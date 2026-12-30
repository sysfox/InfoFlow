package planning

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts Phase 2 planning routes (initiatives, milestones, OKRs,
// project updates, and hill chart dots). Caller must apply authentication middleware.
func (h *Handler) RegisterRoutes(r chi.Router) {
	// Initiatives (workspace-scoped)
	r.Get("/workspaces/{wsId}/initiatives", h.ListInitiatives)
	r.Post("/workspaces/{wsId}/initiatives", h.CreateInitiative)
	r.Get("/workspaces/{wsId}/initiatives/{initiativeId}", h.GetInitiative)
	r.Patch("/workspaces/{wsId}/initiatives/{initiativeId}", h.UpdateInitiative)
	r.Delete("/workspaces/{wsId}/initiatives/{initiativeId}", h.DeleteInitiative)
	r.Post("/workspaces/{wsId}/initiatives/{initiativeId}/projects", h.AttachInitiativeProject)
	r.Delete("/workspaces/{wsId}/initiatives/{initiativeId}/projects/{projId}", h.DetachInitiativeProject)

	// Milestones (project-scoped)
	r.Get("/workspaces/{wsId}/projects/{projId}/milestones", h.ListMilestones)
	r.Post("/workspaces/{wsId}/projects/{projId}/milestones", h.CreateMilestone)
	r.Patch("/workspaces/{wsId}/projects/{projId}/milestones/{milestoneId}", h.UpdateMilestone)
	r.Delete("/workspaces/{wsId}/projects/{projId}/milestones/{milestoneId}", h.DeleteMilestone)

	// OKRs (workspace- or project-scoped)
	r.Get("/workspaces/{wsId}/objectives", h.ListObjectives)
	r.Post("/workspaces/{wsId}/objectives", h.CreateObjective)
	r.Get("/workspaces/{wsId}/objectives/{objId}", h.GetObjective)
	r.Patch("/workspaces/{wsId}/objectives/{objId}", h.UpdateObjective)
	r.Delete("/workspaces/{wsId}/objectives/{objId}", h.DeleteObjective)
	r.Post("/workspaces/{wsId}/objectives/{objId}/key-results", h.CreateKeyResult)
	r.Patch("/workspaces/{wsId}/objectives/{objId}/key-results/{krId}", h.UpdateKeyResult)
	r.Delete("/workspaces/{wsId}/objectives/{objId}/key-results/{krId}", h.DeleteKeyResult)

	// Project status updates (project-scoped)
	r.Get("/workspaces/{wsId}/projects/{projId}/updates", h.ListProjectUpdates)
	r.Post("/workspaces/{wsId}/projects/{projId}/updates", h.CreateProjectUpdate)
	r.Patch("/workspaces/{wsId}/projects/{projId}/updates/{updateId}", h.UpdateProjectUpdate)
	r.Delete("/workspaces/{wsId}/projects/{projId}/updates/{updateId}", h.DeleteProjectUpdate)

	// Hill chart dots (project-scoped)
	r.Get("/workspaces/{wsId}/projects/{projId}/hill-chart", h.ListHillChartDots)
	r.Post("/workspaces/{wsId}/projects/{projId}/hill-chart", h.CreateHillChartDot)
	r.Patch("/workspaces/{wsId}/projects/{projId}/hill-chart/{dotId}", h.UpdateHillChartDot)
	r.Delete("/workspaces/{wsId}/projects/{projId}/hill-chart/{dotId}", h.DeleteHillChartDot)
}

func (h *Handler) publish(ctx context.Context, eventType string, wsID uuid.UUID, projID, entityID *uuid.UUID) {
	if h.broker == nil {
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        eventType,
		WorkspaceID: wsID,
		ProjectID:   projID,
		EntityID:    entityID,
	})
}

type optionalString struct {
	set   bool
	value *string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.value = &s
	return nil
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		o.value = nil
		return nil
	}
	u, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

func parseDatePtr(raw *string, field string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err != nil {
		return nil, httpx.BadRequest("INVALID_DATE", field+" must be in YYYY-MM-DD format")
	}
	return &trimmed, nil
}

func validateDateRange(start, end *string) error {
	if start != nil && end != nil && *end < *start {
		return httpx.BadRequest("INVALID_DATE_RANGE", "target_date must be on or after start_date")
	}
	return nil
}

func isValidHexColor(c string) bool {
	if len(c) != 7 || c[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		b := c[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
			return false
		}
	}
	return true
}

func normalizeColor(raw, fallback string) (string, error) {
	c := strings.TrimSpace(raw)
	if c == "" {
		return fallback, nil
	}
	if !isValidHexColor(c) {
		return "", httpx.BadRequest("INVALID_COLOR", "color must be a #RRGGBB hex string")
	}
	return c, nil
}

func parseOptionalUUIDParam(raw, name string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	u, err := uuid.Parse(trimmed)
	if err != nil {
		return nil, httpx.BadRequest("INVALID_ID", "invalid "+name+" identifier")
	}
	return &u, nil
}

func parseQueryUUID(r *http.Request, name string) (*uuid.UUID, error) {
	return parseOptionalUUIDParam(r.URL.Query().Get(name), name)
}
