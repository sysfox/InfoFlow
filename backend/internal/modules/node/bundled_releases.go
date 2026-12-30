package node

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/infoflow/infoflow/backend/internal/ota"
)

// SeedBundledAgentReleases imports agent binaries pre-packaged inside the container image
// (under bundledDir, accompanied by agent-manifest.json) into node_releases.
// It is idempotent, fail-closed on SHA-256 and symlink/path checks, and never downgrades
// is_latest when the database already holds a newer version for a given target.
// Returns the seeded manifest version (empty when no bundled manifest is present).
func (h *Handler) SeedBundledAgentReleases(ctx context.Context, bundledDir string) (string, error) {
	dir := strings.TrimSpace(bundledDir)
	if dir == "" {
		return "", nil
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve bundled releases dir: %w", err)
	}
	manifestPath := filepath.Join(absDir, "agent-manifest.json")
	info, err := os.Lstat(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat bundled agent manifest: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("bundled agent-manifest.json must be a regular file")
	}
	if info.Size() > ota.MaxManifestBytes {
		return "", fmt.Errorf("bundled agent-manifest.json exceeds maximum size (%d bytes)", ota.MaxManifestBytes)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", fmt.Errorf("read bundled agent manifest: %w", err)
	}
	var manifest ota.AgentManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return "", fmt.Errorf("decode bundled agent-manifest.json: %w", err)
	}
	version := strings.TrimSpace(manifest.Version)
	if _, ok := ota.ParseSemver(version); !ok {
		return "", fmt.Errorf("invalid bundled manifest version %q", version)
	}
	if len(manifest.Assets) == 0 {
		return "", nil
	}

	importedOrSkipped := 0
	allOK := true
	var firstErr error

	for key, asset := range manifest.Assets {
		agentKind := normalizeNodeKind(asset.AgentKind)
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "compute-") && strings.TrimSpace(asset.AgentKind) == "" {
			agentKind = NodeKindCompute
		}
		osName := strings.ToLower(strings.TrimSpace(asset.OS))
		if osName == "" {
			osName = "linux"
		}
		arch := normalizeNodeArch(asset.Arch)
		if !isAllowedReleasePlatform(agentKind, osName, arch) {
			continue
		}

		fileName := strings.TrimSpace(asset.File)
		if fileName == "" || filepath.Base(fileName) != fileName || fileName == "." || fileName == ".." || strings.ContainsAny(fileName, `/\`) {
			err := fmt.Errorf("invalid bundled asset filename %q for %s", asset.File, key)
			allOK = false
			if firstErr == nil {
				firstErr = err
			}
			slog.Warn("skipping bundled agent asset with invalid filename", "key", key, "file", asset.File)
			continue
		}

		assetPath := filepath.Join(absDir, fileName)
		rel, relErr := filepath.Rel(absDir, assetPath)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			err := fmt.Errorf("bundled asset path escapes root directory for %s", key)
			allOK = false
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		st, stErr := os.Lstat(assetPath)
		if stErr != nil {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("stat bundled asset %s: %w", fileName, stErr)
			}
			slog.Warn("bundled agent asset missing", "key", key, "file", fileName, "err", stErr)
			continue
		}
		if !st.Mode().IsRegular() {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("bundled asset %s is not a regular file", fileName)
			}
			continue
		}

		maxBytes := h.maxBinaryBytesForKind(agentKind)
		if st.Size() <= 0 || st.Size() > maxBytes {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("bundled asset %s has invalid size %d bytes", fileName, st.Size())
			}
			continue
		}

		f, openErr := os.Open(assetPath)
		if openErr != nil {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("open bundled asset %s: %w", fileName, openErr)
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
		_ = f.Close()
		if readErr != nil {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("read bundled asset %s: %w", fileName, readErr)
			}
			continue
		}
		if int64(len(data)) > maxBytes {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("bundled asset %s exceeds maximum allowed size (%d bytes)", fileName, maxBytes)
			}
			continue
		}

		expectedSHA := strings.ToLower(strings.TrimSpace(asset.SHA256))
		sum := sha256.Sum256(data)
		actualSHA := hex.EncodeToString(sum[:])
		if expectedSHA == "" || subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
			allOK = false
			err := fmt.Errorf("bundled asset %s SHA-256 mismatch: expected %s, got %s", fileName, expectedSHA, actualSHA)
			if firstErr == nil {
				firstErr = err
			}
			slog.Warn("bundled agent asset checksum mismatch", "key", key, "file", fileName)
			continue
		}

		isLatest := true
		if h.db != nil && h.db.ActivePool() != nil {
			if existing, relErr := h.latestReleaseForTarget(ctx, agentKind, osName, arch); relErr == nil {
				if ota.IsNewer(existing.Version, version) {
					isLatest = false
				}
			}
		}

		if _, impErr := h.ImportAgentRelease(ctx, ota.ImportAgentReleaseInput{
			AgentKind:    agentKind,
			Version:      version,
			OS:           osName,
			Arch:         arch,
			Filename:     fileName,
			Data:         data,
			SHA256:       actualSHA,
			ReleaseNotes: manifest.ReleaseNotes,
			IsLatest:     isLatest,
		}); impErr != nil {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("import bundled asset %s: %w", fileName, impErr)
			}
			slog.Warn("failed to import bundled agent asset", "key", key, "file", fileName, "err", impErr)
			continue
		}
		importedOrSkipped++
	}

	if !allOK {
		return "", firstErr
	}
	if importedOrSkipped == 0 {
		return "", nil
	}
	return version, nil
}
