// Package netguard provides SSRF-hardened outbound HTTP clients and URL validation
// for tenant-controlled webhooks and push endpoints.
package netguard

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrBlockedAddress indicates an outbound target resolved to a loopback, private, link-local, or reserved IP.
	ErrBlockedAddress = errors.New("netguard: outbound address blocked")
	// ErrInsecureScheme indicates an outbound URL does not use the required https scheme.
	ErrInsecureScheme = errors.New("netguard: https scheme required")
	// ErrRedirectBlocked indicates an outbound HTTP response attempted a redirect.
	ErrRedirectBlocked = errors.New("netguard: outbound redirect blocked")
	// ErrInvalidURL indicates a malformed or disallowed URL or deep link.
	ErrInvalidURL = errors.New("netguard: invalid url")
)

var (
	validCustomSchemeRe    = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)
	blockedDeepLinkSchemes = map[string]struct{}{
		"javascript": {},
		"vbscript":   {},
		"data":       {},
		"file":       {},
	}
)

const maxDeepLinkLen = 2048

var extraBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "This" network (RFC 1122)
	netip.MustParsePrefix("100.64.0.0/10"),   // Shared Address Space / CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF Protocol Assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // Reserved
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("100::/64"),      // Discard-Only (RFC 6666)
	netip.MustParsePrefix("2001:db8::/32"), // Documentation
}

// IsBlockedIP reports whether ip must not be dialed by outbound server requests.
func IsBlockedIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range extraBlockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateHTTPSURL verifies that rawURL is a well-formed HTTPS URL without embedded credentials
// or a literal private/loopback/link-local IP host.
func ValidateHTTPSURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("netguard: parse url: %w", err)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("%w: got %q", ErrInsecureScheme, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: empty host", ErrBlockedAddress)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo not allowed", ErrBlockedAddress)
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && IsBlockedIP(ip) {
		return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
	}
	return u, nil
}

// NewSafeHTTPClient returns an http.Client that blocks redirects and enforces post-DNS
// IP filtering inside net.Dialer.Control to prevent SSRF and DNS rebinding attacks.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   min(timeout, 5*time.Second),
		KeepAlive: 30 * time.Second,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: invalid address %q", ErrBlockedAddress, address)
			}
			if IsBlockedIP(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, ap.Addr())
			}
			return nil
		},
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return ErrRedirectBlocked
		},
	}
}

// ParseTrustedProxies parses CIDR ranges or single IP addresses into normalized netip.Prefix entries.
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("netguard: invalid trusted proxy CIDR %q: %w", s, err)
			}
			addr := p.Addr().Unmap()
			bits := p.Bits()
			if p.Addr().Is4In6() && bits >= 96 {
				bits -= 96
			}
			out = append(out, netip.PrefixFrom(addr, bits).Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("netguard: invalid trusted proxy IP %q: %w", s, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func isTrustedIP(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientIP returns the caller's IP address. X-Forwarded-For and X-Real-IP are only honored
// when the direct peer address belongs to trusted; X-Forwarded-For is walked right-to-left.
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(host)
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if !isTrustedIP(peer, trusted) {
		return peer.String()
	}

	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.TrimSpace(parts[i])
			addr, pErr := netip.ParseAddr(cand)
			if pErr != nil {
				continue
			}
			addr = addr.Unmap()
			if !isTrustedIP(addr, trusted) {
				return addr.String()
			}
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, pErr := netip.ParseAddr(xri); pErr == nil {
			addr = addr.Unmap()
			if !isTrustedIP(addr, trusted) {
				return addr.String()
			}
		}
	}
	return peer.String()
}

// ValidateHTTPOrHTTPSURL verifies that rawURL uses http or https with a non-empty host and no userinfo.
func ValidateHTTPOrHTTPSURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: parse url: %w", ErrInvalidURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: scheme must be http or https, got %q", ErrInvalidURL, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: empty host", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo not allowed", ErrInvalidURL)
	}
	return u, nil
}

// ValidateSafeDeepLink allows relative paths starting with "/" or URLs using http, https,
// or safe custom mobile app schemes, rejecting javascript/vbscript/data/file and control characters.
func ValidateSafeDeepLink(rawURL string) error {
	if len(rawURL) > maxDeepLinkLen {
		return fmt.Errorf("%w: deep_link exceeds %d bytes", ErrInvalidURL, maxDeepLinkLen)
	}
	for i := 0; i < len(rawURL); i++ {
		if rawURL[i] < 0x20 || rawURL[i] == 0x7f {
			return fmt.Errorf("%w: deep_link contains control characters", ErrInvalidURL)
		}
	}
	if strings.HasPrefix(rawURL, "/") {
		if strings.HasPrefix(rawURL, "//") {
			return fmt.Errorf("%w: protocol-relative deep_link not allowed", ErrInvalidURL)
		}
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: parse deep_link: %w", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		return fmt.Errorf("%w: deep_link must be a relative path starting with '/' or include a valid scheme", ErrInvalidURL)
	}
	if _, blocked := blockedDeepLinkSchemes[scheme]; blocked {
		return fmt.Errorf("%w: disallowed deep_link scheme %q", ErrInvalidURL, scheme)
	}
	if !validCustomSchemeRe.MatchString(scheme) {
		return fmt.Errorf("%w: invalid deep_link scheme %q", ErrInvalidURL, scheme)
	}
	if (scheme == "http" || scheme == "https") && (u.Host == "" || u.User != nil) {
		return fmt.Errorf("%w: invalid %s deep_link host or userinfo", ErrInvalidURL, scheme)
	}
	return nil
}
