package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedHandlersServeSharedAndLocalAssetsWithCSP(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		handler http.Handler
		paths   []string
	}{
		{"static", Handler(), []string{"/", "/ui.css", "/ui.js", "/app.js"}},
		{"portal", PortalHandler(), []string{"/", "/ui.css", "/ui.js", "/app.js"}},
		{"admin", AdminHandler(), []string{"/", "/ui.css", "/ui.js", "/app.js"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, p := range tc.paths {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, p, nil)
				tc.handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s GET %s = %d, want 200 (body=%s)", tc.name, p, rec.Code, rec.Body.String())
				}
				csp := rec.Header().Get("Content-Security-Policy")
				if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "style-src 'self'") {
					t.Fatalf("%s GET %s missing strict CSP header: %q", tc.name, p, csp)
				}
			}

			// Missing asset must return 404.
			rec404 := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/does-not-exist.js", nil))
			if rec404.Code != http.StatusNotFound {
				t.Fatalf("%s GET missing = %d, want 404", tc.name, rec404.Code)
			}
		})
	}
}

func TestEmbeddedAssetsAreCSPCompliantAndSelfContained(t *testing.T) {
	t.Parallel()

	forbiddenCDNs := []string{
		"cdn.tailwindcss.com",
		"unpkg.com",
		"cdn.jsdelivr.net",
	}
	inlineScriptRe := regexp.MustCompile(`(?is)<script(?:\s[^>]*)?>(.*?)</script>`)
	inlineStyleAttrRe := regexp.MustCompile(`(?i)\bstyle\s*=\s*["']`)
	inlineEventAttrRe := regexp.MustCompile(`(?i)\bon(?:click|change|input|submit|load|error|keydown|keyup|mouseover)\s*=\s*["']`)

	files := []string{
		"shared/ui.js",
		"static/index.html",
		"static/app.js",
		"portal/index.html",
		"portal/app.js",
		"admin/index.html",
		"admin/app.js",
	}

	for _, name := range files {
		raw, err := fs.ReadFile(embeddedAssets, name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		text := string(raw)

		for _, cdn := range forbiddenCDNs {
			if strings.Contains(text, cdn) {
				t.Errorf("%s references forbidden external CDN %q", name, cdn)
			}
		}
		if strings.HasSuffix(name, ".html") {
			for _, m := range inlineScriptRe.FindAllStringSubmatch(text, -1) {
				if strings.TrimSpace(m[1]) != "" {
					t.Errorf("%s contains inline <script> body: %q", name, m[1])
				}
			}
		}
		if inlineStyleAttrRe.MatchString(text) {
			t.Errorf("%s contains inline style= attribute", name)
		}
		if inlineEventAttrRe.MatchString(text) {
			t.Errorf("%s contains inline on*= event handler attribute", name)
		}
	}
}
