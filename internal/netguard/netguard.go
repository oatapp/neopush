// Package netguard provides SSRF-hardened outbound HTTP clients and URL validation
// for tenant-controlled webhooks and push endpoints.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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
)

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
