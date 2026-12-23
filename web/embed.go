// Package web embeds NeoPush's static management UI bundles (Admin Dashboard, Tenant Portal, and local Dev Console)
// with strict Content-Security-Policy headers.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static/* admin/* portal/*
var embeddedAssets embed.FS

func subHandler(dir string) http.Handler {
	sub, err := fs.Sub(embeddedAssets, dir)
	if err != nil {
		panic("web: embed subfs " + dir + ": " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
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
