package storage

import (
	"fmt"
	"mime"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

const maxObjectKeyLen = 1024

// NormalizePrefix trims leading/trailing slashes and validates an optional global key prefix.
// Allowed characters per segment: [a-zA-Z0-9._-], no empty segments, no "." or "..".
func NormalizePrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, '\\') || strings.ContainsRune(trimmed, 0) {
		return "", invalidKeyError("key_prefix must not contain backslashes or NUL bytes")
	}
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", nil
	}
	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", invalidKeyError("key_prefix must not contain empty or traversal segments")
		}
		for _, r := range seg {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
				return "", invalidKeyError("key_prefix contains invalid characters; allowed: a-z A-Z 0-9 . _ - /")
			}
		}
	}
	return strings.Join(parts, "/"), nil
}

// ValidateRelPath validates a POSIX relative path for compute outputs or sub-objects.
// Rejects leading/trailing slashes, empty segments, "." / "..", backslashes, control chars, and drive letters.
func ValidateRelPath(raw string) (string, error) {
	if raw == "" {
		return "", invalidKeyError("relative path must not be empty")
	}
	if len(raw) > maxObjectKeyLen {
		return "", invalidKeyError("relative path exceeds maximum length")
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", invalidKeyError("relative path must not contain NUL bytes or backslashes")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", invalidKeyError("relative path must not contain control characters")
		}
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") {
		return "", invalidKeyError("relative path must not have leading or trailing slashes")
	}
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", invalidKeyError("relative path must not include a Windows drive prefix")
	}
	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", invalidKeyError("relative path contains empty or traversal segment")
		}
	}
	return strings.Join(parts, "/"), nil
}

// ValidateObjectKey validates a complete object key (no leading "/", no traversal, no control chars).
func ValidateObjectKey(raw string) (string, error) {
	return ValidateRelPath(raw)
}

// SanitizedExt returns a safe lowercase alphanumeric file extension (including the dot), or "".
func SanitizedExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" || !strings.HasPrefix(ext, ".") {
		return ""
	}
	body := ext[1:]
	if len(body) == 0 || len(body) > 16 {
		return ""
	}
	for _, r := range body {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return "." + body
}

// BundleArchiveExt returns the validated archive extension for compute bundles.
func BundleArchiveExt(filename string) string {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		return ".tar.gz"
	case strings.HasSuffix(lower, ".tgz"):
		return ".tgz"
	case strings.HasSuffix(lower, ".tar"):
		return ".tar"
	case strings.HasSuffix(lower, ".zip"):
		return ".zip"
	default:
		return ""
	}
}

func validateExt(ext string) (string, error) {
	if ext == "" {
		return "", nil
	}
	lower := strings.ToLower(ext)
	if !strings.HasPrefix(lower, ".") {
		lower = "." + lower
	}
	if lower == ".tar.gz" {
		return ".tar.gz", nil
	}
	body := lower[1:]
	if len(body) == 0 || len(body) > 16 {
		return "", invalidKeyError("invalid file extension")
	}
	for _, r := range body {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return "", invalidKeyError("invalid file extension characters")
		}
	}
	return lower, nil
}

func normalizeUUID(raw, field string) (string, error) {
	u, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", invalidKeyError(fmt.Sprintf("invalid %s UUID", field))
	}
	return strings.ToLower(u.String()), nil
}

// IsSafeInlineImage reports whether mediaType is safe to render inline in browsers.
func IsSafeInlineImage(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// IsActiveMarkupType reports whether mediaType can execute scripts when served inline.
func IsActiveMarkupType(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/svg+xml", "text/html", "application/xhtml+xml", "text/xml", "application/xml":
		return true
	default:
		return false
	}
}

func isActiveMarkupExt(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".svg", ".svgz", ".html", ".htm", ".xhtml", ".xml":
		return true
	default:
		return false
	}
}

// ClassifyAttachment maps a server-sniffed MIME type and sanitized extension to a top-level
// attachment category. Active markup types (.svg/.html/.xml) are always forced to "other".
func ClassifyAttachment(contentType, ext string) string {
	mt := strings.ToLower(strings.TrimSpace(contentType))
	if parsed, _, err := mime.ParseMediaType(mt); err == nil && parsed != "" {
		mt = strings.ToLower(parsed)
	}
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}

	if IsActiveMarkupType(mt) || isActiveMarkupExt(ext) {
		return CategoryOther
	}

	if IsSafeInlineImage(mt) {
		return CategoryImages
	}

	switch mt {
	case "application/pdf",
		"text/plain",
		"text/markdown",
		"text/csv",
		"application/json",
		"application/msword",
		"application/rtf":
		return CategoryDocs
	}
	if strings.HasPrefix(mt, "application/vnd.openxmlformats-officedocument.") ||
		strings.HasPrefix(mt, "application/vnd.ms-") {
		return CategoryDocs
	}

	switch mt {
	case "application/zip",
		"application/x-zip-compressed",
		"application/gzip",
		"application/x-gzip",
		"application/x-tar",
		"application/x-7z-compressed",
		"application/x-rar-compressed",
		"application/vnd.rar",
		"application/x-bzip2",
		"application/x-xz":
		return CategoryArchives
	}

	switch ext {
	case ".stl", ".3mf", ".obj", ".step", ".stp", ".iges", ".igs", ".gcode", ".bgcode", ".amf", ".ply":
		return CategoryModels
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".md", ".txt", ".csv", ".rtf", ".odt":
		return CategoryDocs
	case ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar":
		return CategoryArchives
	default:
		return CategoryOther
	}
}

// SafeAttachmentHeaders returns safe Content-Type and Content-Disposition metadata to store
// alongside an object in S3/COS so direct EdgeOne access cannot execute inline XSS.
func SafeAttachmentHeaders(contentType, ext, filename string) (safeCT, safeCD string) {
	mt := strings.ToLower(strings.TrimSpace(contentType))
	if parsed, _, err := mime.ParseMediaType(mt); err == nil && parsed != "" {
		mt = strings.ToLower(parsed)
	}
	if mt == "" {
		mt = "application/octet-stream"
	}

	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}

	if IsActiveMarkupType(mt) || isActiveMarkupExt(ext) {
		return "application/octet-stream", BuildContentDisposition("attachment", filename)
	}
	if IsSafeInlineImage(mt) {
		return mt, BuildContentDisposition("inline", filename)
	}
	return mt, BuildContentDisposition("attachment", filename)
}

// BuildContentDisposition builds a safe Content-Disposition header value.
func BuildContentDisposition(disposition, filename string) string {
	disp := "attachment"
	if strings.EqualFold(disposition, "inline") {
		disp = "inline"
	}
	clean := sanitizeHeaderFilename(filename)
	if clean == "" {
		return disp
	}
	return mime.FormatMediaType(disp, map[string]string{"filename": clean})
}

func sanitizeHeaderFilename(filename string) string {
	name := strings.ReplaceAll(filename, "\\", "/")
	base := path.Base(name)
	var b strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || r == '"' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}
	return cleaned
}

// BuildKey constructs a validated top-level domain object key with NO "business/" layer.
func BuildKey(prefix string, spec KeySpec) (string, error) {
	normPrefix, err := NormalizePrefix(prefix)
	if err != nil {
		return "", err
	}
	ts := spec.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}
	yyyy := fmt.Sprintf("%04d", ts.Year())
	mm := fmt.Sprintf("%02d", int(ts.Month()))

	var rel string
	switch spec.Domain {
	case DomainAttachments:
		category := strings.ToLower(strings.TrimSpace(spec.Kind))
		switch category {
		case CategoryImages, CategoryDocs, CategoryModels, CategoryArchives, CategoryOther:
		default:
			return "", invalidKeyError("invalid attachment category: " + category)
		}
		wsID, err := normalizeUUID(spec.ScopeID, "workspace_id")
		if err != nil {
			return "", err
		}
		attID, err := normalizeUUID(spec.ObjectID, "attachment_id")
		if err != nil {
			return "", err
		}
		ext, err := validateExt(spec.Ext)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("attachments/%s/%s/%s/%s/%s%s", category, wsID, yyyy, mm, attID, ext)

	case DomainAvatars:
		userID, err := normalizeUUID(spec.ScopeID, "user_id")
		if err != nil {
			return "", err
		}
		avatarID, err := normalizeUUID(spec.ObjectID, "avatar_id")
		if err != nil {
			return "", err
		}
		ext, err := validateExt(spec.Ext)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("avatars/%s/%s%s", userID, avatarID, ext)

	case DomainLogos:
		kind := strings.ToLower(strings.TrimSpace(spec.Kind))
		switch kind {
		case "workspaces", "projects":
		default:
			return "", invalidKeyError("invalid logo kind: " + kind)
		}
		scopeID, err := normalizeUUID(spec.ScopeID, "scope_id")
		if err != nil {
			return "", err
		}
		logoID, err := normalizeUUID(spec.ObjectID, "logo_id")
		if err != nil {
			return "", err
		}
		ext, err := validateExt(spec.Ext)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("logos/%s/%s/%s%s", kind, scopeID, logoID, ext)

	case DomainCompute:
		wsID, err := normalizeUUID(spec.ScopeID, "workspace_id")
		if err != nil {
			return "", err
		}
		objID, err := normalizeUUID(spec.ObjectID, "object_id")
		if err != nil {
			return "", err
		}
		switch spec.Kind {
		case "bundles":
			ext, err := validateExt(spec.Ext)
			if err != nil {
				return "", err
			}
			rel = fmt.Sprintf("compute/bundles/%s/%s/%s/%s%s", wsID, yyyy, mm, objID, ext)
		case "outputs":
			if spec.RelPath == "" {
				// Prefix-only build is allowed via BuildPrefix; BuildKey requires a file rel_path.
				return "", invalidKeyError("compute outputs key requires RelPath")
			}
			relPath, err := ValidateRelPath(spec.RelPath)
			if err != nil {
				return "", err
			}
			rel = fmt.Sprintf("compute/outputs/%s/%s/%s/%s/%s", wsID, yyyy, mm, objID, relPath)
		default:
			return "", invalidKeyError("invalid compute key kind: " + spec.Kind)
		}

	case DomainBackups:
		objID, err := ValidateRelPath(spec.ObjectID)
		if err != nil {
			return "", err
		}
		ext, err := validateExt(spec.Ext)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("backups/%s/%s/%s%s", yyyy, mm, objID, ext)

	case DomainReleases:
		if spec.Kind == "" || spec.ScopeID == "" || spec.RelPath == "" {
			return "", invalidKeyError("releases key requires Kind, ScopeID, and RelPath")
		}
		kind, err := ValidateRelPath(spec.Kind)
		if err != nil {
			return "", err
		}
		scope, err := ValidateRelPath(spec.ScopeID)
		if err != nil {
			return "", err
		}
		relPath, err := ValidateRelPath(spec.RelPath)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("releases/%s/%s/%s", kind, scope, relPath)

	case DomainReports:
		objID, err := ValidateRelPath(spec.ObjectID)
		if err != nil {
			return "", err
		}
		ext, err := validateExt(spec.Ext)
		if err != nil {
			return "", err
		}
		rel = fmt.Sprintf("reports/%s/%s/%s%s", yyyy, mm, objID, ext)

	default:
		return "", invalidKeyError("unsupported storage domain: " + spec.Domain)
	}

	full := rel
	if normPrefix != "" {
		full = normPrefix + "/" + rel
	}
	return ValidateObjectKey(full)
}

// BuildPrefix builds a normalized directory-style prefix ending with "/".
func BuildPrefix(prefix string, parts ...string) (string, error) {
	normPrefix, err := NormalizePrefix(prefix)
	if err != nil {
		return "", err
	}
	segs := make([]string, 0, len(parts)+1)
	if normPrefix != "" {
		segs = append(segs, normPrefix)
	}
	for _, p := range parts {
		if p == "" {
			continue
		}
		cleaned, err := ValidateRelPath(strings.Trim(p, "/"))
		if err != nil {
			return "", err
		}
		segs = append(segs, cleaned)
	}
	if len(segs) == 0 {
		return "", invalidKeyError("prefix must not be empty")
	}
	return strings.Join(segs, "/") + "/", nil
}
