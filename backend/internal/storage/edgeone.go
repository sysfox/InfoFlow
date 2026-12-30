package storage

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultEdgeOneSignParam  = "sign"
	defaultEdgeOneTsParam    = "t"
	defaultEdgeOneTimeFormat = "hex"
	defaultEdgeOneUID        = "0"
	defaultEdgeOneTTL        = 10 * time.Minute
)

// EdgeOneConfig configures Tencent Cloud EdgeOne URL authentication signing.
type EdgeOneConfig struct {
	BaseURL              string
	AuthMode             string
	AuthKey              string
	AuthParam            string
	TsParam              string
	TimeFormat           string // "hex" (default, lowercase without 0x) or "dec" for edgeone_type_d
	DefaultTTL           time.Duration
	AllowPrivateEndpoint bool
}

// EdgeOneSigner signs private COS/EdgeOne download URLs using Type A or Type D authentication.
//
// Per official Tencent Cloud EdgeOne Type A / Type D documentation, the signed timestamp
// parameter is the URL generation time (now.Unix()), and EdgeOne checks
// current_time > timestamp + console_validity. Configure the EdgeOne console validity
// duration to match cdn_url_ttl_sec.
type EdgeOneSigner struct {
	baseURL    string
	authMode   string
	authKey    string
	authParam  string
	tsParam    string
	timeFormat string
	defaultTTL time.Duration
	nowFunc    func() time.Time
}

// NewEdgeOneSigner validates cfg and constructs an EdgeOneSigner.
func NewEdgeOneSigner(cfg EdgeOneConfig) (*EdgeOneSigner, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if mode != CDNAuthModeEdgeOneTypeA && mode != CDNAuthModeEdgeOneTypeD {
		return nil, invalidSettingsError("EdgeOne signer only supports edgeone_type_a or edgeone_type_d")
	}
	baseURL, err := ValidateCDNBaseURL(cfg.BaseURL, cfg.AllowPrivateEndpoint)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, invalidSettingsError("cdn_base_url is required for EdgeOne signing")
	}
	authKey := strings.TrimSpace(cfg.AuthKey)
	if authKey == "" {
		return nil, invalidSettingsError("cdn_auth_key is required for EdgeOne signing")
	}
	authParam := strings.TrimSpace(cfg.AuthParam)
	if authParam == "" {
		authParam = defaultEdgeOneSignParam
	}
	if !isSafeQueryParamName(authParam) {
		return nil, invalidSettingsError("invalid cdn_auth_param")
	}
	tsParam := strings.TrimSpace(cfg.TsParam)
	if tsParam == "" {
		tsParam = defaultEdgeOneTsParam
	}
	if !isSafeQueryParamName(tsParam) {
		return nil, invalidSettingsError("invalid cdn_ts_param")
	}
	timeFormat := strings.ToLower(strings.TrimSpace(cfg.TimeFormat))
	if timeFormat == "" {
		timeFormat = defaultEdgeOneTimeFormat
	}
	if timeFormat != "hex" && timeFormat != "dec" {
		return nil, invalidSettingsError("edgeone time_format must be 'hex' or 'dec'")
	}
	ttl := cfg.DefaultTTL
	if ttl <= 0 {
		ttl = defaultEdgeOneTTL
	}
	return &EdgeOneSigner{
		baseURL:    strings.TrimRight(baseURL, "/"),
		authMode:   mode,
		authKey:    authKey,
		authParam:  authParam,
		tsParam:    tsParam,
		timeFormat: timeFormat,
		defaultTTL: ttl,
		nowFunc:    time.Now,
	}, nil
}

func isSafeQueryParamName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// EncodePathSegments applies strict RFC 3986 percent-encoding to each path segment
// while preserving "/" separators. Spaces are encoded as "%20" (never "+").
func EncodePathSegments(key string) string {
	trimmed := strings.TrimLeft(key, "/")
	if trimmed == "" {
		return ""
	}
	segs := strings.Split(trimmed, "/")
	for i, seg := range segs {
		segs[i] = encodeRFC3986Segment(seg)
	}
	return strings.Join(segs, "/")
}

func encodeRFC3986Segment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SignURL generates an EdgeOne authenticated download URL for key.
// The signed timestamp is the URL generation time (now.Unix()); the returned expiresAt
// is now.Add(ttl) for client/cache metadata. Ensure the EdgeOne console validity
// duration matches cdn_url_ttl_sec.
func (s *EdgeOneSigner) SignURL(key string, opts PresignOptions) (string, time.Time, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", time.Time{}, err
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = s.defaultTTL
	}
	now := s.nowFunc().UTC()
	expiresAt := now.Add(ttl)
	randStr, err := randomHex(8)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("generate edgeone nonce: %w", err)
	}
	signed, err := s.signDeterministic(cleaned, now, randStr, defaultEdgeOneUID, opts)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

func (s *EdgeOneSigner) signDeterministic(key string, signedAt time.Time, randStr, uid string, opts PresignOptions) (string, error) {
	encodedKey := EncodePathSegments(key)
	reqPath := "/" + encodedKey
	ts := signedAt.Unix()

	q := url.Values{}
	switch s.authMode {
	case CDNAuthModeEdgeOneTypeA:
		// Type A: md5(path-ts-rand-uid-key) where ts is the URL generation Unix timestamp.
		tsStr := strconv.FormatInt(ts, 10)
		hashInput := fmt.Sprintf("%s-%s-%s-%s-%s", reqPath, tsStr, randStr, uid, s.authKey)
		token := fmt.Sprintf("%s-%s-%s-%s", tsStr, randStr, uid, md5Hex(hashInput))
		q.Set(s.authParam, token)
	case CDNAuthModeEdgeOneTypeD:
		// Type D: md5(key+path+ts), query: sign=...&t=ts (lowercase hex without 0x by default, or dec).
		var tsFormatted string
		if s.timeFormat == "dec" {
			tsFormatted = strconv.FormatInt(ts, 10)
		} else {
			tsFormatted = strconv.FormatInt(ts, 16)
		}
		hashInput := s.authKey + reqPath + tsFormatted
		q.Set(s.authParam, md5Hex(hashInput))
		q.Set(s.tsParam, tsFormatted)
	default:
		return "", invalidSettingsError("unsupported EdgeOne auth mode: " + s.authMode)
	}

	if opts.ContentDisposition != "" {
		q.Set("response-content-disposition", opts.ContentDisposition)
	}
	if opts.ContentType != "" {
		q.Set("response-content-type", opts.ContentType)
	}

	return fmt.Sprintf("%s/%s?%s", s.baseURL, encodedKey, q.Encode()), nil
}
