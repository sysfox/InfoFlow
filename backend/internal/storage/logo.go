package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// LogoScopeWorkspace identifies workspace logo HMAC signatures.
	LogoScopeWorkspace = "workspace"
	// LogoScopeProject identifies project logo HMAC signatures.
	LogoScopeProject = "project"

	// LocalLogoURLTTL controls the validity window of HMAC-signed local logo URLs.
	// Rotating or deleting a logo updates logo_storage_key, which immediately
	// invalidates previously issued URLs even within this window.
	LocalLogoURLTTL = 24 * time.Hour

	// MaxLogoBytes caps uploaded workspace/project logo images at 2 MiB.
	MaxLogoBytes int64 = 2 << 20
)

// LogoExtFromMIME maps allowed inline image MIME types to safe file extensions.
func LogoExtFromMIME(mediaType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/gif":
		return ".gif", true
	case "image/webp":
		return ".webp", true
	default:
		return "", false
	}
}

// ValidateLogoMIME sniffs magic bytes to allow only PNG, JPEG, GIF, or WebP images
// and rejects active markup (SVG/HTML/XML) and spoofed Content-Type headers.
func ValidateLogoMIME(headerCT string, sniff []byte) (mediaType, ext string, err error) {
	if len(sniff) == 0 {
		return "", "", &StatusError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_LOGO_TYPE",
			Message: "logo file is empty or invalid",
		}
	}
	sniffed, _, parseErr := mime.ParseMediaType(http.DetectContentType(sniff))
	if parseErr != nil || sniffed == "" {
		return "", "", &StatusError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_LOGO_TYPE",
			Message: "unable to determine image content type",
		}
	}
	sniffed = strings.ToLower(strings.TrimSpace(sniffed))
	if IsActiveMarkupType(sniffed) || !IsSafeInlineImage(sniffed) {
		return "", "", &StatusError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_LOGO_TYPE",
			Message: "logo must be a PNG, JPEG, GIF, or WebP image",
		}
	}
	ext, ok := LogoExtFromMIME(sniffed)
	if !ok {
		return "", "", &StatusError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_LOGO_TYPE",
			Message: "logo must be a PNG, JPEG, GIF, or WebP image",
		}
	}

	if trimmedHeader := strings.TrimSpace(headerCT); trimmedHeader != "" {
		claimed, _, hErr := mime.ParseMediaType(trimmedHeader)
		if hErr != nil {
			return "", "", &StatusError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_LOGO_TYPE",
				Message: "invalid image Content-Type header",
			}
		}
		claimed = strings.ToLower(strings.TrimSpace(claimed))
		if claimed != "" && claimed != "application/octet-stream" && claimed != sniffed {
			return "", "", &StatusError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_LOGO_TYPE",
				Message: "declared image Content-Type does not match file contents",
			}
		}
	}
	return sniffed, ext, nil
}

// SignLogo computes a domain-separated HMAC-SHA256 signature binding scope,
// entityID, logoKey, and expiration timestamp.
func SignLogo(secret, scope, entityID, logoKey string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("logo:" + scope + ":" + entityID + ":" + logoKey + ":" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyLogo validates an HMAC-SHA256 signature produced by SignLogo.
func VerifyLogo(secret, scope, entityID, logoKey string, exp int64, sig string) bool {
	if secret == "" || scope == "" || entityID == "" || logoKey == "" || sig == "" || exp <= 0 {
		return false
	}
	if time.Now().Unix() > exp {
		return false
	}
	expected := SignLogo(secret, scope, entityID, logoKey, exp)
	return hmac.Equal([]byte(expected), []byte(sig))
}

func resolveLogoURL(
	ctx context.Context,
	svc Service,
	signingSecret string,
	scope string,
	entityID uuid.UUID,
	localPath string,
	backend, bucket, key, contentType string,
) string {
	if entityID == uuid.Nil {
		return ""
	}
	b := strings.ToLower(strings.TrimSpace(backend))
	k := strings.TrimSpace(key)
	if b == "" || k == "" {
		return ""
	}

	switch b {
	case BackendLocal:
		if signingSecret == "" {
			return ""
		}
		exp := time.Now().UTC().Add(LocalLogoURLTTL).Unix()
		sig := SignLogo(signingSecret, scope, entityID.String(), k, exp)
		return fmt.Sprintf("%s?exp=%d&sig=%s", localPath, exp, sig)

	case BackendS3:
		if svc == nil || !svc.HasReadableS3() {
			return ""
		}
		var opts PresignOptions
		if IsSafeInlineImage(contentType) {
			opts.ContentType = strings.ToLower(strings.TrimSpace(contentType))
			opts.ContentDisposition = "inline"
		}
		signed, _, err := svc.SignDownloadURL(ctx, ObjectRef{
			Backend: BackendS3,
			Bucket:  strings.TrimSpace(bucket),
			Key:     k,
		}, opts)
		if err != nil {
			slog.Warn("failed to resolve logo download url", "scope", scope, "entity_id", entityID, "error", err)
			return ""
		}
		return signed

	default:
		return ""
	}
}

// ResolveWorkspaceLogoURL returns a browser-usable logo URL for a workspace row.
func ResolveWorkspaceLogoURL(
	ctx context.Context,
	svc Service,
	signingSecret string,
	wsID uuid.UUID,
	backend, bucket, key, contentType string,
) string {
	if wsID == uuid.Nil {
		return ""
	}
	return resolveLogoURL(
		ctx,
		svc,
		signingSecret,
		LogoScopeWorkspace,
		wsID,
		fmt.Sprintf("/api/v1/workspaces/%s/logo", wsID.String()),
		backend,
		bucket,
		key,
		contentType,
	)
}

// ResolveProjectLogoURL returns a browser-usable logo URL for a project row.
func ResolveProjectLogoURL(
	ctx context.Context,
	svc Service,
	signingSecret string,
	wsID, projID uuid.UUID,
	backend, bucket, key, contentType string,
) string {
	if wsID == uuid.Nil || projID == uuid.Nil {
		return ""
	}
	return resolveLogoURL(
		ctx,
		svc,
		signingSecret,
		LogoScopeProject,
		projID,
		fmt.Sprintf("/api/v1/workspaces/%s/projects/%s/logo", wsID.String(), projID.String()),
		backend,
		bucket,
		key,
		contentType,
	)
}

// StoreLogoUpload validates magic bytes, enforces MaxLogoBytes, builds a safe domain key,
// uploads the object, runs optional S3 content moderation, and cleans up on rejection.
func StoreLogoUpload(ctx context.Context, svc Service, kind string, scopeID, objectID uuid.UUID, headerCT string, r io.Reader) (ObjectRef, string, error) {
	if svc == nil {
		return ObjectRef{}, "", ErrNotConfigured
	}
	sniffBuf := make([]byte, 512)
	sniffLen, readErr := io.ReadFull(r, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return ObjectRef{}, "", readErr
	}
	sniff := sniffBuf[:sniffLen]

	mediaType, ext, err := ValidateLogoMIME(headerCT, sniff)
	if err != nil {
		return ObjectRef{}, "", err
	}

	key, err := svc.BuildKey(KeySpec{
		Domain:    DomainLogos,
		Kind:      kind,
		ScopeID:   scopeID.String(),
		CreatedAt: time.Now().UTC(),
		ObjectID:  objectID.String(),
		Ext:       ext,
	})
	if err != nil {
		return ObjectRef{}, "", err
	}

	bodyReader := io.MultiReader(bytes.NewReader(sniff), r)
	ref, _, err := svc.PutObject(ctx, key, bodyReader, PutOptions{
		ContentType:        mediaType,
		ContentDisposition: "inline",
		MaxBytes:           MaxLogoBytes,
	})
	if err != nil {
		if strings.Contains(err.Error(), "exceeds maximum allowed size") {
			return ObjectRef{}, "", &StatusError{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    "FILE_TOO_LARGE",
				Message: fmt.Sprintf("logo exceeds maximum allowed size of %d bytes", MaxLogoBytes),
			}
		}
		return ObjectRef{}, "", err
	}

	if ref.Backend == BackendS3 && svc.ModerationEnabled() {
		if _, modErr := svc.ModerateImage(ctx, ref); modErr != nil {
			_ = svc.DeleteObject(ctx, ref)
			return ObjectRef{}, "", modErr
		}
	}
	return ref, mediaType, nil
}
