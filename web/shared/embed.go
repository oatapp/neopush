// Package shared embeds the shared CSS/JS design-system assets used by NeoPush web consoles
// and serves them alongside a component-specific UI bundle with strict CSP and security headers.
package shared

import (
	"embed"
	"errors"
	"io/fs"
	"net/http"
)

//go:embed *.css *.js
var FS embed.FS

type layeredFS struct {
	primary  fs.FS
	fallback fs.FS
}

func (l layeredFS) Open(name string) (fs.File, error) {
	f, err := l.primary.Open(name)
	if err == nil {
		return f, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return l.fallback.Open(name)
	}
	return nil, err
}

// NewLayeredHandler serves files from primary with fallback to shared CSS/JS assets,
// applying NeoPush's strict CSP and browser security headers.
func NewLayeredHandler(primary fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(layeredFS{primary: primary, fallback: FS}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		fileServer.ServeHTTP(w, r)
	})
}
