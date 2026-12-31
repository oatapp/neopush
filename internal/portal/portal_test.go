package portal

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/authz"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
)

func TestPortalTenantIsolationRBACSecretRotationAndPush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := storage.NewMemoryStore()
	rt := router.NewMemoryRouter()
	q := bus.NewMemoryBus(64)
	defer q.Close()
	ring, _ := config.NewKeyRing("v1", map[string]string{"v1": strings.Repeat("dd", 32)})
	idGen, _ := snowflake.New(11)
	sink := analytics.NewService(st, nil)
	disp := dispatcher.NewDispatcher(true, dispatcher.Hooks{})
	eng := logic.NewEngine(st, rt, q, disp, sink, ring, idGen, nil)
	sessions := authn.NewMemorySessionStore()

	// Seed two separate tenants and one app in each.
	t1, _ := st.CreateTenant(ctx, storage.Tenant{TenantID: 10, Slug: "acme", Name: "Acme", Status: 1})
	t2, _ := st.CreateTenant(ctx, storage.Tenant{TenantID: 20, Slug: "other", Name: "Other", Status: 1})
	sec1Enc, _ := ring.Encrypt([]byte("initial-secret-t1-0123456789abcd"))
	sec2Enc, _ := ring.Encrypt([]byte("initial-secret-t2-0123456789abcd"))
	app1, _ := st.CreateApp(ctx, storage.App{AppID: 101, TenantID: t1.TenantID, AppKey: "acme_app", AppSecretEnc: sec1Enc, Name: "Acme App", Status: 1})
	app2, _ := st.CreateApp(ctx, storage.App{AppID: 201, TenantID: t2.TenantID, AppKey: "other_app", AppSecretEnc: sec2Enc, Name: "Other App", Status: 1})

	// Create portal user with RoleOwner in tenant 10 ONLY.
	u, _ := st.UpsertTenantUser(ctx, storage.TenantUser{
		UserID: 500, IdPIssuer: "https://idp.acme.test", IdPSubject: "sub-1", Email: "owner@acme.test", Status: 1,
	})
	_ = st.UpsertTenantMembership(ctx, storage.TenantMembership{TenantID: t1.TenantID, UserID: u.UserID, Role: authz.RoleOwner})
	sess, _ := sessions.Create(ctx, authn.Session{Namespace: authn.NamespacePortal, SubjectID: u.UserID, Email: u.Email}, time.Hour, 4*time.Hour)
	cookie := &http.Cookie{Name: authn.PortalCookieName, Value: sess.ID}

	var invalidatedApp int64
	svc := New(st, eng, sink, sessions, ring, idGen, nil, Options{
		OnInvalidateSecret: func(appID int64) { invalidatedApp = appID },
	})
	h := svc.Handler()

	// 1. Cross-tenant access to tenant 20 MUST fail with 403.
	reqCrossTenant := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/20/apps", nil)
	reqCrossTenant.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqCrossTenant)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant GET apps = %d, want 403", rec.Code)
	}

	// 2. Cross-tenant IDOR (tenant 10 URL + tenant 20's app_id 201) MUST return 404.
	reqIDOR := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/"+strconv.FormatInt(app2.AppID, 10)+"/tasks", nil)
	reqIDOR.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqIDOR)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("IDOR app access = %d, want 404", rec.Code)
	}

	// 3. Rotate app1 secret with grace period -> dual secrets both active + cache invalidated.
	reqRotate := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/"+strconv.FormatInt(app1.AppID, 10)+"/secret/rotate", bytes.NewBufferString(`{"grace_period_sec":3600}`))
	reqRotate.AddCookie(cookie)
	reqRotate.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqRotate)
	if rec.Code != http.StatusOK || invalidatedApp != app1.AppID {
		t.Fatalf("rotate secret = %d body=%s invalidated=%d", rec.Code, rec.Body.String(), invalidatedApp)
	}
	secrets, err := eng.GetAppSecrets(ctx, app1.AppID)
	if err != nil || len(secrets) != 2 {
		t.Fatalf("expected 2 active secrets during rotation grace window, got %d err=%v", len(secrets), err)
	}

	// 4. Submit scheduled push via portal (ignoring any spoofed source) and cancel it.
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	pushBody := `{"source":1,"target_type":"broadcast","schedule_at":"` + future + `","payload":{"title":"Portal","body":"Hello"}}`
	reqPush := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/101/push", strings.NewReader(pushBody))
	reqPush.AddCookie(cookie)
	reqPush.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqPush)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("portal submit push = %d body=%s", rec.Code, rec.Body.String())
	}
	var pushResp logic.PushResult
	_ = json.Unmarshal(rec.Body.Bytes(), &pushResp)

	reqCancel := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/101/tasks/"+strconv.FormatInt(pushResp.TaskID, 10)+"/cancel", nil)
	reqCancel.AddCookie(cookie)
	reqCancel.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqCancel)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":true`) {
		t.Fatalf("portal cancel task = %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Enriched task list includes payload, target_expr, and authoritative numeric source=2 (web).
	reqTasks := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks", nil)
	reqTasks.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTasks)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"payload"`) || !strings.Contains(rec.Body.String(), `"target_expr"`) || !strings.Contains(rec.Body.String(), `"source":2`) {
		t.Fatalf("portal list tasks = %d body=%s", rec.Code, rec.Body.String())
	}
	reqTasksWeb := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks?source=2", nil)
	reqTasksWeb.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTasksWeb)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"source":2`) {
		t.Fatalf("portal list tasks source=2 = %d body=%s", rec.Code, rec.Body.String())
	}
	reqTasksAPI := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks?source=1", nil)
	reqTasksAPI.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTasksAPI)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"source":2`) {
		t.Fatalf("portal list tasks source=1 = %d body=%s", rec.Code, rec.Body.String())
	}
	reqTasksSys := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks?source=system", nil)
	reqTasksSys.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTasksSys)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"source":2`) {
		t.Fatalf("portal list tasks source=system = %d body=%s", rec.Code, rec.Body.String())
	}
	reqTasksBad := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks?source=bad", nil)
	reqTasksBad.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqTasksBad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("portal list tasks source=bad = %d, want 400", rec.Code)
	}

	// 6. Register, list, and delete device.
	reqRegDev := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/101/devices", strings.NewReader(`{"device_id":"dev-p1","user_id":"user-p1","platform":"ios","vendor":"apns","push_token":"apns-tok-1","tags":["vip"]}`))
	reqRegDev.AddCookie(cookie)
	reqRegDev.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqRegDev)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"app_id":"101"`) {
		t.Fatalf("portal register device = %d body=%s", rec.Code, rec.Body.String())
	}

	reqListDevs := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/devices", nil)
	reqListDevs.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqListDevs)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dev-p1"`) {
		t.Fatalf("portal list devices = %d body=%s", rec.Code, rec.Body.String())
	}

	// Cross-tenant device access returns 403 / 404.
	reqCrossDev := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/20/apps/201/devices", nil)
	reqCrossDev.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqCrossDev)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant GET devices = %d, want 403", rec.Code)
	}
	reqIDORDev := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/201/devices", nil)
	reqIDORDev.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqIDORDev)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("IDOR GET devices = %d, want 404", rec.Code)
	}

	// 7. Subscribe & unsubscribe topics.
	reqSub := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/101/topics/subscribe", strings.NewReader(`{"user_id":"user-p1","topics":["orders","news"]}`))
	reqSub.AddCookie(cookie)
	reqSub.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqSub)
	if rec.Code != http.StatusOK {
		t.Fatalf("portal subscribe topics = %d body=%s", rec.Code, rec.Body.String())
	}
	reqUnsub := httptest.NewRequest(http.MethodPost, "/portal/v1/tenants/10/apps/101/topics/unsubscribe", strings.NewReader(`{"user_id":"user-p1","topics":["news"]}`))
	reqUnsub.AddCookie(cookie)
	reqUnsub.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqUnsub)
	if rec.Code != http.StatusOK {
		t.Fatalf("portal unsubscribe topics = %d body=%s", rec.Code, rec.Body.String())
	}

	// 8. Overview aggregates device_count, task_count, funnel_totals, and recent_tasks.
	reqOv := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/overview", nil)
	reqOv.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqOv)
	if rec.Code != http.StatusOK {
		t.Fatalf("portal overview = %d body=%s", rec.Code, rec.Body.String())
	}
	var ov struct {
		DeviceCount int              `json:"device_count"`
		TaskCount   int              `json:"task_count"`
		Funnel      map[string]int64 `json:"funnel_totals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if ov.DeviceCount != 1 || ov.TaskCount != 1 || ov.Funnel == nil {
		t.Fatalf("unexpected overview payload: %+v", ov)
	}

	// Cross-tenant overview isolation.
	reqIDOROv := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/201/overview", nil)
	reqIDOROv.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqIDOROv)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("IDOR GET overview = %d, want 404", rec.Code)
	}

	// Device analytics endpoint + cross-tenant isolation.
	reqStats := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/devices/analytics", nil)
	reqStats.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqStats)
	if rec.Code != http.StatusOK {
		t.Fatalf("portal devices analytics = %d body=%s", rec.Code, rec.Body.String())
	}
	var devStats storage.DeviceAnalytics
	if err := json.Unmarshal(rec.Body.Bytes(), &devStats); err != nil {
		t.Fatalf("decode device analytics: %v", err)
	}
	if devStats.TotalActive != 1 {
		t.Fatalf("TotalActive = %d, want 1", devStats.TotalActive)
	}
	reqIDORStats := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/201/devices/analytics", nil)
	reqIDORStats.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqIDORStats)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("IDOR GET devices analytics = %d, want 404", rec.Code)
	}

	// 9. Delete device.
	reqDelDev := httptest.NewRequest(http.MethodDelete, "/portal/v1/tenants/10/apps/101/devices/dev-p1", nil)
	reqDelDev.AddCookie(cookie)
	reqDelDev.Header.Set("X-CSRF-Token", sess.CSRFToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqDelDev)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("portal delete device = %d body=%s", rec.Code, rec.Body.String())
	}

	// 10. Pagination on devices, tasks, members, audit logs & accurate overview counts.
	for i := range 3 {
		_, _ = st.RegisterDevice(ctx, storage.Device{
			AppID: 101, DeviceID: "p-dev-" + strconv.Itoa(i), Platform: "web", Vendor: "none",
		})
	}
	reqPgDev := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/devices?limit=2", nil)
	reqPgDev.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqPgDev)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_more":true`) {
		t.Fatalf("portal paginated devices = %d body=%s", rec.Code, rec.Body.String())
	}
	reqPgOv := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/overview", nil)
	reqPgOv.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqPgOv)
	var ov2 struct {
		DeviceCount int `json:"device_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ov2)
	if ov2.DeviceCount != 3 {
		t.Fatalf("overview device_count = %d, want 3", ov2.DeviceCount)
	}
	reqBadCur := httptest.NewRequest(http.MethodGet, "/portal/v1/tenants/10/apps/101/tasks?cursor=bad", nil)
	reqBadCur.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqBadCur)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("portal bad task cursor = %d, want 400", rec.Code)
	}
}
