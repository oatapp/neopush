package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/oatapp/neopush/web/admin"
	"github.com/oatapp/neopush/web/portal"
	"github.com/oatapp/neopush/web/shared"
	"github.com/oatapp/neopush/web/static"
)

func TestEmbeddedHandlersServeSharedAndLocalAssetsWithCSP(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		handler http.Handler
		paths   []string
	}{
		{"static", Handler(), []string{"/", "/ui.css", "/i18n.js", "/ui.js", "/app.js"}},
		{"portal", PortalHandler(), []string{"/", "/ui.css", "/i18n.js", "/ui.js", "/app.js"}},
		{"admin", AdminHandler(), []string{"/", "/ui.css", "/i18n.js", "/ui.js", "/app.js"}},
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

	files := []struct {
		name string
		fsys fs.FS
		path string
	}{
		{"shared/i18n.js", shared.FS, "i18n.js"},
		{"shared/ui.js", shared.FS, "ui.js"},
		{"static/index.html", static.FS, "index.html"},
		{"static/app.js", static.FS, "app.js"},
		{"portal/index.html", portal.FS, "index.html"},
		{"portal/app.js", portal.FS, "app.js"},
		{"admin/index.html", admin.FS, "index.html"},
		{"admin/app.js", admin.FS, "app.js"},
	}

	for _, f := range files {
		raw, err := fs.ReadFile(f.fsys, f.path)
		if err != nil {
			t.Fatalf("read embedded %s: %v", f.name, err)
		}
		text := string(raw)

		for _, cdn := range forbiddenCDNs {
			if strings.Contains(text, cdn) {
				t.Errorf("%s references forbidden external CDN %q", f.name, cdn)
			}
		}
		if strings.HasSuffix(f.name, ".html") {
			for _, m := range inlineScriptRe.FindAllStringSubmatch(text, -1) {
				if strings.TrimSpace(m[1]) != "" {
					t.Errorf("%s contains inline <script> body: %q", f.name, m[1])
				}
			}
		}
		if inlineStyleAttrRe.MatchString(text) {
			t.Errorf("%s contains inline style= attribute", f.name)
		}
		if inlineEventAttrRe.MatchString(text) {
			t.Errorf("%s contains inline on*= event handler attribute", f.name)
		}
	}
}

func TestEmbeddedHTMLIncludesI18nScript(t *testing.T) {
	t.Parallel()

	pages := []struct {
		name string
		fsys fs.FS
	}{
		{"static/index.html", static.FS},
		{"portal/index.html", portal.FS},
		{"admin/index.html", admin.FS},
	}
	for _, page := range pages {
		raw, err := fs.ReadFile(page.fsys, "index.html")
		if err != nil {
			t.Fatalf("read embedded %s: %v", page.name, err)
		}
		html := string(raw)
		i18nIdx := strings.Index(html, "i18n.js")
		uiIdx := strings.Index(html, "ui.js")
		appIdx := strings.Index(html, "app.js")
		if i18nIdx < 0 || uiIdx < 0 || appIdx < 0 {
			t.Fatalf("%s missing script reference (i18n=%d ui=%d app=%d)", page.name, i18nIdx, uiIdx, appIdx)
		}
		if !(i18nIdx < uiIdx && uiIdx < appIdx) {
			t.Fatalf("%s must load scripts in order i18n.js -> ui.js -> app.js", page.name)
		}
	}
}
