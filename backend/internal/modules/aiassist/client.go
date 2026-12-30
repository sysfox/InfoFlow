package aiassist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

const (
	maxLLMResponseBytes = 1 << 20 // 1 MiB
	maxUpstreamErrorLen = 300
)

type upstreamError struct {
	statusCode int
	detail     string
}

func (e *upstreamError) Error() string {
	if e.detail == "" {
		return fmt.Sprintf("ai provider returned HTTP %d", e.statusCode)
	}
	return fmt.Sprintf("ai provider returned HTTP %d: %s", e.statusCode, e.detail)
}

func truncateUpstreamError(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxUpstreamErrorLen {
		return s
	}
	return string(runes[:maxUpstreamErrorLen]) + "..."
}

func publicProviderErrorMessage(err error) string {
	var ue *upstreamError
	if errors.As(err, &ue) {
		return fmt.Sprintf("ai provider request failed (HTTP %d)", ue.statusCode)
	}
	return "ai provider request failed"
}

var blockedPrefixes = func() []netip.Prefix {
	cidrs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/96",
		"::ffff:0:0/96",
		"::ffff:0:0:0/96",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2001::/32",
		"2001:2::/48",
		"2001:10::/28",
		"2001:20::/28",
		"2001:db8::/32",
		"2002::/16",
		"fc00::/7",
		"fe80::/10",
		"fec0::/10",
		"ff00::/8",
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}()

func isBlockedAddr(addr netip.Addr, allowLoopback bool) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if allowLoopback && addr.IsLoopback() {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveSafeAddrs(ctx context.Context, host string, allowLoopback bool) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("ai endpoint hostname is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedAddr(addr, allowLoopback) {
			return nil, fmt.Errorf("ai endpoint IP %s is blocked by SSRF policy", addr)
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		if err == nil {
			err = errors.New("no IP addresses resolved")
		}
		return nil, err
	}
	safe := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if isBlockedAddr(a, allowLoopback) {
			return nil, fmt.Errorf("ai endpoint %q resolved to blocked IP %s", host, a)
		}
		safe = append(safe, a.Unmap())
	}
	return safe, nil
}

func validateBaseURL(rawURL string, allowLoopback bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", httpx.BadRequest("INVALID_BASE_URL", "invalid base_url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", httpx.BadRequest("INVALID_BASE_URL", "base_url must use http or https scheme")
	}
	if u.User != nil {
		return "", httpx.BadRequest("INVALID_BASE_URL", "base_url must not contain credentials")
	}
	if u.Hostname() == "" {
		return "", httpx.BadRequest("INVALID_BASE_URL", "base_url must include a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", httpx.BadRequest("INVALID_BASE_URL", "base_url must not contain query parameters or fragments")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := resolveSafeAddrs(ctx, u.Hostname(), allowLoopback); err != nil {
		return "", httpx.BadRequest("ENDPOINT_BLOCKED", err.Error())
	}

	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// newSafeHTTPClient pins outbound dials to validated IPs (preventing DNS rebinding)
// and disables redirects to prevent redirect-based SSRF.
func newSafeHTTPClient(timeout time.Duration, allowLoopback bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: -1,
	}
	transport := &http.Transport{
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			safeAddrs, err := resolveSafeAddrs(ctx, host, allowLoopback)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, a := range safeAddrs {
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func callChatCompletion(ctx context.Context, cfg resolvedConfig, systemPrompt, userPrompt string, allowLoopback bool) (string, error) {
	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"
	payload := map[string]any{
		"model":       cfg.Model,
		"temperature": cfg.Temperature,
		"max_tokens":  cfg.MaxTokens,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	client := newSafeHTTPClient(timeout, allowLoopback && cfg.Provider == "ollama")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMResponseBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxLLMResponseBytes {
		return "", errors.New("ai provider response exceeded maximum size")
	}

	var parsed chatCompletionResponse
	_ = json.Unmarshal(raw, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := ""
		if parsed.Error != nil && parsed.Error.Message != "" {
			detail = truncateUpstreamError(parsed.Error.Message)
		}
		return "", &upstreamError{statusCode: resp.StatusCode, detail: detail}
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("ai provider returned no choices")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}
