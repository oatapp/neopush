// Package probe provides lightweight health probe endpoints, security headers,
// and hardened HTTP/TLS server constructors for split NeoPush component binaries.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/oatapp/neopush/internal/config"
)

// ReadinessCheck validates an external dependency (e.g. PostgreSQL or Redis) for /readyz.
type ReadinessCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// WithSecurityHeaders applies baseline HTTP response security headers and optional HSTS.
func WithSecurityHeaders(next http.Handler, hsts bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		if hsts {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// RegisterProbes registers /livez, /readyz, and /healthz on mux.
func RegisterProbes(mux *http.ServeMux, checks []ReadinessCheck, isDraining func() bool, activeConns func() int64) {
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":    "alive",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
	})

	ready := func(w http.ResponseWriter, r *http.Request) {
		if isDraining != nil && isDraining() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "draining",
			})
			return
		}
		var conns int64
		if activeConns != nil {
			conns = activeConns()
		}

		checkCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		results := make(map[string]string, len(checks))
		for _, rc := range checks {
			if rc.Check == nil {
				continue
			}
			if err := rc.Check(checkCtx); err != nil {
				results[rc.Name] = "error"
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{
					"status": "not_ready",
					"checks": results,
				})
				return
			}
			results[rc.Name] = "ok"
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status":             "ok",
			"active_connections": conns,
			"checks":             results,
			"timestamp":          time.Now().UTC().Format(time.RFC3339),
		})
	}
	mux.HandleFunc("GET /readyz", ready)
	mux.HandleFunc("GET /healthz", ready)
}

// NewHTTPServer builds a hardened *http.Server with TLS 1.2+ AEAD ciphers when cert and key are set.
func NewHTTPServer(addr string, handler http.Handler, tlsCert, tlsKey string, isAdmin bool) *http.Server {
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	if isAdmin {
		srv.ReadTimeout = 15 * time.Second
		srv.WriteTimeout = 30 * time.Second
		srv.IdleTimeout = 60 * time.Second
	}
	if tlsCert != "" && tlsKey != "" {
		srv.TLSConfig = config.BuildServerTLSConfig()
	}
	return srv
}

// ServeHTTP starts srv (with TLS if both tlsCert and tlsKey are set) and invokes onErr on unexpected failure.
func ServeHTTP(srv *http.Server, tlsCert, tlsKey, name string, onErr func()) {
	useTLS := tlsCert != "" && tlsKey != ""
	slog.Info("neopush http server listening", "server", name, "addr", srv.Addr, "tls", useTLS)
	var err error
	if useTLS {
		err = srv.ListenAndServeTLS(tlsCert, tlsKey)
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("http server error", "server", name, "error", err)
		if onErr != nil {
			onErr()
		}
	}
}
