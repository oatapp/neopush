package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
)

func TestAdminLoginCSRFCreateTenantAppAndAudit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := storage.NewMemoryStore()
	sessions := authn.NewMemorySessionStore()
	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("aa", 32)})
	idGen, _ := snowflake.New(10)
	sink := analytics.NewService(st, nil)

	pwHash, err := authn.HashPassword("admin-super-secret-password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	_, _ = st.CreateAdminUser(ctx, storage.AdminUser{
		AdminID: 100, Username: "ops-root", Email: "ops@neopush.dev", PasswordHash: pwHash, Status: 1,
	})

	svc := New(st, sessions, ring, idGen, sink, nil, nil, Options{})
	h := svc.Handler()

	// Unauthenticated request fails with 401.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/v1/tenants", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /admin/v1/tenants = %d, want 401", rec.Code)
	}

	// Login with valid username/password.
	loginBody := `{"username":"ops-root","password":"admin-super-secret-password"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/v1/auth/login", strings.NewReader(loginBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d body=%s", rec.Code, rec.Body.String())
	}
	var loginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginResp)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != authn.AdminCookieName {
		t.Fatalf("missing admin session cookie")
	}
	cookie := cookies[0]

	// POST without CSRF token must be rejected with 403.
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", bytes.NewBufferString(`{"slug":"acme","name":"Acme Corp"}`))
	reqNoCSRF.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqNoCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", rec.Code)
	}

	// POST with CSRF creates tenant.
	reqCreateTenant := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", bytes.NewBufferString(`{"slug":"acme","name":"Acme Corp"}`))
	reqCreateTenant.AddCookie(cookie)
	reqCreateTenant.Header.Set("X-CSRF-Token", loginResp.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqCreateTenant)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tenant status = %d body=%s", rec.Code, rec.Body.String())
	}
	var tenantResp struct {
		TenantID string `json:"tenant_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tenantResp)

	// Create two apps under the same tenant (1:N tenant -> apps).
	for _, key := range []string{"acme_ios", "acme_web"} {
		body, _ := json.Marshal(map[string]any{"tenant_id": tenantResp.TenantID, "app_key": key, "name": key})
		req := httptest.NewRequest(http.MethodPost, "/admin/v1/apps", bytes.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", loginResp.CSRFToken)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"app_secret":"`) {
			t.Fatalf("create app %s = %d %s", key, rec.Code, rec.Body.String())
		}
	}

	// Audit log contains login + tenant.create + 2 app.create entries.
	auditReq := httptest.NewRequest(http.MethodGet, "/admin/v1/audit-logs", nil)
	auditReq.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, auditReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tenant.create"`) {
		t.Fatalf("audit logs = %d %s", rec.Code, rec.Body.String())
	}

	// Webhook DLQ listing & replay endpoint validation.
	_ = st.InsertWebhookDeadLetter(ctx, storage.WebhookDeadLetter{
		AppID: 1, TaskID: 2, MsgID: 3, URL: "https://example.com/hook", Payload: []byte(`{"event_id":"e1"}`), LastError: "500",
	})
	dlqReq := httptest.NewRequest(http.MethodGet, "/admin/v1/webhooks/dlq?app_id=1", nil)
	dlqReq.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, dlqReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dead_letters"`) || !strings.Contains(rec.Body.String(), `"e1"`) {
		t.Fatalf("list webhook dlq = %d %s", rec.Code, rec.Body.String())
	}

	// Verify pagination metadata on tenants, apps, admins, audit logs & count-based overview.
	for _, tc := range []string{
		"/admin/v1/tenants?limit=1",
		"/admin/v1/apps?limit=1",
		"/admin/v1/admins?limit=1",
		"/admin/v1/audit-logs?limit=1",
		"/admin/v1/webhooks/dlq?limit=1",
	} {
		req := httptest.NewRequest(http.MethodGet, tc, nil)
		req.AddCookie(cookie)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_more":`) {
			t.Fatalf("GET %s = %d %s", tc, rec.Code, rec.Body.String())
		}
	}
	ovReq := httptest.NewRequest(http.MethodGet, "/admin/v1/overview", nil)
	ovReq.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, ovReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tenant_count":2`) || !strings.Contains(rec.Body.String(), `"app_count":2`) || !strings.Contains(rec.Body.String(), `"recent_dlq_count":1`) {
		t.Fatalf("admin overview = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers on admin response: %v", rec.Header())
	}

	// Reject non-HTTPS SSO issuer_url on tenant creation.
	badSSOReq := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", bytes.NewBufferString(`{"slug":"bad-sso","name":"Bad","sso_config":{"issuer_url":"http://insecure.example","client_id":"cid"}}`))
	badSSOReq.AddCookie(cookie)
	badSSOReq.Header.Set("X-CSRF-Token", loginResp.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badSSOReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("insecure SSO tenant create = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// Nonexistent admin login still returns 401 cleanly (dummy PBKDF2 timing equalizer).
	badLogin := httptest.NewRequest(http.MethodPost, "/admin/v1/auth/login", strings.NewReader(`{"username":"nobody","password":"wrong-password-123"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badLogin)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown admin login = %d, want 401", rec.Code)
	}
}
