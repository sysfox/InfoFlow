package slicer

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	KindPrinter  = "printer"
	KindFilament = "filament"
	KindProcess  = "process"

	WorkerModeRemoteProxy   = "remote_proxy"
	WorkerModeBrowserDirect = "browser_direct"

	maxWorkerSliceUploadBytes = 100 << 20 // 100 MiB
	maxPresetSettingsBytes    = 256 << 10 // 256 KiB
	maxPresetNameLen          = 120
	maxWorkerNameLen          = 120
)

type PresetDTO struct {
	ID          uuid.UUID       `json:"id"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	Kind        string          `json:"kind"`
	Brand       string          `json:"brand"`
	Name        string          `json:"name"`
	BaseID      string          `json:"base_id"`
	Settings    json.RawMessage `json:"settings"`
	IsDefault   bool            `json:"is_default"`
	CreatedBy   *uuid.UUID      `json:"created_by,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type CreatePresetRequest struct {
	Kind      string          `json:"kind"`
	Brand     string          `json:"brand"`
	Name      string          `json:"name"`
	BaseID    string          `json:"base_id"`
	Settings  json.RawMessage `json:"settings"`
	IsDefault bool            `json:"is_default"`
}

type UpdatePresetRequest struct {
	Brand     *string         `json:"brand"`
	Name      *string         `json:"name"`
	BaseID    *string         `json:"base_id"`
	Settings  json.RawMessage `json:"settings"`
	IsDefault *bool           `json:"is_default"`
}

type WorkerDTO struct {
	ID            uuid.UUID  `json:"id"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	Name          string     `json:"name"`
	Mode          string     `json:"mode"`
	EndpointURL   string     `json:"endpoint_url"`
	HasAuthToken  bool       `json:"has_auth_token"`
	AuthTokenHint string     `json:"auth_token_hint"`
	IsDefault     bool       `json:"is_default"`
	Enabled       bool       `json:"enabled"`
	LastStatus    string     `json:"last_status"`
	LastVersion   string     `json:"last_version"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	CreatedBy     *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type CreateWorkerRequest struct {
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	EndpointURL string `json:"endpoint_url"`
	AuthToken   string `json:"auth_token"`
	IsDefault   bool   `json:"is_default"`
	Enabled     *bool  `json:"enabled"`
}

type UpdateWorkerRequest struct {
	Name           *string `json:"name"`
	Mode           *string `json:"mode"`
	EndpointURL    *string `json:"endpoint_url"`
	AuthToken      *string `json:"auth_token"`
	ClearAuthToken bool    `json:"clear_auth_token"`
	IsDefault      *bool   `json:"is_default"`
	Enabled        *bool   `json:"enabled"`
}

type WorkerHealthResponse struct {
	OK        bool      `json:"ok"`
	Engine    string    `json:"engine"`
	Version   string    `json:"version"`
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	Error     string    `json:"error,omitempty"`
}

type workerRecord struct {
	dto          WorkerDTO
	authTokenEnc string
}
