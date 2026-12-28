package node

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type alertRuntimeState struct {
	firingSince time.Time
	lastFiredAt time.Time
	isFiring    bool
}

// Placeholder hooks replaced by monitors.go and alerts.go in Batch 2.
func (h *Handler) loadMonitorsForNode(_ context.Context, _, _ uuid.UUID) []MonitorSpec {
	return []MonitorSpec{}
}

func (h *Handler) handleMonitorResult(_ context.Context, _ nodeRowAuth, _ MonitorResultPayload) {}

func (h *Handler) evaluateTelemetryAlerts(_ context.Context, _, _ uuid.UUID, _ string, _ TelemetrySnapshot) {}

func (h *Handler) evaluateOfflineAlert(_ context.Context, _, _ uuid.UUID, _ string) {}

func (h *Handler) resolveOfflineAlert(_ context.Context, _, _ uuid.UUID, _ string) {}
