package storage

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const defaultPollInterval = 30 * time.Second

// ManagerConfig configures a DynamicManager instance.
type ManagerConfig struct {
	Repo                 SettingsRepo
	LocalRoot            string
	SigningSecret        string
	AllowPrivateEndpoint bool
	Redis                *redis.Client
	PollInterval         time.Duration
	Logger               *slog.Logger
	S3HTTPClient         *http.Client // Optional override (primarily for tests)
	SkipProbeOnSave      bool         // Optional override (primarily for tests)
}

type runtimeSnapshot struct {
	writeEnabled bool
	keyPrefix    string
	bucket       string
	settings     PublicSettings
	stored       StoredSettings
	accessKey    string
	secretKey    string
	cdnAuthKey   string
	s3           *S3Store
	signer       *EdgeOneSigner
	updatedAt    time.Time
	epoch        uint64
}

// DynamicManager implements Service with atomic hot-switching, read-only S3 fallback
// when disabled, Redis pub/sub propagation, 30s DB updated_at polling, and pluggable
// UsageProvider reporting.
type DynamicManager struct {
	repo                 SettingsRepo
	local                *LocalDriver
	signingSecret        string
	allowPrivateEndpoint bool
	redis                *redis.Client
	pollInterval         time.Duration
	logger               *slog.Logger
	s3HTTPClient         *http.Client
	skipProbeOnSave      bool

	snap      atomic.Pointer[runtimeSnapshot]
	epoch     atomic.Uint64
	saveMu    sync.Mutex
	provMu    sync.RWMutex
	providers []UsageProvider
	syncOnce  sync.Once
}

// NewDynamicManager initializes a DynamicManager with local storage ready immediately.
// Call Reload(ctx) to load persisted S3/EdgeOne settings from the database.
func NewDynamicManager(cfg ManagerConfig) (*DynamicManager, error) {
	if cfg.LocalRoot == "" {
		return nil, invalidSettingsError("LocalRoot is required")
	}
	local, err := NewLocalDriver(cfg.LocalRoot)
	if err != nil {
		return nil, err
	}
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	m := &DynamicManager{
		repo:                 cfg.Repo,
		local:                local,
		signingSecret:        cfg.SigningSecret,
		allowPrivateEndpoint: cfg.AllowPrivateEndpoint,
		redis:                cfg.Redis,
		pollInterval:         pollInterval,
		logger:               logger,
		s3HTTPClient:         cfg.S3HTTPClient,
		skipProbeOnSave:      cfg.SkipProbeOnSave,
	}

	def := DefaultStoredSettings()
	m.snap.Store(&runtimeSnapshot{
		writeEnabled: false,
		settings:     toPublicSettings(def, "", "", ""),
		stored:       def,
		epoch:        m.epoch.Add(1),
	})
	return m, nil
}

// LocalDriver exposes the underlying local filesystem driver (e.g. for migrations).
func (m *DynamicManager) LocalDriver() *LocalDriver {
	return m.local
}

// RegisterUsageProvider registers a business module's S3 object usage reporter.
func (m *DynamicManager) RegisterUsageProvider(p UsageProvider) {
	if p == nil {
		return
	}
	m.provMu.Lock()
	defer m.provMu.Unlock()
	m.providers = append(m.providers, p)
}

// UsageSummary returns S3 object counts reported by all registered UsageProviders.
func (m *DynamicManager) UsageSummary(ctx context.Context) (map[string]int64, error) {
	m.provMu.RLock()
	provs := make([]UsageProvider, len(m.providers))
	copy(provs, m.providers)
	m.provMu.RUnlock()

	bucket := m.CurrentBucket()
	out := make(map[string]int64, len(provs))
	var firstErr error
	for _, p := range provs {
		cnt, err := p.CountS3Objects(ctx, bucket)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("usage provider %s: %w", p.Name(), err)
			}
			continue
		}
		out[p.Name()] = cnt
	}
	return out, firstErr
}

func (m *DynamicManager) currentSnap() *runtimeSnapshot {
	return m.snap.Load()
}

func (m *DynamicManager) BuildKey(spec KeySpec) (string, error) {
	return BuildKey(m.currentSnap().keyPrefix, spec)
}

func (m *DynamicManager) Mode() string {
	if m.IsWriteS3() {
		return BackendS3
	}
	return BackendLocal
}

func (m *DynamicManager) IsWriteS3() bool {
	s := m.currentSnap()
	return s.writeEnabled && s.s3 != nil
}

func (m *DynamicManager) HasReadableS3() bool {
	return m.currentSnap().s3 != nil
}

func (m *DynamicManager) CurrentBucket() string {
	return m.currentSnap().bucket
}

func (m *DynamicManager) CurrentSettings() PublicSettings {
	return m.currentSnap().settings
}

func (m *DynamicManager) resolveReadDriver(snap *runtimeSnapshot, ref ObjectRef) (ObjectDriver, error) {
	backend := strings.ToLower(strings.TrimSpace(ref.Backend))
	if backend == "" || backend == BackendLocal {
		return m.local, nil
	}
	if backend != BackendS3 {
		return nil, invalidKeyError("unsupported storage backend: " + ref.Backend)
	}
	if snap.s3 == nil {
		return nil, ErrNotConfigured
	}
	if ref.Bucket != "" && snap.bucket != "" && ref.Bucket != snap.bucket {
		return nil, bucketMismatchError(ref.Bucket, snap.bucket)
	}
	return snap.s3, nil
}

func (m *DynamicManager) PutObject(ctx context.Context, key string, r io.Reader, opts PutOptions) (ObjectRef, int64, error) {
	snap := m.currentSnap()
	if snap.writeEnabled && snap.s3 != nil {
		n, err := snap.s3.Put(ctx, key, r, opts)
		if err != nil {
			return ObjectRef{}, 0, err
		}
		return ObjectRef{
			Backend: BackendS3,
			Bucket:  snap.bucket,
			Key:     key,
		}, n, nil
	}
	n, err := m.local.Put(ctx, key, r, opts)
	if err != nil {
		return ObjectRef{}, 0, err
	}
	return ObjectRef{
		Backend: BackendLocal,
		Key:     key,
	}, n, nil
}

func (m *DynamicManager) OpenObject(ctx context.Context, ref ObjectRef) (io.ReadCloser, error) {
	drv, err := m.resolveReadDriver(m.currentSnap(), ref)
	if err != nil {
		return nil, err
	}
	return drv.Open(ctx, ref.Key)
}

func (m *DynamicManager) HeadObject(ctx context.Context, ref ObjectRef) (HeadResult, error) {
	drv, err := m.resolveReadDriver(m.currentSnap(), ref)
	if err != nil {
		return HeadResult{}, err
	}
	return drv.Head(ctx, ref.Key)
}

func (m *DynamicManager) DeleteObject(ctx context.Context, ref ObjectRef) error {
	drv, err := m.resolveReadDriver(m.currentSnap(), ref)
	if err != nil {
		return err
	}
	return drv.Delete(ctx, ref.Key)
}

func (m *DynamicManager) DeletePrefix(ctx context.Context, refPrefix ObjectRef) (int, error) {
	drv, err := m.resolveReadDriver(m.currentSnap(), refPrefix)
	if err != nil {
		return 0, err
	}
	return drv.DeletePrefix(ctx, refPrefix.Key)
}

func (m *DynamicManager) requireWriteS3(snap *runtimeSnapshot) (*S3Store, error) {
	if !snap.writeEnabled || snap.s3 == nil {
		return nil, ErrNotConfigured
	}
	return snap.s3, nil
}

func (m *DynamicManager) PresignUpload(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error) {
	snap := m.currentSnap()
	s3Store, err := m.requireWriteS3(snap)
	if err != nil {
		return "", time.Time{}, err
	}
	if opts.TTL <= 0 && snap.stored.UploadURLTTLSec > 0 {
		opts.TTL = time.Duration(snap.stored.UploadURLTTLSec) * time.Second
	}
	return s3Store.PresignPut(ctx, key, opts)
}

func (m *DynamicManager) CreateMultipart(ctx context.Context, key string, opts PresignOptions) (string, error) {
	s3Store, err := m.requireWriteS3(m.currentSnap())
	if err != nil {
		return "", err
	}
	return s3Store.CreateMultipartUpload(ctx, key, opts)
}

func (m *DynamicManager) PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, ttl time.Duration) (string, error) {
	snap := m.currentSnap()
	s3Store, err := m.requireWriteS3(snap)
	if err != nil {
		return "", err
	}
	if ttl <= 0 && snap.stored.UploadURLTTLSec > 0 {
		ttl = time.Duration(snap.stored.UploadURLTTLSec) * time.Second
	}
	return s3Store.PresignUploadPart(ctx, key, uploadID, partNumber, ttl)
}

func (m *DynamicManager) CompleteMultipart(ctx context.Context, key, uploadID string, parts []CompletedPart) error {
	s3Store, err := m.requireWriteS3(m.currentSnap())
	if err != nil {
		return err
	}
	return s3Store.CompleteMultipartUpload(ctx, key, uploadID, parts)
}

func (m *DynamicManager) AbortMultipart(ctx context.Context, key, uploadID string) error {
	s3Store, err := m.requireWriteS3(m.currentSnap())
	if err != nil {
		return err
	}
	return s3Store.AbortMultipartUpload(ctx, key, uploadID)
}

func (m *DynamicManager) SignDownloadURL(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error) {
	snap := m.currentSnap()
	backend := strings.ToLower(strings.TrimSpace(ref.Backend))
	if backend == "" || backend == BackendLocal {
		return "", time.Time{}, ErrUnsupportedOperation
	}
	if backend != BackendS3 {
		return "", time.Time{}, invalidKeyError("unsupported storage backend: " + ref.Backend)
	}
	if snap.s3 == nil {
		return "", time.Time{}, ErrNotConfigured
	}
	if ref.Bucket != "" && snap.bucket != "" && ref.Bucket != snap.bucket {
		return "", time.Time{}, bucketMismatchError(ref.Bucket, snap.bucket)
	}
	if opts.TTL <= 0 && snap.stored.CDNURLTTLSec > 0 {
		opts.TTL = time.Duration(snap.stored.CDNURLTTLSec) * time.Second
	}
	if snap.signer != nil {
		return snap.signer.SignURL(ref.Key, opts)
	}
	return snap.s3.PresignGet(ctx, ref.Key, opts)
}

func (m *DynamicManager) PresignOriginGet(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error) {
	snap := m.currentSnap()
	backend := strings.ToLower(strings.TrimSpace(ref.Backend))
	if backend != BackendS3 {
		return "", time.Time{}, ErrUnsupportedOperation
	}
	if snap.s3 == nil {
		return "", time.Time{}, ErrNotConfigured
	}
	if ref.Bucket != "" && snap.bucket != "" && ref.Bucket != snap.bucket {
		return "", time.Time{}, bucketMismatchError(ref.Bucket, snap.bucket)
	}
	if opts.TTL <= 0 && snap.stored.CDNURLTTLSec > 0 {
		opts.TTL = time.Duration(snap.stored.CDNURLTTLSec) * time.Second
	}
	return snap.s3.PresignGet(ctx, ref.Key, opts)
}

func (m *DynamicManager) ModerationEnabled() bool {
	s := m.currentSnap()
	return s.writeEnabled && s.s3 != nil && s.stored.ModerationEnabled && s.stored.Provider == ProviderCOS
}

func (m *DynamicManager) ModerateImage(ctx context.Context, ref ObjectRef) (ModerationResult, error) {
	snap := m.currentSnap()
	if !snap.writeEnabled || snap.s3 == nil || !snap.stored.ModerationEnabled || snap.stored.Provider != ProviderCOS {
		return ModerationResult{Allowed: true, Skipped: true}, nil
	}
	if strings.ToLower(strings.TrimSpace(ref.Backend)) != BackendS3 {
		return ModerationResult{Allowed: true, Skipped: true}, nil
	}
	if ref.Bucket != "" && snap.bucket != "" && ref.Bucket != snap.bucket {
		return ModerationResult{Allowed: false}, bucketMismatchError(ref.Bucket, snap.bucket)
	}

	return callCOSImageModeration(ctx, ciModerationConfig{
		Endpoint:             snap.stored.Endpoint,
		Region:               snap.stored.Region,
		Bucket:               snap.bucket,
		ForcePathStyle:       snap.stored.ForcePathStyle,
		AccessKeyID:          snap.accessKey,
		SecretAccessKey:      snap.secretKey,
		BizType:              snap.stored.ModerationBizType,
		BlockSuspect:         snap.stored.ModerationBlockSuspect,
		FailOpen:             snap.stored.ModerationFailOpen,
		Timeout:              time.Duration(snap.stored.ModerationTimeoutSec) * time.Second,
		AllowPrivateEndpoint: m.allowPrivateEndpoint,
		HTTPClient:           m.s3HTTPClient,
		Logger:               m.logger,
	}, ref.Key)
}

func (m *DynamicManager) TestModeration(ctx context.Context, candidate *SettingsInput) (*ModerationTestResult, error) {
	start := time.Now()
	snap := m.currentSnap()

	var input SettingsInput
	if candidate != nil {
		input = *candidate
	}
	merged, ak, sk, cdnKey := m.mergeSettings(snap.stored, snap.accessKey, snap.secretKey, snap.cdnAuthKey, input)
	merged.Enabled = true
	merged.ModerationEnabled = true

	if err := validateStoredSettings(&merged, ak, sk, cdnKey, m.allowPrivateEndpoint); err != nil {
		return &ModerationTestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}, nil
	}

	s3Store, err := NewS3Store(S3Config{
		Provider:             merged.Provider,
		Endpoint:             merged.Endpoint,
		Region:               merged.Region,
		Bucket:               merged.Bucket,
		ForcePathStyle:       merged.ForcePathStyle,
		AccessKeyID:          ak,
		SecretAccessKey:      sk,
		AllowPrivateEndpoint: m.allowPrivateEndpoint,
		HTTPClient:           m.s3HTTPClient,
	})
	if err != nil {
		return &ModerationTestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}, nil
	}

	return runModerationProbe(ctx, s3Store, ciModerationConfig{
		Endpoint:             merged.Endpoint,
		Region:               merged.Region,
		Bucket:               merged.Bucket,
		ForcePathStyle:       merged.ForcePathStyle,
		AccessKeyID:          ak,
		SecretAccessKey:      sk,
		BizType:              merged.ModerationBizType,
		BlockSuspect:         merged.ModerationBlockSuspect,
		FailOpen:             false,
		Timeout:              time.Duration(merged.ModerationTimeoutSec) * time.Second,
		AllowPrivateEndpoint: m.allowPrivateEndpoint,
		HTTPClient:           m.s3HTTPClient,
		Logger:               m.logger,
		ForceStrict:          true,
	}, merged.KeyPrefix)
}

func (m *DynamicManager) mergeSettings(base StoredSettings, baseAK, baseSK, baseCDNKey string, input SettingsInput) (merged StoredSettings, ak, sk, cdnKey string) {
	merged = base
	ak, sk, cdnKey = baseAK, baseSK, baseCDNKey

	if input.Enabled != nil {
		merged.Enabled = *input.Enabled
	}
	if input.Provider != nil {
		merged.Provider = *input.Provider
	}
	if input.Endpoint != nil {
		merged.Endpoint = *input.Endpoint
	}
	if input.Region != nil {
		merged.Region = *input.Region
	}
	if input.Bucket != nil {
		merged.Bucket = *input.Bucket
	}
	if input.KeyPrefix != nil {
		merged.KeyPrefix = *input.KeyPrefix
	}
	if input.ForcePathStyle != nil {
		merged.ForcePathStyle = *input.ForcePathStyle
	}
	if input.CDNBaseURL != nil {
		merged.CDNBaseURL = *input.CDNBaseURL
	}
	if input.CDNAuthMode != nil {
		merged.CDNAuthMode = *input.CDNAuthMode
	}
	if input.CDNAuthParam != nil {
		merged.CDNAuthParam = *input.CDNAuthParam
	}
	if input.CDNTsParam != nil {
		merged.CDNTsParam = *input.CDNTsParam
	}
	if input.CDNURLTTLSec != nil {
		merged.CDNURLTTLSec = *input.CDNURLTTLSec
	}
	if input.UploadURLTTLSec != nil {
		merged.UploadURLTTLSec = *input.UploadURLTTLSec
	}
	if input.OutputArchiveEnabled != nil {
		merged.OutputArchiveEnabled = *input.OutputArchiveEnabled
	}
	if input.OutputMaxArchiveMB != nil {
		merged.OutputMaxArchiveMB = *input.OutputMaxArchiveMB
	}
	if input.OutputMaxArchiveFiles != nil {
		merged.OutputMaxArchiveFiles = *input.OutputMaxArchiveFiles
	}
	if input.RetentionDays != nil {
		merged.RetentionDays = *input.RetentionDays
	}
	if input.ModerationEnabled != nil {
		merged.ModerationEnabled = *input.ModerationEnabled
	}
	if input.ModerationBizType != nil {
		merged.ModerationBizType = *input.ModerationBizType
	}
	if input.ModerationBlockSuspect != nil {
		merged.ModerationBlockSuspect = *input.ModerationBlockSuspect
	}
	if input.ModerationFailOpen != nil {
		merged.ModerationFailOpen = *input.ModerationFailOpen
	}
	if input.ModerationTimeoutSec != nil {
		merged.ModerationTimeoutSec = *input.ModerationTimeoutSec
	}

	// Empty secret strings preserve existing values; only explicit clear_* flags wipe them.
	if input.ClearAccessKey != nil && *input.ClearAccessKey {
		ak = ""
	} else if input.AccessKeyID != nil && strings.TrimSpace(*input.AccessKeyID) != "" {
		ak = strings.TrimSpace(*input.AccessKeyID)
	}
	if input.ClearSecretKey != nil && *input.ClearSecretKey {
		sk = ""
	} else if input.SecretAccessKey != nil && strings.TrimSpace(*input.SecretAccessKey) != "" {
		sk = strings.TrimSpace(*input.SecretAccessKey)
	}
	if input.ClearCDNAuthKey != nil && *input.ClearCDNAuthKey {
		cdnKey = ""
	} else if input.CDNAuthKey != nil && strings.TrimSpace(*input.CDNAuthKey) != "" {
		cdnKey = strings.TrimSpace(*input.CDNAuthKey)
	}
	return merged, ak, sk, cdnKey
}

func (m *DynamicManager) buildSnapshot(stored StoredSettings, ak, sk, cdnKey string) (*runtimeSnapshot, error) {
	var (
		s3Store *S3Store
		signer  *EdgeOneSigner
		err     error
	)
	hasCreds := strings.TrimSpace(stored.Bucket) != "" &&
		strings.TrimSpace(stored.Region) != "" &&
		strings.TrimSpace(ak) != "" &&
		strings.TrimSpace(sk) != ""

	// Keep S3Store/EdgeOneSigner available for read-only fallback even when enabled == false.
	if hasCreds {
		s3Store, err = NewS3Store(S3Config{
			Provider:             stored.Provider,
			Endpoint:             stored.Endpoint,
			Region:               stored.Region,
			Bucket:               stored.Bucket,
			ForcePathStyle:       stored.ForcePathStyle,
			AccessKeyID:          ak,
			SecretAccessKey:      sk,
			AllowPrivateEndpoint: m.allowPrivateEndpoint,
			HTTPClient:           m.s3HTTPClient,
		})
		if err != nil {
			return nil, err
		}
	}

	if (stored.CDNAuthMode == CDNAuthModeEdgeOneTypeA || stored.CDNAuthMode == CDNAuthModeEdgeOneTypeD) &&
		strings.TrimSpace(stored.CDNBaseURL) != "" && strings.TrimSpace(cdnKey) != "" {
		signer, err = NewEdgeOneSigner(EdgeOneConfig{
			BaseURL:              stored.CDNBaseURL,
			AuthMode:             stored.CDNAuthMode,
			AuthKey:              cdnKey,
			AuthParam:            stored.CDNAuthParam,
			TsParam:              stored.CDNTsParam,
			DefaultTTL:           time.Duration(stored.CDNURLTTLSec) * time.Second,
			AllowPrivateEndpoint: m.allowPrivateEndpoint,
		})
		if err != nil {
			return nil, err
		}
	}

	return &runtimeSnapshot{
		writeEnabled: stored.Enabled && s3Store != nil,
		keyPrefix:    stored.KeyPrefix,
		bucket:       stored.Bucket,
		settings:     toPublicSettings(stored, ak, sk, cdnKey),
		stored:       stored,
		accessKey:    ak,
		secretKey:    sk,
		cdnAuthKey:   cdnKey,
		s3:           s3Store,
		signer:       signer,
		updatedAt:    stored.UpdatedAt,
		epoch:        m.epoch.Add(1),
	}, nil
}

func (m *DynamicManager) loadAndDecrypt(ctx context.Context) (StoredSettings, string, string, string, error) {
	if m.repo == nil {
		def := DefaultStoredSettings()
		return def, "", "", "", nil
	}
	stored, err := m.repo.Load(ctx)
	if err != nil {
		return StoredSettings{}, "", "", "", err
	}
	ak, err := DecryptSecret(m.signingSecret, stored.AccessKeyIDEnc)
	if err != nil {
		return StoredSettings{}, "", "", "", fmt.Errorf("decrypt access_key_id: %w", err)
	}
	sk, err := DecryptSecret(m.signingSecret, stored.SecretAccessKeyEnc)
	if err != nil {
		return StoredSettings{}, "", "", "", fmt.Errorf("decrypt secret_access_key: %w", err)
	}
	cdnKey, err := DecryptSecret(m.signingSecret, stored.CDNAuthKeyEnc)
	if err != nil {
		return StoredSettings{}, "", "", "", fmt.Errorf("decrypt cdn_auth_key: %w", err)
	}
	return *stored, ak, sk, cdnKey, nil
}

func (m *DynamicManager) Reload(ctx context.Context) error {
	stored, ak, sk, cdnKey, err := m.loadAndDecrypt(ctx)
	if err != nil {
		return err
	}
	if err := validateStoredSettings(&stored, ak, sk, cdnKey, m.allowPrivateEndpoint); err != nil {
		return err
	}
	snap, err := m.buildSnapshot(stored, ak, sk, cdnKey)
	if err != nil {
		return err
	}
	m.snap.Store(snap)
	return nil
}

func (m *DynamicManager) TestConnection(ctx context.Context, candidate SettingsInput) (*TestResult, error) {
	start := time.Now()
	snap := m.currentSnap()

	merged, ak, sk, cdnKey := m.mergeSettings(snap.stored, snap.accessKey, snap.secretKey, snap.cdnAuthKey, candidate)
	// Force validation of required S3 credentials when running a connectivity test.
	merged.Enabled = true
	if err := validateStoredSettings(&merged, ak, sk, cdnKey, m.allowPrivateEndpoint); err != nil {
		return &TestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}, nil
	}

	s3Store, err := NewS3Store(S3Config{
		Provider:             merged.Provider,
		Endpoint:             merged.Endpoint,
		Region:               merged.Region,
		Bucket:               merged.Bucket,
		ForcePathStyle:       merged.ForcePathStyle,
		AccessKeyID:          ak,
		SecretAccessKey:      sk,
		AllowPrivateEndpoint: m.allowPrivateEndpoint,
		HTTPClient:           m.s3HTTPClient,
	})
	if err != nil {
		return &TestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}, nil
	}

	bucketOK, phdOK, err := s3Store.Probe(ctx, merged.KeyPrefix)
	res := &TestResult{
		OK:              err == nil && bucketOK && phdOK,
		BucketReachable: bucketOK,
		PutHeadDeleteOK: phdOK,
		LatencyMS:       time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}

	if merged.CDNAuthMode == CDNAuthModeEdgeOneTypeA || merged.CDNAuthMode == CDNAuthModeEdgeOneTypeD {
		signer, err := NewEdgeOneSigner(EdgeOneConfig{
			BaseURL:              merged.CDNBaseURL,
			AuthMode:             merged.CDNAuthMode,
			AuthKey:              cdnKey,
			AuthParam:            merged.CDNAuthParam,
			TsParam:              merged.CDNTsParam,
			DefaultTTL:           time.Duration(merged.CDNURLTTLSec) * time.Second,
			AllowPrivateEndpoint: m.allowPrivateEndpoint,
		})
		if err != nil {
			res.OK = false
			res.Error = err.Error()
			return res, nil
		}
		sampleKey := "attachments/other/00000000-0000-0000-0000-000000000000/2026/01/probe.txt"
		if merged.KeyPrefix != "" {
			sampleKey = merged.KeyPrefix + "/" + sampleKey
		}
		if u, _, err := signer.SignURL(sampleKey, PresignOptions{}); err == nil {
			res.EdgeOneSampleURL = u
		}
	}

	return res, nil
}

func (m *DynamicManager) SaveSettings(ctx context.Context, input SettingsInput, updatedBy *uuid.UUID) (*PublicSettings, error) {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()

	if m.repo == nil {
		return nil, invalidSettingsError("storage settings repository is not configured")
	}

	cur, curAK, curSK, curCDNKey, err := m.loadAndDecrypt(ctx)
	if err != nil {
		return nil, err
	}

	merged, ak, sk, cdnKey := m.mergeSettings(cur, curAK, curSK, curCDNKey, input)
	if err := validateStoredSettings(&merged, ak, sk, cdnKey, m.allowPrivateEndpoint); err != nil {
		return nil, err
	}

	force := input.Force != nil && *input.Force
	clearingCreds := (curAK != "" && ak == "") || (curSK != "" && sk == "")
	changingBucket := cur.Bucket != "" && cur.Bucket != merged.Bucket
	if (clearingCreds || changingBucket) && !force {
		usage, usageErr := m.UsageSummary(ctx)
		if usageErr != nil {
			return nil, fmt.Errorf("check S3 object usage before changing bucket/credentials: %w", usageErr)
		}
		var total int64
		for _, n := range usage {
			total += n
		}
		if total > 0 {
			return nil, &StatusError{
				Status:  ErrS3ObjectsExist.Status,
				Code:    ErrS3ObjectsExist.Code,
				Message: fmt.Sprintf("%d existing S3 object(s) depend on bucket %q; pass force=true to override", total, cur.Bucket),
				Err:     ErrS3ObjectsExist,
			}
		}
	}

	snap, err := m.buildSnapshot(merged, ak, sk, cdnKey)
	if err != nil {
		return nil, err
	}

	if merged.Enabled && !m.skipProbeOnSave {
		if _, _, err := snap.s3.Probe(ctx, merged.KeyPrefix); err != nil {
			return nil, &StatusError{
				Status:  http.StatusBadGateway,
				Code:    "STORAGE_CONNECTIVITY_FAILED",
				Message: "S3 connectivity check failed: " + err.Error(),
				Err:     err,
			}
		}
	}

	encAK, err := EncryptSecret(m.signingSecret, ak)
	if err != nil {
		return nil, err
	}
	encSK, err := EncryptSecret(m.signingSecret, sk)
	if err != nil {
		return nil, err
	}
	encCDN, err := EncryptSecret(m.signingSecret, cdnKey)
	if err != nil {
		return nil, err
	}

	merged.AccessKeyIDEnc = encAK
	merged.SecretAccessKeyEnc = encSK
	merged.CDNAuthKeyEnc = encCDN
	merged.UpdatedBy = updatedBy

	if err := m.repo.Save(ctx, &merged); err != nil {
		return nil, err
	}

	snap.stored = merged
	snap.updatedAt = merged.UpdatedAt
	snap.settings = toPublicSettings(merged, ak, sk, cdnKey)
	m.snap.Store(snap)

	if m.redis != nil {
		if err := m.redis.Publish(ctx, SettingsUpdateChannel, merged.UpdatedAt.UTC().Format(time.RFC3339Nano)).Err(); err != nil {
			m.logger.Warn("failed to publish storage settings update to redis", "error", err)
		}
	}

	pub := snap.settings
	return &pub, nil
}

// StartSyncLoop propagates storage settings changes across replicas via Redis pub/sub
// and falls back to polling storage_settings.updated_at every PollInterval (default 30s).
func (m *DynamicManager) StartSyncLoop(ctx context.Context) {
	m.syncOnce.Do(func() {
		if m.repo == nil {
			return
		}
		go m.pollLoop(ctx)
		if m.redis != nil {
			go m.redisSubLoop(ctx)
		}
	})
}

func (m *DynamicManager) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			updatedAt, err := m.repo.UpdatedAt(ctx)
			if err != nil {
				m.logger.Warn("storage settings poll failed", "error", err)
				continue
			}
			cur := m.currentSnap().updatedAt
			if !updatedAt.IsZero() && updatedAt.After(cur) {
				if err := m.Reload(ctx); err != nil {
					m.logger.Warn("storage settings reload failed after poll", "error", err)
				} else {
					m.logger.Info("reloaded storage settings from database", "updated_at", updatedAt)
				}
			}
		}
	}
}

func (m *DynamicManager) redisSubLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		sub := m.redis.Subscribe(ctx, SettingsUpdateChannel)
		ch := sub.Channel()
		// Catch up any update missed while (re)connecting.
		if updatedAt, err := m.repo.UpdatedAt(ctx); err == nil && updatedAt.After(m.currentSnap().updatedAt) {
			if err := m.Reload(ctx); err != nil {
				m.logger.Warn("storage settings catch-up reload failed", "error", err)
			}
		}

		closed := false
		for !closed {
			select {
			case <-ctx.Done():
				_ = sub.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					closed = true
					break
				}
				backoff = time.Second
				if msg == nil {
					continue
				}
				if err := m.Reload(ctx); err != nil {
					m.logger.Warn("storage settings reload failed after redis event", "error", err)
				} else {
					m.logger.Info("reloaded storage settings from redis notification")
				}
			}
		}
		_ = sub.Close()

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}
