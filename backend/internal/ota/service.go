package ota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/buildinfo"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/jackc/pgx/v5"
)

const (
	DefaultUpdateBaseURL       = "https://github.com/sysfox/InfoFlow/releases/latest/download"
	DefaultCheckIntervalMin    = 360
	MinCheckIntervalMinutes    = 5
	MaxCheckIntervalMinutes    = 43200
	defaultManifestFetchTimout   = 20 * time.Second
	defaultAssetFetchTimeout     = 3 * time.Minute
	initialSchedulerDelay        = 30 * time.Second
	defaultComputeMaxBinaryBytes = 128 << 20 // 128 MiB for embedded local GUI
)

// ImportAgentReleaseInput carries a verified agent binary ready to be registered in node_releases.
type ImportAgentReleaseInput struct {
	AgentKind    string
	Version      string
	OS           string
	Arch         string
	Filename     string
	Data         []byte
	SHA256       string
	ReleaseNotes string
	IsLatest     bool
	ActorUserID  *uuid.UUID
}

// ImportAgentReleaseResult describes the outcome of importing a single agent release binary.
type ImportAgentReleaseResult struct {
	ReleaseID uuid.UUID `json:"release_id"`
	AgentKind string    `json:"agent_kind,omitempty"`
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	SHA256    string    `json:"sha256"`
	Imported  bool      `json:"imported"`
	Skipped   bool      `json:"skipped"`
}

// AgentAutoDispatchResult describes the outcome of auto-dispatching an update to one online node.
type AgentAutoDispatchResult struct {
	NodeID  uuid.UUID `json:"node_id"`
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Version string    `json:"version,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// AgentReleaseImporter is implemented by *node.Handler to avoid import cycles.
type AgentReleaseImporter interface {
	ImportAgentRelease(ctx context.Context, in ImportAgentReleaseInput) (ImportAgentReleaseResult, error)
	DispatchLatestUpdateAll(ctx context.Context) ([]AgentAutoDispatchResult, error)
	DispatchLatestUpdateForNode(ctx context.Context, wsID, nodeID uuid.UUID, arch, currentVersion string) (bool, error)
}

// Options configures the sub-node agent OTA service defaults.
type Options struct {
	DefaultBaseURL    string
	AllowInsecureHTTP bool
	DefaultInterval   time.Duration
	MaxBinaryBytes    int64
}

// Settings reflects persisted singleton configuration in agent_ota_settings.
type Settings struct {
	UpdateBaseURL        string     `json:"update_base_url"`
	EffectiveBaseURL     string     `json:"effective_base_url"`
	AutoCheckEnabled     bool       `json:"auto_check_enabled"`
	CheckIntervalMinutes int        `json:"check_interval_minutes"`
	AutoSyncReleases     bool       `json:"auto_sync_releases"`
	AutoUpdateNodes      bool       `json:"auto_update_nodes"`
	UpdatedAt            *time.Time `json:"updated_at,omitempty"`
}

// SettingsPatch carries partial updates to agent_ota_settings.
type SettingsPatch struct {
	UpdateBaseURL        *string `json:"update_base_url"`
	AutoCheckEnabled     *bool   `json:"auto_check_enabled"`
	CheckIntervalMinutes *int    `json:"check_interval_minutes"`
	AutoSyncReleases     *bool   `json:"auto_sync_releases"`
	AutoUpdateNodes      *bool   `json:"auto_update_nodes"`
}

// SyncItem summarizes one architecture sync result.
type SyncItem struct {
	Key       string `json:"key"`
	AgentKind string `json:"agent_kind,omitempty"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	File      string `json:"file"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256,omitempty"`
	Status    string `json:"status"` // imported | skipped | failed
	Error     string `json:"error,omitempty"`
}

// SyncResult summarizes an agent release sync run.
type SyncResult struct {
	Version    string                    `json:"version"`
	SyncedAt   time.Time                 `json:"synced_at"`
	Items      []SyncItem                `json:"items"`
	Dispatched []AgentAutoDispatchResult `json:"dispatched,omitempty"`
}

// SyncProgress exposes live download/import progress while SyncAgents is running.
type SyncProgress struct {
	InProgress      bool       `json:"in_progress"`
	Version         string     `json:"version,omitempty"`
	Phase           string     `json:"phase,omitempty"` // fetching_manifest | downloading | importing | dispatching
	CurrentFile     string     `json:"current_file,omitempty"`
	CurrentKey      string     `json:"current_key,omitempty"`
	CompletedAssets int        `json:"completed_assets"`
	TotalAssets     int        `json:"total_assets"`
	DownloadedBytes int64      `json:"downloaded_bytes"`
	TotalBytes      int64      `json:"total_bytes"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
}

// StatusSnapshot is returned by GET /.../releases/ota and /api/v1/admin/agent-ota/status.
type StatusSnapshot struct {
	ServerVersion   string         `json:"server_version"`
	Settings        Settings       `json:"settings"`
	RemoteManifest  *AgentManifest `json:"remote_manifest,omitempty"`
	LastCheckedAt   *time.Time     `json:"last_checked_at,omitempty"`
	LastCheckError  string         `json:"last_check_error,omitempty"`
	LastSyncedAt    *time.Time     `json:"last_synced_at,omitempty"`
	LastSyncVersion string         `json:"last_sync_version,omitempty"`
	LastSyncResult  *SyncResult    `json:"last_sync_result,omitempty"`
	SyncProgress    *SyncProgress  `json:"sync_progress,omitempty"`
}

// Service manages sub-node agent release discovery, verified sync, and auto-OTA policy.
type Service struct {
	db       *db.Manager
	importer AgentReleaseImporter
	opts     Options

	syncMu sync.Mutex

	stateMu         sync.RWMutex
	remoteManifest  *AgentManifest
	lastCheckedAt   *time.Time
	lastCheckError  string
	lastSyncedAt    *time.Time
	lastSyncVersion string
	lastSyncResult  *SyncResult
	syncProgress    *SyncProgress
}

// NewService constructs a new sub-node agent OTA Service.
func NewService(dbMgr *db.Manager, importer AgentReleaseImporter, opts Options) *Service {
	if strings.TrimSpace(opts.DefaultBaseURL) == "" {
		opts.DefaultBaseURL = DefaultUpdateBaseURL
	}
	opts.DefaultBaseURL = strings.TrimRight(strings.TrimSpace(opts.DefaultBaseURL), "/")
	if opts.DefaultInterval <= 0 {
		opts.DefaultInterval = DefaultCheckIntervalMin * time.Minute
	}
	if opts.MaxBinaryBytes <= 0 {
		opts.MaxBinaryBytes = 64 << 20
	}
	return &Service{
		db:       dbMgr,
		importer: importer,
		opts:     opts,
	}
}

func (s *Service) defaultSettings() Settings {
	mins := int(s.opts.DefaultInterval / time.Minute)
	if mins < MinCheckIntervalMinutes {
		mins = MinCheckIntervalMinutes
	}
	if mins > MaxCheckIntervalMinutes {
		mins = MaxCheckIntervalMinutes
	}
	return Settings{
		UpdateBaseURL:        "",
		EffectiveBaseURL:     s.opts.DefaultBaseURL,
		AutoCheckEnabled:     true,
		CheckIntervalMinutes: mins,
		AutoSyncReleases:     true,
		AutoUpdateNodes:      false,
	}
}

func (s *Service) effectiveBaseURL(configured string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(configured), "/")
	if trimmed != "" {
		return trimmed
	}
	return s.opts.DefaultBaseURL
}

// LoadSettings reads the persisted singleton settings row (falling back to defaults if DB is unavailable).
func (s *Service) LoadSettings(ctx context.Context) (Settings, error) {
	def := s.defaultSettings()
	if s.db == nil || s.db.ActivePool() == nil {
		return def, nil
	}
	var st Settings
	var updatedAt time.Time
	err := s.db.QueryRow(ctx, `
		SELECT update_base_url, auto_check_enabled, check_interval_minutes,
		       auto_sync_releases, auto_update_nodes, updated_at
		FROM agent_ota_settings
		WHERE id = 1
	`).Scan(
		&st.UpdateBaseURL,
		&st.AutoCheckEnabled,
		&st.CheckIntervalMinutes,
		&st.AutoSyncReleases,
		&st.AutoUpdateNodes,
		&updatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return def, nil
		}
		return def, err
	}
	st.EffectiveBaseURL = s.effectiveBaseURL(st.UpdateBaseURL)
	st.UpdatedAt = &updatedAt
	return st, nil
}

// SaveSettings validates and persists partial updates to agent_ota_settings.
func (s *Service) SaveSettings(ctx context.Context, actorUserID *uuid.UUID, patch SettingsPatch) (Settings, error) {
	current, err := s.LoadSettings(ctx)
	if err != nil {
		return Settings{}, err
	}
	next := current
	if patch.UpdateBaseURL != nil {
		val := strings.TrimRight(strings.TrimSpace(*patch.UpdateBaseURL), "/")
		if val != "" {
			if err := ValidateRemoteURL(val, s.opts.AllowInsecureHTTP); err != nil {
				return Settings{}, fmt.Errorf("invalid update_base_url: %w", err)
			}
		}
		next.UpdateBaseURL = val
	}
	if patch.AutoCheckEnabled != nil {
		next.AutoCheckEnabled = *patch.AutoCheckEnabled
	}
	if patch.CheckIntervalMinutes != nil {
		mins := *patch.CheckIntervalMinutes
		if mins < MinCheckIntervalMinutes || mins > MaxCheckIntervalMinutes {
			return Settings{}, fmt.Errorf("check_interval_minutes must be between %d and %d", MinCheckIntervalMinutes, MaxCheckIntervalMinutes)
		}
		next.CheckIntervalMinutes = mins
	}
	if patch.AutoSyncReleases != nil {
		next.AutoSyncReleases = *patch.AutoSyncReleases
	}
	if patch.AutoUpdateNodes != nil {
		next.AutoUpdateNodes = *patch.AutoUpdateNodes
	}

	var updatedAt time.Time
	err = s.db.QueryRow(ctx, `
		INSERT INTO agent_ota_settings (
			id, update_base_url, auto_check_enabled, check_interval_minutes,
			auto_sync_releases, auto_update_nodes, updated_by, updated_at
		) VALUES (1, $1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (id) DO UPDATE SET
			update_base_url = EXCLUDED.update_base_url,
			auto_check_enabled = EXCLUDED.auto_check_enabled,
			check_interval_minutes = EXCLUDED.check_interval_minutes,
			auto_sync_releases = EXCLUDED.auto_sync_releases,
			auto_update_nodes = EXCLUDED.auto_update_nodes,
			updated_by = EXCLUDED.updated_by,
			updated_at = NOW()
		RETURNING updated_at
	`, next.UpdateBaseURL, next.AutoCheckEnabled, next.CheckIntervalMinutes,
		next.AutoSyncReleases, next.AutoUpdateNodes, actorUserID).Scan(&updatedAt)
	if err != nil {
		return Settings{}, err
	}
	next.EffectiveBaseURL = s.effectiveBaseURL(next.UpdateBaseURL)
	next.UpdatedAt = &updatedAt
	return next, nil
}

type publicURLCtxKey struct{}

// WithPublicURL attaches a request-derived public master URL to ctx for on-demand OTA dispatch.
func WithPublicURL(ctx context.Context, rawURL string) context.Context {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, publicURLCtxKey{}, trimmed)
}

// PublicURLFromContext retrieves a request-derived public master URL from ctx, if present.
func PublicURLFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(publicURLCtxKey{}).(string)
	return strings.TrimRight(strings.TrimSpace(v), "/")
}

// Status returns current master version, OTA settings, and cached check/sync state.
func (s *Service) Status(ctx context.Context) StatusSnapshot {
	settings, err := s.LoadSettings(ctx)
	if err != nil {
		slog.Warn("failed to load agent OTA settings", "err", err)
		settings = s.defaultSettings()
	}

	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	snap := StatusSnapshot{
		ServerVersion:   buildinfo.Version,
		Settings:        settings,
		LastCheckedAt:   s.lastCheckedAt,
		LastCheckError:  s.lastCheckError,
		LastSyncedAt:    s.lastSyncedAt,
		LastSyncVersion: s.lastSyncVersion,
	}
	if s.remoteManifest != nil {
		cp := *s.remoteManifest
		snap.RemoteManifest = &cp
	}
	if s.lastSyncResult != nil {
		cp := *s.lastSyncResult
		snap.LastSyncResult = &cp
	}
	if s.syncProgress != nil {
		cp := *s.syncProgress
		snap.SyncProgress = &cp
	}
	return snap
}

// CachedRemoteVersion returns the latest remote manifest version cached in memory, if any.
func (s *Service) CachedRemoteVersion() string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.remoteManifest == nil {
		return ""
	}
	return strings.TrimSpace(s.remoteManifest.Version)
}

// CachedRemoteVersionForArch returns the cached remote manifest version if an asset exists for gateway linux/<arch>.
func (s *Service) CachedRemoteVersionForArch(arch string) string {
	return s.CachedRemoteVersionForTarget(AgentKindGateway, "linux", arch)
}

// CachedRemoteVersionForTarget returns the cached remote manifest version if an asset exists for (agentKind, osName, arch).
func (s *Service) CachedRemoteVersionForTarget(agentKind, osName, arch string) string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.remoteManifest == nil {
		return ""
	}
	wantKind := NormalizeAgentKind(agentKind)
	wantOS := strings.ToLower(strings.TrimSpace(osName))
	if wantOS == "" {
		wantOS = "linux"
	}
	wantArch := strings.ToLower(strings.TrimSpace(arch))
	for key, asset := range s.remoteManifest.Assets {
		ak := NormalizeAgentKind(asset.AgentKind)
		if asset.AgentKind == "" && strings.HasPrefix(strings.ToLower(key), "compute-") {
			ak = AgentKindCompute
		}
		ao := strings.ToLower(strings.TrimSpace(asset.OS))
		aa := strings.ToLower(strings.TrimSpace(asset.Arch))
		if ak == wantKind && ao == wantOS && aa == wantArch {
			return strings.TrimSpace(s.remoteManifest.Version)
		}
	}
	return ""
}

// LastCheckedAt returns the timestamp of the last remote manifest check, if any.
func (s *Service) LastCheckedAt() *time.Time {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.lastCheckedAt == nil {
		return nil
	}
	cp := *s.lastCheckedAt
	return &cp
}

// LastCheckError returns the error from the most recent remote manifest check, if any.
func (s *Service) LastCheckError() string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.lastCheckError
}

// CheckNow fetches agent-manifest.json from the configured effective update base URL.
func (s *Service) CheckNow(ctx context.Context) (StatusSnapshot, error) {
	settings, err := s.LoadSettings(ctx)
	if err != nil {
		return s.Status(ctx), err
	}
	baseURL := s.effectiveBaseURL(settings.UpdateBaseURL)
	manifest, fetchErr := fetchAgentManifest(baseURL, s.opts.AllowInsecureHTTP, defaultManifestFetchTimout)
	now := time.Now().UTC()

	s.stateMu.Lock()
	s.lastCheckedAt = &now
	if fetchErr != nil {
		s.lastCheckError = fetchErr.Error()
	} else {
		s.lastCheckError = ""
		s.remoteManifest = &manifest
	}
	s.stateMu.Unlock()

	return s.Status(ctx), fetchErr
}

type syncTarget struct {
	agentKind string
	osName    string
	arch      string
	keys      []string // preferred manifest key order
}

var defaultSyncTargets = []syncTarget{
	{AgentKindGateway, "linux", "amd64", []string{"gateway-linux-amd64", "linux-amd64"}},
	{AgentKindGateway, "linux", "arm64", []string{"gateway-linux-arm64", "linux-arm64"}},
	{AgentKindCompute, "linux", "amd64", []string{"compute-linux-amd64"}},
	{AgentKindCompute, "linux", "arm64", []string{"compute-linux-arm64"}},
	{AgentKindCompute, "windows", "amd64", []string{"compute-windows-amd64"}},
}

func resolveManifestAssetForTarget(assets map[string]AgentAsset, t syncTarget) (string, AgentAsset, bool) {
	for _, k := range t.keys {
		if asset, ok := assets[k]; ok {
			if NormalizeAgentKind(asset.AgentKind) != t.agentKind {
				continue
			}
			return k, asset, true
		}
	}
	for k, asset := range assets {
		if NormalizeAgentKind(asset.AgentKind) == t.agentKind &&
			strings.ToLower(strings.TrimSpace(asset.OS)) == t.osName &&
			strings.ToLower(strings.TrimSpace(asset.Arch)) == t.arch {
			return k, asset, true
		}
	}
	return "", AgentAsset{}, false
}

func (s *Service) setSyncProgress(p *SyncProgress) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.syncProgress = p
}

func (s *Service) updateSyncProgress(fn func(p *SyncProgress)) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.syncProgress == nil {
		return
	}
	fn(s.syncProgress)
}

// SyncAgents downloads verified gateway and compute agent binaries from agent-manifest.json
// and imports them into node_releases, optionally dispatching updates to online auto-update nodes.
func (s *Service) SyncAgents(ctx context.Context, dispatchOnline bool, actorUserID *uuid.UUID) (SyncResult, error) {
	if s.importer == nil {
		return SyncResult{}, errors.New("agent release importer is not configured")
	}
	if !s.syncMu.TryLock() {
		return SyncResult{}, errors.New("an agent release sync is already in progress")
	}
	defer s.syncMu.Unlock()

	startedAt := time.Now().UTC()
	s.setSyncProgress(&SyncProgress{
		InProgress: true,
		Phase:      "fetching_manifest",
		StartedAt:  &startedAt,
	})
	defer s.setSyncProgress(nil)

	settings, err := s.LoadSettings(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	baseURL := s.effectiveBaseURL(settings.UpdateBaseURL)
	manifest, err := fetchAgentManifest(baseURL, s.opts.AllowInsecureHTTP, defaultManifestFetchTimout)
	if err != nil {
		now := time.Now().UTC()
		s.stateMu.Lock()
		s.lastCheckedAt = &now
		s.lastCheckError = err.Error()
		s.stateMu.Unlock()
		return SyncResult{}, err
	}

	now := time.Now().UTC()
	s.stateMu.Lock()
	s.lastCheckedAt = &now
	s.lastCheckError = ""
	s.remoteManifest = &manifest
	s.stateMu.Unlock()

	result := SyncResult{
		Version:  manifest.Version,
		SyncedAt: now,
		Items:    make([]SyncItem, 0, len(manifest.Assets)),
	}

	var firstErr error
	allSucceeded := true
	importedOrSkipped := 0

	totalAssets := 0
	for _, target := range defaultSyncTargets {
		if _, _, ok := resolveManifestAssetForTarget(manifest.Assets, target); ok {
			totalAssets++
		}
	}
	s.updateSyncProgress(func(p *SyncProgress) {
		p.Version = manifest.Version
		p.TotalAssets = totalAssets
	})

	completedAssets := 0
	for _, target := range defaultSyncTargets {
		key, asset, ok := resolveManifestAssetForTarget(manifest.Assets, target)
		if !ok {
			continue
		}
		item := SyncItem{
			Key:       key,
			AgentKind: target.agentKind,
			OS:        strings.ToLower(strings.TrimSpace(asset.OS)),
			Arch:      strings.ToLower(strings.TrimSpace(asset.Arch)),
			File:      path.Base(strings.TrimSpace(asset.File)),
			Version:   manifest.Version,
		}
		if item.OS == "" {
			item.OS = target.osName
		}
		if item.Arch == "" {
			item.Arch = target.arch
		}
		downloadURL := strings.TrimSpace(asset.URL)
		if downloadURL == "" && item.File != "" {
			downloadURL = baseURL + "/" + item.File
		}
		// When a custom mirror URL is configured, always fetch flat assets from that mirror.
		if strings.TrimSpace(settings.UpdateBaseURL) != "" && item.File != "" {
			downloadURL = baseURL + "/" + item.File
		}

		maxBytes := s.opts.MaxBinaryBytes
		if target.agentKind == AgentKindCompute && maxBytes < defaultComputeMaxBinaryBytes {
			maxBytes = defaultComputeMaxBinaryBytes
		}

		s.updateSyncProgress(func(p *SyncProgress) {
			p.Phase = "downloading"
			p.CurrentKey = key
			p.CurrentFile = item.File
			p.CompletedAssets = completedAssets
			p.DownloadedBytes = 0
			p.TotalBytes = asset.SizeBytes
		})

		data, actualSHA, dlErr := downloadVerifiedAssetWithProgress(
			downloadURL,
			baseURL,
			asset.SizeBytes,
			asset.SHA256,
			maxBytes,
			s.opts.AllowInsecureHTTP,
			defaultAssetFetchTimeout,
			func(downloaded, total int64) {
				s.updateSyncProgress(func(p *SyncProgress) {
					p.DownloadedBytes = downloaded
					if total > 0 {
						p.TotalBytes = total
					}
				})
			},
		)
		if dlErr != nil {
			item.Status = "failed"
			item.Error = dlErr.Error()
			result.Items = append(result.Items, item)
			allSucceeded = false
			if firstErr == nil {
				firstErr = dlErr
			}
			completedAssets++
			continue
		}

		s.updateSyncProgress(func(p *SyncProgress) {
			p.Phase = "importing"
		})

		impRes, impErr := s.importer.ImportAgentRelease(ctx, ImportAgentReleaseInput{
			AgentKind:    target.agentKind,
			Version:      manifest.Version,
			OS:           item.OS,
			Arch:         item.Arch,
			Filename:     item.File,
			Data:         data,
			SHA256:       actualSHA,
			ReleaseNotes: manifest.ReleaseNotes,
			IsLatest:     true,
			ActorUserID:  actorUserID,
		})
		if impErr != nil {
			item.Status = "failed"
			item.SHA256 = actualSHA
			item.Error = impErr.Error()
			result.Items = append(result.Items, item)
			allSucceeded = false
			if firstErr == nil {
				firstErr = impErr
			}
			completedAssets++
			continue
		}

		item.SHA256 = impRes.SHA256
		if impRes.Skipped {
			item.Status = "skipped"
		} else {
			item.Status = "imported"
		}
		importedOrSkipped++
		result.Items = append(result.Items, item)
		completedAssets++
	}

	if importedOrSkipped == 0 && firstErr == nil {
		firstErr = errors.New("agent-manifest.json contains no supported agent assets")
		allSucceeded = false
	}

	if dispatchOnline && importedOrSkipped > 0 {
		s.updateSyncProgress(func(p *SyncProgress) {
			p.Phase = "dispatching"
			p.CompletedAssets = completedAssets
		})
		dispatched, dispErr := s.importer.DispatchLatestUpdateAll(ctx)
		if dispErr != nil {
			slog.Warn("agent OTA auto-dispatch failed", "err", dispErr)
			if firstErr == nil {
				firstErr = dispErr
			}
		} else {
			result.Dispatched = dispatched
		}
	}

	s.stateMu.Lock()
	s.lastSyncedAt = &now
	if allSucceeded && importedOrSkipped > 0 {
		s.lastSyncVersion = manifest.Version
	}
	cp := result
	s.lastSyncResult = &cp
	s.stateMu.Unlock()

	return result, firstErr
}

// HandleNodeConnected checks whether a freshly connected node should be automatically upgraded.
func (s *Service) HandleNodeConnected(ctx context.Context, wsID, nodeID uuid.UUID, arch, currentVersion string) {
	if s.importer == nil {
		return
	}
	settings, err := s.LoadSettings(ctx)
	if err != nil || !settings.AutoUpdateNodes {
		return
	}
	if _, err := s.importer.DispatchLatestUpdateForNode(ctx, wsID, nodeID, arch, currentVersion); err != nil {
		slog.Debug("auto-update dispatch on node connect skipped/failed", "node_id", nodeID, "err", err)
	}
}

// MarkSyncedVersion records an already-seeded bundled agent release version so the
// scheduler does not redundantly re-download the same version from the remote origin.
func (s *Service) MarkSyncedVersion(version string) {
	v := strings.TrimSpace(version)
	if v == "" {
		return
	}
	now := time.Now().UTC()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.lastSyncVersion == "" || IsNewer(v, s.lastSyncVersion) {
		s.lastSyncVersion = v
		if s.lastSyncedAt == nil {
			s.lastSyncedAt = &now
		}
	}
}

// StartScheduler periodically checks for new agent releases, syncs binaries, and dispatches updates.
func (s *Service) StartScheduler(ctx context.Context) {
	timer := time.NewTimer(initialSchedulerDelay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		nextWait := s.runScheduledCycle(ctx)
		timer.Reset(nextWait)
	}
}

func (s *Service) runScheduledCycle(ctx context.Context) time.Duration {
	settings, err := s.LoadSettings(ctx)
	if err != nil {
		slog.Warn("agent OTA scheduler failed to load settings", "err", err)
		return s.opts.DefaultInterval
	}
	interval := time.Duration(settings.CheckIntervalMinutes) * time.Minute
	if interval < MinCheckIntervalMinutes*time.Minute {
		interval = MinCheckIntervalMinutes * time.Minute
	}
	if !settings.AutoCheckEnabled {
		return interval
	}

	snap, checkErr := s.CheckNow(ctx)
	if checkErr != nil {
		slog.Warn("agent OTA scheduled check failed", "err", checkErr)
		return interval
	}
	if snap.RemoteManifest == nil || !settings.AutoSyncReleases {
		return interval
	}

	remoteVer := snap.RemoteManifest.Version
	needsSync := snap.LastSyncVersion == "" || IsNewer(remoteVer, snap.LastSyncVersion)
	if !needsSync {
		return interval
	}

	slog.Info("new agent release detected; starting automatic sync", "version", remoteVer, "auto_dispatch", settings.AutoUpdateNodes)
	if _, syncErr := s.SyncAgents(ctx, settings.AutoUpdateNodes, nil); syncErr != nil {
		slog.Warn("agent OTA scheduled sync completed with errors", "version", remoteVer, "err", syncErr)
	}
	return interval
}
