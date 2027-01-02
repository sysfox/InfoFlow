package config

import (
	"path/filepath"
	"testing"
	"time"
)

func clearRailwayAndInfoFlowEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"PORT",
		"DATABASE_URL",
		"REDIS_URL",
		"RAILWAY_ENVIRONMENT",
		"RAILWAY_PUBLIC_DOMAIN",
		"RAILWAY_VOLUME_MOUNT_PATH",
		"INFOFLOW_ADDR",
		"INFOFLOW_DATABASE_URL",
		"INFOFLOW_REDIS_URL",
		"INFOFLOW_PUBLIC_URL",
		"INFOFLOW_COOKIE_SECURE",
		"INFOFLOW_UPLOAD_DIR",
		"INFOFLOW_BACKUP_DIR",
		"INFOFLOW_REPORT_DIR",
		"INFOFLOW_AGENT_RELEASES_DIR",
		"INFOFLOW_DB_STARTUP_WAIT",
		"INFOFLOW_TRUSTED_PROXIES",
		"INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT",
		"INFOFLOW_SIGNING_SECRET",
		"INFOFLOW_ENV",
		"INFOFLOW_UPDATE_ALLOW_INSECURE_HTTP",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
}

func TestLoadRailwayFallbacks(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)

	t.Setenv("PORT", "9090")
	t.Setenv("DATABASE_URL", "postgres://user:pass@postgres.railway.internal:5432/railway")
	t.Setenv("REDIS_URL", "redis://default:pass@redis.railway.internal:6379")
	t.Setenv("RAILWAY_ENVIRONMENT", "production")
	t.Setenv("RAILWAY_PUBLIC_DOMAIN", "infoflow-prod.up.railway.app/")
	t.Setenv("RAILWAY_VOLUME_MOUNT_PATH", "/data")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Addr != ":9090" {
		t.Fatalf("Addr = %q, want %q", cfg.Addr, ":9090")
	}
	if cfg.DatabaseURL != "postgres://user:pass@postgres.railway.internal:5432/railway" {
		t.Fatalf("DatabaseURL = %q", cfg.DatabaseURL)
	}
	if cfg.RedisURL != "redis://default:pass@redis.railway.internal:6379" {
		t.Fatalf("RedisURL = %q", cfg.RedisURL)
	}
	if cfg.PublicURL != "https://infoflow-prod.up.railway.app" {
		t.Fatalf("PublicURL = %q, want %q", cfg.PublicURL, "https://infoflow-prod.up.railway.app")
	}
	if !cfg.CookieSecure {
		t.Fatalf("CookieSecure = false, want true on Railway")
	}
	if cfg.UploadDir != filepath.Join("/data", "uploads") {
		t.Fatalf("UploadDir = %q, want %q", cfg.UploadDir, filepath.Join("/data", "uploads"))
	}
	if cfg.BackupDir != filepath.Join("/data", "backups") {
		t.Fatalf("BackupDir = %q, want %q", cfg.BackupDir, filepath.Join("/data", "backups"))
	}
	if cfg.ReportDir != filepath.Join("/data", "reports") {
		t.Fatalf("ReportDir = %q, want %q", cfg.ReportDir, filepath.Join("/data", "reports"))
	}
	if cfg.AgentReleasesDir != filepath.Join("/data", "agent-releases") {
		t.Fatalf("AgentReleasesDir = %q, want %q", cfg.AgentReleasesDir, filepath.Join("/data", "agent-releases"))
	}
	if cfg.DBStartupWait != 30*time.Second {
		t.Fatalf("DBStartupWait = %v, want 30s", cfg.DBStartupWait)
	}
}

func TestLoadExplicitInfoFlowOverridesRailway(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)

	t.Setenv("PORT", "9090")
	t.Setenv("DATABASE_URL", "postgres://fallback")
	t.Setenv("REDIS_URL", "redis://fallback")
	t.Setenv("RAILWAY_ENVIRONMENT", "production")
	t.Setenv("RAILWAY_PUBLIC_DOMAIN", "fallback.up.railway.app")
	t.Setenv("RAILWAY_VOLUME_MOUNT_PATH", "/data")

	t.Setenv("INFOFLOW_ADDR", "127.0.0.1:7070")
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://explicit")
	t.Setenv("INFOFLOW_REDIS_URL", "redis://explicit")
	t.Setenv("INFOFLOW_PUBLIC_URL", "https://custom.example.com/")
	t.Setenv("INFOFLOW_COOKIE_SECURE", "false")
	t.Setenv("INFOFLOW_UPLOAD_DIR", "/custom/uploads")
	t.Setenv("INFOFLOW_BACKUP_DIR", "/custom/backups")
	t.Setenv("INFOFLOW_REPORT_DIR", "/custom/reports")
	t.Setenv("INFOFLOW_AGENT_RELEASES_DIR", "/custom/releases")
	t.Setenv("INFOFLOW_DB_STARTUP_WAIT", "5s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Addr != "127.0.0.1:7070" {
		t.Fatalf("Addr = %q, want 127.0.0.1:7070", cfg.Addr)
	}
	if cfg.DatabaseURL != "postgres://explicit" {
		t.Fatalf("DatabaseURL = %q, want postgres://explicit", cfg.DatabaseURL)
	}
	if cfg.RedisURL != "redis://explicit" {
		t.Fatalf("RedisURL = %q, want redis://explicit", cfg.RedisURL)
	}
	if cfg.PublicURL != "https://custom.example.com" {
		t.Fatalf("PublicURL = %q, want https://custom.example.com", cfg.PublicURL)
	}
	if cfg.CookieSecure {
		t.Fatalf("CookieSecure = true, want false when explicitly overridden")
	}
	if cfg.UploadDir != "/custom/uploads" {
		t.Fatalf("UploadDir = %q, want /custom/uploads", cfg.UploadDir)
	}
	if cfg.BackupDir != "/custom/backups" {
		t.Fatalf("BackupDir = %q, want /custom/backups", cfg.BackupDir)
	}
	if cfg.ReportDir != "/custom/reports" {
		t.Fatalf("ReportDir = %q, want /custom/reports", cfg.ReportDir)
	}
	if cfg.AgentReleasesDir != "/custom/releases" {
		t.Fatalf("AgentReleasesDir = %q, want /custom/releases", cfg.AgentReleasesDir)
	}
	if cfg.DBStartupWait != 5*time.Second {
		t.Fatalf("DBStartupWait = %v, want 5s", cfg.DBStartupWait)
	}
}

func TestLoadLocalDefaultsUnchanged(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://local/infoflow")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Fatalf("Addr = %q, want :8080", cfg.Addr)
	}
	if cfg.CookieSecure {
		t.Fatalf("CookieSecure = true, want false locally")
	}
	if cfg.PublicURL != "" {
		t.Fatalf("PublicURL = %q, want empty locally", cfg.PublicURL)
	}
	if cfg.UploadDir != filepath.Join("./data", "uploads") {
		t.Fatalf("UploadDir = %q, want %q", cfg.UploadDir, filepath.Join("./data", "uploads"))
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Fatalf("TrustedProxies = %v, want empty by default", cfg.TrustedProxies)
	}
	if cfg.S3AllowPrivateEndpoint {
		t.Fatalf("S3AllowPrivateEndpoint = true, want false by default")
	}
}

func TestLoadS3AllowPrivateEndpoint(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://local/infoflow")
	t.Setenv("INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if !cfg.S3AllowPrivateEndpoint {
		t.Fatalf("S3AllowPrivateEndpoint = false, want true")
	}
}

func TestLoadTrustedProxies(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://local/infoflow")
	t.Setenv("INFOFLOW_TRUSTED_PROXIES", "127.0.0.1, 10.0.0.0/8, ::1, fc00::/7")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if len(cfg.TrustedProxies) != 4 {
		t.Fatalf("TrustedProxies len = %d, want 4 (%v)", len(cfg.TrustedProxies), cfg.TrustedProxies)
	}

	t.Setenv("INFOFLOW_TRUSTED_PROXIES", "not-a-cidr")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid INFOFLOW_TRUSTED_PROXIES entry")
	}
}

func TestLoadAuthAndInviteRateLimits(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://local/infoflow")
	t.Setenv("INFOFLOW_AUTH_RATE_LIMIT_PER_MIN", "15")
	t.Setenv("INFOFLOW_AUTH_IP_RATE_LIMIT_PER_MIN", "90")
	t.Setenv("INFOFLOW_INVITE_RATE_LIMIT_PER_MIN", "40")
	t.Setenv("INFOFLOW_INVITE_IP_RATE_LIMIT_PER_MIN", "160")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.AuthRateLimitPerMin != 15 || cfg.AuthIPRateLimitPerMin != 90 {
		t.Fatalf("unexpected auth limits: per=%d ip=%d", cfg.AuthRateLimitPerMin, cfg.AuthIPRateLimitPerMin)
	}
	if cfg.InviteRateLimitPerMin != 40 || cfg.InviteIPRateLimitPerMin != 160 {
		t.Fatalf("unexpected invite limits: per=%d ip=%d", cfg.InviteRateLimitPerMin, cfg.InviteIPRateLimitPerMin)
	}
}

func TestLoadSigningSecretMinLength(t *testing.T) {
	clearRailwayAndInfoFlowEnv(t)
	t.Setenv("INFOFLOW_DATABASE_URL", "postgres://local/infoflow")
	t.Setenv("INFOFLOW_SIGNING_SECRET", "too-short-secret")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for short INFOFLOW_SIGNING_SECRET in non-dev mode")
	}

	t.Setenv("INFOFLOW_SIGNING_SECRET", "0123456789abcdef0123456789abcdef")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected 32-char secret to succeed, got: %v", err)
	}
	if len(cfg.SigningSecret) != 32 {
		t.Fatalf("SigningSecret len = %d, want 32", len(cfg.SigningSecret))
	}

	t.Setenv("INFOFLOW_SIGNING_SECRET", "dev-short")
	t.Setenv("INFOFLOW_ENV", "development")
	if _, err := Load(); err != nil {
		t.Fatalf("expected short secret allowed in dev mode, got: %v", err)
	}
}
