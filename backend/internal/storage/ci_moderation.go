package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	ciProcessSensitiveContent = "sensitive-content-recognition"
	maxModerationBodyBytes    = 1 << 20 // 1 MiB
	defaultModerationTimeout  = 5 * time.Second
	probePNGSize              = 32 // COS CI requires >= 20x20 pixels
)

type ciRecognitionResultXML struct {
	XMLName  xml.Name `xml:"RecognitionResult"`
	JobID    string   `xml:"JobId"`
	Result   int      `xml:"Result"`
	Label    string   `xml:"Label"`
	SubLabel string   `xml:"SubLabel"`
	Score    int      `xml:"Score"`
}

type ciErrorXML struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

// cosURLEncode encodes s per RFC 3986 (leaving A-Z a-z 0-9 - _ . ~ unencoded;
// spaces become %20, uppercase hex digits).
func cosURLEncode(s string) string {
	return encodeRFC3986Segment(s)
}

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hmacSHA1Hex(key, data string) string {
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}

// BuildCOSAuthHeader computes a Tencent Cloud COS XML V5 Authorization header value
// (q-sign-algorithm=sha1). Never log the returned header or secretKey.
func BuildCOSAuthHeader(
	secretID, secretKey, method, uriPathname string,
	queryParams map[string]string,
	host string,
	now time.Time,
) string {
	ts := now.UTC().Unix()
	keyTime := fmt.Sprintf("%d;%d", ts-60, ts+300)

	// Canonicalize query parameters: lowercase keys, sorted lexicographically.
	type kv struct {
		key string
		val string
	}
	params := make([]kv, 0, len(queryParams))
	for k, v := range queryParams {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		params = append(params, kv{key: lk, val: v})
	}
	sort.Slice(params, func(i, j int) bool {
		return params[i].key < params[j].key
	})

	paramKeyList := make([]string, 0, len(params))
	paramPairs := make([]string, 0, len(params))
	for _, p := range params {
		ek := cosURLEncode(p.key)
		ev := cosURLEncode(p.val)
		paramKeyList = append(paramKeyList, ek)
		paramPairs = append(paramPairs, ek+"="+ev)
	}
	urlParamList := strings.Join(paramKeyList, ";")
	paramString := strings.Join(paramPairs, "&")

	canonicalPath := uriPathname
	if !strings.HasPrefix(canonicalPath, "/") {
		canonicalPath = "/" + canonicalPath
	}

	// Sign only the lowercased host header.
	headerString := "host=" + cosURLEncode(strings.ToLower(strings.TrimSpace(host)))

	httpString := fmt.Sprintf("%s\n%s\n%s\n%s\n",
		strings.ToLower(strings.TrimSpace(method)),
		canonicalPath,
		paramString,
		headerString,
	)

	stringToSign := fmt.Sprintf("sha1\n%s\n%s\n", keyTime, sha1Hex(httpString))
	signKey := hmacSHA1Hex(secretKey, keyTime)
	signature := hmacSHA1Hex(signKey, stringToSign)

	return fmt.Sprintf(
		"q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=host&q-url-param-list=%s&q-signature=%s",
		secretID, keyTime, keyTime, urlParamList, signature,
	)
}

type ciModerationConfig struct {
	Endpoint             string
	Region               string
	Bucket               string
	ForcePathStyle       bool
	AccessKeyID          string
	SecretAccessKey      string
	BizType              string
	BlockSuspect         bool
	FailOpen             bool
	Timeout              time.Duration
	AllowPrivateEndpoint bool
	HTTPClient           *http.Client
	Logger               *slog.Logger
	ForceStrict          bool // Used by TestModeration to report real CI failures even when FailOpen=true
}

// resolveCOSModerationTarget returns the request URL, canonical signed path, and Host header.
func resolveCOSModerationTarget(endpoint, region, bucket, key string, forcePathStyle bool, queryParams map[string]string) (reqURL, uriPathname, host string, err error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", "", "", err
	}
	encodedKey := EncodePathSegments(cleaned)

	var scheme, baseHost, pathPrefix string
	trimmedEP := strings.TrimSpace(endpoint)
	if trimmedEP == "" {
		scheme = "https"
		baseHost = fmt.Sprintf("%s.cos.%s.myqcloud.com", bucket, region)
	} else {
		u, parseErr := url.Parse(trimmedEP)
		if parseErr != nil {
			return "", "", "", invalidSettingsError("invalid COS endpoint URL")
		}
		scheme = strings.ToLower(u.Scheme)
		hostname := u.Hostname()
		port := u.Port()
		lowerHost := strings.ToLower(hostname)
		lowerBucketPrefix := strings.ToLower(bucket) + "."

		switch {
		case forcePathStyle:
			baseHost = u.Host
			pathPrefix = "/" + bucket
		case strings.HasPrefix(lowerHost, lowerBucketPrefix):
			// Endpoint already includes <bucket>. prefix; avoid duplicating it.
			baseHost = u.Host
		case strings.HasSuffix(lowerHost, ".myqcloud.com"):
			if port != "" {
				baseHost = bucket + "." + hostname + ":" + port
			} else {
				baseHost = bucket + "." + hostname
			}
		default:
			// Custom domain already mapped to the bucket or proxy.
			baseHost = u.Host
		}
		if p := strings.TrimRight(u.Path, "/"); p != "" {
			pathPrefix = p + pathPrefix
		}
	}

	uriPathname = pathPrefix + "/" + cleaned
	encodedPath := pathPrefix + "/" + encodedKey

	// Build sorted RFC 3986 query string matching BuildCOSAuthHeader.
	keys := make([]string, 0, len(queryParams))
	for k := range queryParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, cosURLEncode(k)+"="+cosURLEncode(queryParams[k]))
	}
	rawQuery := strings.Join(pairs, "&")

	reqURL = fmt.Sprintf("%s://%s%s?%s", scheme, baseHost, encodedPath, rawQuery)
	return reqURL, uriPathname, baseHost, nil
}

func buildModerationHTTPClient(timeout time.Duration, allowPrivate bool, override *http.Client) *http.Client {
	if override != nil {
		return override
	}
	if allowPrivate {
		return &http.Client{
			Transport: &http.Transport{
				TLSHandshakeTimeout:   5 * time.Second,
				ResponseHeaderTimeout: timeout,
				MaxIdleConns:          16,
				MaxIdleConnsPerHost:   8,
			},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return newSafeHTTPClient(timeout)
}

func moderationRejectedError(label string) error {
	msg := "image rejected by content moderation"
	if strings.TrimSpace(label) != "" {
		msg = fmt.Sprintf("image rejected by content moderation (%s)", label)
	}
	return &StatusError{
		Status:  ErrModerationRejected.Status,
		Code:    ErrModerationRejected.Code,
		Message: msg,
		Err:     ErrModerationRejected,
	}
}

func moderationUnavailableError(reason string) error {
	msg := "content moderation service is unavailable"
	if strings.TrimSpace(reason) != "" {
		msg = fmt.Sprintf("content moderation service is unavailable: %s", reason)
	}
	return &StatusError{
		Status:  ErrModerationUnavailable.Status,
		Code:    ErrModerationUnavailable.Code,
		Message: msg,
		Err:     ErrModerationUnavailable,
	}
}

func callCOSImageModeration(ctx context.Context, cfg ciModerationConfig, key string) (ModerationResult, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultModerationTimeout
	}

	failOrOpen := func(reason string, logAttrs ...any) (ModerationResult, error) {
		if cfg.FailOpen && !cfg.ForceStrict {
			attrs := append([]any{"reason", reason}, logAttrs...)
			logger.Warn("content moderation unavailable; allowing upload due to fail-open policy", attrs...)
			return ModerationResult{Allowed: true, Skipped: true}, nil
		}
		return ModerationResult{Allowed: false}, moderationUnavailableError(reason)
	}

	queryParams := map[string]string{
		"ci-process":         ciProcessSensitiveContent,
		"large-image-detect": "1",
	}
	if bt := strings.TrimSpace(cfg.BizType); bt != "" {
		queryParams["biz-type"] = bt
	}

	reqURL, uriPathname, host, err := resolveCOSModerationTarget(cfg.Endpoint, cfg.Region, cfg.Bucket, key, cfg.ForcePathStyle, queryParams)
	if err != nil {
		return failOrOpen(err.Error())
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return failOrOpen("build moderation request failed")
	}
	req.Host = host
	authHeader := BuildCOSAuthHeader(cfg.AccessKeyID, cfg.SecretAccessKey, http.MethodGet, uriPathname, queryParams, host, time.Now())
	req.Header.Set("Authorization", authHeader)

	client := buildModerationHTTPClient(timeout, cfg.AllowPrivateEndpoint, cfg.HTTPClient)
	resp, err := client.Do(req)
	if err != nil {
		// Never leak raw URLs (which may include internal endpoints or keys) in error messages.
		return failOrOpen("request failed or timed out")
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxModerationBodyBytes+1))
	if readErr != nil {
		return failOrOpen("failed to read moderation response")
	}
	if len(body) > maxModerationBodyBytes {
		return failOrOpen("moderation response exceeded 1 MiB limit")
	}

	if resp.StatusCode != http.StatusOK {
		var ciErr ciErrorXML
		if xml.Unmarshal(body, &ciErr) == nil && (ciErr.Code != "" || ciErr.Message != "") {
			return failOrOpen(fmt.Sprintf("HTTP %d %s: %s", resp.StatusCode, ciErr.Code, ciErr.Message), "status", resp.StatusCode, "ci_code", ciErr.Code)
		}
		return failOrOpen(fmt.Sprintf("HTTP %d", resp.StatusCode), "status", resp.StatusCode)
	}

	var parsed ciRecognitionResultXML
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return failOrOpen("invalid moderation XML response")
	}

	res := ModerationResult{
		Result:   parsed.Result,
		Label:    strings.TrimSpace(parsed.Label),
		SubLabel: strings.TrimSpace(parsed.SubLabel),
		Score:    parsed.Score,
		JobID:    strings.TrimSpace(parsed.JobID),
	}

	switch parsed.Result {
	case 0:
		res.Allowed = true
		return res, nil
	case 1:
		res.Allowed = false
		return res, moderationRejectedError(res.Label)
	case 2:
		if cfg.BlockSuspect {
			res.Allowed = false
			return res, moderationRejectedError(res.Label)
		}
		res.Allowed = true
		logger.Warn("content moderation flagged image as suspect; allowed by configuration",
			"label", res.Label, "score", res.Score, "job_id", res.JobID)
		return res, nil
	default:
		return failOrOpen(fmt.Sprintf("unexpected moderation result code %d", parsed.Result))
	}
}

// generateProbePNG builds a valid 32x32 solid PNG in memory (>= 20x20 COS CI minimum).
func generateProbePNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, probePNGSize, probePNGSize))
	c := color.RGBA{R: 59, G: 130, B: 246, A: 255}
	for y := 0; y < probePNGSize; y++ {
		for x := 0; x < probePNGSize; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func runModerationProbe(ctx context.Context, s3Store *S3Store, cfg ciModerationConfig, keyPrefix string) (*ModerationTestResult, error) {
	start := time.Now()
	pngBytes, err := generateProbePNG()
	if err != nil {
		return &ModerationTestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     "failed to generate probe PNG: " + err.Error(),
		}, nil
	}

	normPrefix, err := NormalizePrefix(keyPrefix)
	if err != nil {
		return &ModerationTestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     err.Error(),
		}, nil
	}
	probeKey := "__infoflow_probe__/moderation-" + uuid.NewString() + ".png"
	if normPrefix != "" {
		probeKey = normPrefix + "/" + probeKey
	}

	if _, err := s3Store.Put(ctx, probeKey, bytes.NewReader(pngBytes), PutOptions{
		ContentType: "image/png",
		MaxBytes:    int64(len(pngBytes)),
	}); err != nil {
		return &ModerationTestResult{
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     "probe upload failed: " + err.Error(),
		}, nil
	}
	defer func() {
		delCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s3Store.Delete(delCtx, probeKey)
	}()

	cfg.ForceStrict = true
	res, modErr := callCOSImageModeration(ctx, cfg, probeKey)
	out := &ModerationTestResult{
		OK:        modErr == nil && res.Allowed,
		Result:    res.Result,
		Label:     res.Label,
		Score:     res.Score,
		LatencyMS: time.Since(start).Milliseconds(),
	}
	if modErr != nil {
		out.Error = modErr.Error()
	}
	return out, nil
}
