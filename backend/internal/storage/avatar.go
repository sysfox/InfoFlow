package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// LocalAvatarURLTTL controls the validity window of HMAC-signed local avatar URLs.
// Rotating or deleting an avatar updates users.avatar_storage_key, which immediately
// invalidates previously issued URLs even within this window.
const LocalAvatarURLTTL = 24 * time.Hour

// SignAvatar computes a domain-separated HMAC-SHA256 signature binding userID,
// avatarKey, and expiration timestamp so rotated/deleted avatars invalidate old URLs.
func SignAvatar(secret, userID, avatarKey string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("avatar:" + userID + ":" + avatarKey + ":" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyAvatar validates an HMAC-SHA256 signature produced by SignAvatar.
func VerifyAvatar(secret, userID, avatarKey string, exp int64, sig string) bool {
	if secret == "" || userID == "" || avatarKey == "" || sig == "" || exp <= 0 {
		return false
	}
	if time.Now().Unix() > exp {
		return false
	}
	expected := SignAvatar(secret, userID, avatarKey, exp)
	return hmac.Equal([]byte(expected), []byte(sig))
}

// ResolveAvatarURL returns a browser-usable avatar URL for a user row without ever
// failing the caller: returns "" when unset, misconfigured, or on bucket mismatch.
func ResolveAvatarURL(
	ctx context.Context,
	svc Service,
	signingSecret string,
	userID uuid.UUID,
	backend, bucket, key, contentType string,
) string {
	if userID == uuid.Nil {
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
		exp := time.Now().UTC().Add(LocalAvatarURLTTL).Unix()
		sig := SignAvatar(signingSecret, userID.String(), k, exp)
		return fmt.Sprintf("/api/v1/users/%s/avatar?exp=%d&sig=%s", userID.String(), exp, sig)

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
			slog.Warn("failed to resolve avatar download url", "user_id", userID, "error", err)
			return ""
		}
		return signed

	default:
		return ""
	}
}
