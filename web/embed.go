// Package web embeds NeoPush's static management UI bundles (Admin Dashboard, Tenant Portal, and local Dev Console)
// with a shared design-system kit and strict Content-Security-Policy headers.
package web

import (
	"embed"
	"errors"
	"io/fs"
	"net/http"
)

//go:embed shared/* static/* admin/* portal/*
var embeddedAssets embed.FS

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

func subHandler(dir string) http.Handler {
	primary, err := fs.Sub(embeddedAssets, dir)
	if err != nil {
		panic("web: embed subfs " + dir + ": " + err.Error())
	}
	shared, err := fs.Sub(embeddedAssets, "shared")
	if err != nil {
		panic("web: embed subfs shared: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(layeredFS{primary: primary, fallback: shared}))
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

// Handler serves the local development WebSocket test console (non-production only).
func Handler() http.Handler {
	return subHandler("static")
}

// AdminHandler serves the isolated platform Admin Dashboard UI.
func AdminHandler() http.Handler {
	return subHandler("admin")
}

// PortalHandler serves the multi-tenant Tenant Portal UI.
func PortalHandler() http.Handler {
	return subHandler("portal")
}
