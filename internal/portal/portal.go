// Package portal implements NeoPush's public Tenant Portal HTTP API (/portal/v1/*),
// authenticated via OIDC PKCE SSO (platform default or per-tenant IdP) with strict
// 1:N tenant-to-apps RBAC isolation, write-only secrets, dual-secret rotation, and audit logging.
package portal

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/authz"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/deviceenv"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
)

const (
	portalIdleTTL     = 60 * time.Minute
	portalAbsTTL      = 12 * time.Hour
	oidcFlowCookie    = "np_portal_oidc"
	maxPortalBody     = 1 << 20
	defaultRotateWait = 24 * time.Hour
)

// Options configures Tenant Portal OIDC defaults, cookie flags, proxy trust, and cache invalidation hooks.
type Options struct {
	DefaultOIDC           *authn.OIDCConfig
	OIDCClient            *authn.OIDCClient
	SecureCookies         bool
	EnableHSTS            bool
	AllowUnsafeWebhookURL bool
	TrustedProxies        []netip.Prefix
	OnInvalidateSecret    func(appID int64)
}

var validPortalVendorRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// Service exposes /portal/v1/* endpoints and optional embedded Tenant Portal UI.
type Service struct {
	store         storage.Store
	engine        *logic.Engine
	analytics     *analytics.Service
	sessions      authn.SessionStore
	authThrottler *authn.LoginThrottler
	oidc          *authn.OIDCClient
	keyring       *config.KeyRing
	idGen         *snowflake.Generator
	uiHandler     http.Handler
	opts          Options
	mux           *http.ServeMux
}

// New creates a configured Tenant Portal Service.
func New(
	store storage.Store,
	engine *logic.Engine,
	sink *analytics.Service,
	sessions authn.SessionStore,
	keyring *config.KeyRing,
	idGen *snowflake.Generator,
	uiHandler http.Handler,
	opts Options,
) *Service {
	if sessions == nil {
		sessions = authn.NewMemorySessionStore()
	}
	oidcClient := opts.OIDCClient
	if oidcClient == nil {
		oidcClient = authn.NewOIDCClient()
	}
	s := &Service{
		store:         store,
		engine:        engine,
		analytics:     sink,
		sessions:      sessions,
		authThrottler: authn.NewLoginThrottler(20, 5*time.Minute),
		oidc:          oidcClient,
		keyring:       keyring,
		idGen:         idGen,
		uiHandler:     uiHandler,
		opts:          opts,
		mux:           http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the Tenant Portal HTTP handler with security headers applied.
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
	s.mux.HandleFunc("GET /portal/v1/auth/login", s.handleOIDCLogin)
	s.mux.HandleFunc("GET /portal/v1/auth/callback", s.handleOIDCCallback)
	s.mux.HandleFunc("POST /portal/v1/auth/logout", s.requireTenantUser(s.handleLogout))
	s.mux.HandleFunc("GET /portal/v1/me", s.requireTenantUser(s.handleMe))

	// Tenant-scoped routes (1:N tenant -> apps), enforcing role + tenant ownership on every request.
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps", s.requireTenantRole(authz.RoleViewer, s.handleListApps))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps", s.requireTenantRole(authz.RoleOwner, s.handleCreateApp))
	s.mux.HandleFunc("PUT /portal/v1/tenants/{tenant_id}/apps/{app_id}/vendor-configs", s.requireTenantRole(authz.RoleOperator, s.handleUpdateVendorConfigs))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/secret/rotate", s.requireTenantRole(authz.RoleOwner, s.handleRotateAppSecret))
	s.mux.HandleFunc("PUT /portal/v1/tenants/{tenant_id}/apps/{app_id}/webhook", s.requireTenantRole(authz.RoleOperator, s.handleUpdateWebhook))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/templates", s.requireTenantRole(authz.RoleOperator, s.handleUpsertTemplate))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/push", s.requireTenantRole(authz.RoleOperator, s.handleSubmitPush))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/overview", s.requireTenantRole(authz.RoleViewer, s.handleAppOverview))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices", s.requireTenantRole(authz.RoleViewer, s.handleListDevices))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices/analytics", s.requireTenantRole(authz.RoleViewer, s.handleDeviceAnalytics))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices", s.requireTenantRole(authz.RoleOperator, s.handleRegisterDevice))
	s.mux.HandleFunc("DELETE /portal/v1/tenants/{tenant_id}/apps/{app_id}/devices/{device_id}", s.requireTenantRole(authz.RoleOperator, s.handleDeleteDevice))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/topics/subscribe", s.requireTenantRole(authz.RoleOperator, s.handleSubscribeTopics))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/topics/unsubscribe", s.requireTenantRole(authz.RoleOperator, s.handleUnsubscribeTopics))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/tasks", s.requireTenantRole(authz.RoleViewer, s.handleListTasks))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/apps/{app_id}/tasks/{task_id}/cancel", s.requireTenantRole(authz.RoleOperator, s.handleCancelTask))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/tasks/{task_id}/stats", s.requireTenantRole(authz.RoleViewer, s.handleTaskStats))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/apps/{app_id}/messages/{msg_id}/trace", s.requireTenantRole(authz.RoleViewer, s.handleMessageTrace))

	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/members", s.requireTenantRole(authz.RoleViewer, s.handleListMembers))
	s.mux.HandleFunc("POST /portal/v1/tenants/{tenant_id}/members", s.requireTenantRole(authz.RoleOwner, s.handleUpsertMember))
	s.mux.HandleFunc("DELETE /portal/v1/tenants/{tenant_id}/members/{user_id}", s.requireTenantRole(authz.RoleOwner, s.handleDeleteMember))
	s.mux.HandleFunc("GET /portal/v1/tenants/{tenant_id}/audit-logs", s.requireTenantRole(authz.RoleViewer, s.handleListAuditLogs))

	if s.uiHandler != nil {
		s.mux.Handle("GET /portal/", http.StripPrefix("/portal/", s.uiHandler))
		s.mux.HandleFunc("GET /portal", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/portal/", http.StatusFound)
		})
	}
}

func (s *Service) resolveOIDCConfig(ctx context.Context, tenantSlug string) (authn.OIDCConfig, error) {
	if tenantSlug != "" {
		t, err := s.store.GetTenantBySlug(ctx, tenantSlug)
		if err != nil {
			return authn.OIDCConfig{}, err
		}
		if t.Status != 1 {
			return authn.OIDCConfig{}, errors.New("tenant disabled")
		}
		if len(t.SSOConfigEnc) > 0 {
			plain, err := s.keyring.Decrypt(t.SSOConfigEnc)
			if err != nil {
				return authn.OIDCConfig{}, err
			}
			var cfg authn.OIDCConfig
			if err := json.Unmarshal(plain, &cfg); err == nil && cfg.IssuerURL != "" {
				return cfg, nil
			}
		}
	}
	if s.opts.DefaultOIDC != nil && s.opts.DefaultOIDC.IssuerURL != "" {
		return *s.opts.DefaultOIDC, nil
	}
	return authn.OIDCConfig{}, errors.New("oidc provider not configured")
}

type oidcFlowState struct {
	State      string `json:"state"`
	Nonce      string `json:"nonce"`
	Verifier   string `json:"verifier"`
	TenantSlug string `json:"tenant_slug,omitempty"`
	ExpiresAt  int64  `json:"expires_at"`
}

func (s *Service) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	ip := clientIP(r, s.opts.TrustedProxies)
	if err := s.authThrottler.Check("oidc:"+ip, now); err != nil {
		w.Header().Set("Retry-After", "60")
		writeJSONError(w, http.StatusTooManyRequests, "too many authentication attempts")
		return
	}
	tenantSlug := strings.TrimSpace(r.URL.Query().Get("tenant"))
	cfg, err := s.resolveOIDCConfig(r.Context(), tenantSlug)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusServiceUnavailable, "SSO is not configured for this tenant")
		return
	}
	state, err := authn.NewRandomToken(24)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	nonce, err := authn.NewRandomToken(24)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	verifier, err := authn.NewRandomToken(32)
	if err != nil {
		s.writeError(w, r, err)
		return
	}

	authURL, err := s.oidc.AuthCodeURL(r.Context(), cfg, state, nonce, verifier)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		s.writeError(w, r, err)
		return
	}

	// Encrypt OIDC PKCE state in an HttpOnly SameSite=Lax cookie scoped to /portal.
	flowJSON, _ := json.Marshal(oidcFlowState{
		State:      state,
		Nonce:      nonce,
		Verifier:   verifier,
		TenantSlug: tenantSlug,
		ExpiresAt:  now.Add(10 * time.Minute).Unix(),
	})
	flowEnc, err := s.keyring.Encrypt(flowJSON)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	authn.SetSessionCookieWithPath(w, oidcFlowCookie, encodeCookieBytes(flowEnc), "/portal", 600, s.opts.SecureCookies)
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Service) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	ip := clientIP(r, s.opts.TrustedProxies)
	if err := s.authThrottler.Check("oidc:"+ip, now); err != nil {
		w.Header().Set("Retry-After", "60")
		writeJSONError(w, http.StatusTooManyRequests, "too many authentication attempts")
		return
	}
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" || len(code) > 2048 || len(state) > 256 {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusBadRequest, "missing or invalid code or state")
		return
	}
	c, err := r.Cookie(oidcFlowCookie)
	if err != nil || c.Value == "" {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusBadRequest, "missing oidc flow cookie")
		return
	}
	authn.ClearSessionCookieWithPath(w, oidcFlowCookie, "/portal", s.opts.SecureCookies)

	encBytes, err := decodeCookieBytes(c.Value)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusBadRequest, "invalid oidc flow cookie")
		return
	}
	plain, err := s.keyring.Decrypt(encBytes)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusBadRequest, "invalid oidc flow state")
		return
	}
	var flow oidcFlowState
	if err := json.Unmarshal(plain, &flow); err != nil || flow.ExpiresAt < now.Unix() ||
		subtle.ConstantTimeCompare([]byte(flow.State), []byte(state)) != 1 {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusUnauthorized, "oidc state mismatch or expired")
		return
	}

	cfg, err := s.resolveOIDCConfig(r.Context(), flow.TenantSlug)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		writeJSONError(w, http.StatusServiceUnavailable, "oidc provider unavailable")
		return
	}
	claims, err := s.oidc.ExchangeAndVerify(r.Context(), cfg, code, flow.Verifier, flow.Nonce)
	if err != nil {
		s.authThrottler.RecordFailure("oidc:"+ip, now)
		slog.WarnContext(r.Context(), "portal oidc verification failed", "error", err)
		writeJSONError(w, http.StatusUnauthorized, "SSO authentication failed")
		return
	}

	user, err := s.store.UpsertTenantUser(r.Context(), storage.TenantUser{
		UserID:     s.idGen.NextID(),
		IdPIssuer:  claims.Issuer,
		IdPSubject: claims.Subject,
		Email:      claims.Email,
		Name:       claims.Name,
		Status:     1,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if user.Status != 1 {
		writeJSONError(w, http.StatusForbidden, "user account disabled")
		return
	}

	sess, err := s.sessions.Create(r.Context(), authn.Session{
		Namespace: authn.NamespacePortal,
		SubjectID: user.UserID,
		Email:     user.Email,
		Name:      user.Name,
	}, portalIdleTTL, portalAbsTTL)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.authThrottler.Reset("oidc:" + ip)
	authn.SetSessionCookieWithPath(w, authn.PortalCookieName, sess.ID, "/portal", int(portalAbsTTL.Seconds()), s.opts.SecureCookies)
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":    strconv.FormatInt(user.UserID, 10),
		"email":      user.Email,
		"name":       user.Name,
		"csrf_token": sess.CSRFToken,
	})
}

func (s *Service) requireTenantUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(authn.PortalCookieName)
		if err != nil || c.Value == "" {
			writeJSONError(w, http.StatusUnauthorized, "portal authentication required")
			return
		}
		sess, err := s.sessions.Get(r.Context(), authn.NamespacePortal, c.Value)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "portal session expired or invalid")
			return
		}
		user, err := s.store.GetTenantUserByID(r.Context(), sess.SubjectID)
		if err != nil || user.Status != 1 {
			_ = s.sessions.Delete(r.Context(), authn.NamespacePortal, sess.ID)
			writeJSONError(w, http.StatusUnauthorized, "user disabled")
			return
		}
		if !authn.VerifyCSRF(r, sess.CSRFToken) {
			writeJSONError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		_ = s.sessions.Touch(r.Context(), authn.NamespacePortal, sess.ID, portalIdleTTL)

		mems, err := s.store.ListUserMemberships(r.Context(), user.UserID)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		roles := make(map[int64]string, len(mems))
		for _, m := range mems {
			roles[m.TenantID] = m.Role
		}

		p := authz.TenantPrincipal{
			UserID:      user.UserID,
			Email:       user.Email,
			Name:        user.Name,
			SessionID:   sess.ID,
			CSRFToken:   sess.CSRFToken,
			Memberships: roles,
		}
		next(w, r.WithContext(authz.WithTenant(r.Context(), p)))
	}
}

func (s *Service) requireTenantRole(minRole string, next http.HandlerFunc) http.HandlerFunc {
	return s.requireTenantUser(func(w http.ResponseWriter, r *http.Request) {
		tenantID, err := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
		if err != nil || tenantID <= 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid tenant_id")
			return
		}
		p, _ := authz.TenantFromContext(r.Context())
		if !authz.CanAccessTenant(p, tenantID, minRole) {
			writeJSONError(w, http.StatusForbidden, "insufficient tenant permissions")
			return
		}
		t, err := s.store.GetTenant(r.Context(), tenantID)
		if err != nil || t.Status != 1 {
			writeJSONError(w, http.StatusForbidden, "tenant not found or suspended")
			return
		}
		next(w, r)
	})
}

func (s *Service) resolveOwnedApp(ctx context.Context, r *http.Request) (int64, storage.App, int, string) {
	tenantID, err := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	if err != nil || tenantID <= 0 {
		return 0, storage.App{}, http.StatusBadRequest, "invalid tenant_id"
	}
	appID, err := strconv.ParseInt(r.PathValue("app_id"), 10, 64)
	if err != nil || appID <= 0 {
		return 0, storage.App{}, http.StatusBadRequest, "invalid app_id"
	}
	app, err := s.store.GetAppByID(ctx, appID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return 0, storage.App{}, http.StatusNotFound, "app not found"
		}
		return 0, storage.App{}, http.StatusInternalServerError, "internal server error"
	}
	// Strict cross-tenant IDOR prevention.
	if app.TenantID != tenantID {
		return 0, storage.App{}, http.StatusNotFound, "app not found"
	}
	return tenantID, app, 0, ""
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	_ = s.sessions.Delete(r.Context(), authn.NamespacePortal, p.SessionID)
	authn.ClearSessionCookieWithPath(w, authn.PortalCookieName, "/portal", s.opts.SecureCookies)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenants := make([]map[string]any, 0, len(p.Memberships))
	for tid, role := range p.Memberships {
		t, err := s.store.GetTenant(r.Context(), tid)
		if err != nil || t.Status != 1 {
			continue
		}
		tenants = append(tenants, map[string]any{
			"tenant_id": strconv.FormatInt(t.TenantID, 10),
			"slug":      t.Slug,
			"name":      t.Name,
			"role":      role,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":    strconv.FormatInt(p.UserID, 10),
		"email":      p.Email,
		"name":       p.Name,
		"csrf_token": p.CSRFToken,
		"tenants":    tenants,
	})
}

func (s *Service) handleListApps(w http.ResponseWriter, r *http.Request) {
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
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
			"webhook_url":    a.WebhookURL,
			"has_vendor_cfg": len(a.VendorConfigsEnc) > 0,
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
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	var req struct {
		AppKey string `json:"app_key"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || req.AppKey == "" || req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "app_key and name are required")
		return
	}
	plainSecret, err := authn.NewRandomToken(32)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	secEnc, err := s.keyring.Encrypt([]byte(plainSecret))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	app, err := s.store.CreateApp(r.Context(), storage.App{
		AppID:        s.idGen.NextID(),
		TenantID:     tenantID,
		AppKey:       req.AppKey,
		AppSecretEnc: secEnc,
		Name:         req.Name,
		Status:       1,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.app.create", tenantID, app.AppID, app.AppKey, map[string]any{"name": app.Name})
	writeJSON(w, http.StatusCreated, map[string]any{
		"app_id":     strconv.FormatInt(app.AppID, 10),
		"tenant_id":  strconv.FormatInt(app.TenantID, 10),
		"app_key":    app.AppKey,
		"app_secret": plainSecret, // Shown once at creation.
		"name":       app.Name,
	})
}

func (s *Service) handleUpdateVendorConfigs(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPortalBody+1))
	if err != nil || len(raw) == 0 || len(raw) > maxPortalBody || !json.Valid(raw) {
		writeJSONError(w, http.StatusBadRequest, "valid vendor_configs JSON body is required")
		return
	}
	enc, err := s.keyring.Encrypt(raw)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.store.UpdateAppVendorConfigs(r.Context(), app.AppID, enc); err != nil {
		s.writeError(w, r, err)
		return
	}
	if s.opts.OnInvalidateSecret != nil {
		s.opts.OnInvalidateSecret(app.AppID)
	}
	s.recordAudit(r, p.UserID, "portal.vendor_configs.update", tenantID, app.AppID, app.AppKey, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleRotateAppSecret(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		GracePeriodSec int64 `json:"grace_period_sec,omitempty"`
	}
	_ = decodeJSON(r, &req)
	grace := defaultRotateWait
	if req.GracePeriodSec > 0 && req.GracePeriodSec <= 7*86400 {
		grace = time.Duration(req.GracePeriodSec) * time.Second
	}

	newSecret, err := authn.NewRandomToken(32)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	newEnc, err := s.keyring.Encrypt([]byte(newSecret))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	prevExpires := time.Now().UTC().Add(grace)
	if err := s.store.RotateAppSecret(r.Context(), app.AppID, newEnc, app.AppSecretEnc, prevExpires); err != nil {
		s.writeError(w, r, err)
		return
	}
	if s.opts.OnInvalidateSecret != nil {
		s.opts.OnInvalidateSecret(app.AppID)
	}
	s.recordAudit(r, p.UserID, "portal.app_secret.rotate", tenantID, app.AppID, app.AppKey, map[string]any{"prev_expires_at": prevExpires})
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id":          strconv.FormatInt(app.AppID, 10),
		"app_secret":      newSecret, // Shown once on rotation.
		"prev_expires_at": prevExpires,
	})
}

func (s *Service) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		WebhookURL    string `json:"webhook_url"`
		WebhookSecret string `json:"webhook_secret,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.WebhookURL != "" && !s.opts.AllowUnsafeWebhookURL {
		if _, err := netguard.ValidateHTTPSURL(req.WebhookURL); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid or disallowed webhook_url")
			return
		}
	}
	var whEnc []byte
	if req.WebhookSecret != "" {
		var err error
		whEnc, err = s.keyring.Encrypt([]byte(req.WebhookSecret))
		if err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	if err := s.store.UpdateAppWebhook(r.Context(), app.AppID, req.WebhookURL, whEnc); err != nil {
		s.writeError(w, r, err)
		return
	}
	if s.opts.OnInvalidateSecret != nil {
		s.opts.OnInvalidateSecret(app.AppID)
	}
	s.recordAudit(r, p.UserID, "portal.webhook.update", tenantID, app.AppID, app.AppKey, map[string]any{"webhook_url": req.WebhookURL})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleUpsertTemplate(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		TemplateCode string          `json:"template_code"`
		Locale       string          `json:"locale"`
		TitleTpl     string          `json:"title_tpl"`
		BodyTpl      string          `json:"body_tpl"`
		ExtraTpl     json.RawMessage `json:"extra_tpl,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil || req.TemplateCode == "" {
		writeJSONError(w, http.StatusBadRequest, "template_code is required")
		return
	}
	tpl, err := s.store.UpsertTemplate(r.Context(), storage.Template{
		AppID:        app.AppID,
		TemplateCode: req.TemplateCode,
		Locale:       req.Locale,
		TitleTpl:     req.TitleTpl,
		BodyTpl:      req.BodyTpl,
		ExtraTpl:     req.ExtraTpl,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.template.upsert", tenantID, app.AppID, req.TemplateCode, map[string]any{"locale": req.Locale})
	writeJSON(w, http.StatusOK, map[string]any{
		"app_id":        strconv.FormatInt(tpl.AppID, 10),
		"template_code": tpl.TemplateCode,
		"locale":        tpl.Locale,
		"version":       tpl.Version,
	})
}

func (s *Service) handleSubmitPush(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req logic.PushRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.AppID = app.AppID
	req.Source = logic.SourceWeb
	res, err := s.engine.SubmitPush(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.push.submit", tenantID, app.AppID, strconv.FormatInt(res.TaskID, 10), map[string]any{"target_type": req.TargetType})
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Service) handleListTasks(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	statusPtr, err := parseTaskStatusParam(r.URL.Query().Get("status"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sourcePtr, err := storage.ParseTaskSource(r.URL.Query().Get("source"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListPushTasksPage(r.Context(), app.AppID, storage.TaskListFilter{
		Status: statusPtr,
		Source: sourcePtr,
		Search: q,
	}, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, t := range page.Items {
		out = append(out, toPortalTaskMap(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks":       out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func toPortalTaskMap(t storage.PushTask) map[string]any {
	return map[string]any{
		"task_id":          strconv.FormatInt(t.TaskID, 10),
		"app_id":           strconv.FormatInt(t.AppID, 10),
		"biz_msg_id":       t.BizMsgID,
		"target_type":      t.TargetType,
		"target_expr":      t.TargetExpr,
		"source":           t.Source,
		"template_code":    t.TemplateCode,
		"payload":          t.Payload,
		"qos":              t.QoS,
		"collapse_key":     t.CollapseKey,
		"ttl_sec":          t.TTLSec,
		"rate_limit_qps":   t.RateLimitQPS,
		"status":           t.Status,
		"schedule_at":      t.ScheduleAt,
		"respect_timezone": t.RespectTimezone,
		"created_at":       t.CreatedAt,
		"updated_at":       t.UpdatedAt,
	}
}

func toPortalDeviceMap(d storage.Device) map[string]any {
	return map[string]any{
		"app_id":          strconv.FormatInt(d.AppID, 10),
		"device_id":       d.DeviceID,
		"user_id":         d.UserID,
		"platform":        d.Platform,
		"vendor":          d.Vendor,
		"push_token":      d.PushToken,
		"web_push_sub":    d.WebPushSub,
		"tags":            d.Tags,
		"locale":          d.Locale,
		"timezone":        d.Timezone,
		"app_version":     d.AppVersion,
		"os_name":         d.OSName,
		"os_version":      d.OSVersion,
		"browser_name":    d.BrowserName,
		"browser_version": d.BrowserVersion,
		"device_model":    d.DeviceModel,
		"sdk_version":     d.SDKVersion,
		"user_agent":      d.UserAgent,
		"env_meta":        d.EnvMeta,
		"dnd_start_min":   d.DNDStartMin,
		"dnd_end_min":     d.DNDEndMin,
		"status":          d.Status,
		"last_active_at":  d.LastActiveAt,
		"created_at":      d.CreatedAt,
		"updated_at":      d.UpdatedAt,
	}
}

func (s *Service) handleAppOverview(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	devCount, err := s.store.CountActiveDevicesByApp(r.Context(), app.AppID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	taskCount, err := s.store.CountPushTasksByApp(r.Context(), app.AppID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	tasksPage, err := s.store.ListPushTasksPage(r.Context(), app.AppID, storage.TaskListFilter{}, "", 20)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	funnelTotals := map[string]int64{
		"accepted":   0,
		"dispatched": 0,
		"delivered":  0,
		"displayed":  0,
		"clicked":    0,
		"failed":     0,
		"revoked":    0,
	}
	taskIDs := make([]int64, 0, len(tasksPage.Items))
	recentTasks := make([]map[string]any, 0, len(tasksPage.Items))
	for _, t := range tasksPage.Items {
		taskIDs = append(taskIDs, t.TaskID)
		recentTasks = append(recentTasks, toPortalTaskMap(t))
	}
	if s.analytics != nil && len(taskIDs) > 0 {
		if agg, err := s.analytics.TasksFunnel(r.Context(), app.AppID, taskIDs); err == nil {
			for k := range funnelTotals {
				funnelTotals[k] = agg[k]
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_count":  devCount,
		"task_count":    taskCount,
		"funnel_totals": funnelTotals,
		"recent_tasks":  recentTasks,
	})
}

func (s *Service) handleListDevices(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	page, err := s.store.ListDevicesPage(r.Context(), app.AppID, storage.DeviceListFilter{
		UserID:   r.URL.Query().Get("user_id"),
		Platform: r.URL.Query().Get("platform"),
		Vendor:   r.URL.Query().Get("vendor"),
		Search:   q,
	}, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, d := range page.Items {
		out = append(out, toPortalDeviceMap(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices":     out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleDeviceAnalytics(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	stats, err := s.store.GetDeviceAnalytics(r.Context(), app.AppID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Service) handleRegisterDevice(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		DeviceID       string            `json:"device_id"`
		UserID         string            `json:"user_id,omitempty"`
		Platform       string            `json:"platform"`
		Vendor         string            `json:"vendor,omitempty"`
		PushToken      string            `json:"push_token,omitempty"`
		WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
		Tags           []string          `json:"tags,omitempty"`
		Locale         string            `json:"locale,omitempty"`
		Timezone       string            `json:"timezone,omitempty"`
		AppVersion     string            `json:"app_version,omitempty"`
		OSName         string            `json:"os_name,omitempty"`
		OSVersion      string            `json:"os_version,omitempty"`
		BrowserName    string            `json:"browser_name,omitempty"`
		BrowserVersion string            `json:"browser_version,omitempty"`
		DeviceModel    string            `json:"device_model,omitempty"`
		SDKVersion     string            `json:"sdk_version,omitempty"`
		UserAgent      string            `json:"user_agent,omitempty"`
		EnvMeta        map[string]string `json:"env_meta,omitempty"`
		DNDStartMin    *int16            `json:"dnd_start_min,omitempty"`
		DNDEndMin      *int16            `json:"dnd_end_min,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.DeviceID == "" || req.Platform == "" {
		writeJSONError(w, http.StatusBadRequest, "device_id and platform are required")
		return
	}
	if req.Platform != "web" && req.Platform != "ios" && req.Platform != "android" {
		writeJSONError(w, http.StatusBadRequest, "platform must be web, ios, or android")
		return
	}
	if req.Vendor != "" && req.Vendor != "none" {
		if !validPortalVendorRe.MatchString(req.Vendor) {
			writeJSONError(w, http.StatusBadRequest, "invalid vendor identifier")
			return
		}
		if req.Vendor == "webpush" {
			var sub struct {
				Endpoint string `json:"endpoint"`
				Keys     struct {
					P256dh string `json:"p256dh"`
					Auth   string `json:"auth"`
				} `json:"keys"`
			}
			if len(req.WebPushSub) == 0 || len(req.WebPushSub) > 4096 ||
				json.Unmarshal(req.WebPushSub, &sub) != nil || sub.Endpoint == "" || sub.Keys.P256dh == "" || sub.Keys.Auth == "" {
				writeJSONError(w, http.StatusBadRequest, "invalid web_push_sub")
				return
			}
			if !s.opts.AllowUnsafeWebhookURL {
				if _, err := netguard.ValidateHTTPSURL(sub.Endpoint); err != nil {
					writeJSONError(w, http.StatusBadRequest, "web_push_sub endpoint must use public https")
					return
				}
			}
		} else if req.PushToken == "" || len(req.PushToken) > 512 {
			writeJSONError(w, http.StatusBadRequest, "valid push_token is required")
			return
		}
	}
	env := deviceenv.EnrichAndSanitize(deviceenv.Info{
		OSName:         req.OSName,
		OSVersion:      req.OSVersion,
		BrowserName:    req.BrowserName,
		BrowserVersion: req.BrowserVersion,
		DeviceModel:    req.DeviceModel,
		SDKVersion:     req.SDKVersion,
		UserAgent:      req.UserAgent,
		EnvMeta:        req.EnvMeta,
	})
	dev, err := s.store.RegisterDevice(r.Context(), storage.Device{
		AppID:          app.AppID,
		DeviceID:       req.DeviceID,
		UserID:         req.UserID,
		Platform:       req.Platform,
		Vendor:         req.Vendor,
		PushToken:      req.PushToken,
		WebPushSub:     req.WebPushSub,
		Tags:           req.Tags,
		Locale:         req.Locale,
		Timezone:       req.Timezone,
		AppVersion:     req.AppVersion,
		OSName:         env.OSName,
		OSVersion:      env.OSVersion,
		BrowserName:    env.BrowserName,
		BrowserVersion: env.BrowserVersion,
		DeviceModel:    env.DeviceModel,
		SDKVersion:     env.SDKVersion,
		UserAgent:      env.UserAgent,
		EnvMeta:        deviceenv.MarshalEnvMeta(env.EnvMeta),
		DNDStartMin:    req.DNDStartMin,
		DNDEndMin:      req.DNDEndMin,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.device.register", tenantID, app.AppID, dev.DeviceID, map[string]any{"platform": dev.Platform})
	writeJSON(w, http.StatusOK, toPortalDeviceMap(dev))
}

func (s *Service) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	devID := r.PathValue("device_id")
	if devID == "" {
		writeJSONError(w, http.StatusBadRequest, "device_id is required")
		return
	}
	if err := s.store.DeleteDevice(r.Context(), app.AppID, devID); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.device.delete", tenantID, app.AppID, devID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Service) handleSubscribeTopics(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		UserID string   `json:"user_id"`
		Topics []string `json:"topics"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.SubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.topics.subscribe", tenantID, app.AppID, req.UserID, map[string]any{"topics": req.Topics})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleUnsubscribeTopics(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	var req struct {
		UserID string   `json:"user_id"`
		Topics []string `json:"topics"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.UserID == "" || len(req.Topics) == 0 {
		writeJSONError(w, http.StatusBadRequest, "user_id and topics are required")
		return
	}
	if err := s.engine.UnsubscribeTopics(r.Context(), app.AppID, req.UserID, req.Topics); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.topics.unsubscribe", tenantID, app.AppID, req.UserID, map[string]any{"topics": req.Topics})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	taskID, err := strconv.ParseInt(r.PathValue("task_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	cancelled, err := s.engine.CancelTask(r.Context(), app.AppID, taskID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.task.cancel", tenantID, app.AppID, strconv.FormatInt(taskID, 10), map[string]any{"cancelled": cancelled})
	writeJSON(w, http.StatusOK, map[string]any{"task_id": strconv.FormatInt(taskID, 10), "cancelled": cancelled})
}

func (s *Service) handleTaskStats(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	taskID, err := strconv.ParseInt(r.PathValue("task_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	stats, err := s.analytics.TaskFunnel(r.Context(), app.AppID, taskID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": strconv.FormatInt(taskID, 10), "funnel": stats})
}

func (s *Service) handleMessageTrace(w http.ResponseWriter, r *http.Request) {
	_, app, code, msg := s.resolveOwnedApp(r.Context(), r)
	if code != 0 {
		writeJSONError(w, code, msg)
		return
	}
	msgID, err := strconv.ParseInt(r.PathValue("msg_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid msg_id")
		return
	}
	cursor, limit, _, err := parsePagination(r, 100, 500)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	since := time.Now().UTC().Add(-30 * 24 * time.Hour)
	page, err := s.store.ListMessageTracePage(r.Context(), app.AppID, msgID, since, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, l := range page.Items {
		out = append(out, map[string]any{
			"id":         strconv.FormatInt(l.ID, 10),
			"task_id":    strconv.FormatInt(l.TaskID, 10),
			"msg_id":     strconv.FormatInt(l.MsgID, 10),
			"device_id":  l.DeviceID,
			"channel":    l.Channel,
			"event_type": l.EventType,
			"error_code": l.ErrorCode,
			"latency_ms": l.LatencyMS,
			"created_at": l.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"msg_id":      strconv.FormatInt(msgID, 10),
		"events":      out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleListMembers(w http.ResponseWriter, r *http.Request) {
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	cursor, limit, _, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.store.ListTenantMembersPage(r.Context(), tenantID, cursor, limit)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(page.Items))
	for _, m := range page.Items {
		out = append(out, map[string]any{
			"tenant_id":  strconv.FormatInt(m.TenantID, 10),
			"user_id":    strconv.FormatInt(m.UserID, 10),
			"role":       m.Role,
			"created_at": m.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"members":     out,
		"next_cursor": page.NextCursor,
		"has_more":    page.HasMore,
		"limit":       limit,
	})
}

func (s *Service) handleUpsertMember(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	var req struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil || req.UserID == "" || !authz.ValidRole(req.Role) {
		writeJSONError(w, http.StatusBadRequest, "valid user_id and role are required")
		return
	}
	uid, err := strconv.ParseInt(req.UserID, 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := s.store.UpsertTenantMembership(r.Context(), storage.TenantMembership{
		TenantID: tenantID, UserID: uid, Role: req.Role,
	}); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.member.upsert", tenantID, 0, req.UserID, map[string]any{"role": req.Role})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	p, _ := authz.TenantFromContext(r.Context())
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	uid, err := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	if err := s.store.DeleteTenantMembership(r.Context(), tenantID, uid); err != nil {
		s.writeError(w, r, err)
		return
	}
	s.recordAudit(r, p.UserID, "portal.member.delete", tenantID, 0, strconv.FormatInt(uid, 10), nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Service) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	tenantID, _ := strconv.ParseInt(r.PathValue("tenant_id"), 10, 64)
	cursor, limit, q, err := parsePagination(r, 50, 200)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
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
			"action":     l.Action,
			"app_id":     strconv.FormatInt(l.AppID, 10),
			"target":     l.Target,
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

func parseTaskStatusParam(raw string) (*storage.TaskStatus, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "all" {
		return nil, nil
	}
	var st storage.TaskStatus
	switch s {
	case "0", "pending":
		st = storage.TaskPending
	case "1", "running":
		st = storage.TaskRunning
	case "2", "completed":
		st = storage.TaskCompleted
	case "3", "cancelled", "canceled":
		st = storage.TaskCancelled
	case "4", "failed":
		st = storage.TaskFailed
	default:
		return nil, errors.New("invalid status filter")
	}
	return &st, nil
}

func (s *Service) recordAudit(r *http.Request, userID int64, action string, tenantID, appID int64, target string, diff any) {
	var raw json.RawMessage
	if diff != nil {
		raw, _ = json.Marshal(diff)
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.store.InsertAuditLog(auditCtx, storage.AuditLog{
		ActorType: "tenant_user",
		ActorID:   userID,
		ActorIP:   clientIP(r, s.opts.TrustedProxies),
		Action:    action,
		TenantID:  tenantID,
		AppID:     appID,
		Target:    target,
		Diff:      raw,
	})
}

func (s *Service) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, logic.ErrValidation), errors.Is(err, storage.ErrInvalidCursor):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, logic.ErrAppDisabled):
		writeJSONError(w, http.StatusForbidden, "application is disabled")
	case errors.Is(err, storage.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, storage.ErrConflict):
		writeJSONError(w, http.StatusConflict, "resource already exists")
	default:
		slog.ErrorContext(r.Context(), "portal request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	return netguard.ClientIP(r, trusted)
}

func encodeCookieBytes(b []byte) string {
	const hexChars = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexChars[v>>4]
		out[i*2+1] = hexChars[v&0x0f]
	}
	return string(out)
}

func decodeCookieBytes(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errors.New("odd hex len")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		hi, err := fromHexChar(s[i])
		if err != nil {
			return nil, err
		}
		lo, err := fromHexChar(s[i+1])
		if err != nil {
			return nil, err
		}
		out[i/2] = (hi << 4) | lo
	}
	return out, nil
}

func fromHexChar(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	default:
		return 0, errors.New("invalid hex char")
	}
}

func decodeJSON(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPortalBody+1))
	if err != nil {
		return err
	}
	if len(raw) > maxPortalBody {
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
