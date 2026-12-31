// Package web re-exports NeoPush's per-console embedded UI handlers (Admin Dashboard,
// Tenant Portal, and local Dev Console). Split component binaries import the sub-packages
// directly so unrelated console assets are not linked in.
package web

import (
	"net/http"

	"github.com/oatapp/neopush/web/admin"
	"github.com/oatapp/neopush/web/portal"
	"github.com/oatapp/neopush/web/static"
)

// Handler serves the local development WebSocket test console (non-production only).
func Handler() http.Handler {
	return static.Handler()
}

// AdminHandler serves the isolated platform Admin Dashboard UI.
func AdminHandler() http.Handler {
	return admin.Handler()
}

// PortalHandler serves the multi-tenant Tenant Portal UI.
func PortalHandler() http.Handler {
	return portal.Handler()
}
