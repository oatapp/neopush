package netguard

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewSafeHTTPClientTLSMinVersion(t *testing.T) {
	t.Parallel()
	c := NewSafeHTTPClient(3 * time.Second)
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil {
		t.Fatalf("expected *http.Transport with non-nil TLSClientConfig")
	}
	if tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS MinVersion = 0x%x, want >= 0x%x", tr.TLSClientConfig.MinVersion, tls.VersionTLS12)
	}
}

func TestParseTrustedProxiesAndClientIP(t *testing.T) {
	t.Parallel()

	if _, err := ParseTrustedProxies([]string{"not-an-ip"}); err == nil {
		t.Fatalf("expected error for invalid IP")
	}
	if _, err := ParseTrustedProxies([]string{"10.0.0.0/99"}); err == nil {
		t.Fatalf("expected error for invalid CIDR")
	}

	trusted, err := ParseTrustedProxies([]string{"10.0.0.0/8", "127.0.0.1", "::ffff:192.168.1.10"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies failed: %v", err)
	}

	// Untrusted peer must ignore spoofed X-Forwarded-For and X-Real-IP.
	reqUntrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqUntrusted.RemoteAddr = "203.0.113.9:54321"
	reqUntrusted.Header.Set("X-Forwarded-For", "1.2.3.4")
	reqUntrusted.Header.Set("X-Real-IP", "5.6.7.8")
	if got := ClientIP(reqUntrusted, trusted); got != "203.0.113.9" {
		t.Fatalf("untrusted ClientIP = %q, want 203.0.113.9", got)
	}

	// No trusted proxies configured must ignore headers.
	reqNoTrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqNoTrusted.RemoteAddr = "10.0.0.5:1234"
	reqNoTrusted.Header.Set("X-Forwarded-For", "198.51.100.7")
	if got := ClientIP(reqNoTrusted, nil); got != "10.0.0.5" {
		t.Fatalf("nil trusted ClientIP = %q, want 10.0.0.5", got)
	}

	// Trusted peer walks X-Forwarded-For right-to-left, ignoring attacker-prepended IP.
	reqTrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqTrusted.RemoteAddr = "10.0.0.5:1234"
	reqTrusted.Header.Set("X-Forwarded-For", "9.9.9.9, 198.51.100.42, 10.2.3.4")
	if got := ClientIP(reqTrusted, trusted); got != "198.51.100.42" {
		t.Fatalf("trusted ClientIP = %q, want 198.51.100.42", got)
	}

	// Invalid XFF falls back to valid untrusted X-Real-IP, then peer IP.
	reqFallback := httptest.NewRequest(http.MethodGet, "/", nil)
	reqFallback.RemoteAddr = "127.0.0.1:9999"
	reqFallback.Header.Set("X-Forwarded-For", "bogus, 10.1.1.1")
	reqFallback.Header.Set("X-Real-IP", "198.51.100.55")
	if got := ClientIP(reqFallback, trusted); got != "198.51.100.55" {
		t.Fatalf("X-Real-IP fallback ClientIP = %q, want 198.51.100.55", got)
	}

	reqAllTrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	reqAllTrusted.RemoteAddr = "192.168.1.10:8080"
	reqAllTrusted.Header.Set("X-Forwarded-For", "10.1.1.1, invalid")
	if got := ClientIP(reqAllTrusted, trusted); got != "192.168.1.10" {
		t.Fatalf("all-trusted ClientIP = %q, want 192.168.1.10", got)
	}
}

func TestValidateHTTPOrHTTPSURLAndSafeDeepLink(t *testing.T) {
	t.Parallel()

	if _, err := ValidateHTTPOrHTTPSURL("https://cdn.example.com/a.png"); err != nil {
		t.Fatalf("valid https failed: %v", err)
	}
	if _, err := ValidateHTTPOrHTTPSURL("http://cdn.example.com/a.png"); err != nil {
		t.Fatalf("valid http failed: %v", err)
	}
	for _, bad := range []string{"javascript:alert(1)", "ftp://example.com/x", "https://user:pass@example.com/x", "https:///nohost"} {
		if _, err := ValidateHTTPOrHTTPSURL(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	for _, ok := range []string{"/orders/123", "https://example.com/path", "http://example.com/path", "myapp://open/order?id=1"} {
		if err := ValidateSafeDeepLink(ok); err != nil {
			t.Fatalf("expected valid deep link %q, got %v", ok, err)
		}
	}
	for _, bad := range []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"vbscript:msgbox(1)",
		"data:text/html,<script>",
		"file:///etc/passwd",
		"//evil.example/phish",
		"/bad\npath",
		"orders/123",
		"https://user:pass@example.com",
		"/" + strings.Repeat("a", maxDeepLinkLen+1),
	} {
		if err := ValidateSafeDeepLink(bad); err == nil {
			t.Fatalf("expected deep link %q to be rejected", bad)
		}
	}
}
