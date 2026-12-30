package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	BackendLocal = "local"
	BackendS3    = "s3"

	ProviderCOS = "cos"
	ProviderS3  = "s3"

	DomainAttachments = "attachments"
	DomainAvatars     = "avatars"
	DomainLogos       = "logos"
	DomainCompute     = "compute"
	DomainBackups     = "backups"
	DomainReleases    = "releases"
	DomainReports     = "reports"

	CategoryImages   = "images"
	CategoryDocs     = "docs"
	CategoryModels   = "models"
	CategoryArchives = "archives"
	CategoryOther    = "other"

	CDNAuthModeEdgeOneTypeA = "edgeone_type_a"
	CDNAuthModeEdgeOneTypeD = "edgeone_type_d"
	CDNAuthModePresignedS3  = "presigned_s3"

	SettingsUpdateChannel = "infoflow:storage:settings_updated"
)

// StatusError carries an HTTP status code and machine-readable error code without
// coupling internal/storage to internal/httpx.
type StatusError struct {
	Status  int
	Code    string
	Message string
	Err     error
}

func (e *StatusError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}

func (e *StatusError) Unwrap() error {
	return e.Err
}

// HTTPStatusError matches the convention used by db.ReadOnlyError.
func (e *StatusError) HTTPStatusError() (int, string, string) {
	return e.Status, e.Code, e.Error()
}

var (
	ErrNotConfigured = &StatusError{
		Status:  http.StatusServiceUnavailable,
		Code:    "STORAGE_NOT_CONFIGURED",
		Message: "S3 object storage is not configured",
	}
	ErrBucketMismatch = &StatusError{
		Status:  http.StatusServiceUnavailable,
		Code:    "STORAGE_BUCKET_MISMATCH",
		Message: "object resides in a different bucket than the currently configured S3 bucket",
	}
	ErrS3ObjectsExist = &StatusError{
		Status:  http.StatusConflict,
		Code:    "STORAGE_S3_OBJECTS_EXIST",
		Message: "existing S3 objects depend on the current bucket and credentials; pass force=true to override",
	}
	ErrUnsupportedOperation = &StatusError{
		Status:  http.StatusNotImplemented,
		Code:    "STORAGE_UNSUPPORTED_OPERATION",
		Message: "operation is not supported by the active storage backend",
	}
	ErrObjectNotFound = &StatusError{
		Status:  http.StatusNotFound,
		Code:    "STORAGE_OBJECT_NOT_FOUND",
		Message: "storage object not found",
	}
	ErrInvalidKey = &StatusError{
		Status:  http.StatusBadRequest,
		Code:    "STORAGE_INVALID_KEY",
		Message: "invalid storage object key",
	}
	ErrInvalidSettings = &StatusError{
		Status:  http.StatusBadRequest,
		Code:    "STORAGE_INVALID_SETTINGS",
		Message: "invalid storage settings",
	}
	ErrModerationRejected = &StatusError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "CONTENT_MODERATION_REJECTED",
		Message: "image rejected by content moderation",
	}
	ErrModerationUnavailable = &StatusError{
		Status:  http.StatusServiceUnavailable,
		Code:    "MODERATION_UNAVAILABLE",
		Message: "content moderation service is unavailable",
	}
)

func bucketMismatchError(recordBucket, activeBucket string) error {
	return &StatusError{
		Status:  http.StatusServiceUnavailable,
		Code:    "STORAGE_BUCKET_MISMATCH",
		Message: fmt.Sprintf("object bucket %q does not match configured bucket %q", recordBucket, activeBucket),
		Err:     ErrBucketMismatch,
	}
}

func invalidSettingsError(msg string) error {
	return &StatusError{
		Status:  http.StatusBadRequest,
		Code:    "STORAGE_INVALID_SETTINGS",
		Message: msg,
		Err:     ErrInvalidSettings,
	}
}

func invalidKeyError(msg string) error {
	return &StatusError{
		Status:  http.StatusBadRequest,
		Code:    "STORAGE_INVALID_KEY",
		Message: msg,
		Err:     ErrInvalidKey,
	}
}

// ObjectRef identifies the physical location of a persisted object.
type ObjectRef struct {
	Backend string
	Bucket  string
	Key     string
}

// KeySpec describes a structured top-level domain object key.
// Layout (no "business/" segment):
//   - attachments: [{key_prefix}/]attachments/{category}/{workspace_id}/{yyyy}/{mm}/{id}{ext}
//   - avatars: [{key_prefix}/]avatars/{user_id}/{avatar_id}{ext}
//   - compute bundles: [{key_prefix}/]compute/bundles/{workspace_id}/{yyyy}/{mm}/{id}{ext}
//   - compute outputs: [{key_prefix}/]compute/outputs/{workspace_id}/{yyyy}/{mm}/{job_id}/{rel_path}
type KeySpec struct {
	Domain    string
	Kind      string
	ScopeID   string
	CreatedAt time.Time
	ObjectID  string
	Ext       string
	RelPath   string
}

// PutOptions configures an object upload.
type PutOptions struct {
	ContentType        string
	ContentDisposition string
	MaxBytes           int64
	Metadata           map[string]string
}

// PresignOptions configures presigned upload/download or EdgeOne URL generation.
type PresignOptions struct {
	TTL                time.Duration
	ContentType        string
	ContentLength      int64
	ContentDisposition string
}

// HeadResult holds metadata returned by Head.
type HeadResult struct {
	SizeBytes   int64
	ContentType string
	ETag        string
}

// CompletedPart identifies a single uploaded multipart chunk.
type CompletedPart struct {
	PartNumber int32  `json:"part_number"`
	ETag       string `json:"etag"`
}

// PresignedPart pairs a part number with its presigned PUT URL.
type PresignedPart struct {
	PartNumber int32  `json:"part_number"`
	UploadURL  string `json:"upload_url"`
}

// UsageProvider lets business modules register S3 object count reporters without
// coupling internal/storage to any business package.
type UsageProvider interface {
	Name() string
	CountS3Objects(ctx context.Context, bucket string) (int64, error)
}

// Service is the unified, zero-business-dependency facade consumed by business modules.
type Service interface {
	RegisterUsageProvider(p UsageProvider)
	BuildKey(spec KeySpec) (string, error)
	Mode() string
	IsWriteS3() bool
	HasReadableS3() bool
	CurrentBucket() string
	CurrentSettings() PublicSettings

	PutObject(ctx context.Context, key string, r io.Reader, opts PutOptions) (ObjectRef, int64, error)
	OpenObject(ctx context.Context, ref ObjectRef) (io.ReadCloser, error)
	HeadObject(ctx context.Context, ref ObjectRef) (HeadResult, error)
	DeleteObject(ctx context.Context, ref ObjectRef) error
	DeletePrefix(ctx context.Context, refPrefix ObjectRef) (int, error)

	PresignUpload(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error)
	CreateMultipart(ctx context.Context, key string, opts PresignOptions) (string, error)
	PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, ttl time.Duration) (string, error)
	CompleteMultipart(ctx context.Context, key, uploadID string, parts []CompletedPart) error
	AbortMultipart(ctx context.Context, key, uploadID string) error

	SignDownloadURL(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error)
	PresignOriginGet(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error)

	ModerationEnabled() bool
	ModerateImage(ctx context.Context, ref ObjectRef) (ModerationResult, error)
	TestModeration(ctx context.Context, candidate *SettingsInput) (*ModerationTestResult, error)

	TestConnection(ctx context.Context, candidate SettingsInput) (*TestResult, error)
	SaveSettings(ctx context.Context, input SettingsInput, updatedBy *uuid.UUID) (*PublicSettings, error)
	Reload(ctx context.Context) error
	UsageSummary(ctx context.Context) (map[string]int64, error)
	StartSyncLoop(ctx context.Context)
}

// StoredSettings represents the persisted singleton row in storage_settings.
type StoredSettings struct {
	Enabled               bool
	Provider              string
	Endpoint              string
	Region                string
	Bucket                string
	KeyPrefix             string
	ForcePathStyle        bool
	AccessKeyIDEnc        string
	SecretAccessKeyEnc    string
	CDNBaseURL            string
	CDNAuthMode           string
	CDNAuthKeyEnc         string
	CDNAuthParam          string
	CDNTsParam            string
	CDNURLTTLSec          int
	UploadURLTTLSec       int
	OutputArchiveEnabled  bool
	OutputMaxArchiveMB    int
	OutputMaxArchiveFiles  int
	RetentionDays          int
	ModerationEnabled      bool
	ModerationBizType      string
	ModerationBlockSuspect bool
	ModerationFailOpen     bool
	ModerationTimeoutSec   int
	UpdatedBy              *uuid.UUID
	UpdatedAt              time.Time
}

// PublicSettings is the secret-masked API representation returned to admins and UI.
type PublicSettings struct {
	Enabled                   bool       `json:"enabled"`
	Provider                  string     `json:"provider"`
	Endpoint                  string     `json:"endpoint"`
	Region                    string     `json:"region"`
	Bucket                    string     `json:"bucket"`
	KeyPrefix                 string     `json:"key_prefix"`
	ForcePathStyle            bool       `json:"force_path_style"`
	AccessKeyIDMasked         string     `json:"access_key_id_masked"`
	AccessKeyIDConfigured     bool       `json:"access_key_id_configured"`
	SecretAccessKeyMasked     string     `json:"secret_access_key_masked"`
	SecretAccessKeyConfigured bool       `json:"secret_access_key_configured"`
	CDNBaseURL                string     `json:"cdn_base_url"`
	CDNAuthMode               string     `json:"cdn_auth_mode"`
	CDNAuthKeyMasked          string     `json:"cdn_auth_key_masked"`
	CDNAuthKeyConfigured      bool       `json:"cdn_auth_key_configured"`
	CDNAuthParam              string     `json:"cdn_auth_param"`
	CDNTsParam                string     `json:"cdn_ts_param"`
	CDNURLTTLSec              int        `json:"cdn_url_ttl_sec"`
	UploadURLTTLSec           int        `json:"upload_url_ttl_sec"`
	OutputArchiveEnabled      bool       `json:"output_archive_enabled"`
	OutputMaxArchiveMB        int        `json:"output_max_archive_mb"`
	OutputMaxArchiveFiles     int        `json:"output_max_archive_files"`
	RetentionDays             int        `json:"retention_days"`
	ModerationEnabled         bool       `json:"moderation_enabled"`
	ModerationBizType         string     `json:"moderation_biz_type"`
	ModerationBlockSuspect    bool       `json:"moderation_block_suspect"`
	ModerationFailOpen        bool       `json:"moderation_fail_open"`
	ModerationTimeoutSec      int        `json:"moderation_timeout_sec"`
	UpdatedBy                 *uuid.UUID `json:"updated_by,omitempty"`
	UpdatedAt                 time.Time  `json:"updated_at"`
}

// SettingsInput is the PATCH / test payload. Blank secret fields preserve existing saved values.
type SettingsInput struct {
	Enabled               *bool   `json:"enabled,omitempty"`
	Provider              *string `json:"provider,omitempty"`
	Endpoint              *string `json:"endpoint,omitempty"`
	Region                *string `json:"region,omitempty"`
	Bucket                *string `json:"bucket,omitempty"`
	KeyPrefix             *string `json:"key_prefix,omitempty"`
	ForcePathStyle        *bool   `json:"force_path_style,omitempty"`
	AccessKeyID           *string `json:"access_key_id,omitempty"`
	SecretAccessKey       *string `json:"secret_access_key,omitempty"`
	ClearAccessKey        *bool   `json:"clear_access_key,omitempty"`
	ClearSecretKey        *bool   `json:"clear_secret_key,omitempty"`
	CDNBaseURL            *string `json:"cdn_base_url,omitempty"`
	CDNAuthMode           *string `json:"cdn_auth_mode,omitempty"`
	CDNAuthKey            *string `json:"cdn_auth_key,omitempty"`
	ClearCDNAuthKey       *bool   `json:"clear_cdn_auth_key,omitempty"`
	CDNAuthParam          *string `json:"cdn_auth_param,omitempty"`
	CDNTsParam            *string `json:"cdn_ts_param,omitempty"`
	CDNURLTTLSec          *int    `json:"cdn_url_ttl_sec,omitempty"`
	UploadURLTTLSec       *int    `json:"upload_url_ttl_sec,omitempty"`
	OutputArchiveEnabled  *bool   `json:"output_archive_enabled,omitempty"`
	OutputMaxArchiveMB    *int    `json:"output_max_archive_mb,omitempty"`
	OutputMaxArchiveFiles  *int    `json:"output_max_archive_files,omitempty"`
	RetentionDays          *int    `json:"retention_days,omitempty"`
	ModerationEnabled      *bool   `json:"moderation_enabled,omitempty"`
	ModerationBizType      *string `json:"moderation_biz_type,omitempty"`
	ModerationBlockSuspect *bool   `json:"moderation_block_suspect,omitempty"`
	ModerationFailOpen     *bool   `json:"moderation_fail_open,omitempty"`
	ModerationTimeoutSec   *int    `json:"moderation_timeout_sec,omitempty"`
	Force                  *bool   `json:"force,omitempty"`
}

// ModerationResult holds the verdict from Tencent Cloud COS CI image moderation.
type ModerationResult struct {
	Allowed  bool   `json:"allowed"`
	Result   int    `json:"result"`
	Label    string `json:"label"`
	SubLabel string `json:"sub_label"`
	Score    int    `json:"score"`
	JobID    string `json:"job_id"`
	Skipped  bool   `json:"skipped"`
}

// ModerationTestResult reports the outcome of a live COS CI image moderation probe.
type ModerationTestResult struct {
	OK        bool   `json:"ok"`
	Result    int    `json:"result"`
	Label     string `json:"label,omitempty"`
	Score     int    `json:"score,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// TestResult reports the outcome of a live storage connectivity probe.
type TestResult struct {
	OK               bool   `json:"ok"`
	BucketReachable  bool   `json:"bucket_reachable"`
	PutHeadDeleteOK  bool   `json:"put_head_delete_ok"`
	EdgeOneSampleURL string `json:"edgeone_sample_url,omitempty"`
	LatencyMS        int64  `json:"latency_ms"`
	Error            string `json:"error,omitempty"`
}
