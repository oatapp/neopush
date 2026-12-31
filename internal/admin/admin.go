// Package admin implements NeoPush's internal Admin Dashboard HTTP API (/admin/v1/*),
// authenticated via isolated local username/password sessions (PBKDF2-SHA256 + login throttling + CSRF)
// and designed to bind strictly to NEOPUSH_ADMIN_ADDR.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/authz"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
)

const (
	adminIdleTTL = 30 * time.Minute
	adminAbsTTL  = 8 * time.Hour
	maxAdminBody = 1 << 20
)

// Options configures Admin Dashboard security, proxy trust, and optional secret-cache invalidation callbacks.
type Options struct {
	SecureCookies      bool
	EnableHSTS         bool
	AllowUnsafeURLs    bool
	TrustedProxies     []netip.Prefix
	OnInvalidateSecret func(appID int64)
}

// ConnectionCounter reports active long-lived connections when an in-process gateway is attached.
type ConnectionCounter interface {
	ConnectionCount() int64
}

// Service exposes /admin/v1/* endpoints and optional embedded Admin UI.
type Service struct {
	store     storage.Store
	sessions  authn.SessionStore
	throttler *authn.LoginThrottler
	keyring   *config.KeyRing
	idGen     *snowflake.Generator
	analytics *analytics.Service
	gateway   ConnectionCounter
	uiHandler http.Handler
	opts      Options
	mux       *http.ServeMux
}

// New creates a configured Admin Dashboard Service.
func New(
	store storage.Store,
	sessions authn.SessionStore,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	sink *analytics.Service,
	gw ConnectionCounter,
	uiHandler http.Handler,
	opts Options,
) *Service {
	if sessions == nil {
		sessions = authn.NewMemorySessionStore()
	}
	s := &Service{
		store:     store,
		sessions:  sessions,
		throttler: authn.NewLoginThrottler(5, 15*time.Minute),
		keyring:   keyring,
		idGen:     idGen,
		analytics: sink,
		gateway:   gw,
		uiHandler: uiHandler,
		opts:      opts,
		mux:       http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the Admin Dashboard HTTP handler with security headers applied.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		if s.opts.EnableHSTS {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Service) registerRoutes() {
	s.mux.HandleFunc("POST /admin/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /admin/v1/auth/logout", s.requireAdmin(s.handleLogout))
	s.mux.HandleFunc("GET /admin/v1/me", s.requireAdmin(s.handleMe))
	s.mux.HandleFunc("GET /admin/v1/overview", s.requireAdmin(s.handleOverview))

	s.mux.HandleFunc("GET /admin/v1/tenants", s.requireAdmin(s.handleListTenants))
	s.mux.HandleFunc("POST /admin/v1/tenants", s.requireAdmin(s.handleCreateTenant))
	s.mux.HandleFunc("PUT /admin/v1/tenants/{tenant_id}", s.requireAdmin(s.handleUpdateTenant))
	s.mux.HandleFunc("POST /admin/v1/tenants/{tenant_id}/members", s.requireAdmin(s.handleAssignTenantMember))

	s.mux.HandleFunc("GET /admin/v1/apps", s.requireAdmin(s.handleListApps))
	s.mux.HandleFunc("POST /admin/v1/apps", s.requireAdmin(s.handleCreateApp))
	s.mux.HandleFunc("PUT /admin/v1/apps/{app_id}", s.requireAdmin(s.handleUpdateApp))

	s.mux.HandleFunc("GET /admin/v1/admins", s.requireAdmin(s.handleListAdmins))
	s.mux.HandleFunc("POST /admin/v1/admins", s.requireAdmin(s.handleCreateAdmin))
	s.mux.HandleFunc("POST /admin/v1/crypto/rotate", s.requireAdmin(s.handleRotateMasterKeys))
	s.mux.HandleFunc("GET /admin/v1/audit-logs", s.requireAdmin(s.handleListAuditLogs))
	s.mux.HandleFunc("GET /admin/v1/webhooks/dlq", s.requireAdmin(s.handleListWebhookDLQ))
	s.mux.HandleFunc("POST /admin/v1/webhooks/dlq/{id}/replay", s.requireAdmin(s.handleReplayWebhookDLQ))

	if s.uiHandler != nil {
		s.mux.Handle("GET /admin/", http.StripPrefix("/admin/", s.uiHandler))
		s.mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/admin/", http.StatusFound)
		})
	}
}

func (s *Service) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(authn.AdminCookieName)
		if err != nil || cookie.Value == "" {
			writeJSONError(w, http.StatusUnauthorized, "admin authentication required")
			return
		}
		sess, err := s.sessions.Get(r.Context(), authn.NamespaceAdmin, cookie.Value)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "admin session expired or invalid")
			return
		}
		user, err := s.store.GetAdminUserByID(r.Context(), sess.SubjectID)
		if err != nil || user.Status != 1 {
			_ = s.sessions.Delete(r.Context(), authn.NamespaceAdmin, sess.ID)
			writeJSONError(w, http.StatusUnauthorized, "admin account disabled")
			return
		}
		if !authn.VerifyCSRF(r, sess.CSRFToken) {
			writeJSONError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		_ = s.sessions.Touch(r.Context(), authn.NamespaceAdmin, sess.ID, adminIdleTTL)

		p := authz.AdminPrincipal{
			AdminID:   user.AdminID,
			Username:  user.Username,
			Email:     user.Email,
			SessionID: sess.ID,
			CSRFToken: sess.CSRFToken,
		}
		next(w, r.WithContext(authz.WithAdmin(r.Context(), p)))
	}
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Username == "" || req.Password == "" {
		writeJSONError(w, http.StatusBadRequest, "username and password are required")
		return
	}
	now := time.Now().UTC()
	ip := clientIP(r, s.opts.TrustedProxies)
	if err := s.throttler.Check("ip:"+ip, now); err != nil {
		w.Header().Set("Retry-After", "60")
		writeJSONError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}
	if err := s.throttler.Check("user:"+req.Username, now); err != nil {
		w.Header().Set("Retry-After", "60")
		writeJSONError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}

	user, err := s.store.GetAdminUserByUsername(r.Context(), req.Username)
	if err != nil || user.Status != 1 {
		authn.DummyVerifyPassword(req.Password)
		s.throttler.RecordFailure("ip:"+ip, now)
		s.throttler.RecordFailure("user:"+req.Username, now)
		writeJSONError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if !authn.VerifyPassword(req.Password, user.PasswordHash) {
		s.throttler.RecordFailure("ip:"+ip, now)
		s.throttler.RecordFailure("user:"+req.Username, now)
		writeJSONError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.throttler.Reset("ip:" + ip)
	s.throttler.Reset("user:" + req.Username)

	sess, err := s.sessions.Create(r.Context(), authn.Session{
		Namespace: authn.NamespaceAdmin,
		SubjectID: user.AdminID,
		Username:  user.Username,
		Email:     user.Email,
	}, adminIdleTTL, adminAbsTTL)
	if err != nil {
		slog.ErrorContext(r.Context(), "create admin session failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	_ = s.store.UpdateAdminLastLogin(r.Context(), user.AdminID, now)
	s.recordAudit(r, user.AdminID, "admin.login", 0, 0, user.Username, nil)

	authn.SetSessionCookieWithPath(w, authn.AdminCookieName, sess.ID, "/admin", int(adminAbsTTL.Seconds()), s.opts.SecureCookies)
	writeJSON(w, http.StatusOK, map[string]any{
		"admin_id":   strconv.FormatInt(user.AdminID, 10),
		"username":   user.Username,
		"email":      user.Email,
		"csrf_token": sess.CSRFToken,
	})
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	_ = s.sessions.Delete(r.Context(), authn.NamespaceAdmin, p.SessionID)
	authn.ClearSessionCookieWithPath(w, authn.AdminCookieName, "/admin", s.opts.SecureCookies)
	s.recordAudit(r, p.AdminID, "admin.logout", 0, 0, p.Username, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"admin_id":   strconv.FormatInt(p.AdminID, 10),
		"username":   p.Username,
		"email":      p.Email,
		"csrf_token": p.CSRFToken,
	})
}

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) {
	tenantCount, err := s.store.CountTenants(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	appCount, err := s.store.CountApps(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	dlqCount, _ := s.store.CountWebhookDeadLetters(r.Context(), 0)
	health, _ := s.store.CheckDefaultPartitionsNonEmpty(r.Context())

	var conns int64
	if s.gateway != nil {
		conns = s.gateway.ConnectionCount()
	}
	funnel := map[string]int64{}
	if s.analytics != nil {
		m := s.analytics.Metrics()
		funnel = map[string]int64{
			"accepted":   m.EventsAccepted.Load(),
			"dispatched": m.EventsDispatched.Load(),
			"delivered":  m.EventsDelivered.Load(),
			"displayed":  m.EventsDisplayed.Load(),
			"clicked":    m.EventsClicked.Load(),
			"failed":     m.EventsFailed.Load(),
			"revoked":    m.EventsRevoked.Load(),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active_connections": conns,
		"tenant_count":       tenantCount,
		"app_count":          appCount,
		"funnel_totals":      funnel,
		"partition_health":   health,
		"recent_dlq_count":   dlqCount,
	})
}

func (s *Service) handleListTenants(w http.ResponseWriter, r *http.Request) {
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListTenantsPage(r.Context(), storage.TenantListFilter{Search: q}, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, t := range page.Items {
		out = append(out, map[string]any{
			"tenant_id":      strconv.FormatInt(t.TenantID, 10),
			"slug":           t.Slug,
			"name":           t.Name,
			"has_sso_config": len(t.SSOConfigEnc) > 0,
			"status":         t.Status,
			"created_at":     t.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenants":     out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func validateSSOConfig(raw json.RawMessage, allowUnsafe bool) error {
	var cfg authn.OIDCConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return errors.New("invalid sso_config json")
	}
	if cfg.IssuerURL == "" || cfg.ClientID == "" {
		return errors.New("sso_config requires issuer_url and client_id")
	}
	if !allowUnsafe {
		if _, err := netguard.ValidateHTTPSURL(cfg.IssuerURL); err != nil {
			return errors.New("sso_config issuer_url must be a public https url")
		}
		if cfg.RedirectURL != "" {
			if _, err := netguard.ValidateHTTPSURL(cfg.RedirectURL); err != nil {
				return errors.New("sso_config redirect_url must be a public https url")
			}
		}
	}
	return nil
}

func (s *Service) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	var req struct {
		Slug      string          `json:"slug"`
		Name      string          `json:"name"`
		SSOConfig json.RawMessage `json:"sso_config,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Slug == "" || req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "slug and name are required")
		return
	}
	var ssoEnc []byte
	if len(req.SSOConfig) > 0 {
		if err := validateSSOConfig(req.SSOConfig, s.opts.AllowUnsafeURLs); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		var err error
		ssoEnc, err = s.keyring.Encrypt(req.SSOConfig)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	t, err := s.store.CreateTenant(r.Context(), storage.Tenant{
		TenantID:     s.idGen.NextID(),
		Slug:         req.Slug,
		Name:         req.Name,
		SSOConfigEnc: ssoEnc,
		Status:       1,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.AdminID, "tenant.create", t.TenantID, 0, t.Slug, map[string]any{"name": t.Name})
	writeJSON(w, http.StatusCreated, map[string]any{
		"tenant_id": strconv.FormatInt(t.TenantID, 10),
		"slug":      t.Slug,
		"name":      t.Name,
		"status":    t.Status,
	})
}

func (s *Service) handleUpdateTenant(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
		return
	}
	var req struct {
		Name      string          `json:"name,omitempty"`
		Status    *int16          `json:"status,omitempty"`
		SSOConfig json.RawMessage `json:"sso_config,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	existing, err := s.store.GetTenant(r.Context(), tenantID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	status := existing.Status
	if req.Status != nil {
		if *req.Status != 0 && *req.Status != 1 {
			writeJSONError(w, http.StatusBadRequest, "status must be 0 or 1")
			return
		}
		status = *req.Status
	}
	var ssoEnc []byte
	if len(req.SSOConfig) > 0 {
		if err := validateSSOConfig(req.SSOConfig, s.opts.AllowUnsafeURLs); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		ssoEnc, err = s.keyring.Encrypt(req.SSOConfig)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	if err := s.store.UpdateTenant(r.Context(), storage.Tenant{
		TenantID:     tenantID,
		Name:         req.Name,
		Status:       status,
		SSOConfigEnc: ssoEnc,
	}); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.AdminID, "tenant.update", tenantID, 0, existing.Slug, map[string]any{"status": status})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleAssignTenantMember(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
		return
	}
	var req struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil || req.UserID == "" || !authz.ValidRole(req.Role) {
		writeJSONError(w, http.StatusBadRequest, "valid user_id and role (owner|operator|viewer) are required")
		return
	}
	uid, err := strconv.ParseInt(req.UserID, 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := s.store.UpsertTenantMembership(r.Context(), storage.TenantMembership{
		TenantID: tenantID,
		UserID:   uid,
		Role:     req.Role,
	}); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.AdminID, "tenant.member.assign", tenantID, 0, req.UserID, map[string]any{"role": req.Role})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleListApps(w http.ResponseWriter, r *http.Request) {
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tenantID int64
	if raw := r.URL.Query().Get("tenant_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
			return
		}
		tenantID = v
	}
	page, err := s.store.ListAppsPage(r.Context(), storage.AppListFilter{
		TenantID: tenantID,
		Search:   q,
	}, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, a := range page.Items {
		out = append(out, map[string]any{
			"app_id":         strconv.FormatInt(a.AppID, 10),
			"tenant_id":      strconv.FormatInt(a.TenantID, 10),
			"app_key":        a.AppKey,
			"name":           a.Name,
			"qps_limit":      a.QPSLimit,
			"daily_user_cap": a.DailyUserCap,
			"status":         a.Status,
			"created_at":     a.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps":        out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleCreateApp(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	var req struct {
		TenantID      string          `json:"tenant_id,omitempty"`
		AppKey        string          `json:"app_key"`
		AppSecret     string          `json:"app_secret,omitempty"`
		Name          string          `json:"name"`
		VendorConfigs json.RawMessage `json:"vendor_configs,omitempty"`
		WebhookURL    string          `json:"webhook_url,omitempty"`
		WebhookSecret string          `json:"webhook_secret,omitempty"`
		QPSLimit      int             `json:"qps_limit,omitempty"`
		DailyUserCap  int             `json:"daily_user_cap,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil || req.AppKey == "" || req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "app_key and name are required")
		return
	}
	tenantID := int64(1)
	if req.TenantID != "" {
		var err error
		tenantID, err = strconv.ParseInt(req.TenantID, 10, 64)
		if err != nil || tenantID <= 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
			return
		}
	}
	if _, err := s.store.GetTenant(r.Context(), tenantID); err != nil {
		s.writeError(w, r, err)
		return
	}
	if req.WebhookURL != "" && !s.opts.AllowUnsafeURLs {
		if _, err := netguard.ValidateHTTPSURL(req.WebhookURL); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid or disallowed webhook_url")
			return
		}
	}
	plainSecret := req.AppSecret
	if plainSecret == "" {
		var err error
		plainSecret, err = authn.NewRandomToken(32)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	secEnc, err := s.keyring.Encrypt([]byte(plainSecret))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var vendorEnc, whEnc []byte
	if len(req.VendorConfigs) > 0 {
		vendorEnc, err = s.keyring.Encrypt(req.VendorConfigs)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	if req.WebhookSecret != "" {
		whEnc, err = s.keyring.Encrypt([]byte(req.WebhookSecret))
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}

	app, err := s.store.CreateApp(r.Context(), storage.App{
		AppID:            s.idGen.NextID(),
		TenantID:         tenantID,
		AppKey:           req.AppKey,
		AppSecretEnc:     secEnc,
		Name:             req.Name,
		VendorConfigsEnc: vendorEnc,
		WebhookURL:       req.WebhookURL,
		WebhookSecretEnc: whEnc,
		QPSLimit:         req.QPSLimit,
		DailyUserCap:     req.DailyUserCap,
		Status:           1,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.AdminID, "app.create", tenantID, app.AppID, app.AppKey, map[string]any{"name": app.Name})
	// AppSecret is shown once on creation and never readable again.
	writeJSON(w, http.StatusCreated, map[string]any{
		"app_id":     strconv.FormatInt(app.AppID, 10),
		"tenant_id":  strconv.FormatInt(app.TenantID, 10),
		"app_key":    app.AppKey,
		"app_secret": plainSecret,
		"name":       app.Name,
	})
}

func (s *Service) handleUpdateApp(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	appID, err := strconv.ParseInt(r.PathValue("app_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid app_id")
		return
	}
	var req struct {
		Status       *int16 `json:"status,omitempty"`
		QPSLimit     *int   `json:"qps_limit,omitempty"`
		DailyUserCap *int   `json:"daily_user_cap,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	app, err := s.store.GetAppByID(r.Context(), appID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if req.Status != nil {
		if *req.Status != 0 && *req.Status != 1 {
			writeJSONError(w, http.StatusBadRequest, "status must be 0 or 1")
			return
		}
		if err := s.store.UpdateAppStatus(r.Context(), appID, *req.Status); err != nil {
			s.writeError(w, r, err)
			return
		}
		if s.opts.OnInvalidateSecret != nil {
			s.opts.OnInvalidateSecret(appID)
		}
	}
	if req.QPSLimit != nil || req.DailyUserCap != nil {
		qps := app.QPSLimit
		capDay := app.DailyUserCap
		if req.QPSLimit != nil {
			qps = *req.QPSLimit
		}
		if req.DailyUserCap != nil {
			capDay = *req.DailyUserCap
		}
		if err := s.store.UpdateAppQuotas(r.Context(), appID, qps, capDay); err != nil {
			s.writeError(w, r, err)
			return
		}
		if s.opts.OnInvalidateSecret != nil {
			s.opts.OnInvalidateSecret(appID)
		}
	}
	s.recordAudit(r, p.AdminID, "app.update", app.TenantID, appID, app.AppKey, req)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleListAdmins(w http.ResponseWriter, r *http.Request) {
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListAdminUsersPage(r.Context(), q, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, a := range page.Items {
		out = append(out, map[string]any{
			"admin_id":      strconv.FormatInt(a.AdminID, 10),
			"username":      a.Username,
			"email":         a.Email,
			"status":        a.Status,
			"last_login_at": a.LastLoginAt,
			"created_at":    a.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"admins":      out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleCreateAdmin(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email,omitempty"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Username == "" || req.Password == "" {
		writeJSONError(w, http.StatusBadRequest, "username and password are required")
		return
	}
	hash, err := authn.HashPassword(req.Password)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.store.CreateAdminUser(r.Context(), storage.AdminUser{
		AdminID:      s.idGen.NextID(),
		Username:     req.Username,
		Email:        req.Email,
		PasswordHash: hash,
		Status:       1,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.AdminID, "admin.create", 0, 0, created.Username, nil)
	writeJSON(w, http.StatusCreated, map[string]any{
		"admin_id": strconv.FormatInt(created.AdminID, 10),
		"username": created.Username,
		"email":    created.Email,
	})
}

func (s *Service) handleRotateMasterKeys(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	rotatedApps := 0
	cursor := ""
	for {
		page, err := s.store.ListAppsPage(r.Context(), storage.AppListFilter{}, cursor, 200)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		for _, a := range page.Items {
			changed := false
			if need, err := s.keyring.NeedsRotation(a.AppSecretEnc); err == nil && need {
				reEnc, err := s.keyring.ReEncrypt(a.AppSecretEnc)
				if err != nil {
					s.writeError(w, r, err)
					return
				}
				if err := s.store.UpdateAppSecret(r.Context(), a.AppID, reEnc); err != nil {
					s.writeError(w, r, err)
					return
				}
				changed = true
			}
			if len(a.VendorConfigsEnc) > 0 {
				if need, err := s.keyring.NeedsRotation(a.VendorConfigsEnc); err == nil && need {
					reEnc, err := s.keyring.ReEncrypt(a.VendorConfigsEnc)
					if err != nil {
						s.writeError(w, r, err)
						return
					}
					if err := s.store.UpdateAppVendorConfigs(r.Context(), a.AppID, reEnc); err != nil {
						s.writeError(w, r, err)
						return
					}
					changed = true
				}
			}
			if len(a.WebhookSecretEnc) > 0 {
				if need, err := s.keyring.NeedsRotation(a.WebhookSecretEnc); err == nil && need {
					reEnc, err := s.keyring.ReEncrypt(a.WebhookSecretEnc)
					if err != nil {
						s.writeError(w, r, err)
						return
					}
					if err := s.store.UpdateAppWebhook(r.Context(), a.AppID, a.WebhookURL, reEnc); err != nil {
						s.writeError(w, r, err)
						return
					}
					changed = true
				}
			}
			if changed {
				rotatedApps++
				if s.opts.OnInvalidateSecret != nil {
					s.opts.OnInvalidateSecret(a.AppID)
				}
			}
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}

	tCursor := ""
	for {
		tPage, err := s.store.ListTenantsPage(r.Context(), storage.TenantListFilter{}, tCursor, 200)
		if err != nil {
			break
		}
		for _, t := range tPage.Items {
			if len(t.SSOConfigEnc) > 0 {
				if need, err := s.keyring.NeedsRotation(t.SSOConfigEnc); err == nil && need {
					if reEnc, err := s.keyring.ReEncrypt(t.SSOConfigEnc); err == nil {
						_ = s.store.UpdateTenant(r.Context(), storage.Tenant{
							TenantID: t.TenantID, Name: t.Name, Status: t.Status, SSOConfigEnc: reEnc,
						})
					}
				}
			}
		}
		if !tPage.HasMore {
			break
		}
		tCursor = tPage.NextCursor
	}

	s.recordAudit(r, p.AdminID, "crypto.rotate", 0, 0, s.keyring.ActiveVersion(), map[string]any{"rotated_apps": rotatedApps})
	writeJSON(w, http.StatusOK, map[string]any{
		"active_version": s.keyring.ActiveVersion(),
		"rotated_apps":   rotatedApps,
	})
}

func (s *Service) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tenantID int64
	if raw := r.URL.Query().Get("tenant_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
			return
		}
		tenantID = v
	}
	page, err := s.store.ListAuditLogsPage(r.Context(), storage.AuditLogFilter{
		TenantID: tenantID,
		Search:   q,
	}, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, l := range page.Items {
		out = append(out, map[string]any{
			"id":         strconv.FormatInt(l.ID, 10),
			"actor_type": l.ActorType,
			"actor_id":   strconv.FormatInt(l.ActorID, 10),
			"actor_ip":   l.ActorIP,
			"action":     l.Action,
			"tenant_id":  strconv.FormatInt(l.TenantID, 10),
			"app_id":     strconv.FormatInt(l.AppID, 10),
			"target":     l.Target,
			"diff":       l.Diff,
			"created_at": l.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"audit_logs":  out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleListWebhookDLQ(w http.ResponseWriter, r *http.Request) {
	var appID int64
	if raw := r.URL.Query().Get("app_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid app_id")
			return
		}
		appID = v
	}
	cursor, limit, _, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListWebhookDeadLettersPage(r.Context(), appID, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, e := range page.Items {
		out = append(out, map[string]any{
			"id":         strconv.FormatInt(e.ID, 10),
			"app_id":     strconv.FormatInt(e.AppID, 10),
			"task_id":    strconv.FormatInt(e.TaskID, 10),
			"msg_id":     strconv.FormatInt(e.MsgID, 10),
			"url":        e.URL,
			"payload":    json.RawMessage(e.Payload),
			"last_error": e.LastError,
			"failed_at":  e.FailedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dead_letters": out,
		"next_cursor":  page.NextCursor,
		"has_more":     page.HasMore,
		"limit":        limit,
	})
}

func (s *Service) handleReplayWebhookDLQ(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.AdminFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid dead letter id")
		return
	}
	if s.analytics == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "analytics service unavailable")
		return
	}
	dl, err := s.store.GetWebhookDeadLetter(r.Context(), id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.analytics.ReplayWebhook(r.Context(), dl); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = s.store.DeleteWebhookDeadLetter(r.Context(), id)
	s.recordAudit(r, p.AdminID, "webhook.dlq.replay", 0, dl.AppID, strconv.FormatInt(id, 10), map[string]any{"url": dl.URL})
	writeJSON(w, http.StatusOK, map[string]any{"replayed": true, "id": strconv.FormatInt(id, 10)})
}

func (s *Service) recordAudit(r *http.Request, adminID int64, action string, tenantID, appID int64, target string, diff any) {
	var raw json.RawMessage
	if diff != nil {
		raw, _ = json.Marshal(diff)
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.store.InsertAuditLog(auditCtx, storage.AuditLog{
		ActorType: "admin",
		ActorID:   adminID,
		ActorIP:   clientIP(r, s.opts.TrustedProxies),
		Action:    action,
		TenantID:  tenantID,
		AppID:     appID,
		Target:    target,
		Diff:      raw,
	})
}

func parsePagination(r *http.Request, defaultLimit, maxLimit int) (cursor string, limit int, q string, err error) {
	cursor = r.URL.Query().Get("cursor")
	q = strings.TrimSpace(r.URL.Query().Get("q"))
	limit = defaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, pErr := strconv.Atoi(raw)
		if pErr != nil || v <= 0 {
			return "", 0, "", errors.New("invalid limit parameter")
		}
		limit = v
	}
	limit = storage.ClampPageLimit(limit, defaultLimit, maxLimit)
	return cursor, limit, q, nil
}

func (s *Service) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrInvalidCursor):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, storage.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, storage.ErrConflict):
		writeJSONError(w, http.StatusConflict, "resource already exists")
	default:
		slog.ErrorContext(r.Context(), "admin request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	return netguard.ClientIP(r, trusted)
}

func decodeJSON(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAdminBody+1))
	if err != nil {
		return err
	}
	if len(raw) > maxAdminBody {
		return errors.New("body too large")
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
