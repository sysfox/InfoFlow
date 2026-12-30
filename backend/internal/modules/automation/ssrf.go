package automation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var blockedWebhookPrefixes = func() []netip.Prefix {
	cidrs := []string{
		// IPv4 non-global / special-purpose ranges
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
		// IPv6 non-global / tunneling / special-purpose ranges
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

func isBlockedWebhookAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, p := range blockedWebhookPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveAndValidateWebhookHost(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("webhook hostname is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedWebhookAddr(addr) {
			return nil, fmt.Errorf("webhook target IP %s is blocked by SSRF policy", addr)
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
		if isBlockedWebhookAddr(a) {
			return nil, fmt.Errorf("webhook target %q resolved to blocked IP %s", host, a)
		}
		safe = append(safe, a.Unmap())
	}
	return safe, nil
}

func validateWebhookURL(ctx context.Context, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("webhook url is required")
	}
	if len(trimmed) > 2048 {
		return "", errors.New("webhook url is too long")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("invalid webhook url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("webhook url must use http or https scheme")
	}
	if u.User != nil {
		return "", errors.New("webhook url must not contain credentials")
	}
	host := u.Hostname()
	if host == "" {
		return "", errors.New("webhook url must include a host")
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := resolveAndValidateWebhookHost(resolveCtx, host); err != nil {
		return "", err
	}
	u.Scheme = scheme
	return u.String(), nil
}

// newSafeWebhookHTTPClient pins outbound connections to validated global-unicast IPs
// (preventing DNS rebinding TOCTOU) and disables redirects to prevent redirect-based SSRF.
func newSafeWebhookHTTPClient(timeout time.Duration) *http.Client {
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
			safeAddrs, err := resolveAndValidateWebhookHost(ctx, host)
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
