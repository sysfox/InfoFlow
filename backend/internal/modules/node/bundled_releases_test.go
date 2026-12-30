package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/infoflow/infoflow/backend/internal/ota"
)

func TestSeedBundledAgentReleasesMissingOrEmptyDir(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{
		ReleasesDir:   t.TempDir(),
		SigningSecret: "test-secret",
	})

	if ver, err := h.SeedBundledAgentReleases(context.Background(), ""); err != nil || ver != "" {
		t.Fatalf("empty dir: got (%q, %v), want (\"\", nil)", ver, err)
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if ver, err := h.SeedBundledAgentReleases(context.Background(), missing); err != nil || ver != "" {
		t.Fatalf("missing dir: got (%q, %v), want (\"\", nil)", ver, err)
	}
	emptyDir := t.TempDir()
	if ver, err := h.SeedBundledAgentReleases(context.Background(), emptyDir); err != nil || ver != "" {
		t.Fatalf("dir without manifest: got (%q, %v), want (\"\", nil)", ver, err)
	}
}

func TestSeedBundledAgentReleasesRejectsTraversalAndBadChecksum(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{
		ReleasesDir:   t.TempDir(),
		SigningSecret: "test-secret",
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		dir := t.TempDir()
		manifest := ota.AgentManifest{
			Version: "0.6.1",
			Assets: map[string]ota.AgentAsset{
				"linux-amd64": {
					AgentKind: "gateway",
					OS:        "linux",
					Arch:      "amd64",
					File:      "../evil-binary",
					SHA256:    "0000",
				},
			},
		}
		raw, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(dir, "agent-manifest.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SeedBundledAgentReleases(context.Background(), dir); err == nil {
			t.Fatal("expected error for path traversal filename, got nil")
		}
	})

	t.Run("checksum mismatch rejected", func(t *testing.T) {
		dir := t.TempDir()
		binName := "infoflow-agent-v0.6.1-linux-amd64"
		if err := os.WriteFile(filepath.Join(dir, binName), []byte("real-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		badSum := sha256.Sum256([]byte("other-bytes"))
		manifest := ota.AgentManifest{
			Version: "0.6.1",
			Assets: map[string]ota.AgentAsset{
				"linux-amd64": {
					AgentKind: "gateway",
					OS:        "linux",
					Arch:      "amd64",
					File:      binName,
					SHA256:    hex.EncodeToString(badSum[:]),
				},
			},
		}
		raw, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(dir, "agent-manifest.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SeedBundledAgentReleases(context.Background(), dir); err == nil {
			t.Fatal("expected error for SHA-256 mismatch, got nil")
		}
	})
}
