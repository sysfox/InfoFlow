package storage

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const encPrefixV1 = "v1:"

func deriveSettingsKey(signingSecret string) [32]byte {
	return sha256.Sum256([]byte("infoflow-storage-settings:" + signingSecret))
}

// EncryptSecret encrypts a secret using AES-256-GCM (v1:<base64>) with a domain-separated
// key derived from signingSecret.
func EncryptSecret(signingSecret, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key := deriveSettingsKey(signingSecret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encPrefixV1 + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecret decrypts a secret encoded with EncryptSecret.
func DecryptSecret(signingSecret, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !strings.HasPrefix(encoded, encPrefixV1) {
		return "", errors.New("unsupported storage secret ciphertext format")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encPrefixV1))
	if err != nil {
		return "", fmt.Errorf("decode storage secret: %w", err)
	}
	key := deriveSettingsKey(signingSecret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("storage secret ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("storage secret decryption failed")
	}
	return string(plaintext), nil
}

// MaskSecret masks a secret string as "****<last4>" (or "****" if shorter than 4 chars).
func MaskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) < 4 {
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}

var blockedEndpointPrefixes = func() []netip.Prefix {
	cidrs := []string{
		// IPv4 non-global / special-purpose ranges
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		// IPv6 non-global / tunneling / special-purpose ranges
		"::/96",
		"::ffff:0:0/96",
		"::ffff:0:0:0/96",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2001::/32",
		"2001:2::/48",
		"2001:10::/28",
		"2001:20::/28",
		"2001:db8::/32",
		"2002::/16",
		"fc00::/7",
		"fe80::/10",
		"fec0::/10",
		"ff00::/8",
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}()

func isBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, p := range blockedEndpointPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveAndValidateHost(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("hostname is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedAddr(addr) {
			return nil, fmt.Errorf("target IP %s is blocked by SSRF policy", addr)
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		if err == nil {
			err = errors.New("no IP addresses resolved")
		}
		return nil, err
	}
	safe := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if isBlockedAddr(a) {
			return nil, fmt.Errorf("target %q resolved to blocked IP %s", host, a)
		}
		safe = append(safe, a.Unmap())
	}
	return safe, nil
}

// ValidateEndpoint validates and normalizes an S3/COS endpoint URL with SSRF protection.
func ValidateEndpoint(rawURL string, allowPrivate bool) (string, error) {
	return validateStorageURL(rawURL, "endpoint", allowPrivate)
}

// ValidateCDNBaseURL validates and normalizes an EdgeOne CDN base URL with SSRF protection.
func ValidateCDNBaseURL(rawURL string, allowPrivate bool) (string, error) {
	return validateStorageURL(rawURL, "cdn_base_url", allowPrivate)
}

func validateStorageURL(rawURL, field string, allowPrivate bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", invalidSettingsError(fmt.Sprintf("invalid %s URL", field))
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", invalidSettingsError(fmt.Sprintf("%s must use http or https scheme", field))
	}
	if !allowPrivate && scheme != "https" {
		return "", invalidSettingsError(fmt.Sprintf("%s must use https unless INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT is enabled", field))
	}
	if u.User != nil {
		return "", invalidSettingsError(fmt.Sprintf("%s must not contain credentials", field))
	}
	host := u.Hostname()
	if host == "" {
		return "", invalidSettingsError(fmt.Sprintf("%s must include a host", field))
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", invalidSettingsError(fmt.Sprintf("%s must not include query parameters or fragments", field))
	}

	if !allowPrivate {
		// Reject literal blocked IPs immediately without relying on DNS.
		if addr, err := netip.ParseAddr(host); err == nil {
			if isBlockedAddr(addr) {
				return "", invalidSettingsError(fmt.Sprintf("%s IP %s is blocked by SSRF policy", field, addr))
			}
		} else {
			lowerHost := strings.ToLower(host)
			if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
				strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
				return "", invalidSettingsError(fmt.Sprintf("%s host %q is blocked by SSRF policy", field, host))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			// For DNS lookup failures during validation of otherwise syntactically valid public
			// domains, fail closed so SSRF-bypassing hostnames cannot slip through.
			if _, err := resolveAndValidateHost(ctx, host); err != nil {
				return "", invalidSettingsError(fmt.Sprintf("%s blocked: %v", field, err))
			}
		}
	}

	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// newSafeHTTPClient pins outbound connections to validated global-unicast IPs
// (preventing DNS rebinding TOCTOU) and disables redirects.
func newSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			safeAddrs, err := resolveAndValidateHost(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, a := range safeAddrs {
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// DefaultStoredSettings returns the default configuration matching migrations 0015 & 0016.
func DefaultStoredSettings() StoredSettings {
	return StoredSettings{
		Enabled:                false,
		Provider:               ProviderCOS,
		CDNAuthMode:            CDNAuthModePresignedS3,
		CDNAuthParam:           defaultEdgeOneSignParam,
		CDNTsParam:             defaultEdgeOneTsParam,
		CDNURLTTLSec:           600,
		UploadURLTTLSec:        900,
		OutputArchiveEnabled:   true,
		OutputMaxArchiveMB:     1024,
		OutputMaxArchiveFiles:  1000,
		RetentionDays:          30,
		ModerationEnabled:      false,
		ModerationBizType:      "",
		ModerationBlockSuspect: true,
		ModerationFailOpen:     false,
		ModerationTimeoutSec:   5,
	}
}

func isValidModerationBizType(raw string) bool {
	if len(raw) > 64 {
		return false
	}
	for _, r := range raw {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func validateStoredSettings(s *StoredSettings, accessKey, secretKey, cdnAuthKey string, allowPrivate bool) error {
	s.Provider = strings.ToLower(strings.TrimSpace(s.Provider))
	if s.Provider == "" {
		s.Provider = ProviderCOS
	}
	if s.Provider != ProviderCOS && s.Provider != ProviderS3 {
		return invalidSettingsError("provider must be 'cos' or 's3'")
	}

	s.Region = strings.TrimSpace(s.Region)
	s.Bucket = strings.TrimSpace(s.Bucket)

	normPrefix, err := NormalizePrefix(s.KeyPrefix)
	if err != nil {
		return err
	}
	s.KeyPrefix = normPrefix

	if strings.TrimSpace(s.Endpoint) != "" {
		ep, err := ValidateEndpoint(s.Endpoint, allowPrivate)
		if err != nil {
			return err
		}
		s.Endpoint = ep
	} else {
		s.Endpoint = ""
	}

	s.CDNAuthMode = strings.ToLower(strings.TrimSpace(s.CDNAuthMode))
	if s.CDNAuthMode == "" {
		s.CDNAuthMode = CDNAuthModePresignedS3
	}
	switch s.CDNAuthMode {
	case CDNAuthModeEdgeOneTypeA, CDNAuthModeEdgeOneTypeD, CDNAuthModePresignedS3:
	default:
		return invalidSettingsError("cdn_auth_mode must be 'edgeone_type_a', 'edgeone_type_d', or 'presigned_s3'")
	}

	if strings.TrimSpace(s.CDNBaseURL) != "" {
		cdn, err := ValidateCDNBaseURL(s.CDNBaseURL, allowPrivate)
		if err != nil {
			return err
		}
		s.CDNBaseURL = cdn
	} else {
		s.CDNBaseURL = ""
	}

	s.CDNAuthParam = strings.TrimSpace(s.CDNAuthParam)
	if s.CDNAuthParam == "" {
		s.CDNAuthParam = defaultEdgeOneSignParam
	}
	if !isSafeQueryParamName(s.CDNAuthParam) {
		return invalidSettingsError("invalid cdn_auth_param")
	}
	s.CDNTsParam = strings.TrimSpace(s.CDNTsParam)
	if s.CDNTsParam == "" {
		s.CDNTsParam = defaultEdgeOneTsParam
	}
	if !isSafeQueryParamName(s.CDNTsParam) {
		return invalidSettingsError("invalid cdn_ts_param")
	}

	if s.CDNURLTTLSec < 60 || s.CDNURLTTLSec > 86400 {
		return invalidSettingsError("cdn_url_ttl_sec must be between 60 and 86400")
	}
	if s.UploadURLTTLSec < 60 || s.UploadURLTTLSec > 3600 {
		return invalidSettingsError("upload_url_ttl_sec must be between 60 and 3600")
	}
	if s.OutputMaxArchiveMB < 1 || s.OutputMaxArchiveMB > 51200 {
		return invalidSettingsError("output_max_archive_mb must be between 1 and 51200")
	}
	if s.OutputMaxArchiveFiles < 1 || s.OutputMaxArchiveFiles > 10000 {
		return invalidSettingsError("output_max_archive_files must be between 1 and 10000")
	}
	if s.RetentionDays < 0 || s.RetentionDays > 3650 {
		return invalidSettingsError("retention_days must be between 0 and 3650")
	}

	s.ModerationBizType = strings.TrimSpace(s.ModerationBizType)
	if !isValidModerationBizType(s.ModerationBizType) {
		return invalidSettingsError("moderation_biz_type must match ^[a-zA-Z0-9_-]{0,64}$")
	}
	if s.ModerationTimeoutSec < 1 || s.ModerationTimeoutSec > 30 {
		return invalidSettingsError("moderation_timeout_sec must be between 1 and 30")
	}
	if s.ModerationEnabled && s.Provider != ProviderCOS {
		return invalidSettingsError("moderation_enabled requires provider='cos'")
	}

	if s.Enabled {
		if s.Region == "" {
			return invalidSettingsError("region is required when S3 storage is enabled")
		}
		if s.Bucket == "" {
			return invalidSettingsError("bucket is required when S3 storage is enabled")
		}
		if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
			return invalidSettingsError("access_key_id and secret_access_key are required when S3 storage is enabled")
		}
		if s.CDNAuthMode == CDNAuthModeEdgeOneTypeA || s.CDNAuthMode == CDNAuthModeEdgeOneTypeD {
			if s.CDNBaseURL == "" {
				return invalidSettingsError("cdn_base_url is required for EdgeOne authentication")
			}
			if strings.TrimSpace(cdnAuthKey) == "" {
				return invalidSettingsError("cdn_auth_key is required for EdgeOne authentication")
			}
		}
	}

	return nil
}

func toPublicSettings(s StoredSettings, accessKey, secretKey, cdnAuthKey string) PublicSettings {
	return PublicSettings{
		Enabled:                   s.Enabled,
		Provider:                  s.Provider,
		Endpoint:                  s.Endpoint,
		Region:                    s.Region,
		Bucket:                    s.Bucket,
		KeyPrefix:                 s.KeyPrefix,
		ForcePathStyle:            s.ForcePathStyle,
		AccessKeyIDMasked:         MaskSecret(accessKey),
		AccessKeyIDConfigured:     strings.TrimSpace(accessKey) != "",
		SecretAccessKeyMasked:     MaskSecret(secretKey),
		SecretAccessKeyConfigured: strings.TrimSpace(secretKey) != "",
		CDNBaseURL:                s.CDNBaseURL,
		CDNAuthMode:               s.CDNAuthMode,
		CDNAuthKeyMasked:          MaskSecret(cdnAuthKey),
		CDNAuthKeyConfigured:      strings.TrimSpace(cdnAuthKey) != "",
		CDNAuthParam:              s.CDNAuthParam,
		CDNTsParam:                s.CDNTsParam,
		CDNURLTTLSec:              s.CDNURLTTLSec,
		UploadURLTTLSec:           s.UploadURLTTLSec,
		OutputArchiveEnabled:      s.OutputArchiveEnabled,
		OutputMaxArchiveMB:        s.OutputMaxArchiveMB,
		OutputMaxArchiveFiles:     s.OutputMaxArchiveFiles,
		RetentionDays:             s.RetentionDays,
		ModerationEnabled:         s.ModerationEnabled,
		ModerationBizType:         s.ModerationBizType,
		ModerationBlockSuspect:    s.ModerationBlockSuspect,
		ModerationFailOpen:        s.ModerationFailOpen,
		ModerationTimeoutSec:      s.ModerationTimeoutSec,
		UpdatedBy:                 s.UpdatedBy,
		UpdatedAt:                 s.UpdatedAt,
	}
}

// SettingsRepo decouples DynamicManager from PostgreSQL for unit testing.
type SettingsRepo interface {
	Load(ctx context.Context) (*StoredSettings, error)
	Save(ctx context.Context, s *StoredSettings) error
	UpdatedAt(ctx context.Context) (time.Time, error)
}

// DBExecutor is the minimal query/exec surface satisfied by *db.Manager and *pgxpool.Pool.
type DBExecutor interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PGSettingsRepo persists singleton storage_settings in PostgreSQL.
type PGSettingsRepo struct {
	db DBExecutor
}

// NewPGSettingsRepo creates a PostgreSQL-backed SettingsRepo.
func NewPGSettingsRepo(db DBExecutor) *PGSettingsRepo {
	return &PGSettingsRepo{db: db}
}

func (r *PGSettingsRepo) Load(ctx context.Context) (*StoredSettings, error) {
	var s StoredSettings
	err := r.db.QueryRow(ctx, `
		SELECT enabled, provider, endpoint, region, bucket, key_prefix, force_path_style,
		       access_key_id_enc, secret_access_key_enc,
		       cdn_base_url, cdn_auth_mode, cdn_auth_key_enc, cdn_auth_param, cdn_ts_param,
		       cdn_url_ttl_sec, upload_url_ttl_sec,
		       output_archive_enabled, output_max_archive_mb, output_max_archive_files, retention_days,
		       moderation_enabled, moderation_biz_type, moderation_block_suspect, moderation_fail_open, moderation_timeout_sec,
		       updated_by, updated_at
		FROM storage_settings
		WHERE id = 1
	`).Scan(
		&s.Enabled, &s.Provider, &s.Endpoint, &s.Region, &s.Bucket, &s.KeyPrefix, &s.ForcePathStyle,
		&s.AccessKeyIDEnc, &s.SecretAccessKeyEnc,
		&s.CDNBaseURL, &s.CDNAuthMode, &s.CDNAuthKeyEnc, &s.CDNAuthParam, &s.CDNTsParam,
		&s.CDNURLTTLSec, &s.UploadURLTTLSec,
		&s.OutputArchiveEnabled, &s.OutputMaxArchiveMB, &s.OutputMaxArchiveFiles, &s.RetentionDays,
		&s.ModerationEnabled, &s.ModerationBizType, &s.ModerationBlockSuspect, &s.ModerationFailOpen, &s.ModerationTimeoutSec,
		&s.UpdatedBy, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			def := DefaultStoredSettings()
			return &def, nil
		}
		return nil, fmt.Errorf("load storage_settings: %w", err)
	}
	return &s, nil
}

func (r *PGSettingsRepo) Save(ctx context.Context, s *StoredSettings) error {
	var updatedAt time.Time
	err := r.db.QueryRow(ctx, `
		INSERT INTO storage_settings (
			id, enabled, provider, endpoint, region, bucket, key_prefix, force_path_style,
			access_key_id_enc, secret_access_key_enc,
			cdn_base_url, cdn_auth_mode, cdn_auth_key_enc, cdn_auth_param, cdn_ts_param,
			cdn_url_ttl_sec, upload_url_ttl_sec,
			output_archive_enabled, output_max_archive_mb, output_max_archive_files, retention_days,
			moderation_enabled, moderation_biz_type, moderation_block_suspect, moderation_fail_open, moderation_timeout_sec,
			updated_by, updated_at
		) VALUES (
			1, $1, $2, $3, $4, $5, $6, $7,
			$8, $9,
			$10, $11, $12, $13, $14,
			$15, $16,
			$17, $18, $19, $20,
			$21, $22, $23, $24, $25,
			$26, NOW()
		)
		ON CONFLICT (id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			provider = EXCLUDED.provider,
			endpoint = EXCLUDED.endpoint,
			region = EXCLUDED.region,
			bucket = EXCLUDED.bucket,
			key_prefix = EXCLUDED.key_prefix,
			force_path_style = EXCLUDED.force_path_style,
			access_key_id_enc = EXCLUDED.access_key_id_enc,
			secret_access_key_enc = EXCLUDED.secret_access_key_enc,
			cdn_base_url = EXCLUDED.cdn_base_url,
			cdn_auth_mode = EXCLUDED.cdn_auth_mode,
			cdn_auth_key_enc = EXCLUDED.cdn_auth_key_enc,
			cdn_auth_param = EXCLUDED.cdn_auth_param,
			cdn_ts_param = EXCLUDED.cdn_ts_param,
			cdn_url_ttl_sec = EXCLUDED.cdn_url_ttl_sec,
			upload_url_ttl_sec = EXCLUDED.upload_url_ttl_sec,
			output_archive_enabled = EXCLUDED.output_archive_enabled,
			output_max_archive_mb = EXCLUDED.output_max_archive_mb,
			output_max_archive_files = EXCLUDED.output_max_archive_files,
			retention_days = EXCLUDED.retention_days,
			moderation_enabled = EXCLUDED.moderation_enabled,
			moderation_biz_type = EXCLUDED.moderation_biz_type,
			moderation_block_suspect = EXCLUDED.moderation_block_suspect,
			moderation_fail_open = EXCLUDED.moderation_fail_open,
			moderation_timeout_sec = EXCLUDED.moderation_timeout_sec,
			updated_by = EXCLUDED.updated_by,
			updated_at = NOW()
		RETURNING updated_at
	`,
		s.Enabled, s.Provider, s.Endpoint, s.Region, s.Bucket, s.KeyPrefix, s.ForcePathStyle,
		s.AccessKeyIDEnc, s.SecretAccessKeyEnc,
		s.CDNBaseURL, s.CDNAuthMode, s.CDNAuthKeyEnc, s.CDNAuthParam, s.CDNTsParam,
		s.CDNURLTTLSec, s.UploadURLTTLSec,
		s.OutputArchiveEnabled, s.OutputMaxArchiveMB, s.OutputMaxArchiveFiles, s.RetentionDays,
		s.ModerationEnabled, s.ModerationBizType, s.ModerationBlockSuspect, s.ModerationFailOpen, s.ModerationTimeoutSec,
		s.UpdatedBy,
	).Scan(&updatedAt)
	if err != nil {
		return fmt.Errorf("save storage_settings: %w", err)
	}
	s.UpdatedAt = updatedAt
	return nil
}

func (r *PGSettingsRepo) UpdatedAt(ctx context.Context) (time.Time, error) {
	var updatedAt time.Time
	err := r.db.QueryRow(ctx, `SELECT updated_at FROM storage_settings WHERE id = 1`).Scan(&updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, nil
		}
		return time.Time{}, fmt.Errorf("query storage_settings updated_at: %w", err)
	}
	return updatedAt, nil
}
