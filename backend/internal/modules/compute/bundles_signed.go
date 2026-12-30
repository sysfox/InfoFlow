package compute

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

const (
	bundleUploadSignedURLTTL  = 15 * time.Minute
	maxSignedBundleTokenLen   = 4096
	defaultSignedBundleName   = "bundle.zip"
)

type signedBundleUploadToken struct {
	WorkspaceID uuid.UUID `json:"w"`
	NodeID      uuid.UUID `json:"n"`
	UserID      uuid.UUID `json:"u"`
	Filename    string    `json:"f"`
	MaxBytes    int64     `json:"s,omitempty"`
	ExpiresNano int64     `json:"e"`
	Nonce       string    `json:"x"`
}

func (h *Handler) signBundleUploadPayload(payloadB64 string) string {
	mac := hmac.New(sha256.New, h.bundleUploadKey)
	mac.Write([]byte(payloadB64))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) releaseBundleUploadNonce(nonce string) {
	h.consumedUploadsMu.Lock()
	delete(h.consumedUploads, nonce)
	h.consumedUploadsMu.Unlock()
}

func (h *Handler) claimBundleUploadNonce(nonce string, expiresNano int64) bool {
	nowNano := time.Now().UTC().UnixNano()
	h.consumedUploadsMu.Lock()
	defer h.consumedUploadsMu.Unlock()
	if h.consumedUploads == nil {
		h.consumedUploads = make(map[string]int64)
	}
	for k, exp := range h.consumedUploads {
		if nowNano > exp {
			delete(h.consumedUploads, k)
		}
	}
	if exp, exists := h.consumedUploads[nonce]; exists && nowNano <= exp {
		return false
	}
	if len(h.consumedUploads) >= maxConsumedBundleUploadIDs {
		var oldestKey string
		var oldestExp int64
		first := true
		for k, exp := range h.consumedUploads {
			if first || exp < oldestExp {
				oldestKey = k
				oldestExp = exp
				first = false
			}
		}
		if !first {
			delete(h.consumedUploads, oldestKey)
		}
	}
	h.consumedUploads[nonce] = expiresNano
	return true
}

// SignBundleUploadURL issues a short-lived single-use HMAC-SHA256 signed upload URL
// that streams a bundle directly to an online compute node without exposing any PAT.
func (h *Handler) SignBundleUploadURL(wsID, nodeID, userID uuid.UUID, filename string, sizeHint int64) (string, string, time.Time, error) {
	if strings.TrimSpace(filename) == "" {
		filename = defaultSignedBundleName
	}
	safeName, _, err := sanitizeBundleFilename(filename)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if sizeHint < 0 {
		return "", "", time.Time{}, httpx.BadRequest("INVALID_SIZE", "size_bytes must not be negative")
	}
	maxBundleBytes := h.effectiveMaxBundleBytes(nil)
	if sizeHint > maxBundleBytes {
		return "", "", time.Time{}, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			fmt.Sprintf("bundle exceeds maximum allowed size of %d bytes", maxBundleBytes))
	}
	if len(h.bundleUploadKey) == 0 {
		return "", "", time.Time{}, errors.New("bundle upload signing key is not configured")
	}

	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", "", time.Time{}, err
	}
	exp := time.Now().UTC().Add(bundleUploadSignedURLTTL)
	raw, err := json.Marshal(signedBundleUploadToken{
		WorkspaceID: wsID,
		NodeID:      nodeID,
		UserID:      userID,
		Filename:    safeName,
		MaxBytes:    sizeHint,
		ExpiresNano: exp.UnixNano(),
		Nonce:       hex.EncodeToString(nonce[:]),
	})
	if err != nil {
		return "", "", time.Time{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	token := payloadB64 + "." + h.signBundleUploadPayload(payloadB64)

	relURL := fmt.Sprintf("/api/v1/workspaces/%s/compute/nodes/%s/bundles/signed?token=%s",
		wsID.String(), nodeID.String(), url.QueryEscape(token))
	if pub := strings.TrimRight(strings.TrimSpace(h.opts.PublicURL), "/"); pub != "" {
		return pub + relURL, safeName, exp, nil
	}
	return relURL, safeName, exp, nil
}

func (h *Handler) verifySignedBundleUploadToken(token string) (signedBundleUploadToken, error) {
	if len(h.bundleUploadKey) == 0 {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "bundle upload signing is unavailable")
	}
	if token == "" || len(token) > maxSignedBundleTokenLen {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token")
	}
	gotSig, err := hex.DecodeString(parts[1])
	if err != nil || len(gotSig) != sha256.Size {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token signature")
	}
	mac := hmac.New(sha256.New, h.bundleUploadKey)
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token signature")
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token payload")
	}
	var tok signedBundleUploadToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token payload")
	}
	if tok.Nonce == "" {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid upload token nonce")
	}
	if time.Now().UTC().After(time.Unix(0, tok.ExpiresNano).UTC()) {
		return signedBundleUploadToken{}, httpx.Forbidden("TOKEN_EXPIRED", "upload token has expired")
	}
	safeName, _, err := sanitizeBundleFilename(tok.Filename)
	if err != nil {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid filename in upload token")
	}
	tok.Filename = safeName
	if tok.MaxBytes < 0 {
		return signedBundleUploadToken{}, httpx.Forbidden("INVALID_TOKEN", "invalid size hint in upload token")
	}
	return tok, nil
}

// ServeSignedBundleUpload verifies a short-lived HMAC-SHA256 upload token, re-checks
// active user status and MCP submit permissions, and streams a raw or multipart archive
// straight to an online compute node without writing to master disk.
func (h *Handler) ServeSignedBundleUpload(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		w.Header().Set("Allow", "PUT, POST")
		httpx.WriteError(w, httpx.NewError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "PUT or POST is required"))
		return
	}

	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tok, err := h.verifySignedBundleUploadToken(strings.TrimSpace(r.URL.Query().Get("token")))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tok.WorkspaceID != wsID || tok.NodeID != nodeID {
		httpx.WriteError(w, httpx.Forbidden("TOKEN_MISMATCH", "upload token does not match requested node"))
		return
	}

	active, err := checkUserActiveFn(h, r.Context(), tok.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !active {
		httpx.WriteError(w, httpx.Forbidden("USER_DISABLED", "user account is disabled"))
		return
	}

	access, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, tok.UserID, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.AllowMCP {
		httpx.WriteError(w, httpx.Forbidden("MCP_DISABLED", "MCP access is disabled for this compute node"))
		return
	}
	if !access.AllowMCPSubmit {
		httpx.WriteError(w, httpx.Forbidden("MCP_SUBMIT_DISABLED", "MCP job submission is disabled for this compute node"))
		return
	}

	if !h.IsNodeOnline(nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	if !h.claimBundleUploadNonce(tok.Nonce, tok.ExpiresNano) {
		httpx.WriteError(w, httpx.Forbidden("TOKEN_USED", "upload token has already been used"))
		return
	}
	var succeeded bool
	defer func() {
		if !succeeded {
			h.releaseBundleUploadNonce(tok.Nonce)
		}
	}()

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var (
		bundle   BundleDTO
		filename = tok.Filename
		sizeHint int64
	)

	if strings.HasPrefix(ct, "multipart/") {
		mr, mErr := r.MultipartReader()
		if mErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "invalid multipart stream: "+mErr.Error()))
			return
		}
		var found bool
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "failed to read multipart upload: "+pErr.Error()))
				return
			}
			if part.FormName() != "file" {
				_ = part.Close()
				continue
			}
			found = true
			if pf := strings.TrimSpace(part.FileName()); pf != "" {
				filename = pf
			}
			if rawSize := strings.TrimSpace(r.Header.Get("X-Bundle-Size")); rawSize != "" {
				if n, nErr := strconv.ParseInt(rawSize, 10, 64); nErr == nil && n > 0 {
					sizeHint = n
				}
			}
			bundle, err = h.streamBundleFromReader(r.Context(), wsID, nodeID, tok.UserID, filename, sizeHint, tok.MaxBytes, part)
			_ = part.Close()
			break
		}
		if !found {
			httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "multipart field 'file' is required"))
			return
		}
	} else {
		defer func() { _ = r.Body.Close() }()
		if qf := strings.TrimSpace(r.URL.Query().Get("filename")); qf != "" {
			filename = qf
		} else if hf := strings.TrimSpace(r.Header.Get("X-Filename")); hf != "" {
			filename = hf
		}
		if r.ContentLength > 0 {
			sizeHint = r.ContentLength
		}
		bundle, err = h.streamBundleFromReader(r.Context(), wsID, nodeID, tok.UserID, filename, sizeHint, tok.MaxBytes, r.Body)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	succeeded = true

	// Never record the signed URL or token in audit details.
	h.recordAudit(r.Context(), wsID, &nodeID, &tok.UserID, "compute.bundle.upload_signed", bundle.Filename, map[string]any{
		"bundle_id":  bundle.ID.String(),
		"size_bytes": bundle.SizeBytes,
		"sha256":     bundle.SHA256,
		"source":     "mcp",
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusCreated, bundle)
}
