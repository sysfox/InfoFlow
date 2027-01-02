package slicer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/infoflow/infoflow/backend/internal/httpx"
)

var blockedWorkerPrefixes = func() []netip.Prefix {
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

func isBlockedWorkerAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, p := range blockedWorkerPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveAndValidateWorkerHost(ctx context.Context, host string) ([]netip.Addr, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("worker hostname is empty")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedWorkerAddr(addr) {
			return nil, fmt.Errorf("worker target IP %s is blocked by SSRF policy", addr)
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
		if isBlockedWorkerAddr(a) {
			return nil, fmt.Errorf("worker target %q resolved to blocked IP %s", host, a)
		}
		safe = append(safe, a.Unmap())
	}
	return safe, nil
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.Unmap().IsLoopback()
	}
	return false
}

// validateBrowserDirectOrigin restricts browser_direct workers to a bare loopback origin so a
// stored endpoint cannot steer browsers to arbitrary remote or path-prefixed targets.
func validateBrowserDirectOrigin(u *url.URL, scheme, host string) error {
	if scheme != "http" {
		return httpx.BadRequest("INVALID_ENDPOINT", "browser_direct endpoint must use http://127.0.0.1:<port> or http://localhost:<port>")
	}
	if h := strings.ToLower(host); h != "127.0.0.1" && h != "localhost" {
		return httpx.BadRequest("INVALID_ENDPOINT", "browser_direct endpoint host must be 127.0.0.1 or localhost")
	}
	if n, err := strconv.Atoi(u.Port()); err != nil || n < 1 || n > 65535 {
		return httpx.BadRequest("INVALID_ENDPOINT", "browser_direct endpoint must include a port")
	}
	if strings.Trim(u.EscapedPath(), "/") != "" {
		return httpx.BadRequest("INVALID_ENDPOINT", "browser_direct endpoint must not include a path")
	}
	return nil
}

// validateWorkerEndpoint validates and normalizes a slicer worker endpoint URL.
// - remote_proxy: http/https only, no userinfo, must resolve exclusively to public global-unicast IPs.
// - browser_direct: backend never dials it; only http://127.0.0.1:<port> or http://localhost:<port> with no path.
func validateWorkerEndpoint(mode, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "endpoint_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "invalid endpoint_url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "endpoint_url must use http or https scheme")
	}
	if u.User != nil {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "endpoint_url must not contain credentials")
	}
	host := u.Hostname()
	if host == "" {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "endpoint_url must include a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", httpx.BadRequest("INVALID_ENDPOINT", "endpoint_url must not include query parameters or fragments")
	}

	switch mode {
	case WorkerModeRemoteProxy:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := resolveAndValidateWorkerHost(ctx, host); err != nil {
			return "", httpx.BadRequest("ENDPOINT_BLOCKED", err.Error())
		}
	case WorkerModeBrowserDirect:
		if err := validateBrowserDirectOrigin(u, scheme, host); err != nil {
			return "", err
		}
	default:
		return "", httpx.BadRequest("INVALID_MODE", "mode must be remote_proxy or browser_direct")
	}

	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// newSafeWorkerHTTPClient pins outbound connections to validated global-unicast IPs
// (preventing DNS rebinding TOCTOU) and disables redirects to prevent redirect-based SSRF.
func newSafeWorkerHTTPClient(timeout time.Duration) *http.Client {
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
			safeAddrs, err := resolveAndValidateWorkerHost(ctx, host)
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
