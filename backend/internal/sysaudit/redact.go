package sysaudit

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	redactedValue = "[REDACTED]"
	maxDepth      = 6
	maxMapKeys    = 64
	maxSliceLen   = 50
	maxStringLen  = 1024
)

var sensitiveKeyTokens = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"authorization",
	"cookie",
	"auth_code",
	"access_code",
	"private_key",
	"session_id",
	"session_hash",
	"credential",
	"signing_secret",
	"webhook_secret",
	"cdn_auth_key",
	"secret_access_key",
	"access_key_id",
	"password_hash",
	"token_hash",
	"code_hash",
	"raw_key",
	"x-api-key",
}

var sensitiveValuePrefixes = []string{
	"if_pat_",
	"if_sess_",
	"bearer ",
	"basic ",
	"$argon2",
	"$2a$",
	"$2b$",
	"$2y$",
}

func isSafeMetadataKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.HasSuffix(lower, "_configured") ||
		strings.HasSuffix(lower, "_masked") ||
		strings.HasSuffix(lower, "_hint") ||
		strings.HasSuffix(lower, "_prefix") ||
		strings.HasSuffix(lower, "_ttl_sec") ||
		strings.HasSuffix(lower, "_count") ||
		strings.HasSuffix(lower, "_len")
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if isSafeMetadataKey(lower) {
		return false
	}
	for _, tok := range sensitiveKeyTokens {
		if strings.Contains(lower, tok) {
			if strings.HasSuffix(lower, "_id") && tok != "session_id" && tok != "access_key_id" {
				return false
			}
			return true
		}
	}
	return false
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			return s[:n]
		}
		n = i
	}
	return s[:n]
}

func sanitizeMetadataValue(v any) any {
	if s, ok := v.(string); ok {
		if len(s) > 32 {
			return redactedValue
		}
		return s
	}
	return sanitizeValue(v, 1)
}

// RedactString scrubs known credential prefixes and truncates overly long strings.
func RedactString(s string) string {
	trimmed := strings.TrimSpace(s)
	lower := strings.ToLower(trimmed)
	for _, prefix := range sensitiveValuePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return redactedValue
		}
	}
	if len(s) > maxStringLen {
		return truncateUTF8(s, maxStringLen) + "...(truncated)"
	}
	if !utf8.ValidString(s) {
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	return s
}

// RedactDetails returns a deep, bounded, secret-redacted copy of details suitable for JSONB storage.
func RedactDetails(details map[string]any) map[string]any {
	if len(details) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, min(len(details), maxMapKeys))
	count := 0
	for k, v := range details {
		if count >= maxMapKeys {
			out["_truncated_keys"] = true
			break
		}
		count++
		if isSensitiveKey(k) {
			out[k] = redactedValue
			continue
		}
		if isSafeMetadataKey(k) {
			out[k] = sanitizeMetadataValue(v)
			continue
		}
		out[k] = sanitizeValue(v, 1)
	}
	return out
}

func sanitizeValue(v any, depth int) any {
	if v == nil {
		return nil
	}
	if depth >= maxDepth {
		return "[MAX_DEPTH]"
	}
	switch val := v.(type) {
	case string:
		return RedactString(val)
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return val
	case map[string]any:
		out := make(map[string]any, min(len(val), maxMapKeys))
		count := 0
		for k, item := range val {
			if count >= maxMapKeys {
				out["_truncated_keys"] = true
				break
			}
			count++
			if isSensitiveKey(k) {
				out[k] = redactedValue
				continue
			}
			if isSafeMetadataKey(k) {
				out[k] = sanitizeMetadataValue(item)
				continue
			}
			out[k] = sanitizeValue(item, depth+1)
		}
		return out
	case []any:
		n := min(len(val), maxSliceLen)
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = sanitizeValue(val[i], depth+1)
		}
		return out
	case []string:
		n := min(len(val), maxSliceLen)
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = RedactString(val[i])
		}
		return out
	case fmt.Stringer:
		return RedactString(val.String())
	default:
		return RedactString(fmt.Sprint(val))
	}
}
