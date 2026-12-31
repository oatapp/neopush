package probe

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRegisterProbesAndSecurityHeaders(t *testing.T) {
	t.Parallel()

	draining := false
	failCheck := false
	conns := int64(42)

	mux := http.NewServeMux()
	RegisterProbes(mux, []ReadinessCheck{
		{
			Name: "redis",
			Check: func(_ context.Context) error {
				if failCheck {
					return errors.New("down")
				}
				return nil
			},
		},
	}, func() bool { return draining }, func() int64 { return conns })

	h := WithSecurityHeaders(mux, true)

	// /livez returns 200 with security headers & no-store.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/livez = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("X-Frame-Options") != "DENY" ||
		rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("missing expected security headers: %v", rec.Header())
	}

	// /readyz ok reports active_connections and checks.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal /readyz: %v", err)
	}
	if body["status"] != "ok" || body["active_connections"] != float64(42) {
		t.Fatalf("unexpected /readyz body: %v", body)
	}

	// /readyz fails when check errors.
	failCheck = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz failing check = %d, want 503", rec.Code)
	}

	// /readyz returns draining 503.
	failCheck = false
	draining = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/healthz draining = %d, want 503", rec.Code)
	}
}
