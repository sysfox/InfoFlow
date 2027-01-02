package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr                    string
	DatabaseURL             string
	SecondaryDatabaseURL    string
	DBMode                  string
	DBHealthInterval        time.Duration
	DBFailoverThreshold     int
	DBRecoveryThreshold     int
	DBAutoFailback          bool
	DBSyncInterval          time.Duration
	DBStartupWait           time.Duration
	RedisURL                string
	RedisHealthInterval     time.Duration
	RedisCircuitCooldown    time.Duration
	ReadyRequireRedis       bool
	CORSOrigins             []string
	TrustedProxies          []string
	AllowRegistration       bool
	CookieSecure            bool
	CookieDomain            string
	SigningSecret           string
	SessionTTL              time.Duration
	UploadDir               string
	MaxUploadMB             int64
	BackupDir               string
	BackupEnabled           bool
	BackupInterval          time.Duration
	BackupJitter            time.Duration
	BackupRetentionCount    int
	BackupRetentionDays     int
	BackupIncludeUploads    bool
	BackupBeforeMigrate     bool
	ServeUI                 bool
	AutoMigrate             bool
	LogLevel                slog.Level
	LogFile                 string
	SlowRequestMS           int64
	ReportEnabled           bool
	ReportInterval          time.Duration
	ReportDir               string
	ReportWebhookURL        string
	ReportWebhookSecret     string
	RateLimitPerMin         int64
	AuthRateLimitPerMin     int64
	AuthIPRateLimitPerMin   int64
	InviteRateLimitPerMin   int64
	InviteIPRateLimitPerMin int64
	AgentReleasesDir        string
	BundledAgentReleasesDir string
	AgentMaxBinaryMB        int64
	PublicURL               string
	UpdateBaseURL           string
	UpdateAllowInsecureHTTP bool
	UpdateCheckInterval     time.Duration
	S3AllowPrivateEndpoint  bool
	MetricsToken            string
}

func Load() (*Config, error) {
	defaultAddr := ":8080"
	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		if strings.HasPrefix(port, ":") {
			defaultAddr = port
		} else {
			defaultAddr = ":" + port
		}
	}

	isRailway := strings.TrimSpace(os.Getenv("RAILWAY_ENVIRONMENT")) != "" ||
		strings.TrimSpace(os.Getenv("RAILWAY_PUBLIC_DOMAIN")) != ""

	defaultDataDir := "./data"
	if volPath := strings.TrimSpace(os.Getenv("RAILWAY_VOLUME_MOUNT_PATH")); volPath != "" {
		defaultDataDir = volPath
	}

	defaultPublicURL := ""
	if domain := strings.TrimSpace(os.Getenv("RAILWAY_PUBLIC_DOMAIN")); domain != "" {
		domain = strings.TrimPrefix(strings.TrimPrefix(domain, "https://"), "http://")
		domain = strings.TrimRight(domain, "/")
		if domain != "" {
			defaultPublicURL = "https://" + domain
		}
	}

	cfg := &Config{
		Addr:                    envOr("INFOFLOW_ADDR", defaultAddr),
		DatabaseURL:             envFirst("INFOFLOW_DATABASE_URL", "DATABASE_URL"),
		SecondaryDatabaseURL:    strings.TrimSpace(os.Getenv("INFOFLOW_SECONDARY_DATABASE_URL")),
		DBMode:                  strings.ToLower(envOr("INFOFLOW_DB_MODE", "failover")),
		DBHealthInterval:        envDuration("INFOFLOW_DB_HEALTH_INTERVAL", 5*time.Second),
		DBFailoverThreshold:     int(envInt64("INFOFLOW_DB_FAILOVER_THRESHOLD", 3)),
		DBRecoveryThreshold:     int(envInt64("INFOFLOW_DB_RECOVERY_THRESHOLD", 3)),
		DBAutoFailback:          envBool("INFOFLOW_DB_AUTO_FAILBACK", false),
		DBSyncInterval:          envDuration("INFOFLOW_DB_SYNC_INTERVAL", 5*time.Minute),
		DBStartupWait:           envDuration("INFOFLOW_DB_STARTUP_WAIT", 30*time.Second),
		RedisURL:                envFirst("INFOFLOW_REDIS_URL", "REDIS_URL"),
		RedisHealthInterval:     envDuration("INFOFLOW_REDIS_HEALTH_INTERVAL", 10*time.Second),
		RedisCircuitCooldown:    envDuration("INFOFLOW_REDIS_CIRCUIT_COOLDOWN", 15*time.Second),
		ReadyRequireRedis:       envBool("INFOFLOW_READY_REQUIRE_REDIS", false),
		AllowRegistration:       envBool("INFOFLOW_ALLOW_REGISTRATION", false),
		CookieSecure:            envBool("INFOFLOW_COOKIE_SECURE", isRailway),
		CookieDomain:            strings.TrimSpace(os.Getenv("INFOFLOW_COOKIE_DOMAIN")),
		SigningSecret:           strings.TrimSpace(os.Getenv("INFOFLOW_SIGNING_SECRET")),
		SessionTTL:              envDuration("INFOFLOW_SESSION_TTL", 168*time.Hour),
		UploadDir:               envOr("INFOFLOW_UPLOAD_DIR", filepath.Join(defaultDataDir, "uploads")),
		MaxUploadMB:             envInt64("INFOFLOW_MAX_UPLOAD_MB", 20),
		BackupDir:               envOr("INFOFLOW_BACKUP_DIR", filepath.Join(defaultDataDir, "backups")),
		BackupEnabled:           envBool("INFOFLOW_BACKUP_ENABLED", true),
		BackupInterval:          envDuration("INFOFLOW_BACKUP_INTERVAL", 24*time.Hour),
		BackupJitter:            envDuration("INFOFLOW_BACKUP_JITTER", 0),
		BackupRetentionCount:    int(envInt64("INFOFLOW_BACKUP_RETENTION_COUNT", 14)),
		BackupRetentionDays:     int(envInt64("INFOFLOW_BACKUP_RETENTION_DAYS", 30)),
		BackupIncludeUploads:    envBool("INFOFLOW_BACKUP_INCLUDE_UPLOADS", true),
		BackupBeforeMigrate:     envBool("INFOFLOW_BACKUP_BEFORE_MIGRATE", false),
		ServeUI:                 envBool("INFOFLOW_SERVE_UI", true),
		AutoMigrate:             envBool("INFOFLOW_AUTO_MIGRATE", true),
		LogLevel:                parseLogLevel(envOr("INFOFLOW_LOG_LEVEL", "info")),
		LogFile:                 strings.TrimSpace(os.Getenv("INFOFLOW_LOG_FILE")),
		SlowRequestMS:           envInt64("INFOFLOW_SLOW_REQUEST_MS", 500),
		ReportEnabled:           envBool("INFOFLOW_REPORT_ENABLED", true),
		ReportInterval:          envDuration("INFOFLOW_REPORT_INTERVAL", time.Hour),
		ReportDir:               envOr("INFOFLOW_REPORT_DIR", filepath.Join(defaultDataDir, "reports")),
		ReportWebhookURL:        strings.TrimSpace(os.Getenv("INFOFLOW_REPORT_WEBHOOK_URL")),
		ReportWebhookSecret:     strings.TrimSpace(os.Getenv("INFOFLOW_REPORT_WEBHOOK_SECRET")),
		RateLimitPerMin:         envInt64("INFOFLOW_RATE_LIMIT_PER_MIN", 300),
		AuthRateLimitPerMin:     envInt64("INFOFLOW_AUTH_RATE_LIMIT_PER_MIN", 10),
		AuthIPRateLimitPerMin:   envInt64("INFOFLOW_AUTH_IP_RATE_LIMIT_PER_MIN", 60),
		InviteRateLimitPerMin:   envInt64("INFOFLOW_INVITE_RATE_LIMIT_PER_MIN", 30),
		InviteIPRateLimitPerMin: envInt64("INFOFLOW_INVITE_IP_RATE_LIMIT_PER_MIN", 120),
		AgentReleasesDir:        envOr("INFOFLOW_AGENT_RELEASES_DIR", filepath.Join(defaultDataDir, "agent-releases")),
		BundledAgentReleasesDir: strings.TrimSpace(os.Getenv("INFOFLOW_BUNDLED_AGENT_RELEASES_DIR")),
		AgentMaxBinaryMB:        envInt64("INFOFLOW_AGENT_MAX_BINARY_MB", 64),
		PublicURL:               strings.TrimRight(envOr("INFOFLOW_PUBLIC_URL", defaultPublicURL), "/"),
		UpdateBaseURL:           strings.TrimRight(envOr("INFOFLOW_UPDATE_BASE_URL", "https://github.com/sysfox/InfoFlow/releases/latest/download"), "/"),
		UpdateAllowInsecureHTTP: envBool("INFOFLOW_UPDATE_ALLOW_INSECURE_HTTP", false),
		UpdateCheckInterval:     envDuration("INFOFLOW_UPDATE_CHECK_INTERVAL", 6*time.Hour),
		S3AllowPrivateEndpoint:  envBool("INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT", false),
		MetricsToken:            strings.TrimSpace(os.Getenv("INFOFLOW_METRICS_TOKEN")),
	}

	if rawOrigins := strings.TrimSpace(os.Getenv("INFOFLOW_CORS_ORIGINS")); rawOrigins != "" {
		for _, part := range strings.Split(rawOrigins, ",") {
			origin := strings.TrimSpace(part)
			if origin != "" {
				cfg.CORSOrigins = append(cfg.CORSOrigins, strings.TrimRight(origin, "/"))
			}
		}
	}

	if rawProxies := strings.TrimSpace(os.Getenv("INFOFLOW_TRUSTED_PROXIES")); rawProxies != "" {
		for _, part := range strings.Split(rawProxies, ",") {
			entry := strings.TrimSpace(part)
			if entry == "" {
				continue
			}
			if _, err := parseTrustedProxy(entry); err != nil {
				return nil, fmt.Errorf("INFOFLOW_TRUSTED_PROXIES contains invalid IP/CIDR %q: %w", entry, err)
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, entry)
		}
	}

	if cfg.DatabaseURL == "" {
		return nil, errors.New("INFOFLOW_DATABASE_URL is required")
	}
	if cfg.MaxUploadMB <= 0 {
		return nil, errors.New("INFOFLOW_MAX_UPLOAD_MB must be greater than 0")
	}
	if cfg.AgentMaxBinaryMB <= 0 {
		return nil, errors.New("INFOFLOW_AGENT_MAX_BINARY_MB must be greater than 0")
	}
	if cfg.SessionTTL <= 0 {
		return nil, errors.New("INFOFLOW_SESSION_TTL must be greater than 0")
	}

	if cfg.SigningSecret == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("generate signing secret: %w", err)
		}
		cfg.SigningSecret = hex.EncodeToString(buf)
	} else {
		envName := strings.ToLower(envFirst("INFOFLOW_ENV", "GO_ENV", "ENV"))
		isDev := envName == "dev" || envName == "development" || envName == "test"
		if !isDev && !cfg.UpdateAllowInsecureHTTP && len(cfg.SigningSecret) < 32 {
			return nil, errors.New("INFOFLOW_SIGNING_SECRET must be at least 32 characters")
		}
	}

	return cfg, nil
}

func (c *Config) MaxUploadBytes() int64 {
	return c.MaxUploadMB * 1024 * 1024
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envFirst(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func parseTrustedProxy(raw string) (netip.Prefix, error) {
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}
